package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var glossary = map[string]string{}
var connectors = obj{}

func init() {
	g, _ := assets.ReadFile("site/glossario.json")
	json.Unmarshal(g, &glossary)
	c, _ := assets.ReadFile("conectores.json")
	json.Unmarshal(c, &connectors)
}
func explain(q string) string {
	best := ""
	for k := range glossary {
		if strings.Contains(strings.ToLower(q), k) && len(k) > len(best) {
			best = k
		}
	}
	return glossary[best]
}
func fail(w http.ResponseWriter, status int, s string) { reply(w, status, obj{"detail": s}) }
func decode(r *http.Request, v any) bool {
	d := json.NewDecoder(r.Body)
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func register(m *http.ServeMux, db *sql.DB) {
	m.HandleFunc("GET /api/saude", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, obj{"status": "ok", "versao": "2.0-go"}) })
	m.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		_, e := search(r.Context(), "direito", 1, false)
		reply(w, 200, obj{"indice_de_leis": e == nil, "datajud_chave_definida": key() != "", "ia_gratuita_configurada": os.Getenv("FREE_LLM_BASE_URL") != "" && os.Getenv("FREE_LLM_MODEL") != "", "ia_chave_definida": os.Getenv("FREE_LLM_API_KEY") != ""})
	})
	m.HandleFunc("GET /api/conectores", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, connectors) })
	m.HandleFunc("GET /api/traduzir", func(w http.ResponseWriter, r *http.Request) {
		s := explain(r.URL.Query().Get("movimento"))
		if s == "" {
			s = "Movimentação não encontrada no glossário."
		}
		reply(w, 200, obj{"explicacao": s})
	})
	m.HandleFunc("GET /api/processo/{numero}", func(w http.ResponseWriter, r *http.Request) {
		code, data := processo(r.Context(), db, r.PathValue("numero"))
		reply(w, code, data)
	})
	m.HandleFunc("GET /api/leis", func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		n := 5
		current := false
		var err error
		if v.Has("limite") {
			n, err = strconv.Atoi(v.Get("limite"))
		}
		if v.Has("vigentes") && err == nil {
			current, err = strconv.ParseBool(v.Get("vigentes"))
		}
		if err != nil || n < 1 || n > 20 || v.Get("q") == "" || len(v.Get("q")) > 4096 {
			fail(w, 422, "Confira a consulta e o limite.")
			return
		}
		items, e := search(r.Context(), v.Get("q"), n, current)
		if e != nil {
			fail(w, 503, "Índice indisponível.")
			return
		}
		reply(w, 200, items)
	})
	for _, path := range []string{"POST /api/ensinar", "GET /admin/pendentes", "POST /admin/aprovar", "POST /admin/chaves", "POST /admin/creditos"} {
		m.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { manage(w, r, db) })
	}
	for _, path := range []string{"POST /api/chat", "POST /api/chat-llm"} {
		m.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) { chat(w, r, db) })
	}
}
func manage(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	var p struct {
		Pergunta, Resposta, Rotulo, Chave string
		ID, Creditos, Tokens              int
	}
	if r.URL.Path != "/api/ensinar" {
		t := os.Getenv("ADMIN_TOKEN")
		if t == "" || subtle.ConstantTimeCompare([]byte(t), []byte(r.Header.Get("X-Admin-Token"))) != 1 {
			fail(w, 403, "Acesso negado.")
			return
		}
	}
	bad := func() { fail(w, 422, "Dados inválidos.") }
	if r.Method == "POST" && !decode(r, &p) {
		bad()
		return
	}
	var err error
	out := obj{}
	switch r.URL.Path {
	case "/api/ensinar":
		a, b := utf8.RuneCountInString(p.Pergunta), utf8.RuneCountInString(p.Resposta)
		if a < 5 || a > 300 || b < 5 || b > 1500 {
			bad()
			return
		}
		_, err = db.Exec("INSERT INTO conhecimento(pergunta,resposta) VALUES(?,?)", clean(p.Pergunta), clean(p.Resposta))
		out["status"] = "pendente"
	case "/admin/pendentes":
		list := []obj{}
		rows, e := db.Query("SELECT id,pergunta,resposta FROM conhecimento WHERE aprovado=0 ORDER BY id LIMIT 200")
		if e != nil {
			fail(w, 503, "Banco indisponível.")
			return
		}
		defer rows.Close()
		for rows.Next() {
			var id int
			var q, a string
			if err = rows.Scan(&id, &q, &a); err != nil {
				break
			}
			list = append(list, obj{"id": id, "pergunta": q, "resposta": a})
		}
		rows.Close()
		out["pendentes"] = list
		gaps := []obj{}
		if g, e := db.Query("SELECT texto,n FROM lacunas ORDER BY n DESC LIMIT 30"); e == nil {
			defer g.Close()
			for g.Next() {
				var q string
				var n int
				if g.Scan(&q, &n) == nil {
					gaps = append(gaps, obj{"texto": q, "n": n})
				}
			}
		}
		out["lacunas"] = gaps
	case "/admin/aprovar":
		err = db.QueryRow("UPDATE conhecimento SET aprovado=1 WHERE id=? RETURNING id", p.ID).Scan(&p.ID)
		out["status"] = "aprovado"
	case "/admin/chaves":
		if p.Creditos < 0 || len(p.Rotulo) > 200 {
			bad()
			return
		}
		var buf [32]byte
		rand.Read(buf[:])
		k := "oj_" + hex.EncodeToString(buf[:])
		_, err = db.Exec("INSERT INTO contas(h,creditos,dia,rotulo) VALUES(?,?,date('now'),?)", hash(k), p.Creditos, p.Rotulo)
		out["chave"] = k
	case "/admin/creditos":
		if p.Tokens < 1 {
			bad()
			return
		}
		err = db.QueryRow("UPDATE contas SET creditos=creditos+? WHERE h=? RETURNING creditos", p.Tokens, hash(p.Chave)).Scan(&p.Creditos)
		out["creditos"] = p.Creditos
	}
	if err == sql.ErrNoRows {
		fail(w, 404, "Registro ausente.")
	} else if err != nil {
		fail(w, 503, "Banco indisponível.")
	} else {
		reply(w, 200, out)
	}
}

var days = regexp.MustCompile(`(?i)([0-9]{1,3})\s+dias`)
var dateText = regexp.MustCompile(`\d{4}-\d\d-\d\d|\d\d/\d\d/\d{4}`)
var numberText = regexp.MustCompile(`\b\d{7}-?\d{2}\.?\d{4}\.?\d\.?\d{2}\.?\d{4}\b`)

func calculate(data obj) (int, string) {
	b, _ := json.Marshal(data)
	w := httptest.NewRecorder()
	prazo(w, httptest.NewRequest("POST", "/api/prazo", bytes.NewReader(b)))
	return w.Code, w.Body.String()
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func chat(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	var p struct{ Mensagens []message }
	if !decode(r, &p) || len(p.Mensagens) > 40 {
		fail(w, 422, "Conversa inválida.")
		return
	}
	q := ""
	size := 0
	for _, m := range p.Mensagens {
		size += len(m.Content)
		if m.Role == "user" {
			q = strings.TrimSpace(m.Content)
		} else if m.Role != "assistant" {
			fail(w, 422, "Papel inválido.")
			return
		}
	}
	if q == "" || size > 8000 {
		fail(w, 422, "Confira a mensagem.")
		return
	}
	if r.URL.Path == "/api/chat-llm" {
		paid(w, r, db, p.Mensagens)
		return
	}
	answer := func(s string) { reply(w, 200, obj{"resposta": s}) }
	if n := numberText.FindString(q); n != "" {
		code, v := processo(r.Context(), db, n)
		s, _ := json.Marshal(v)
		reply(w, code, obj{"resposta": string(s), "processo": v})
		return
	}
	if m := days.FindStringSubmatch(q); m != nil {
		d := dateText.FindString(q)
		if d == "" {
			answer("Informe também a data inicial em AAAA-MM-DD.")
			return
		}
		if t, e := time.Parse("02/01/2006", d); e == nil {
			d = t.Format(time.DateOnly)
		}
		n, _ := strconv.Atoi(m[1])
		_, s := calculate(obj{"dias": n, "inicio": d, "dias_uteis": !strings.Contains(strings.ToLower(q), "corridos")})
		var v obj
		json.Unmarshal([]byte(s), &v)
		if end, ok := v["vencimento"].(string); ok {
			answer("Vencimento estimado em " + end + ". Confira os feriados locais.")
		} else {
			answer("Confira a data e o prazo.")
		}
		return
	}
	var learned string
	if db.QueryRow("UPDATE conhecimento SET usos=usos+1 WHERE id=(SELECT id FROM conhecimento WHERE aprovado=1 AND lower(pergunta)=lower(?) ORDER BY id DESC LIMIT 1) RETURNING resposta", q).Scan(&learned) == nil {
		answer(learned)
		return
	}
	if s := explain(q); s != "" {
		answer(s)
		return
	}
	laws, _ := search(r.Context(), q, 1, false)
	if len(laws) > 0 {
		l := laws[0]
		answer(l["titulo"].(string) + " — " + l["urn"].(string) + "\n" + l["texto"].(string))
		return
	}
	if s := local(r.Context(), clean(q)); s != "" {
		answer(s)
		return
	}
	answer("Não encontrei uma resposta. Tente um termo jurídico, um número CNJ ou um prazo com data.")
}
