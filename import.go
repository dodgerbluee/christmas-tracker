package main

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

type importedGift struct {
	giftInput
	group, source string
}

func (a *app) importCommand(args []string) error {
	flags := flag.NewFlagSet("import", flag.ContinueOnError)
	username := flags.String("owner", "", "app username that will own the gifts")
	year := flags.Int("year", 0, "Christmas year")
	sheet := flags.String("sheet", "", "import only the named worksheet")
	commit := flags.Bool("commit", false, "save the previewed records")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *year < 1900 || *year > 9999 || flags.NArg() != 1 || (*commit && *username == "") {
		return errors.New("usage: christmas import -year YEAR [-sheet NAME] [-owner USERNAME -commit] WORKBOOK.xlsx")
	}
	batch, err := readWorkbook(flags.Arg(0), *sheet)
	if err != nil {
		return err
	}
	fmt.Printf("%d: %d gifts in %s\n", *year, len(batch), filepath.Base(flags.Arg(0)))
	if !*commit {
		return nil
	}
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner int64
	err = tx.QueryRow(`SELECT id FROM users WHERE username=?`, *username).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("import owner must have an app account")
	}
	if err != nil {
		return err
	}
	lists := make(map[string]int64)
	var inserted int64
	for _, item := range batch {
		list, exists := lists[item.group]
		if !exists {
			var group int64
			err = tx.QueryRow(`INSERT INTO groups(owner,name) VALUES (?,?) ON CONFLICT(owner,name)
    DO UPDATE SET name=groups.name RETURNING id`, owner, item.group).Scan(&group)
			if err != nil {
				return err
			}
			err = tx.QueryRow(`INSERT INTO lists(group_id,owner,year) VALUES (?,?,?) ON CONFLICT(group_id,year)
    DO UPDATE SET year=lists.year RETURNING id`, group, owner, *year).Scan(&list)
			if err != nil {
				return err
			}
			lists[item.group] = list
		}
		recipient, err := recipientID(tx, owner, item.Recipient)
		if err != nil {
			return err
		}
		res, err := tx.Exec(`INSERT INTO gifts(list_id,owner,recipient_id,name,price_cents,status,giver,category,notes,gift_number,source)
   VALUES (?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(list_id,source) DO NOTHING`, list, owner, recipient, item.Name, item.PriceCents,
			item.Status, item.Giver, item.Category, item.Notes, item.GiftNumber, item.source)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		inserted += count
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	fmt.Printf("Imported %d gifts. Already present: %d.\n", inserted, int64(len(batch))-inserted)
	return nil
}

func readWorkbook(path, sheetFilter string) ([]importedGift, error) {
	workbook, err := excelize.OpenFile(path)
	if err != nil {
		return nil, err
	}
	defer workbook.Close()
	var items []importedGift
	for _, sheet := range workbook.GetSheetList() {
		if sheetFilter != "" && sheet != sheetFilter {
			continue
		}
		rows, err := workbook.GetRows(sheet, excelize.Options{RawCellValue: true})
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			continue
		}
		layout := sheet
		if len(rows[0]) >= 3 && rows[0][0] == "Loved One" && rows[0][1] == "Gift" && rows[0][2] == "Price" {
			layout = "2024"
		}
		switch layout {
		case "2024", "Kids", "Sanders":
		default:
			return nil, fmt.Errorf("unsupported sheet layout: %s", sheet)
		}
		warn := func(cell, message string) { fmt.Printf("Review %s!%s — %s\n", sheet, cell, message) }
		recipient := ""
		santa := false
		for index, row := range rows {
			n := strconv.Itoa(index + 1)
			col := func(i int) string {
				if i >= len(row) {
					return ""
				}
				return strings.TrimSpace(row[i])
			}
			add := func(cell, group string, input giftInput) {
				if input.Recipient == "" {
					input.Recipient = "Unassigned"
					warn(cell, "recipient unclear")
				}
				input.Status = "Unspecified"
				items = append(items, importedGift{giftInput: input, group: group, source: sheet + "!" + cell})
			}
			priced := func(cell, value string) *int64 {
				if value == "" {
					return nil
				}
				formula, _ := workbook.GetCellFormula(sheet, cell)
				if formula != "" {
					warn(cell, "formula omitted from gift price")
					return nil
				}
				if cents, ok := parseCents(value); ok {
					return &cents
				}
				warn(cell, "unrecognized price")
				return nil
			}
			switch layout {
			case "2024":
				if index == 0 {
					continue
				}
				if col(0) == "Santa Gifts" {
					santa = true
					recipient = ""
					continue
				}
				if col(0) != "" {
					recipient = recipientAlias(col(0))
				}
				if col(1) != "" {
					price := priced("C"+n, col(2))
					notes := col(4)
					if n == "7" || n == "8" {
						if n == "7" {
							warn("C7:C8", "merged price left blank on both gifts")
						}
						if col(2) != "" {
							notes = strings.TrimSpace(notes + "\nShared spreadsheet price C7:C8: " + col(2))
						}
						price = nil
					}
					giver := ""
					if santa {
						giver = "Santa"
					}
					add("B"+n, "Kids", giftInput{Recipient: recipient, Name: col(1), PriceCents: price, GiftNumber: normalizeNumber(col(3)), Giver: giver, Notes: notes})
				}
				if index >= 72 && col(7) != "" {
					add("H"+n, "Kids", giftInput{Recipient: recipientAlias(col(6)), Name: col(7), Category: "Stocking", PriceCents: priced("I"+n, col(8))})
				}
			case "Kids":
				if index == 0 {
					continue
				}
				if col(0) == "" && col(2) == "" && col(1) != "" {
					recipient = col(1)
				}
				if col(2) != "" {
					add("C"+n, "Kids", giftInput{Recipient: recipient, Name: col(2), GiftNumber: normalizeNumber(col(0)), Giver: col(1)})
				}
				if col(3) != "" || col(4) != "" {
					warn("D"+n+":E"+n, "unlabeled values left out of prices")
				}
				if col(5) != "" && col(5) != "Stocking" {
					if index < 8 {
						who := recipientAlias(col(6))
						if col(6) == "1 each boy" {
							who = "Boys"
							warn("G"+n, "shared stocking item kept as one gift")
						}
						add("F"+n, "Kids", giftInput{Recipient: who, Name: col(5), Category: "Stocking", Notes: col(6)})
					} else {
						warn("F"+n, "side note or loose idea omitted")
					}
				}
			case "Sanders":
				if strings.HasPrefix(strings.ToUpper(col(1)), "TOTAL") {
					continue
				}
				if col(1) != "" {
					recipient = col(1)
				}
				if col(2) == "" {
					continue
				}
				if strings.EqualFold(col(2), "nothing") || strings.HasPrefix(strings.ToLower(col(2)), "more ideas") {
					warn("C"+n, "placeholder or loose note omitted")
					continue
				}
				var price *int64
				notes := ""
				if _, ok := parseCents(col(3)); ok {
					price = priced("D"+n, col(3))
				} else {
					notes = col(3)
				}
				if col(4) != "" || col(5) != "" || col(6) != "" || col(7) != "" {
					warn("E"+n+":H"+n, "unlabeled totals omitted")
				}
				add("C"+n, "Extended Family", giftInput{Recipient: recipient, Name: col(2), PriceCents: price, Notes: notes})
			}
		}
	}
	if len(items) == 0 {
		return nil, errors.New("no gift rows found")
	}
	return items, nil
}

func parseCents(value string) (int64, bool) {
	number, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimPrefix(value, "$"), ",", ""), 64)
	if err != nil || math.IsNaN(number) || number < 0 || number > 1000000 {
		return 0, false
	}
	return int64(math.Round(number * 100)), true
}

func normalizeNumber(value string) string { return strings.TrimSuffix(value, ".0") }

func recipientAlias(value string) string {
	switch value {
	case "G":
		return "Gregory"
	case "N":
		return "Noah"
	case "boys":
		return "Boys"
	default:
		return value
	}
}
