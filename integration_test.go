package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestIntegration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DB_PATH", dir+"/state.db")
	t.Setenv("LEIS_DB_PATH", dir+"/idx.db")
	t.Setenv("LEIS_DIR", "data/leis_iniciais")
	t.Setenv("ADMIN_TOKEN", "local-test")
	t.Setenv("DATAJUD_API_KEY_FILE", dir+"/key")
	if err := ingest(); err != nil {
		t.Fatal(err)
	}
	db, err := openDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := handler(db)
	request := func(path, body string, admin bool, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if admin {
			r.Header.Set("X-Admin-Token", "local-test")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if !strings.Contains(request("/api/leis?q=consumidor&limite=1", "", false, 200), "urn:lex") {
		t.Fatal("fonte")
	}
	request("/api/leis?q=x&limite=21", "", false, 422)
	request("/api/ensinar", `{"pergunta":"pergunta teste","resposta":"resposta teste"}`, false, 200)
	request("/admin/pendentes", "", false, 403)
	request("/admin/aprovar", `{"id":1}`, true, 200)
	if !strings.Contains(request("/api/chat", `{"mensagens":[{"role":"user","content":"pergunta teste"}]}`, false, 200), "resposta teste") {
		t.Fatal("chat")
	}
	var account struct{ Chave string }
	json.Unmarshal([]byte(request("/admin/chaves", "{}", true, 200)), &account)
	request("/admin/creditos", `{"tokens":10,"chave":"`+account.Chave+`"}`, true, 200)
	request("/api/chat-llm", `{"mensagens":[{"role":"user","content":"teste"}]}`, false, 401)
	prev := client.Transport
	defer func() { client.Transport = prev }()
	for _, sig := range []string{"1", "null", "0"} {
		if err := os.WriteFile(dir+"/key", []byte("teste"+sig), 0600); err != nil {
			t.Fatal(err)
		}
		client.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "APIKey teste"+sig {
				t.Fatal("rotação")
			}
			body := `{"hits":{"hits":[{"_source":{"numeroProcesso":"00000011120258260001","nivelSigilo":` + sig + `,"classe":{"nome":"exemplo"},"movimentos":[{"nome":"123.456.789-00"}]}}]}}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		code := 200
		if sig == "null" {
			code = 502
		}
		v := request("/api/processo/00000011120258260001", "", false, code)
		var n int
		if err = db.QueryRow("SELECT count(*) FROM snapshots").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(v, "123.456") || sig != "0" && (n != 0 || strings.Contains(v, "exemplo")) || sig == "0" && n != 1 {
			t.Fatal("sigilo")
		}
	}

	for _, tool := range catalog {
		_, bad := call(context.Background(), db, tool["name"].(string), obj{"consulta": "consumidor", "dias": 1, "data_inicio": "2026-12-18", "numero_cnj": "00000011120258260001", "nome_movimento": "conclusos para despacho", "caso_de_uso": "csv"})
		if bad {
			t.Fatal(tool["name"])
		}
	}

	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("private"))}, nil
	})
	if v := request("/api/processo/00000011120258260001", "", false, 502); !strings.Contains(v, "401") || strings.Contains(v, "private") {
		t.Fatal("erro do provedor")
	}
}

func TestGemini(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "mock-key")
	prev := client.Transport
	defer func() { client.Transport = prev }()
	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "generativelanguage.googleapis.com" || r.Header.Get("Authorization") != "Bearer mock-key" {
			t.Fatal("destino")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"}}]}`))}, nil
	})
	for q, status := range map[string]int{"teste": 200, "123.456.789-00": 422, "0000001-11.2025.8.26.0001": 422} {
		w := httptest.NewRecorder()
		handler(nil).ServeHTTP(w, httptest.NewRequest("POST", "/api/chat", strings.NewReader(`{"gemini":true,"mensagens":[{"role":"user","content":"`+q+`"}]}`)))
		if w.Code != status || strings.Contains(w.Body.String(), "mock-key") {
			t.Fatal(w.Code)
		}
	}
}
