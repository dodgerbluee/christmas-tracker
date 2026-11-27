package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/crypto/argon2"
	"golang.org/x/oauth2"
)

const sessionCookie = "gift_session"
const loginCookie = "gift_oidc"

type authConfig struct {
	origin, issuer   string
	password, secure bool
	verifier         *oidc.IDTokenVerifier
	oauth            oauth2.Config
	attempts         loginLimiter
}

type loginLimiter struct {
	sync.Mutex
	buckets map[string]attemptBucket
}
type attemptBucket struct {
	count   int
	expires time.Time
}

func (l *loginLimiter) allow(ip string) bool {
	l.Lock()
	defer l.Unlock()
	now := time.Now()
	if l.buckets == nil {
		l.buckets = make(map[string]attemptBucket)
	}
	for key, entry := range l.buckets {
		if now.After(entry.expires) {
			delete(l.buckets, key)
		}
	}
	entry, exists := l.buckets[ip]
	if !exists {
		if len(l.buckets) >= 4096 {
			return false
		}
		entry.expires = now.Add(time.Minute)
	}
	if entry.count >= 12 {
		return false
	}
	entry.count++
	l.buckets[ip] = entry
	return true
}

func (a *app) configureAuth(ctx context.Context) error {
	a.auth.origin = strings.TrimRight(env("PUBLIC_ORIGIN", "http://127.0.0.1:8080"), "/")
	origin, err := url.Parse(a.auth.origin)
	if err != nil || origin.Host == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return errors.New("PUBLIC_ORIGIN must be an origin such as https://gifts.example.com")
	}
	a.auth.secure = origin.Scheme == "https"
	if !a.auth.secure && !(origin.Scheme == "http" && (origin.Hostname() == "localhost" || origin.Hostname() == "127.0.0.1" || origin.Hostname() == "::1")) {
		return errors.New("PUBLIC_ORIGIN must use HTTPS outside localhost")
	}
	mode := env("AUTH_MODE", "password")
	if mode != "password" && mode != "oidc" && mode != "both" {
		return errors.New("AUTH_MODE must be password, oidc, or both")
	}
	a.auth.password = mode != "oidc"
	if mode == "password" {
		return nil
	}
	a.auth.issuer = env("OIDC_ISSUER", "")
	id, secret := env("OIDC_CLIENT_ID", ""), env("OIDC_CLIENT_SECRET", "")
	if a.auth.issuer == "" || id == "" || secret == "" {
		return errors.New("set OIDC_ISSUER, OIDC_CLIENT_ID, and OIDC_CLIENT_SECRET")
	}
	issuerURL, err := url.Parse(a.auth.issuer)
	if err != nil || issuerURL.Scheme != "https" || issuerURL.Host == "" || issuerURL.User != nil {
		return errors.New("OIDC_ISSUER must be an HTTPS URL")
	}
	provider, err := oidc.NewProvider(ctx, a.auth.issuer)
	if err != nil {
		return fmt.Errorf("OIDC discovery: %w", err)
	}
	a.auth.verifier = provider.Verifier(&oidc.Config{ClientID: id})
	a.auth.oauth = oauth2.Config{
		ClientID: id, ClientSecret: secret, Endpoint: provider.Endpoint(),
		RedirectURL: a.auth.origin + "/api/auth/oidc/callback", Scopes: []string{oidc.ScopeOpenID, "profile"},
	}
	return nil
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func tokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func passwordHash(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	digest := argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32)
	return base64.RawStdEncoding.EncodeToString(append(salt, digest...)), nil
}

func validPassword(password, hash string) bool {
	data, _ := base64.RawStdEncoding.DecodeString(hash)
	configured := len(data) == 48
	if !configured {
		data = make([]byte, 48)
	}
	digest := argon2.IDKey([]byte(password), data[:16], 3, 64*1024, 2, 32)
	return subtle.ConstantTimeCompare(digest, data[16:]) == 1 && configured
}

func (a *app) cookie(w http.ResponseWriter, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: age, HttpOnly: true, Secure: a.auth.secure, SameSite: http.SameSiteLaxMode})
}

type account struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

func (a *app) currentUser(r *http.Request) (account, error) {
	var user account
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return user, sql.ErrNoRows
	}
	err = a.db.QueryRowContext(r.Context(), `SELECT users.id, username FROM sessions JOIN users ON users.id=sessions.user_id WHERE token=? AND expires>?`,
		tokenHash(cookie.Value), time.Now().Unix()).Scan(&user.ID, &user.Username)
	return user, err
}

func (a *app) newSession(w http.ResponseWriter, r *http.Request, id int64) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	oldToken := ""
	if old, err := r.Cookie(sessionCookie); err == nil {
		oldToken = tokenHash(old.Value)
	}
	now := time.Now()
	if _, err := tx.Exec(`DELETE FROM sessions WHERE expires<=? OR token=?`, now.Unix(), oldToken); err != nil {
		return err
	}
	age := 7 * 24 * time.Hour
	if _, err := tx.Exec(`INSERT INTO sessions VALUES (?,?,?)`, tokenHash(token), id, now.Add(age).Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	a.cookie(w, sessionCookie, token, int(age.Seconds()))
	return nil
}

func (a *app) registerAuth(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/session", func(w http.ResponseWriter, r *http.Request) {
		user, err := a.currentUser(r)
		var active *account
		if err == nil {
			active = &user
		} else if !errors.Is(err, sql.ErrNoRows) {
			serverError(w, err)
			return
		}
		reply(w, 200, map[string]any{"user": active, "password": a.auth.password, "oidc": a.auth.verifier != nil})
	})
	mux.HandleFunc("POST /api/auth/login", a.loginPassword)
	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(sessionCookie); err == nil {
			if _, err := a.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token=?`, tokenHash(cookie.Value)); err != nil {
				serverError(w, err)
				return
			}
		}
		a.cookie(w, sessionCookie, "", -1)
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/auth/oidc", a.startOIDC)
	mux.HandleFunc("POST /api/auth/oidc/link", a.startLink)
	mux.HandleFunc("GET /api/auth/oidc/callback", a.finishOIDC)
}

func (a *app) loginPassword(w http.ResponseWriter, r *http.Request) {
	if !a.auth.password {
		problem(w, 404, "Password sign-in is disabled")
		return
	}
	var input struct{ Username, Password string }
	if !decode(w, r, &input) {
		return
	}
	if !usernamePattern.MatchString(input.Username) || len(input.Password) > 256 {
		problem(w, 401, "Incorrect username or password")
		return
	}
	if !a.allowPasswordAttempt(r) {
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return
	}
	var id int64
	var hash sql.NullString
	err := a.db.QueryRowContext(r.Context(), `SELECT id,password FROM users WHERE username=?`, input.Username).Scan(&id, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	if !validPassword(input.Password, hash.String) || err != nil {
		problem(w, 401, "Incorrect username or password")
		return
	}
	if err := a.newSession(w, r, id); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) startOIDC(w http.ResponseWriter, r *http.Request) {
	if a.auth.verifier == nil {
		problem(w, 404, "authentik sign-in is disabled")
		return
	}
	destination, err := a.oidcDestination(w, "")
	if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, destination, http.StatusFound)
}

func (a *app) allowPasswordAttempt(r *http.Request) bool {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	return a.auth.attempts.allow(ip)
}

func (a *app) startLink(w http.ResponseWriter, r *http.Request) {
	if !a.auth.password || a.auth.verifier == nil {
		problem(w, 404, "Account linking is disabled")
		return
	}
	user, err := a.currentUser(r)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 401, "Sign in to continue")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	var input struct{ Password string }
	if !decode(w, r, &input) {
		return
	}
	if len(input.Password) > 256 {
		problem(w, 400, "Incorrect app password")
		return
	}
	if !a.allowPasswordAttempt(r) {
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return
	}
	var hash sql.NullString
	if err := a.db.QueryRowContext(r.Context(), `SELECT password FROM users WHERE id=?`, user.ID).Scan(&hash); err != nil {
		serverError(w, err)
		return
	}
	if !validPassword(input.Password, hash.String) {
		problem(w, 400, "Incorrect app password")
		return
	}
	cookie, _ := r.Cookie(sessionCookie)
	destination, err := a.oidcDestination(w, tokenHash(cookie.Value))
	if err != nil {
		serverError(w, err)
		return
	}
	reply(w, 200, map[string]string{"url": destination})
}

func (a *app) oidcDestination(w http.ResponseWriter, session string) (string, error) {
	state, err := randomToken()
	if err != nil {
		return "", err
	}
	nonce, err := randomToken()
	if err != nil {
		return "", err
	}
	verifier, err := randomToken()
	if err != nil {
		return "", err
	}
	a.cookie(w, loginCookie, strings.Join([]string{state, nonce, verifier, session}, "."), 600)
	options := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if session != "" {
		options = append(options, oauth2.SetAuthURLParam("prompt", "login"))
	}
	return a.auth.oauth.AuthCodeURL(state, options...), nil
}

func (a *app) finishOIDC(w http.ResponseWriter, r *http.Request) {
	if a.auth.verifier == nil {
		problem(w, 404, "authentik sign-in is disabled")
		return
	}
	failure := "/?signin=failed"
	redirectError := func() { http.Redirect(w, r, failure, http.StatusSeeOther) }
	cookie, err := r.Cookie(loginCookie)
	a.cookie(w, loginCookie, "", -1)
	if err != nil {
		redirectError()
		return
	}
	parts := strings.Split(cookie.Value, ".")
	state, code := r.URL.Query().Get("state"), r.URL.Query().Get("code")
	if len(parts) != 4 || state == "" || code == "" || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(state)) != 1 {
		redirectError()
		return
	}
	var linkUser account
	if parts[3] != "" {
		failure = "/?link=failed"
		session, err := r.Cookie(sessionCookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(parts[3]), []byte(tokenHash(session.Value))) != 1 {
			redirectError()
			return
		}
		linkUser, err = a.currentUser(r)
		if err != nil {
			redirectError()
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	token, err := a.auth.oauth.Exchange(ctx, code, oauth2.VerifierOption(parts[2]))
	if err != nil {
		redirectError()
		return
	}
	raw, _ := token.Extra("id_token").(string)
	identity, err := a.auth.verifier.Verify(ctx, raw)
	if err != nil || identity.Nonce != parts[1] || identity.Subject == "" {
		redirectError()
		return
	}
	var profile struct {
		Username string `json:"preferred_username"`
	}
	if err := identity.Claims(&profile); err != nil {
		redirectError()
		return
	}
	if linkUser.ID != 0 {
		var id int64
		err := a.db.QueryRowContext(ctx, `INSERT INTO identities(issuer,subject,user_id) VALUES (?,?,?)
   ON CONFLICT(issuer,subject) DO UPDATE SET user_id=excluded.user_id WHERE identities.user_id=excluded.user_id
   RETURNING user_id`, identity.Issuer, identity.Subject, linkUser.ID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			redirectError()
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		http.Redirect(w, r, "/?link=ok", http.StatusSeeOther)
		return
	}
	id, err := a.oidcAccount(ctx, identity.Issuer, identity.Subject, profile.Username)
	if err != nil {
		serverError(w, err)
		return
	}
	if err := a.newSession(w, r, id); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *app) oidcAccount(ctx context.Context, issuer, subject, preferred string) (int64, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRow(`SELECT user_id FROM identities WHERE issuer=? AND subject=?`, issuer, subject).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if !usernamePattern.MatchString(preferred) {
		preferred = "gift-user"
	}
	username := preferred
	for {
		result, err := tx.Exec(`INSERT INTO users(username) VALUES (?) ON CONFLICT(username) DO NOTHING`, username)
		if err != nil {
			return 0, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if count == 1 {
			id, err = result.LastInsertId()
			if err != nil {
				return 0, err
			}
			break
		}
		suffix, err := randomToken()
		if err != nil {
			return 0, err
		}
		username = preferred[:min(31, len(preferred))] + "-" + suffix[:8]
	}
	if _, err := tx.Exec(`INSERT INTO identities VALUES (?,?,?)`, issuer, subject, id); err != nil {
		return 0, err
	}
	return id, tx.Commit()
}
