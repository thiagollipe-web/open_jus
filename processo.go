package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

var protocols = new(http.Protocols)

func init() { protocols.SetHTTP1(true) }

var client = &http.Client{Transport: &http.Transport{Protocols: protocols, MaxIdleConnsPerHost: 4, IdleConnTimeout: 45 * time.Second, TLSHandshakeTimeout: 10 * time.Second}, Timeout: 42 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type providerError int

func (e providerError) Error() string { return fmt.Sprintf("HTTP %d", e) }
func post(ctx context.Context, url string, headers map[string]string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return providerError(resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}
func key() string {
	if f := os.Getenv("DATAJUD_API_KEY_FILE"); f != "" {
		b, e := os.ReadFile(f)
		if e != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	return os.Getenv("DATAJUD_API_KEY")
}
func hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

var cpf = regexp.MustCompile(`\b[0-9]{3}\.?[0-9]{3}\.?[0-9]{3}-?[0-9]{2}\b`)

func clean(s string) string { return cpf.ReplaceAllString(s, "[CPF]") }

type item struct{ Nome, DataHora string }
type source struct {
	NumeroProcesso        string
	NivelSigilo           *int
	Classe, OrgaoJulgador item
	Assuntos, Movimentos  []item
}

func processo(ctx context.Context, db *sql.DB, num string) (int, obj) {
	alias, number := parse(num)
	if alias == "" {
		return 422, obj{"detail": "Número CNJ inválido."}
	}
	k := key()
	if k == "" {
		return 503, obj{"detail": "Chave DataJud ausente."}
	}
	var out struct {
		Hits struct {
			Hits []struct {
				Source source `json:"_source"`
			}
		}
	}
	err := post(ctx, "https://api-publica.datajud.cnj.jus.br/api_publica_"+alias+"/_search", map[string]string{"Authorization": "APIKey " + k}, obj{"size": 1, "track_total_hits": false, "_source": []string{"numeroProcesso", "nivelSigilo", "classe.nome", "orgaoJulgador.nome", "assuntos.nome", "movimentos.nome", "movimentos.dataHora"}, "query": obj{"match": obj{"numeroProcesso": number}}}, &out)
	bad := obj{"detail": "Consulta ao DataJud indisponível."}
	var upstream providerError
	var network *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return 504, obj{"detail": "O DataJud não respondeu a tempo."}
	case errors.As(err, &upstream):
		if upstream == 429 {
			return 503, obj{"detail": "Limite de consultas do DataJud atingido."}
		}
		return 502, obj{"detail": "O DataJud retornou " + upstream.Error() + "."}
	case errors.As(err, &network):
		return 502, obj{"detail": "Falha de conexão com o DataJud."}
	case err != nil || out.Hits.Hits == nil:
		return 502, obj{"detail": "Não foi possível interpretar a resposta do DataJud."}
	}

	if len(out.Hits.Hits) == 0 {
		return 200, obj{"encontrado": false}
	}
	s := out.Hits.Hits[0].Source
	if s.NivelSigilo == nil || s.NumeroProcesso != number {
		return 502, bad
	}
	if *s.NivelSigilo != 0 {
		return 200, obj{"encontrado": true, "sigiloso": true, "aviso": "Processo sigiloso. Dados não armazenados."}
	}
	sort.SliceStable(s.Movimentos, func(i, j int) bool { return s.Movimentos[i].DataHora > s.Movimentos[j].DataHora })
	ass := []string{}
	for _, a := range s.Assuntos {
		ass = append(ass, clean(a.Nome))
	}
	moves := []obj{}
	for _, m := range s.Movimentos[:min(20, len(s.Movimentos))] {
		moves = append(moves, obj{"nome": clean(m.Nome), "data": m.DataHora, "explicacao": explain(m.Nome)})
	}
	laws, _ := search(ctx, s.Classe.Nome+" "+strings.Join(ass, " "), 3, false)
	related := []obj{}
	for _, l := range laws {
		related = append(related, obj{"titulo": l["titulo"], "arquivo": l["path"], "urn": l["urn"], "trecho": l["texto"]})
	}
	result := obj{"encontrado": true, "sigiloso": false, "classe": clean(s.Classe.Nome), "assuntos": ass, "orgao_julgador": clean(s.OrgaoJulgador.Nome), "movimentos": moves, "legislacao_relacionada": related}
	tx, e := db.BeginTx(ctx, nil)
	if e != nil {
		return 503, bad
	}
	defer tx.Rollback()
	var prev string
	var old struct{ Movimentos []obj }
	e = tx.QueryRow("SELECT payload FROM snapshots WHERE numero_hash=? ORDER BY id DESC LIMIT 1", hash(number)).Scan(&prev)
	if e != nil && e != sql.ErrNoRows {
		return 503, bad
	}
	json.Unmarshal([]byte(prev), &old)
	seen := map[string]bool{}
	for _, m := range old.Movimentos {
		seen[fmt.Sprint(m["data"], m["nome"])] = true
	}
	news := []string{}
	for _, m := range moves {
		if !seen[fmt.Sprint(m["data"], m["nome"])] {
			news = append(news, m["nome"].(string))
		}
	}
	payload, _ := json.Marshal(obj{"movimentos": moves})
	if string(payload) != prev {
		_, e = tx.Exec("INSERT INTO snapshots(numero_hash,sigiloso,capturado_em,payload) VALUES(?,0,datetime('now'),?)", hash(number), string(payload))
		if e != nil {
			return 503, bad
		}
	}
	if tx.Commit() != nil {
		return 503, bad
	}
	result["novos_desde_ultima_consulta"] = news
	return 200, result
}
