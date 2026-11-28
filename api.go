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
	ID          int64 `json:"id"`
	RecipientID int64 `json:"recipientId"`
	giftInput
}
type share struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}

type route func(http.ResponseWriter, *http.Request, account)
type listRoute func(http.ResponseWriter, *http.Request, *sql.Tx, int64, int64, string)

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
			handler(w, r, tx, id, owner, role)
		})
	}
	auth("GET /api/account/preferences", a.accountPreferences)
	auth("GET /api/account/tax", a.taxPreferences)
	auth("PUT /api/account/tax", a.saveTaxPreferences)
	auth("POST /api/account/tax/lookup", a.lookupTaxRate)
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
	list("POST /api/lists/{list}/gifts", "editor", a.saveGift)
	list("PUT /api/lists/{list}/gifts/{gift}", "editor", a.saveGift)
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

func (a *app) gifts(w http.ResponseWriter, r *http.Request, tx *sql.Tx, id, owner int64, role string) {
	rows, err := tx.Query(`SELECT g.id,g.recipient_id,r.name,g.name,g.price_cents,g.status,g.giver,g.category,g.notes,g.gift_number
  FROM gifts g JOIN recipients r ON r.id=g.recipient_id LEFT JOIN gift_order o ON o.gift_id=g.id
  WHERE g.list_id=? ORDER BY r.name, o.position IS NULL, o.position, g.id`, id)
	values, err := collect(rows, err, func(r *sql.Rows, v *gift) error {
		return r.Scan(&v.ID, &v.RecipientID, &v.Recipient, &v.Name, &v.PriceCents, &v.Status, &v.Giver, &v.Category, &v.Notes, &v.GiftNumber)
	})
	result(w, values, err)
}

func (a *app) moveGift(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, role string) {
	id, ok := pathID(w, r, "gift")
	if !ok {
		return
	}
	var input struct {
		TargetID int64 `json:"targetId"`
		After    bool  `json:"after"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.TargetID <= 0 || input.TargetID == id {
		problem(w, 400, "Choose a different gift to move next to")
		return
	}
	var recipient int64
	err := tx.QueryRow(`SELECT recipient_id FROM gifts WHERE list_id=? AND id=?`, list, id).Scan(&recipient)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "Gift not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	rows, err := tx.Query(`SELECT g.id FROM gifts g LEFT JOIN gift_order o ON o.gift_id=g.id
  WHERE g.list_id=? AND g.recipient_id=? ORDER BY o.position IS NULL,o.position,g.id`, list, recipient)
	ids, err := collect(rows, err, func(row *sql.Rows, id *int64) error { return row.Scan(id) })
	if err != nil {
		serverError(w, err)
		return
	}
	from := slices.Index(ids, id)
	ids = slices.Delete(ids, from, from+1)
	target := slices.Index(ids, input.TargetID)
	if target < 0 {
		problem(w, 409, "Both gifts must still belong to the same recipient and list")
		return
	}
	if input.After {
		target++
	}
	ids = slices.Insert(ids, target, id)
	for position, giftID := range ids {
		if _, err := tx.Exec(`INSERT INTO gift_order(gift_id,position) VALUES (?,?)
   ON CONFLICT(gift_id) DO UPDATE SET position=excluded.position`, giftID, position); err != nil {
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

func (a *app) saveGift(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, role string) {
	var input giftInput
	if !decode(w, r, &input) {
		return
	}
	input.Recipient = strings.TrimSpace(input.Recipient)
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 300 || input.Recipient == "" || len(input.Recipient) > 100 {
		problem(w, 400, "Enter a recipient and gift name")
		return
	}
	switch input.Status {
	case "Idea", "Purchased", "Wrapped", "Unspecified":
	default:
		problem(w, 400, "Choose a valid status")
		return
	}
	if (input.PriceCents != nil && (*input.PriceCents < 0 || *input.PriceCents > 100000000)) ||
		len(input.Giver) > 100 || len(input.Category) > 100 || len(input.GiftNumber) > 100 || len(input.Notes) > 4000 {
		problem(w, 400, "Price or gift details exceed the allowed limits")
		return
	}
	recipient, err := recipientID(tx, owner, input.Recipient)
	if err != nil {
		serverError(w, err)
		return
	}
	args := []any{recipient, input.Name, input.PriceCents, input.Status, input.Giver, input.Category, input.Notes, input.GiftNumber}
	if r.Method == "POST" {
		_, err = tx.Exec(`INSERT INTO gifts(recipient_id,name,price_cents,status,giver,category,notes,gift_number,list_id,owner)
   VALUES (?,?,?,?,?,?,?,?,?,?)`, append(args, list, owner)...)
	} else {
		id, ok := pathID(w, r, "gift")
		if !ok {
			return
		}
		var updated int64
		err = tx.QueryRow(`UPDATE gifts SET recipient_id=?,name=?,price_cents=?,status=?,giver=?,category=?,notes=?,gift_number=?
   WHERE list_id=? AND id=? RETURNING id`, append(args, list, id)...).Scan(&updated)
	}
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "Gift not found")
		return
	}
	finish(w, tx, err)
}

func (a *app) deleteGift(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, role string) {
	id, ok := pathID(w, r, "gift")
	if !ok {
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

func (a *app) shares(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, role string) {
	rows, err := tx.Query(`SELECT u.username,s.role FROM shares s JOIN users u ON u.id=s.user_id
  WHERE s.list_id=? ORDER BY u.username`, list)
	values, err := collect(rows, err, func(r *sql.Rows, v *share) error { return r.Scan(&v.Username, &v.Role) })
	result(w, values, err)
}

func (a *app) saveShare(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, role string) {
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

func (a *app) deleteShare(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, role string) {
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
