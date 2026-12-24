package main

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// Combining and moving always write consecutive positions for a bundle.
func giftBlocks(items []gift) [][]gift {
	var blocks [][]gift
	for len(items) > 0 {
		n := 1
		for n < len(items) && items[0].BundleID != 0 && items[n].BundleID == items[0].BundleID {
			n++
		}
		blocks = append(blocks, items[:n:n])
		items = items[n:]
	}
	return blocks
}

// Imported gifts can have a numeric label but no recorded purchase status.
// They participate in the same sequence without changing that status.
func needsNumber(g gift) bool {
	if strings.EqualFold(strings.TrimSpace(g.Category), "Stocking") {
		return false
	}
	if g.Status == "Purchased" || g.Status == "Received" || g.Status == "Wrapped" {
		return true
	}
	label, err := strconv.Atoi(strings.TrimSpace(g.GiftNumber))
	return g.Status == "Unspecified" && err == nil && label > 0
}

func numberGifts(items []gift) {
	counts := make(map[int64]int)
	for _, block := range giftBlocks(items) {
		if !slices.ContainsFunc(block, needsNumber) {
			continue
		}
		recipient := block[0].RecipientID
		counts[recipient]++
		number := strconv.Itoa(counts[recipient])
		for i := range block {
			block[i].Numbered = true
			block[i].ManualGiftNumber = block[i].GiftNumber
			block[i].GiftNumber = number
		}
	}
}

func combineItems(tx *sql.Tx, items []gift) error {
	var bundle int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(bundle_id),0)+1 FROM gift_bundles`).Scan(&bundle); err != nil {
		return err
	}
	for _, item := range items {
		if _, err := tx.Exec(`INSERT INTO gift_bundles(gift_id,bundle_id) VALUES (?,?)
			ON CONFLICT(gift_id) DO UPDATE SET bundle_id=excluded.bundle_id`, item.ID, bundle); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) separateGift(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	id, ok := pathID(w, r, "gift")
	if !ok {
		return
	}
	// Dissolve the bundle in place, retaining all of its item records.
	var bundle int64
	err := tx.QueryRow(`SELECT b.bundle_id FROM gift_bundles b JOIN gifts g ON g.id=b.gift_id
		WHERE g.id=? AND g.list_id=?`, id, list).Scan(&bundle)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 409, "These items are no longer combined")
		return
	}
	if err == nil {
		err = recordGift(tx, list, id, user, "Separated", true)
	}
	if err == nil {
		_, err = tx.Exec(`DELETE FROM gift_bundles WHERE bundle_id=?`, bundle)
	}
	finish(w, tx, err)
}

func (a *app) moveGift(w http.ResponseWriter, r *http.Request, tx *sql.Tx, list, owner int64, user account) {
	id, ok := pathID(w, r, "gift")
	if !ok {
		return
	}
	var input struct {
		TargetID    int64   `json:"targetId"`
		After       bool    `json:"after"`
		Combine     bool    `json:"combine"`
		ExpectedIDs []int64 `json:"expectedIds"`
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
	// Locate both gifts in this recipient's order. Each bundle moves as a unit.
	rows, err := tx.Query(`SELECT g.id,COALESCE(b.bundle_id,0)
		FROM gifts g LEFT JOIN gift_order o ON o.gift_id=g.id
		LEFT JOIN gift_bundles b ON b.gift_id=g.id
		WHERE g.list_id=? AND g.recipient_id=? ORDER BY o.position IS NULL,o.position,g.id`, list, recipient)
	items, err := collect(rows, err, func(row *sql.Rows, g *gift) error { return row.Scan(&g.ID, &g.BundleID) })
	if err != nil {
		serverError(w, err)
		return
	}
	blocks := giftBlocks(items)
	find := func(id int64) int {
		return slices.IndexFunc(blocks, func(block []gift) bool {
			return slices.ContainsFunc(block, func(item gift) bool { return item.ID == id })
		})
	}
	from := find(id)
	moving := blocks[from]
	blocks = slices.Delete(blocks, from, from+1)
	target := find(input.TargetID)
	if target < 0 {
		problem(w, 409, "Choose two different gifts for the same recipient and list")
		return
	}
	if input.Combine {
		joined := append(slices.Clone(blocks[target]), moving...)
		if input.ExpectedIDs != nil && !slices.EqualFunc(joined, input.ExpectedIDs, func(g gift, id int64) bool { return g.ID == id }) {
			problem(w, 409, "These items changed. Review the refreshed list before merging.")
			return
		}
		if err := combineItems(tx, joined); err != nil {
			serverError(w, err)
			return
		}
		blocks[target] = joined
	} else {
		if input.After {
			target++
		}
		blocks = slices.Insert(blocks, target, moving)
	}
	ids := make([]int64, 0, len(items))
	for _, block := range blocks {
		for _, item := range block {
			ids = append(ids, item.ID)
		}
	}
	for position, giftID := range ids {
		if _, err := tx.Exec(`INSERT INTO gift_order(gift_id,position) VALUES (?,?)
   ON CONFLICT(gift_id) DO UPDATE SET position=excluded.position`, giftID, position); err != nil {
			serverError(w, err)
			return
		}
	}
	action := "Reordered"
	if input.Combine {
		action = "Merged"
	}
	finish(w, tx, recordGift(tx, list, id, user, action, true))
}
