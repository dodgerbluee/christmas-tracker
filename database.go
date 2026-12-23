package main

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func databasePath() string {
	if path := os.Getenv("DATABASE_PATH"); path != "" {
		return path
	}
	return filepath.Join(os.Getenv("DATA_DIR"), "christmas.db")
}

func openDatabase(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve SQLite database path %q: %w", path, err)
	}
	dir := filepath.Dir(absolute)
	if err := os.MkdirAll(dir, 0750); err != nil {
		return nil, fmt.Errorf("create SQLite data directory %q: %w", dir, err)
	}

	source := url.URL{
		Scheme: "file",
		Path:   absolute,
		RawQuery: url.Values{"_pragma": {
			"busy_timeout(5000)",
			"journal_mode(WAL)",
			"foreign_keys(ON)",
		}}.Encode(),
	}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite at %q: %w", absolute, err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open SQLite at %q (uid %d gid %d): %w", absolute, os.Geteuid(), os.Getegid(), err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize SQLite schema at %q: %w", absolute, err)
	}
	if err := migrateReceivedStatus(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("upgrade gift statuses: %w", err)
	}
	return db, nil
}

// SQLite requires rebuilding the table to expand the status CHECK constraint.
// Suspend cascades during the rebuild so order, flags and bundle membership survive.
func migrateReceivedStatus(db *sql.DB) error {
	var supported bool
	if err := db.QueryRow(`SELECT instr(sql, 'Received') > 0 FROM sqlite_schema WHERE name='gifts' AND type='table'`).Scan(&supported); err != nil || supported {
		return err
	}
	if _, err := db.Exec("PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TEMP TABLE saved_gifts AS SELECT * FROM gifts; DROP TABLE gifts;`); err != nil {
		return err
	}
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO gifts SELECT * FROM saved_gifts; DROP TABLE saved_gifts;`); err != nil {
		return err
	}
	var violations int
	if err := tx.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("%d foreign key violations", violations)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = db.Exec("PRAGMA foreign_keys=ON")
	return err
}
