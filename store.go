package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	_ "github.com/mattn/go-sqlite3"
	"go.yaml.in/yaml/v3"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func paths() (string, string, error) {
	a, _ := filepath.Abs(env("DB_PATH", "data/openjus.db"))
	b, _ := filepath.Abs(env("LEIS_DB_PATH", "data/leis.db"))
	x, _ := os.Stat(a)
	y, _ := os.Stat(b)
	if a == b || x != nil && y != nil && os.SameFile(x, y) {
		return "", "", errors.New("separe os bancos")
	}
	return a, b, nil
}
func openDB() (*sql.DB, error) {
	file, _, err := paths()
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", file+"?_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS conhecimento(id INTEGER PRIMARY KEY,pergunta TEXT,resposta TEXT,aprovado INTEGER DEFAULT 0,usos INTEGER DEFAULT 0);
 CREATE TABLE IF NOT EXISTS lacunas(texto TEXT PRIMARY KEY,n INTEGER DEFAULT 1);
 CREATE TABLE IF NOT EXISTS contas(h TEXT PRIMARY KEY,creditos INTEGER DEFAULT 0,gratis_usado INTEGER DEFAULT 0,dia TEXT,rotulo TEXT);
 CREATE TABLE IF NOT EXISTS snapshots(id INTEGER PRIMARY KEY,numero_hash TEXT,numero TEXT,sigiloso INTEGER,capturado_em TEXT,payload TEXT);`)
	return db, err
}
func ingest() error {
	_, out, err := paths()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(out), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(out), "indice-*")
	if err != nil {
		return err
	}
	f.Close()
	defer os.Remove(f.Name())
	db, err := sql.Open("sqlite3", f.Name())
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE leis_docs(path TEXT PRIMARY KEY,titulo TEXT,urn TEXT,situacao TEXT,ementa TEXT,meta TEXT);
 CREATE VIRTUAL TABLE leis_fts USING fts5(texto,path UNINDEXED,titulo,urn UNINDEXED,situacao UNINDEXED);`)
	if err != nil {
		return err
	}
	root := env("LEIS_DIR", "data/leis_iniciais")
	count := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		raw, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		body := strings.ReplaceAll(string(raw), "\r\n", "\n")
		meta := map[string]any{}
		if strings.HasPrefix(body, "---\n") {
			head, rest, ok := strings.Cut(body[4:], "\n---\n")
			if !ok {
				return errors.New("YAML incompleto: " + path)
			}
			if e = yaml.Unmarshal([]byte(head), &meta); e != nil {
				return e
			}
			body = rest
		}
		if strings.TrimSpace(body) == "" {
			return nil
		}
		pick := func(keys ...string) string {
			for _, k := range keys {
				if s, ok := meta[k].(string); ok && s != "" {
					return s
				}
			}
			return ""
		}
		title := pick("titulo", "título", "title", "nome")
		if title == "" {
			title = strings.TrimSuffix(d.Name(), ".md")
		}
		urn, status := pick("urn", "urn_lex", "lex"), pick("situacao", "situação", "status")
		rel, _ := filepath.Rel(root, path)
		j, e := json.Marshal(meta)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO leis_docs VALUES(?,?,?,?,?,?)", rel, title, urn, status, pick("ementa"), string(j)); e != nil {
			return e
		}
		chars := []rune(body)
		for i := 0; i < len(chars); i += 1400 {
			if _, e = tx.Exec("INSERT INTO leis_fts VALUES(?,?,?,?,?)", string(chars[i:min(i+1600, len(chars))]), rel, title, urn, status); e != nil {
				return e
			}
			count++
		}
		return nil
	})
	if err != nil {
		return err
	}
	if count == 0 {
		return errors.New("acervo vazio")
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if err = db.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), out)
}

var words = regexp.MustCompile(`[\pL\pN_]+`)

func search(ctx context.Context, q string, n int, current bool) ([]obj, error) {
	result := []obj{}
	var terms []string
	for _, t := range words.FindAllString(q, 64) {
		if utf8.RuneCountInString(t) > 2 {
			terms = append(terms, "\""+t+"\"")
		}
	}
	if len(terms) == 0 {
		return result, nil
	}
	_, file, err := paths()
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", "file:"+file+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	query := "SELECT f.texto,f.path,f.titulo,f.urn,f.situacao,bm25(leis_fts),d.meta FROM leis_fts f JOIN leis_docs d ON d.path=f.path WHERE leis_fts MATCH ?"
	if current {
		query += " AND lower(trim(f.situacao)) IN ('vigente','em vigor','vigente parcialmente','parcialmente vigente')"
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY 6 LIMIT ?", strings.Join(terms, " OR "), n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var body, path, title, urn, status, meta string
		var score float64
		if err = rows.Scan(&body, &path, &title, &urn, &status, &score, &meta); err != nil {
			return nil, err
		}
		var data obj
		json.Unmarshal([]byte(meta), &data)
		result = append(result, obj{"texto": body, "path": path, "titulo": title, "urn": urn, "situacao": status, "score": score, "fonte": data["fonte"], "baixado_em": data["baixado_em"], "versao_texto": data["versao_texto"]})
	}
	return result, rows.Err()
}
