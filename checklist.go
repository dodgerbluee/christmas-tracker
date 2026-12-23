package main

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

type checklistTask struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Yearly bool   `json:"yearly"`
	Done   bool   `json:"done"`
}

// A yearly task has one definition and independent checkmarks for each year.
const activeTask = `owner=? AND start_year<=? AND (yearly=1 OR start_year=?) AND (last_year IS NULL OR last_year>=?)`

func (a *app) checklist(w http.ResponseWriter, r *http.Request, user account) {
	year, err := strconv.Atoi(r.PathValue("year"))
	if err != nil || year < 1900 || year > 9999 {
		problem(w, 400, "Choose a year between 1900 and 9999")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		rows, err := a.db.QueryContext(r.Context(), `SELECT id,name,yearly,
   EXISTS(SELECT 1 FROM checklist_completions WHERE task_id=t.id AND year=?)
   FROM checklist_tasks t WHERE `+activeTask+` ORDER BY id`, year, user.ID, year, year, year)
		tasks, err := collect(rows, err, func(row *sql.Rows, t *checklistTask) error {
			return row.Scan(&t.ID, &t.Name, &t.Yearly, &t.Done)
		})
		result(w, tasks, err)
		return
	case http.MethodPost:
		var input struct {
			Name   string `json:"name"`
			Yearly *bool  `json:"yearly"`
		}
		if !decode(w, r, &input) {
			return
		}
		name := strings.TrimSpace(input.Name)
		if name == "" || utf8.RuneCountInString(name) > 200 || input.Yearly == nil {
			problem(w, 400, "Enter a task of up to 200 characters and choose how often it repeats")
			return
		}
		task := checklistTask{Name: name, Yearly: *input.Yearly}
		err = a.db.QueryRowContext(r.Context(), `INSERT INTO checklist_tasks(owner,name,start_year,yearly) VALUES(?,?,?,?) RETURNING id`, user.ID, name, year, task.Yearly).Scan(&task.ID)
		if err != nil {
			serverError(w, err)
			return
		}
		reply(w, 201, task)
		return
	}
	id, ok := pathID(w, r, "task")
	if !ok {
		return
	}
	var input struct {
		Done *bool `json:"done"`
	}
	if r.Method == http.MethodPut {
		if !decode(w, r, &input) {
			return
		}
		if input.Done == nil {
			problem(w, 400, "Choose a completion state")
			return
		}
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		serverError(w, err)
		return
	}
	defer tx.Rollback()
	var start int
	err = tx.QueryRow(`SELECT start_year FROM checklist_tasks WHERE id=? AND `+activeTask, id, user.ID, year, year, year).Scan(&start)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, 404, "Task not found")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	switch {
	case r.Method == http.MethodDelete:
		if start == year {
			_, err = tx.Exec(`DELETE FROM checklist_tasks WHERE id=?`, id)
		} else {
			// Stop repeating without losing the history of earlier Christmases.
			_, err = tx.Exec(`UPDATE checklist_tasks SET last_year=? WHERE id=?`, year-1, id)
			if err == nil {
				_, err = tx.Exec(`DELETE FROM checklist_completions WHERE task_id=? AND year>=?`, id, year)
			}
		}
	case *input.Done:
		_, err = tx.Exec(`INSERT INTO checklist_completions(task_id,year) VALUES (?,?) ON CONFLICT DO NOTHING`, id, year)
	default:
		_, err = tx.Exec(`DELETE FROM checklist_completions WHERE task_id=? AND year=?`, id, year)
	}
	finish(w, tx, err)
}
