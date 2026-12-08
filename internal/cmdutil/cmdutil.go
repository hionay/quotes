package cmdutil

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"

	"github.com/hionay/quotes/internal/repository"
)

func NewSQLitePool(ctx context.Context, path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("sql.Open(%q): %w", path, err)
	}
	// One connection serializes writes, so SQLite never returns SQLITE_BUSY.
	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("db.PingContext(%q): %w", path, err)
	}
	if _, err := db.ExecContext(ctx, repository.Schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema (%q): %w", path, err)
	}
	// Write probe: on an existing file the schema is a no-op, so check here that
	// the file and its directory (for the journal) are writable, not on the first vote.
	if _, err := db.ExecContext(ctx, "PRAGMA user_version = 0"); err != nil {
		db.Close()
		return nil, fmt.Errorf("write probe (%q): %w", path, err)
	}
	return db, nil
}
