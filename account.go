package main

import (
	"bytes"
	"database/sql"
	"errors"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
)

type accountPreferences struct {
	Theme     *string `json:"theme"`
	HasAvatar bool    `json:"hasAvatar"`
}

func (a *app) accountPreferences(w http.ResponseWriter, r *http.Request, user account) {
	var settings accountPreferences
	err := a.db.QueryRowContext(r.Context(), `SELECT theme, avatar IS NOT NULL FROM account_preferences WHERE user_id=?`, user.ID).Scan(&settings.Theme, &settings.HasAvatar)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	reply(w, 200, settings)
}

func (a *app) updateTheme(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ Theme string }
	if !decode(w, r, &input) {
		return
	}
	switch input.Theme {
	case "system", "light", "dark":
	default:
		problem(w, 400, "Choose System, Light, or Dark.")
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO account_preferences(user_id,theme) VALUES(?,?)
 ON CONFLICT(user_id) DO UPDATE SET theme=excluded.theme`, user.ID, input.Theme); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) accountAvatar(w http.ResponseWriter, r *http.Request, user account) {
	var avatar []byte
	err := a.db.QueryRowContext(r.Context(), `SELECT avatar FROM account_preferences WHERE user_id=? AND avatar IS NOT NULL`, user.ID).Scan(&avatar)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(avatar)
}

func (a *app) updateAvatar(w http.ResponseWriter, r *http.Request, user account) {
	var avatar any
	if r.Method == http.MethodPut {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64*1024))
		if err != nil {
			problem(w, 400, "Choose a valid avatar image.")
			return
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || config.Width != 128 || config.Height != 128 {
			problem(w, 400, "Choose a valid avatar image.")
			return
		}
		image, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			problem(w, 400, "Choose a valid avatar image.")
			return
		}
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, image, &jpeg.Options{Quality: 85}); err != nil {
			serverError(w, err)
			return
		}
		avatar = encoded.Bytes()
	}
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO account_preferences(user_id,avatar) VALUES(?,?)
 ON CONFLICT(user_id) DO UPDATE SET avatar=excluded.avatar`, user.ID, avatar); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) updateUsername(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ Username, Password string }
	if !decode(w, r, &input) {
		return
	}
	input.Username = strings.TrimSpace(input.Username)
	if !usernamePattern.MatchString(input.Username) {
		problem(w, 400, "Enter a valid username.")
		return
	}
	if user.HasPassword {
		if _, ok := a.confirmAccountPassword(w, r, user.ID, input.Password); !ok {
			return
		}
	}
	var changed int64
	err := a.db.QueryRowContext(r.Context(), `UPDATE users SET username=? WHERE id=?
 AND NOT EXISTS (SELECT 1 FROM users WHERE username=? AND id<>?) RETURNING id`,
		input.Username, user.ID, input.Username, user.ID).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "That username is already in use.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) confirmAccountPassword(w http.ResponseWriter, r *http.Request, userID int64, password string) (string, bool) {
	if len(password) > 256 {
		problem(w, 400, "Incorrect current password.")
		return "", false
	}
	if !a.allowPasswordAttempt(r) {
		problem(w, 429, "Too many attempts. Try again in a minute.")
		return "", false
	}
	var stored sql.NullString
	if err := a.db.QueryRowContext(r.Context(), `SELECT password FROM users WHERE id=?`, userID).Scan(&stored); err != nil {
		serverError(w, err)
		return "", false
	}
	if !validPassword(password, stored.String) {
		problem(w, 400, "Incorrect current password.")
		return "", false
	}
	return stored.String, true
}

func (a *app) updatePassword(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ Current, Password string }
	if !decode(w, r, &input) {
		return
	}
	if !passwordLengthAllowed(input.Password) {
		problem(w, 400, "Use at least 10 characters and at most 256 bytes.")
		return
	}
	previous, ok := a.confirmAccountPassword(w, r, user.ID, input.Current)
	if !ok {
		return
	}
	hash, err := passwordHash(input.Password)
	if err != nil {
		serverError(w, err)
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	var changed int64
	err = tx.QueryRow(`UPDATE users SET password=? WHERE id=? AND password=? RETURNING id`, hash, user.ID, previous).Scan(&changed)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "Your password changed. Sign in again.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id=?`, user.ID); err != nil {
		serverError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		serverError(w, err)
		return
	}
	a.cookie(w, sessionCookie, "", -1)
	w.WriteHeader(204)
}
