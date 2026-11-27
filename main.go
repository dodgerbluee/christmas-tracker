package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed schema.sql
var schema string

type app struct {
	db   *sql.DB
	auth authConfig
}

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func env(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func run() error {
	path := env("DATABASE_PATH", "christmas.db")
	source := (&url.URL{Scheme: "file", Opaque: path}).String()
	db, err := sql.Open("sqlite3", source+"?_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	a := &app{db: db}
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "user":
			if len(args) != 2 || !usernamePattern.MatchString(args[1]) {
				return errors.New("usage: christmas user USERNAME, with the password on standard input")
			}
			data, err := io.ReadAll(io.LimitReader(os.Stdin, 1024))
			if err != nil {
				return err
			}
			password := strings.TrimRight(string(data), "\r\n")
			if len(password) < 12 || len(password) > 256 {
				return errors.New("password must be 12 to 256 bytes")
			}
			hash, err := passwordHash(password)
			if err != nil {
				return err
			}
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`INSERT INTO users (username,password) VALUES (?,?) ON CONFLICT(username) DO UPDATE SET password=excluded.password`, args[1], hash); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id=(SELECT id FROM users WHERE username=?)`, args[1]); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE login_settings SET password_enabled=1,revision=revision+1
    WHERE id=1 AND password_enabled=0 AND EXISTS(SELECT 1 FROM instance_admin JOIN users ON users.id=instance_admin.user_id WHERE username=?)`, args[1]); err != nil {
				return err
			}
			return tx.Commit()
		case "import":
			return a.importCommand(args[1:])
		default:
			return errors.New("unknown command")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := a.configureAuth(ctx); err != nil {
		return err
	}
	root := env("WEB_DIR", "web/dist/gift-tracker/browser")
	if _, err := os.Stat(filepath.Join(root, "index.html")); err != nil {
		return fmt.Errorf("Angular build is missing at %s: %w", root, err)
	}
	server := &http.Server{
		Addr:              env("ADDR", "127.0.0.1:8080"),
		Handler:           a.handler(root),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second,
	}
	log.Printf("Christmas gift tracker listening on %s", server.Addr)
	return server.ListenAndServe()
}

func (a *app) handler(root string) http.Handler {
	mux := http.NewServeMux()
	a.registerAuth(mux)
	a.registerAdmin(mux)
	a.registerAPI(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { problem(w, 404, "Endpoint not found") })
	mux.Handle("/", http.FileServer(http.Dir(root)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != "GET" && r.Method != "HEAD" && r.Header.Get("Origin") != a.auth.origin {
				problem(w, 403, "Request origin does not match this app")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if data != nil {
		_ = json.NewEncoder(w).Encode(data)
	}
}

func problem(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"error": message})
}

func serverError(w http.ResponseWriter, err error) {
	log.Print(err)
	problem(w, 500, "Something went wrong")
}

func decode(w http.ResponseWriter, r *http.Request, out any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		problem(w, 400, "Invalid request")
		return false
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		problem(w, 400, "Invalid request")
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		problem(w, 404, "Not found")
		return 0, false
	}
	return id, true
}
