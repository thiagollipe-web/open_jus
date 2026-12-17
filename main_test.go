package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPI(t *testing.T) {
	h := handler(nil)
	for _, c := range []struct {
		method, path, body, want string
		status                   int
	}{
		{"GET", "/api/cnj/00000011120258260001", "", "tjsp", 200},
		{"GET", "/api/cnj/00000011220258260001", "", "detail", 422},
		{"POST", "/api/prazo", `{"inicio":"2026-12-18","dias":1}`, "2027-01-21", 200},
		{"POST", "/api/prazo", `{"inicio":"2026-02-13","dias":1,"feriados_extras":["2026-02-18"]}`, "2026-02-19", 200},
		{"POST", "/api/prazo", `{"inicio":"2026-02-13","dias":0}`, "detail", 422},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, strings.NewReader(c.body)))
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%v: %s", c, w.Body.String())
		}
	}
}
