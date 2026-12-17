package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type obj = map[string]any

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

var pattern = regexp.MustCompile(`^([0-9]{7})-?([0-9]{2})\.?([0-9]{4})\.?([0-9])\.?([0-9]{2})\.?([0-9]{4})$`)
var states = strings.Fields("- ac al ap am ba ce dft es go ma mt ms mg pa pb pr pe pi rj rn rs ro rr sc se sp to")

func tribunal(j string, n int) string {
	if n == 0 {
		return map[string]string{"3": "stj", "5": "tst", "6": "tse", "7": "stm"}[j]
	}
	switch {
	case j == "4" && n <= 6:
		return "trf" + strconv.Itoa(n)
	case j == "5" && n <= 24:
		return "trt" + strconv.Itoa(n)
	case j == "6" && n < len(states):
		return "tre-" + strings.Replace(states[n], "dft", "df", 1)
	case j == "8" && n < len(states):
		return "tj" + states[n]
	case j == "9":
		return map[int]string{13: "tjmmg", 21: "tjmrs", 26: "tjmsp"}[n]
	}
	return ""
}
func cnj(w http.ResponseWriter, r *http.Request) {
	m := pattern.FindStringSubmatch(strings.TrimSpace(r.PathValue("numero")))
	if m == nil {
		reply(w, 422, obj{"detail": "Formato CNJ inválido."})
		return
	}
	rest := 0
	for _, c := range m[1] + m[3] + m[4] + m[5] + m[6] + "00" {
		rest = (rest*10 + int(c-'0')) % 97
	}
	dv, _ := strconv.Atoi(m[2])
	n, _ := strconv.Atoi(m[5])
	alias := tribunal(m[4], n)
	if dv != 98-rest || alias == "" {
		reply(w, 422, obj{"detail": "Verifique o dígito e o tribunal."})
		return
	}
	reply(w, 200, obj{"formatado": m[1] + "-" + m[2] + "." + strings.Join(m[3:], "."), "tribunal_datajud": alias})
}
func handler(target *url.URL) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/cnj/{numero}", cnj)
	mux.HandleFunc("POST /api/prazo", prazo)
	proxy := &httputil.ReverseProxy{Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(target)
		p.SetXForwarded()
	}, ErrorHandler: func(w http.ResponseWriter, r *http.Request, e error) {
		reply(w, 502, obj{"detail": "Serviço indisponível."})
	}}
	mux.Handle("/api/", proxy)
	mux.Handle("/admin/", proxy)
	mux.Handle("/", http.FileServer(http.Dir("site")))
	slots := make(chan struct{}, 64)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			reply(w, 503, obj{"detail": "Servidor ocupado."})
			return
		}
		if r.ContentLength > 1<<20 {
			reply(w, 413, obj{"detail": "Corpo muito grande."})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}
func main() {
	target, _ := url.Parse("http://127.0.0.1:8001")
	addr := os.Getenv("OPENJUS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8000"
	}
	s := &http.Server{Addr: addr, Handler: handler(target), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		deadline, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		if err := s.Shutdown(deadline); err != nil {
			log.Print(err)
		}
		close(done)
	}()
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-done
}
