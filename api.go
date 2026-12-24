package main

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
)

type listSummary struct {
	ID      int64  `json:"id"`
	GroupID int64  `json:"groupId"`
	Group   string `json:"group"`
	Owner   string `json:"owner"`
	Year    int    `json:"year"`
	Role    string `json:"role"`
}
type group struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}
type giftInput struct {
	Recipient  string `json:"recipient"`
	Name       string `json:"name"`
	PriceCents *int64 `json:"priceCents"`
	Status     string `json:"status"`
	Giver      string `json:"giver"`
	Category   string `json:"category"`
	Notes      string `json:"notes"`
	GiftNumber string `json:"giftNumber"`
}
type gift struct {
	ID               int64  `json:"id"`
	RecipientID      int64  `json:"recipientId"`
	SplitCount       int    `json:"splitCount"`
	BundleID         int64  `json:"bundleId,omitempty"`
	Numbered         bool   `json:"numbered,omitempty"`
	ManualGiftNumber string `json:"manualGiftNumber,omitempty"`
	giftInput
}
type share struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}

type route func(http.ResponseWriter, *http.Request, account)
type listRoute func(http.ResponseWriter, *http.Request, *sql.Tx, int64, int64, account)

func (a *app) registerAPI(mux *http.ServeMux) {
	auth := func(pattern string, handler route) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			user, err := a.currentUser(r)
			if errors.Is(err, sql.ErrNoRows) {
				problem(w, 401, "Sign in to continue")
				return
			}
			if err != nil {
				serverError(w, err)
				return
			}
			handler(w, r, user)
		})
	}
	list := func(pattern, required string, handler listRoute) {
		auth(pattern, func(w http.ResponseWriter, r *http.Request, user account) {
			id, ok := pathID(w, r, "list")
			if !ok {
				return
			}
			tx, err := a.db.BeginTx(r.Context(), nil)
			if err != nil {
				serverError(w, err)
				return
			}
			defer tx.Rollback()
			var owner int64
			var role string
			err = tx.QueryRow(`SELECT l.owner, CASE WHEN l.owner=? THEN 'owner' ELSE s.role END
    FROM lists l LEFT JOIN shares s ON s.list_id=l.id AND s.user_id=?
    WHERE l.id=? AND (l.owner=? OR s.user_id IS NOT NULL)`, user.ID, user.ID, id, user.ID).Scan(&owner, &role)
			if errors.Is(err, sql.ErrNoRows) {
				problem(w, 404, "List not found")
				return
			}
			if err != nil {
				serverError(w, err)
				return
			}
			if (required == "owner" && role != "owner") || (required == "editor" && role == "viewer") {
				problem(w, 403, "You do not have permission to change this list")
				return
			}
			handler(w, r, tx, id, owner, user)
		})
	}
	auth("GET /api/checklist/{year}", a.checklist)
	auth("POST /api/checklist/{year}", a.checklist)
	auth("PUT /api/checklist/{year}/{task}", a.checklist)
	auth("DELETE /api/checklist/{year}/{task}", a.checklist)
	auth("GET /api/account/preferences", a.accountPreferences)
	auth("GET /api/account/tax", a.taxPreferences)
	auth("PUT /api/account/tax", a.saveTaxPreferences)
	auth("PUT /api/account/theme", a.updateTheme)
	auth("GET /api/account/avatar", a.accountAvatar)
	auth("PUT /api/account/avatar", a.updateAvatar)
	auth("DELETE /api/account/avatar", a.updateAvatar)
	auth("PUT /api/account/username", a.updateUsername)
	auth("PUT /api/account/password", a.updatePassword)
	auth("GET /api/lists", a.listIndex)
	auth("POST /api/lists", a.createList)
	auth("GET /api/groups", a.groups)
	auth("POST /api/groups", a.createGroup)
	auth("GET /api/recipients", a.recipients)
	list("GET /api/lists/{list}/gifts", "viewer", a.gifts)
	list("GET /api/lists/{list}/history", "viewer", a.giftHistory)
	list("PUT /api/lists/{list}/recipient-order", "editor", a.setRecipientOrder)
	list("GET /api/lists/{list}/recipient-groups", "editor", a.recipientGroups)
	list("POST /api/lists/{list}/gifts", "editor", a.saveGift)
	list("PUT /api/lists/{list}/gifts/status", "editor", a.updateGifts)
	list("PATCH /api/lists/{list}/gifts", "editor", a.updateGifts)
	list("PUT /api/lists/{list}/gifts/{gift}", "editor", a.saveGift)
	list("DELETE /api/lists/{list}/gifts/{gift}/bundle", "editor", a.separateGift)
	list("PUT /api/lists/{list}/gifts/{gift}/order", "editor", a.moveGift)
	list("DELETE /api/lists/{list}/gifts/{gift}", "editor", a.deleteGift)
	list("GET /api/lists/{list}/shares", "owner", a.shares)
	list("PUT /api/lists/{list}/shares", "owner", a.saveShare)
	list("DELETE /api/lists/{list}/shares/{username}", "owner", a.deleteShare)
}

func collect[T any](rows *sql.Rows, err error, scan func(*sql.Rows, *T) error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := make([]T, 0)
	for rows.Next() {
		var value T
		if err := scan(rows, &value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func result[T any](w http.ResponseWriter, value T, err error) {
	if err != nil {
		serverError(w, err)
		return
	}
	reply(w, 200, value)
}

func (a *app) listIndex(w http.ResponseWriter, r *http.Request, user account) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT l.id,g.id,g.name,u.username,l.year,
  CASE WHEN l.owner=? THEN 'owner' ELSE s.role END
  FROM lists l JOIN groups g ON g.id=l.group_id JOIN users u ON u.id=l.owner
  LEFT JOIN shares s ON s.list_id=l.id AND s.user_id=?
  WHERE l.owner=? OR s.user_id IS NOT NULL
  ORDER BY l.year DESC,g.name,u.username`, user.ID, user.ID, user.ID)
	values, err := collect(rows, err, func(r *sql.Rows, v *listSummary) error {
		return r.Scan(&v.ID, &v.GroupID, &v.Group, &v.Owner, &v.Year, &v.Role)
	})
	result(w, values, err)
}

func (a *app) groups(w http.ResponseWriter, r *http.Request, user account) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id,name FROM groups WHERE owner=? ORDER BY name`, user.ID)
	values, err := collect(rows, err, func(r *sql.Rows, v *group) error { return r.Scan(&v.ID, &v.Name) })
	result(w, values, err)
}

func (a *app) recipients(w http.ResponseWriter, r *http.Request, user account) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id,name FROM recipients WHERE owner=? ORDER BY name`, user.ID)
	values, err := collect(rows, err, func(r *sql.Rows, v *group) error { return r.Scan(&v.ID, &v.Name) })
	result(w, values, err)
}

func (a *app) createGroup(w http.ResponseWriter, r *http.Request, user account) {
	var input struct{ Name string }
	if !decode(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 100 {
		problem(w, 400, "Enter a group name up to 100 bytes")
		return
	}
	var id int64
	err := a.db.QueryRowContext(r.Context(), `INSERT INTO groups(owner,name) VALUES (?,?) ON CONFLICT(owner,name) DO NOTHING RETURNING id`, user.ID, input.Name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "You already have a group with that name")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	reply(w, 201, group{ID: id, Name: input.Name})
}

func (a *app) createList(w http.ResponseWriter, r *http.Request, user account) {
	var input struct {
		GroupID int64
		Year    int
	}
	if !decode(w, r, &input) {
		return
	}
	if input.Year < 1900 || input.Year > 9999 {
		problem(w, 400, "Enter a year from 1900 to 9999")
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	list := listSummary{GroupID: input.GroupID, Year: input.Year, Role: "owner", Owner: user.Username}
	err = tx.QueryRow(`SELECT name FROM groups WHERE id=? AND owner=?`, input.GroupID, user.ID).Scan(&list.Group)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "Group not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	err = tx.QueryRow(`INSERT INTO lists(group_id,owner,year) VALUES (?,?,?) ON CONFLICT(group_id,year)
  DO UPDATE SET year=excluded.year RETURNING id`, input.GroupID, user.ID, input.Year).Scan(&list.ID)
	if err != nil {
		serverError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		serverError(w, err)
		return
	}
	reply(w, 201, list)
}

func (a *app) gifts(w http.ResponseWriter, r *http.Request, tx *sql.Tx, id, owner int64, user account) {
	rows, err := tx.Query(`SELECT g.id,g.recipient_id,r.name,g.name,g.price_cents,
   CASE WHEN COALESCE(f.wish_list,lower(g.category)='wish list') THEN 'Wish List' ELSE g.status END,
   g.giver,g.category,g.notes,g.gift_number,COALESCE(f.split_count,0),COALESCE(b.bundle_id,0)
  FROM gifts g JOIN recipients r ON r.id=g.recipient_id LEFT JOIN gift_order o ON o.gift_id=g.id
  LEFT JOIN gift_flags f ON f.gift_id=g.id
  LEFT JOIN gift_bundles b ON b.gift_id=g.id
  LEFT JOIN recipient_order ro ON ro.list_id=g.list_id AND ro.recipient_id=g.recipient_id
  WHERE g.list_id=? ORDER BY ro.position IS NULL, ro.position, r.name, o.position IS NULL, o.position, g.id`, id)
	values, err := collect(rows, err, func(r *sql.Rows, v *gift) error {
		return r.Scan(&v.ID, &v.RecipientID, &v.Recipient, &v.Name, &v.PriceCents, &v.Status, &v.Giver, &v.Category, &v.Notes, &v.GiftNumber, &v.SplitCount, &v.BundleID)
	})
	// Derive numbers from the same order the list displays. Keep imported
	// labels separate so editing a gift never freezes its current position.
	numberGifts(values)
	result(w, values, err)
}

func (a *app) setRecipientOrder(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	var input struct {
		IDs []int64 `json:"ids"`
	}
	if !decode(w, r, &input) {
		return
	}
	rows, err := tx.Query(`SELECT DISTINCT recipient_id FROM gifts WHERE list_id=?`, list)
	ids, err := collect(rows, err, func(row *sql.Rows, id *int64) error { return row.Scan(id) })
	if err != nil {
		serverError(w, err)
		return
	}
	// Require a permutation of this list's current recipients, including shared lists.
	slices.Sort(ids)
	sorted := slices.Clone(input.IDs)
	slices.Sort(sorted)
	if len(ids) == 0 || !slices.Equal(ids, sorted) {
		problem(w, 409, "The recipients have changed. Refresh the list and try again.")
		return
	}
	if _, err := tx.Exec(`DELETE FROM recipient_order WHERE list_id=?`, list); err != nil {
		serverError(w, err)
		return
	}
	for position, id := range input.IDs {
		if _, err := tx.Exec(`INSERT INTO recipient_order(list_id,recipient_id,position) VALUES (?,?,?)`, list, id, position); err != nil {
			serverError(w, err)
			return
		}
	}
	finish(w, tx, nil)
}

func (a *app) updateGifts(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	// Missing fields keep each item's value. An explicit empty string clears it.
	var input struct {
		IDs      []int64 `json:"ids"`
		Status   *string `json:"status"`
		Giver    *string `json:"giver"`
		Category *string `json:"category"`
		Notes    *string `json:"notes"`
		BundleID *int64  `json:"bundleId"`
	}
	if !decode(w, r, &input) {
		return
	}
	if len(input.IDs) == 0 || (input.Status == nil && input.Giver == nil && input.Category == nil && input.Notes == nil) {
		problem(w, 400, "Choose gifts and at least one change")
		return
	}
	if (input.Giver != nil && len(*input.Giver) > 100) || (input.Category != nil && len(*input.Category) > 100) || (input.Notes != nil && len(*input.Notes) > 4000) {
		problem(w, 400, "Gift details exceed the allowed limits")
		return
	}
	action := "Updated"
	var wish bool
	if input.Status != nil {
		action = "Marked " + *input.Status
		status, isWish, ok := storedGiftStatus(*input.Status)
		if !ok {
			problem(w, 400, "Choose a valid status")
			return
		}
		input.Status = &status
		wish = isWish
	}
	if input.BundleID != nil {
		rows, err := tx.Query(`SELECT g.id FROM gifts g JOIN gift_bundles b ON b.gift_id=g.id
			WHERE g.list_id=? AND b.bundle_id=? ORDER BY g.id`, list, *input.BundleID)
		ids, err := collect(rows, err, func(row *sql.Rows, id *int64) error { return row.Scan(id) })
		if err != nil {
			serverError(w, err)
			return
		}
		slices.Sort(input.IDs)
		if !slices.Equal(ids, input.IDs) {
			problem(w, 409, "This combined gift has changed. Refresh the list and try again.")
			return
		}
	}
	for _, id := range input.IDs {
		// Older imports infer Wish List from category until an explicit flag exists.
		if input.Category != nil && input.Status == nil {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO gift_flags(gift_id,wish_list)
				SELECT id,lower(category)='wish list' FROM gifts WHERE list_id=? AND id=?`, list, id); err != nil {
				serverError(w, err)
				return
			}
		}
		var updated int64
		err := tx.QueryRow(`UPDATE gifts SET status=COALESCE(?,status),giver=COALESCE(?,giver),
			category=COALESCE(?,category),notes=COALESCE(?,notes)
			WHERE list_id=? AND id=? RETURNING id`, input.Status, input.Giver, input.Category, input.Notes, list, id).Scan(&updated)
		if errors.Is(err, sql.ErrNoRows) {
			problem(w, 409, "A selected gift is no longer in this list. Refresh and try again.")
			return
		}
		if err == nil && input.Status != nil {
			_, err = tx.Exec(`INSERT INTO gift_flags(gift_id,wish_list) VALUES (?,?)
				ON CONFLICT(gift_id) DO UPDATE SET wish_list=excluded.wish_list`, updated, wish)
		}
		if err == nil {
			err = recordGift(tx, list, id, user, action, false)
		}
		if err != nil {
			serverError(w, err)
			return
		}
	}
	finish(w, tx, nil)
}

func recipientID(tx *sql.Tx, owner int64, name string) (int64, error) {
	var id int64
	err := tx.QueryRow(`INSERT INTO recipients(owner,name) VALUES (?,?) ON CONFLICT(owner,name)
  DO UPDATE SET name=recipients.name RETURNING id`, owner, name).Scan(&id)
	return id, err
}

func (a *app) deleteGift(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	id, ok := pathID(w, r, "gift")
	if !ok {
		return
	}
	if err := recordGift(tx, list, id, user, "Deleted", false); err != nil {
		serverError(w, err)
		return
	}
	var deleted int64
	err := tx.QueryRow(`DELETE FROM gifts WHERE list_id=? AND id=? RETURNING id`, list, id).Scan(&deleted)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "Gift not found")
		return
	}
	finish(w, tx, err)
}

func (a *app) shares(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	rows, err := tx.Query(`SELECT u.username,s.role FROM shares s JOIN users u ON u.id=s.user_id
  WHERE s.list_id=? ORDER BY u.username`, list)
	values, err := collect(rows, err, func(r *sql.Rows, v *share) error { return r.Scan(&v.Username, &v.Role) })
	result(w, values, err)
}

func (a *app) saveShare(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	var input share
	if !decode(w, r, &input) {
		return
	}
	input.Username = strings.TrimSpace(input.Username)
	if !usernamePattern.MatchString(input.Username) || (input.Role != "editor" && input.Role != "viewer") {
		problem(w, 400, "Enter a username and choose Viewer or Editor")
		return
	}
	var userID int64
	err := tx.QueryRow(`SELECT id FROM users WHERE username=? AND id<>?`, input.Username, owner).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "No eligible user with that username")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	_, err = tx.Exec(`INSERT INTO shares VALUES (?,?,?) ON CONFLICT(list_id,user_id) DO UPDATE SET role=excluded.role`, list, userID, input.Role)
	finish(w, tx, err)
}

func (a *app) deleteShare(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	_, err := tx.Exec(`DELETE FROM shares WHERE list_id=? AND user_id=(SELECT id FROM users WHERE username=?)`, list, r.PathValue("username"))
	finish(w, tx, err)
}

func finish(w http.ResponseWriter, tx *sql.Tx, err error) {
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		serverError(w, err)
		return
	}
	w.WriteHeader(204)
}
