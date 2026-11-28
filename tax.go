package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var salesTaxZIP = regexp.MustCompile(`^[0-9]{5}(-[0-9]{4})?$`)

type taxPreferences struct {
	ZIP     string `json:"zip"`
	RatePPM *int64 `json:"ratePpm"`
}

func (a *app) taxPreferences(w http.ResponseWriter, r *http.Request, user account) {
	var prefs taxPreferences
	err := a.db.QueryRowContext(r.Context(), `SELECT zip,rate_ppm FROM account_sales_tax WHERE user_id=?`, user.ID).Scan(&prefs.ZIP, &prefs.RatePPM)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		serverError(w, err)
		return
	}
	reply(w, 200, struct {
		taxPreferences
		LookupAvailable bool `json:"lookupAvailable"`
	}{prefs, strings.TrimSpace(env("TAXJAR_API_TOKEN", "")) != ""})
}

func (a *app) saveTaxPreferences(w http.ResponseWriter, r *http.Request, user account) {
	var prefs taxPreferences
	if !decode(w, r, &prefs) {
		return
	}
	prefs.ZIP = strings.TrimSpace(prefs.ZIP)
	if prefs.ZIP != "" && !salesTaxZIP.MatchString(prefs.ZIP) {
		problem(w, 400, "Enter a U.S. ZIP code or ZIP+4.")
		return
	}
	if prefs.RatePPM != nil && (*prefs.RatePPM < 0 || *prefs.RatePPM > 1000000) {
		problem(w, 400, "Enter a sales tax rate between 0% and 100%.")
		return
	}
	if _, err := a.db.ExecContext(r.Context(), `INSERT INTO account_sales_tax(user_id,zip,rate_ppm) VALUES(?,?,?)
   ON CONFLICT(user_id) DO UPDATE SET zip=excluded.zip, rate_ppm=excluded.rate_ppm`, user.ID, prefs.ZIP, prefs.RatePPM); err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}

type zipRate struct {
	RatePPM int64  `json:"ratePpm"`
	City    string `json:"city"`
	State   string `json:"state"`
}

var errTaxZIPNotFound = errors.New("no rate found")

var taxJarClient = &http.Client{
	Timeout:       6 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func taxJarRate(ctx context.Context, client *http.Client, token, zip string) (zipRate, error) {
	var result zipRate
	if !salesTaxZIP.MatchString(zip) {
		return result, errors.New("invalid ZIP code")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.taxjar.com/v2/rates/"+zip+"?country=US", nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode == 404 {
		return result, errTaxZIPNotFound
	}
	if response.StatusCode != 200 {
		return result, fmt.Errorf("tax provider returned HTTP %d", response.StatusCode)
	}
	var payload struct {
		Rate struct {
			Combined json.Number `json:"combined_rate"`
			City     string      `json:"city"`
			State    string      `json:"state"`
		} `json:"rate"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 32*1024)).Decode(&payload); err != nil {
		return result, err
	}
	value, err := payload.Rate.Combined.Float64()
	if err != nil || math.IsNaN(value) || value < 0 || value > 1 {
		return result, errors.New("tax provider returned an invalid rate")
	}
	return zipRate{RatePPM: int64(math.Round(value * 1000000)), City: payload.Rate.City, State: payload.Rate.State}, nil
}

func (a *app) lookupTaxRate(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ ZIP string }
	if !decode(w, r, &input) {
		return
	}
	input.ZIP = strings.TrimSpace(input.ZIP)
	if !salesTaxZIP.MatchString(input.ZIP) {
		problem(w, 400, "Enter a U.S. ZIP code or ZIP+4.")
		return
	}
	token := strings.TrimSpace(env("TAXJAR_API_TOKEN", ""))
	if token == "" {
		problem(w, 503, "ZIP lookup is unavailable. Enter the rate manually.")
		return
	}
	if !a.taxLookups.allow(strconv.FormatInt(user.ID, 10)) {
		problem(w, 429, "Too many ZIP lookups. Try again in a minute.")
		return
	}
	result, err := taxJarRate(r.Context(), taxJarClient, token, input.ZIP)
	if errors.Is(err, errTaxZIPNotFound) {
		problem(w, 404, "No sales tax rate was returned for that ZIP.")
		return
	}
	if err != nil {
		problem(w, 502, "ZIP lookup failed. Try again or enter a rate manually.")
		return
	}
	reply(w, 200, result)
}
