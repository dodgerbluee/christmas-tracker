package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

type giftPlacement struct {
	Recipient string `json:"recipient"`
	GroupID   int64  `json:"groupId"`
}

type giftSave struct {
	giftInput
	Recipients   []giftPlacement `json:"recipients"`
	Distribution string          `json:"distribution"`
}

func (a *app) recipientGroups(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	rows, err := tx.Query(`SELECT DISTINCT recipients.name, l.group_id
		FROM gifts g JOIN recipients ON recipients.id=g.recipient_id JOIN lists l ON l.id=g.list_id
		JOIN lists source ON source.id=? AND source.year=l.year
		WHERE l.owner=? AND (l.owner=? OR EXISTS (
			SELECT 1 FROM shares WHERE list_id=l.id AND user_id=? AND role='editor'
		)) ORDER BY recipients.name,l.group_id`, list, owner, user.ID, user.ID)
	values, err := collect(rows, err, func(row *sql.Rows, placement *giftPlacement) error {
		return row.Scan(&placement.Recipient, &placement.GroupID)
	})
	result(w, values, err)
}

func storedGiftStatus(status string) (stored string, wish, valid bool) {
	switch status {
	case "Wish List":
		return "Idea", true, true
	case "Idea", "Purchased", "Received", "Wrapped", "Unspecified":
		return status, false, true
	default:
		return "", false, false
	}
}

func (a *app) saveGift(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	var input giftSave
	if !decode(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 300 {
		problem(w, 400, "Enter a gift name")
		return
	}
	status, wish, ok := storedGiftStatus(input.Status)
	if !ok {
		problem(w, 400, "Choose a valid status")
		return
	}
	if (input.PriceCents != nil && (*input.PriceCents < 0 || *input.PriceCents > 100000000)) ||
		len(input.Giver) > 100 || len(input.Category) > 100 || len(input.GiftNumber) > 100 || len(input.Notes) > 4000 {
		problem(w, 400, "Price or gift details exceed the allowed limits")
		return
	}
	if len(input.Recipients) == 0 {
		input.Recipients = []giftPlacement{{Recipient: input.Recipient}}
	}
	if len(input.Recipients) > 20 || (len(input.Recipients) > 1 && input.Distribution != "split" && input.Distribution != "duplicate") {
		problem(w, 400, "Choose Split or Duplicate for up to 20 recipients")
		return
	}
	var sourceGroup int64
	var year int
	if err := tx.QueryRow(`SELECT group_id,year FROM lists WHERE id=?`, list).Scan(&sourceGroup, &year); err != nil {
		serverError(w, err)
		return
	}

	var existingID int64
	splitCount := 0
	if r.Method == http.MethodPut {
		var ok bool
		existingID, ok = pathID(w, r, "gift")
		if !ok {
			return
		}
		err := tx.QueryRow(`SELECT COALESCE(f.split_count,0) FROM gifts g
			LEFT JOIN gift_flags f ON f.gift_id=g.id WHERE g.list_id=? AND g.id=?`, list, existingID).Scan(&splitCount)
		if errors.Is(err, sql.ErrNoRows) {
			problem(w, 404, "Gift not found")
			return
		}
		if err != nil {
			serverError(w, err)
			return
		}
	}
	split := len(input.Recipients) > 1 && input.Distribution == "split"
	if len(input.Recipients) > 1 {
		splitCount = 0
		if split {
			splitCount = len(input.Recipients)
		}
	}
	seen := map[int64]bool{}
	for index, placement := range input.Recipients {
		name := strings.TrimSpace(placement.Recipient)
		if name == "" || len(name) > 100 {
			problem(w, 400, "Enter a name for every recipient")
			return
		}
		recipient, err := recipientID(tx, owner, name)
		if err != nil {
			serverError(w, err)
			return
		}
		if seen[recipient] {
			problem(w, 400, "Choose each recipient only once")
			return
		}
		seen[recipient] = true
		target := list
		if placement.GroupID != 0 && placement.GroupID != sourceGroup {
			target, err = writableGiftList(tx, placement.GroupID, year, owner, user.ID)
			if errors.Is(err, sql.ErrNoRows) {
				problem(w, 403, "You do not have permission to add gifts to that group")
				return
			}
			if err != nil {
				serverError(w, err)
				return
			}
		}
		price := input.PriceCents
		if split && price != nil {
			amount := *price / int64(splitCount)
			if int64(index) < *price%int64(splitCount) {
				amount++
			}
			price = &amount
		}
		var giftID int64
		action := "Added"
		if index == 0 && existingID != 0 {
			action = "Edited"
			if target != list {
				if err := recordGift(tx, list, existingID, user, "Moved out", false); err != nil {
					serverError(w, err)
					return
				}
				action = "Moved in"
			}
			err = tx.QueryRow(`UPDATE gifts SET list_id=?,recipient_id=?,name=?,price_cents=?,status=?,giver=?,category=?,notes=?,gift_number=?
				WHERE list_id=? AND id=? RETURNING id`, target, recipient, input.Name, price, status,
				input.Giver, input.Category, input.Notes, input.GiftNumber, list, existingID).Scan(&giftID)
		} else {
			err = tx.QueryRow(`INSERT INTO gifts(list_id,owner,recipient_id,name,price_cents,status,giver,category,notes,gift_number)
				VALUES (?,?,?,?,?,?,?,?,?,?) RETURNING id`, target, owner, recipient, input.Name, price, status,
				input.Giver, input.Category, input.Notes, input.GiftNumber).Scan(&giftID)
		}
		if err == nil {
			_, err = tx.Exec(`INSERT INTO gift_flags(gift_id,wish_list,split_count) VALUES (?,?,?)
				ON CONFLICT(gift_id) DO UPDATE SET wish_list=excluded.wish_list, split_count=excluded.split_count`, giftID, wish, splitCount)
		}
		if err == nil {
			err = recordGift(tx, target, giftID, user, action, false)
		}
		if err != nil {
			serverError(w, err)
			return
		}
	}
	finish(w, tx, nil)
}

func writableGiftList(tx *sql.Tx, groupID int64, year int, owner, actor int64) (int64, error) {
	var id int64
	if actor == owner {
		err := tx.QueryRow(`INSERT INTO lists(group_id,owner,year)
			SELECT id,owner,? FROM groups WHERE id=? AND owner=?
			ON CONFLICT(group_id,year) DO UPDATE SET year=excluded.year RETURNING id`, year, groupID, owner).Scan(&id)
		return id, err
	}
	err := tx.QueryRow(`SELECT l.id FROM lists l JOIN shares s ON s.list_id=l.id
		WHERE l.group_id=? AND l.year=? AND l.owner=? AND s.user_id=? AND s.role='editor'`, groupID, year, owner, actor).Scan(&id)
	return id, err
}
