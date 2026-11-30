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
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/crypto/argon2"
	"golang.org/x/oauth2"
)

const sessionCookie = "gift_session"
const loginCookie = "gift_oidc"

var errLoginSettingsChanged = errors.New("sign-in settings changed")

type authConfig struct {
	origin   string
	secure   bool
	attempts loginLimiter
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
	if err := a.migrateLegacyAuth(ctx); err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `INSERT INTO instance_admin(id,user_id)
  SELECT 1,id FROM users WHERE NOT EXISTS(SELECT 1 FROM instance_admin) ORDER BY id LIMIT 1
  ON CONFLICT(id) DO NOTHING`)
	return err
}

func discoverProvider(ctx context.Context, issuer string) (*oidc.Provider, error) {
	endpoint, err := url.Parse(issuer)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, errors.New("issuer must be an HTTPS URL")
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery: %w", err)
	}
	var claims struct {
		Keys string `json:"jwks_uri"`
	}
	if err := provider.Claims(&claims); err != nil {
		return nil, err
	}
	config := provider.Endpoint()
	for _, raw := range []string{config.AuthURL, config.TokenURL, claims.Keys} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return nil, errors.New("provider endpoints must use HTTPS")
		}
	}
	return provider, nil
}

func (a *app) oauthConfig(s loginSettings, provider *oidc.Provider) oauth2.Config {
	return oauth2.Config{
		ClientID: s.ClientID, ClientSecret: s.Secret, Endpoint: provider.Endpoint(),
		RedirectURL: a.auth.origin + oidcCallback, Scopes: []string{oidc.ScopeOpenID, "profile"},
	}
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

func passwordLengthAllowed(password string) bool {
	return len(password) <= 256 && utf8.RuneCountInString(password) >= 10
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
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	Admin       bool   `json:"admin"`
	HasPassword bool   `json:"hasPassword"`
}

func (a *app) currentUser(r *http.Request) (account, error) {
	var user account
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return user, sql.ErrNoRows
	}
	err = a.db.QueryRowContext(r.Context(), `SELECT users.id, username, EXISTS(SELECT 1 FROM instance_admin WHERE user_id=users.id), users.password IS NOT NULL FROM sessions JOIN users ON users.id=sessions.user_id WHERE token=? AND expires>?`,
		tokenHash(cookie.Value), time.Now().Unix()).Scan(&user.ID, &user.Username, &user.Admin, &user.HasPassword)
	return user, err
}

func checkLoginRevision(tx *sql.Tx, expected int64) error {
	if expected < 0 {
		return nil
	}
	var current int64
	if err := tx.QueryRow(`SELECT COALESCE((SELECT revision FROM login_settings WHERE id=1),0)`).Scan(&current); err != nil {
		return err
	}
	if current != expected {
		return errLoginSettingsChanged
	}
	return nil
}

func (a *app) newSession(w http.ResponseWriter, r *http.Request, id, revision int64) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkLoginRevision(tx, revision); err != nil {
		return err
	}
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
	if _, err := tx.Exec(`INSERT INTO instance_admin(id,user_id) VALUES (1,?) ON CONFLICT(id) DO NOTHING`, id); err != nil {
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
		s, err := a.settings(r.Context())
		if err != nil {
			serverError(w, err)
			return
		}
		var setup bool
		if active == nil {
			if err := a.db.QueryRowContext(r.Context(), `SELECT NOT EXISTS(SELECT 1 FROM users)`).Scan(&setup); err != nil {
				serverError(w, err)
				return
			}
		}
		reply(w, 200, map[string]any{"user": active, "password": s.Password, "oidc": s.Enabled, "providerName": s.Name, "setup": setup})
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
	mux.HandleFunc("GET "+oidcCallback, a.finishOIDC)
}

func (a *app) loginPassword(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if !s.Password {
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
	err = a.db.QueryRowContext(r.Context(), `SELECT id,password FROM users WHERE username=?`, input.Username).Scan(&id, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	if !validPassword(input.Password, hash.String) || err != nil {
		problem(w, 401, "Incorrect username or password")
		return
	}
	if err := a.newSession(w, r, id, s.Revision); errors.Is(err, errLoginSettingsChanged) {
		problem(w, 409, "Sign-in settings changed. Reload and try again.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) startOIDC(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if !s.Enabled {
		problem(w, 404, "authentik sign-in is disabled")
		return
	}
	destination, err := a.oidcDestination(w, r, s, "")
	if err != nil {
		problem(w, 502, "Could not start OIDC sign-in. Check the provider settings.")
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
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if !s.Password || !s.Enabled {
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
	destination, err := a.oidcDestination(w, r, s, tokenHash(cookie.Value))
	if err != nil {
		problem(w, 502, "Could not start OIDC sign-in. Check the provider settings.")
		return
	}
	reply(w, 200, map[string]string{"url": destination})
}

func (a *app) oidcDestination(w http.ResponseWriter, r *http.Request, s loginSettings, session string) (string, error) {
	provider, err := discoverProvider(r.Context(), s.Issuer)
	if err != nil {
		return "", err
	}
	config := a.oauthConfig(s, provider)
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
	a.cookie(w, loginCookie, strings.Join([]string{state, nonce, verifier, session, strconv.FormatInt(s.Revision, 10)}, "."), 600)
	options := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if session != "" {
		options = append(options, oauth2.SetAuthURLParam("prompt", "login"))
	}
	return config.AuthCodeURL(state, options...), nil
}

func (a *app) finishOIDC(w http.ResponseWriter, r *http.Request) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if !s.Enabled {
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
	if len(parts) != 5 || parts[4] != strconv.FormatInt(s.Revision, 10) || state == "" || code == "" || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(state)) != 1 {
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
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	provider, err := discoverProvider(ctx, s.Issuer)
	if err != nil {
		redirectError()
		return
	}
	config := a.oauthConfig(s, provider)
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(parts[2]))
	if err != nil {
		redirectError()
		return
	}
	raw, _ := token.Extra("id_token").(string)
	identity, err := provider.Verifier(&oidc.Config{ClientID: s.ClientID}).Verify(ctx, raw)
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
		err := a.db.QueryRowContext(ctx, `INSERT INTO identities(issuer,subject,user_id)
   SELECT ?,?,? WHERE EXISTS(SELECT 1 FROM login_settings WHERE id=1 AND revision=?)
   AND EXISTS(SELECT 1 FROM sessions WHERE token=? AND user_id=? AND expires>?)
   AND NOT EXISTS(SELECT 1 FROM blocked_oidc_identities WHERE issuer=? AND subject=?)
   ON CONFLICT(issuer,subject) DO UPDATE SET user_id=excluded.user_id WHERE identities.user_id=excluded.user_id
   RETURNING user_id`, identity.Issuer, identity.Subject, linkUser.ID, s.Revision, parts[3], linkUser.ID, time.Now().Unix(), identity.Issuer, identity.Subject).Scan(&id)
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
	id, err := a.oidcAccount(ctx, s, identity.Issuer, identity.Subject, profile.Username)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errLoginSettingsChanged) {
		redirectError()
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if err := a.newSession(w, r, id, s.Revision); errors.Is(err, errLoginSettingsChanged) {
		redirectError()
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *app) oidcAccount(ctx context.Context, s loginSettings, issuer, subject, preferred string) (int64, error) {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if err := checkLoginRevision(tx, s.Revision); err != nil {
		return 0, err
	}
	var blocked bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM blocked_oidc_identities WHERE issuer=? AND subject=?)`, issuer, subject).Scan(&blocked); err != nil {
		return 0, err
	}
	if blocked {
		return 0, sql.ErrNoRows
	}
	var id int64
	err = tx.QueryRow(`SELECT user_id FROM identities WHERE issuer=? AND subject=?`, issuer, subject).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if !s.AutoRegister {
		return 0, sql.ErrNoRows
	}
	if usernamePattern.MatchString(preferred) {
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM blocked_oidc_usernames WHERE username=?)`, preferred).Scan(&blocked); err != nil {
			return 0, err
		}
		if blocked {
			return 0, sql.ErrNoRows
		}
	} else {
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
