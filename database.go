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
	return db, nil
}
