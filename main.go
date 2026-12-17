package main

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
func parse(num string) (string, string) {
	m := pattern.FindStringSubmatch(strings.TrimSpace(num))
	if m == nil {
		return "", ""
	}
	rest := 0
	for _, c := range m[1] + m[3] + m[4] + m[5] + m[6] + "00" {
		rest = (rest*10 + int(c-'0')) % 97
	}
	dv, _ := strconv.Atoi(m[2])
	n, _ := strconv.Atoi(m[5])
	alias := tribunal(m[4], n)
	if dv != 98-rest || alias == "" {
		return "", ""
	}
	return alias, strings.Join(m[1:], "")
}
func cnj(w http.ResponseWriter, r *http.Request) {
	alias, n := parse(r.PathValue("numero"))
	if alias == "" {
		reply(w, 422, obj{"detail": "Número CNJ inválido."})
		return
	}
	m := pattern.FindStringSubmatch(n)
	reply(w, 200, obj{"formatado": m[1] + "-" + m[2] + "." + strings.Join(m[3:], "."), "tribunal_datajud": alias})
}

//go:embed site conectores.json
var assets embed.FS

func handler(db *sql.DB) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/cnj/{numero}", cnj)
	mux.HandleFunc("POST /api/prazo", prazo)
	register(mux, db)
	site, _ := fs.Sub(assets, "site")
	mux.Handle("/", http.FileServerFS(site))
	var mu sync.Mutex
	counts := map[string]int{}
	window := time.Now()
	slots := make(chan struct{}, 64)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
		w.Header().Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/admin/") {
			if r.Header.Get("Origin") == "https://thiagollipe-web.github.io" && strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-OpenJus-Key")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
				if r.Method == "OPTIONS" {
					w.WriteHeader(204)
					return
				}
			}
			ip, _, _ := net.SplitHostPort(r.RemoteAddr)
			mu.Lock()
			if time.Since(window) >= time.Minute {
				clear(counts)
				window = time.Now()
			}
			if len(counts) >= 10000 && counts[ip] == 0 || counts[ip] >= 60 {
				mu.Unlock()
				reply(w, 429, obj{"detail": "Limite por minuto atingido."})
				return
			}
			counts[ip]++
			mu.Unlock()
		}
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
		ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}
func main() {
	if len(os.Args) > 1 && os.Args[1] == "ingest" {
		if err := ingest(); err != nil {
			log.Fatal(err)
		}
		return
	}
	db, err := openDB()
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		mcp(db)
		return
	}
	addr := os.Getenv("OPENJUS_ADDR")
	if port := os.Getenv("PORT"); port != "" {
		addr = ":" + port
	}
	if addr == "" {
		addr = "127.0.0.1:8000"
	}
	s := &http.Server{Addr: addr, Handler: handler(db), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 55 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		deadline, cancel := context.WithTimeout(context.Background(), 50*time.Second)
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
