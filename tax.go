package main

import (
	"database/sql"
	"errors"
	"net/http"
)

type taxPreferences struct {
	RatePPM *int64 `json:"ratePpm"`
}

func (a *app) taxPreferences(w http.ResponseWriter, r *http.Request, user account) {
	var prefs taxPreferences
	err := a.db.QueryRowContext(r.Context(), `SELECT rate_ppm FROM account_sales_tax WHERE user_id=?`, user.ID).Scan(&prefs.RatePPM)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	reply(w, 200, prefs)
}

func (a *app) saveTaxPreferences(w http.ResponseWriter, r *http.Request, user account) {
	var prefs taxPreferences
	if !decode(w, r, &prefs) {
		return
	}
	if prefs.RatePPM != nil && (*prefs.RatePPM < 0 || *prefs.RatePPM > 1000000) {
		problem(w, 400, "Enter a sales tax rate between 0% and 100%.")
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO account_sales_tax(user_id,rate_ppm) VALUES(?,?)
   ON CONFLICT(user_id) DO UPDATE SET rate_ppm=excluded.rate_ppm`, user.ID, prefs.RatePPM); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}
