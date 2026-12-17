package main

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

func local(ctx context.Context, q string) string {
	base, model := os.Getenv("FREE_LLM_BASE_URL"), os.Getenv("FREE_LLM_MODEL")
	if o := os.Getenv("OLLAMA_URL"); o != "" {
		base = strings.TrimRight(o, "/") + "/v1"
		model = env("OLLAMA_MODEL", "qwen2.5:0.5b")
	}
	u, err := url.Parse(base)
	if err != nil || model == "" || u.Host == "" || u.User != nil {
		return ""
	}
	h := map[string]string{}
	if os.Getenv("OLLAMA_URL") == "" {
		if u.Scheme != "https" {
			return ""
		}
		if k := os.Getenv("FREE_LLM_API_KEY"); k != "" {
			h["Authorization"] = "Bearer " + k
		}
	} else if u.Scheme != "https" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" {
		return ""
	}
	var out struct{ Choices []struct{ Message message } }
	if post(ctx, strings.TrimRight(base, "/")+"/chat/completions", h, obj{"model": model, "messages": []message{{"system", "Responda em português. Não invente leis ou prazos. Indique incertezas."}, {"user", q}}, "max_tokens": 280}, &out) != nil || len(out.Choices) == 0 {
		return ""
	}
	return out.Choices[0].Message.Content
}

var pending sync.Map

func paid(w http.ResponseWriter, r *http.Request, db *sql.DB, msgs []message) {
	k := r.Header.Get("X-OpenJus-Key")
	h := hash(k)
	if _, busy := pending.LoadOrStore(h, true); busy {
		fail(w, 429, "Consulta em andamento.")
		return
	}
	defer pending.Delete(h)
	day := time.Now().UTC().Format(time.DateOnly)
	var credits, used int
	if k == "" || db.QueryRow("SELECT creditos, CASE WHEN dia=? THEN gratis_usado ELSE 0 END FROM contas WHERE h=?", day, h).Scan(&credits, &used) != nil {
		fail(w, 401, "Chave inválida.")
		return
	}
	quota, _ := strconv.Atoi(env("FREE_DAILY_TOKENS", "5000"))
	free := max(0, quota-used)
	if credits+free <= 0 {
		fail(w, 402, "Saldo esgotado.")
		return
	}
	token, model := os.Getenv("ANTHROPIC_API_KEY"), os.Getenv("ANTHROPIC_MODEL")
	var out struct {
		Content []struct{ Text string }
		Usage   struct {
			In  int `json:"input_tokens"`
			Out int `json:"output_tokens"`
		}
	}
	if token == "" || model == "" || post(r.Context(), "https://api.anthropic.com/v1/messages", map[string]string{"x-api-key": token, "anthropic-version": "2023-06-01"}, obj{"model": model, "max_tokens": min(640, free+credits), "messages": msgs, "system": "Assistente informativo de direito brasileiro. Não invente referências."}, &out) != nil || len(out.Content) == 0 {
		fail(w, 503, "IA indisponível.")
		return
	}
	cost := out.Usage.In + out.Usage.Out
	deduct := min(cost, free)
	err := db.QueryRow("UPDATE contas SET gratis_usado=?,dia=?,creditos=max(0,creditos-?) WHERE h=? RETURNING creditos", used+deduct, day, cost-deduct, h).Scan(&credits)
	if err != nil {
		fail(w, 503, "Falha na contabilização.")
		return
	}
	reply(w, 200, obj{"resposta": out.Content[0].Text, "tokens": cost, "saldo": obj{"creditos": credits, "gratis_restante": free - deduct}})
}

var geminiSlots = make(chan struct{}, 2)

func gemini(w http.ResponseWriter, r *http.Request, q string) {
	k := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if k == "" {
		fail(w, 503, "Gemini não configurado.")
		return
	}
	if len(q) > 3000 || cpf.MatchString(q) || numberText.MatchString(q) {
		fail(w, 422, "Use até 3.000 bytes e remova CPF e número do processo.")
		return
	}
	select {
	case geminiSlots <- struct{}{}:
		defer func() { <-geminiSlots }()
	default:
		fail(w, 429, "Gemini ocupado. Tente novamente em instantes.")
		return
	}
	var out struct{ Choices []struct{ Message message } }
	model := env("GEMINI_MODEL", "gemini-3.1-flash-lite")
	err := post(r.Context(), "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions", map[string]string{"Authorization": "Bearer " + k}, obj{"model": model, "messages": []message{{"system", "Responda em português brasileiro com brevidade. Para questões jurídicas, indique incertezas, não invente normas e não solicite dados pessoais."}, {"user", q}}, "max_tokens": 768}, &out)
	if err != nil || len(out.Choices) == 0 || out.Choices[0].Message.Content == "" {
		if code, ok := err.(providerError); ok {
			fail(w, 502, "Gemini retornou "+code.Error()+".")
			return
		}
		fail(w, 502, "Gemini indisponível no momento.")
		return
	}
	reply(w, 200, obj{"resposta": out.Choices[0].Message.Content, "modelo": model})
}
