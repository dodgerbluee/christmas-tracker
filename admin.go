package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

type loginSettings struct {
	Revision     int64  `json:"revision"`
	Password     bool   `json:"password"`
	Enabled      bool   `json:"enabled"`
	AutoRegister bool   `json:"autoRegister"`
	Name         string `json:"name"`
	Issuer       string `json:"issuer"`
	ClientID     string `json:"clientId"`
	Secret       string `json:"-"`
}

func (a *app) settings(ctx context.Context) (loginSettings, error) {
	s := loginSettings{Password: true, AutoRegister: true, Name: "authentik"}
	err := a.db.QueryRowContext(ctx, `SELECT revision,password_enabled,oidc_enabled,auto_register,provider_name,issuer,client_id,client_secret
  FROM login_settings WHERE id=1`).Scan(&s.Revision, &s.Password, &s.Enabled, &s.AutoRegister, &s.Name, &s.Issuer, &s.ClientID, &s.Secret)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return s, err
}

// Preserve deployments that already use environment-based sign-in.
func (a *app) migrateLegacyAuth(ctx context.Context) error {
	mode := env("AUTH_MODE", "")
	issuer, id, secret := env("OIDC_ISSUER", ""), env("OIDC_CLIENT_ID", ""), env("OIDC_CLIENT_SECRET", "")
	if (mode != "oidc" && mode != "both") || issuer == "" || id == "" || secret == "" {
		return nil
	}
	_, err := a.db.ExecContext(ctx, `INSERT INTO login_settings(id,password_enabled,oidc_enabled,issuer,client_id,client_secret)
  VALUES (1,?,1,?,?,?) ON CONFLICT(id) DO NOTHING`, mode != "oidc", issuer, id, secret)
	return err
}

func (a *app) setupAccount(w http.ResponseWriter, r *http.Request) {
	var input struct{ Username, Password string }
	if !decode(w, r, &input) {
		return
	}
	var open bool
	if err := a.db.QueryRowContext(r.Context(), `SELECT NOT EXISTS(SELECT 1 FROM users)`).Scan(&open); err != nil {
		serverError(w, err)
		return
	}
	if !open {
		problem(w, 409, "Setup is complete. Sign in to continue.")
		return
	}
	id, ok := a.createLocalUser(w, r, input.Username, input.Password, true)
	if !ok {
		return
	}
	if err := a.newSession(w, r, id, -1); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) createLocalUser(w http.ResponseWriter, r *http.Request, username, password string, setup bool) (int64, bool) {
	username = strings.TrimSpace(username)
	if !usernamePattern.MatchString(username) || !passwordLengthAllowed(password) {
		problem(w, 400, "Use a valid username and a password of at least 10 characters and at most 256 bytes")
		return 0, false
	}
	if !a.allowPasswordAttempt(r) {
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return 0, false
	}
	hash, err := passwordHash(password)
	if err != nil {
		serverError(w, err)
		return 0, false
	}
	var id int64
	err = a.db.QueryRowContext(r.Context(), `INSERT INTO users(username,password)
  SELECT ?,? WHERE NOT ? OR NOT EXISTS(SELECT 1 FROM users)
  ON CONFLICT(username) DO NOTHING RETURNING id`, username, hash, setup).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		message := "That username is already in use"
		if setup {
			message = "Setup is complete. Sign in to continue."
		}
		problem(w, 409, message)
		return 0, false
	}
	if err != nil {
		serverError(w, err)
		return 0, false
	}
	return id, true
}

func (a *app) requireAdmin(handler route) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := a.currentUser(r)
		if errors.Is(err, sql.ErrNoRows) {
			problem(w, 401, "Sign in to continue")
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
		if !user.Admin {
			problem(w, 403, "Administrator access required")
			return
		}
		handler(w, r, user)
	}
}

func (a *app) registerAdmin(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/auth/setup", a.setupAccount)
	mux.HandleFunc("GET /api/admin/login", a.requireAdmin(a.adminLoginSettings))
	mux.HandleFunc("PUT /api/admin/login", a.requireAdmin(a.saveLoginSettings))
	mux.HandleFunc("POST /api/admin/login/test", a.requireAdmin(a.testLoginProvider))
	mux.HandleFunc("GET /api/admin/users", a.requireAdmin(func(w http.ResponseWriter, r *http.Request, _ account) {
		rows, err := a.db.QueryContext(r.Context(), `SELECT id,username,EXISTS(SELECT 1 FROM instance_admin WHERE user_id=users.id),password IS NOT NULL FROM users ORDER BY username`)
		users, err := collect(rows, err, func(row *sql.Rows, user *account) error {
			return row.Scan(&user.ID, &user.Username, &user.Admin, &user.HasPassword)
		})
		result(w, users, err)
	}))
	mux.HandleFunc("POST /api/admin/users", a.requireAdmin(func(w http.ResponseWriter, r *http.Request, _ account) {
		var input struct{ Username, Password string }
		if !decode(w, r, &input) {
			return
		}
		if _, ok := a.createLocalUser(w, r, input.Username, input.Password, false); ok {
			w.WriteHeader(204)
		}
	}))
}

const oidcCallback = "/api/auth/oidc/callback"

func (a *app) adminLoginSettings(w http.ResponseWriter, r *http.Request, _ account) {
	s, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	reply(w, 200, struct {
		loginSettings
		HasSecret   bool   `json:"hasSecret"`
		CallbackURL string `json:"callbackUrl"`
	}{s, s.Secret != "", a.auth.origin + oidcCallback})
}

func (a *app) testLoginProvider(w http.ResponseWriter, r *http.Request, _ account) {
	var input struct{ Issuer string }
	if !decode(w, r, &input) {
		return
	}
	if _, err := discoverProvider(r.Context(), strings.TrimSpace(input.Issuer)); err != nil {
		problem(w, 400, "Could not discover an OIDC provider at that issuer URL")
		return
	}
	w.WriteHeader(204)
}

func (a *app) saveLoginSettings(w http.ResponseWriter, r *http.Request, user account) {
	var s struct {
		Revision                             int64
		Password, Enabled, AutoRegister      bool
		Name, Issuer, ClientID, ClientSecret string
	}
	if !decode(w, r, &s) {
		return
	}
	s.Name, s.Issuer, s.ClientID = strings.TrimSpace(s.Name), strings.TrimSpace(s.Issuer), strings.TrimSpace(s.ClientID)
	if len(s.Name) > 80 || len(s.Issuer) > 2000 || len(s.ClientID) > 1000 || len(s.ClientSecret) > 4000 {
		problem(w, 400, "Provider settings are too long")
		return
	}
	if s.Name == "" {
		s.Name = "authentik"
	}
	previous, err := a.settings(r.Context())
	if err != nil {
		serverError(w, err)
		return
	}
	if previous.Revision != s.Revision {
		problem(w, 409, "Settings changed. Reopen Admin settings and retry.")
		return
	}
	if s.ClientSecret == "" {
		if s.Issuer == previous.Issuer && s.ClientID == previous.ClientID {
			s.ClientSecret = previous.Secret
		}
	}
	if !s.Password && !s.Enabled {
		problem(w, 400, "Keep at least one sign-in method enabled")
		return
	}
	if s.Enabled {
		if s.ClientID == "" || s.ClientSecret == "" {
			problem(w, 400, "Enter the client ID and client secret")
			return
		}
		if _, err := discoverProvider(r.Context(), s.Issuer); err != nil {
			problem(w, 400, "Could not discover an OIDC provider at that issuer URL")
			return
		}
	}
	if !s.Password {
		var linked bool
		err := a.db.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM identities WHERE issuer=? AND user_id=?)`, s.Issuer, user.ID).Scan(&linked)
		if err != nil {
			serverError(w, err)
			return
		}
		if !linked || !previous.Enabled || s.ClientID != previous.ClientID || s.Issuer != previous.Issuer {
			problem(w, 400, "Enable both methods and link your administrator account before turning off passwords")
			return
		}
	}
	if s.Password && !s.Enabled {
		var hasPassword bool
		err := a.db.QueryRowContext(r.Context(), `SELECT password IS NOT NULL FROM users WHERE id=?`, user.ID).Scan(&hasPassword)
		if err != nil {
			serverError(w, err)
			return
		}
		if !hasPassword {
			problem(w, 400, "Set a local password for the administrator before turning off OIDC")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := a.db.ExecContext(ctx, `INSERT INTO login_settings(id,password_enabled,oidc_enabled,auto_register,provider_name,issuer,client_id,client_secret)
  SELECT 1,?,?,?,?,?,?,? WHERE ?=0 OR EXISTS(SELECT 1 FROM login_settings WHERE id=1 AND revision=?)
  ON CONFLICT(id) DO UPDATE SET revision=login_settings.revision+1,password_enabled=excluded.password_enabled,
   oidc_enabled=excluded.oidc_enabled,auto_register=excluded.auto_register,provider_name=excluded.provider_name,
   issuer=excluded.issuer,client_id=excluded.client_id,client_secret=excluded.client_secret
  WHERE login_settings.revision=?`, s.Password, s.Enabled, s.AutoRegister, s.Name, s.Issuer, s.ClientID, s.ClientSecret, s.Revision, s.Revision, s.Revision)
	if err != nil {
		serverError(w, err)
		return
	}
	changed, err := res.RowsAffected()
	if err != nil {
		serverError(w, err)
		return
	}
	if changed == 0 {
		problem(w, 409, "Settings changed. Reopen Admin settings and retry.")
		return
	}
	w.WriteHeader(204)
}
