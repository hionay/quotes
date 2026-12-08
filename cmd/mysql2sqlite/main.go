// one-off: delete after the NAS cut-over (plan mysql-to-sqlite, Task 6)
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"

	_ "github.com/go-sql-driver/mysql"

	"github.com/hionay/quotes/internal/cmdutil"
)

const insertQuery = "INSERT INTO quotes (id, quote, comment, date, ip, likes, votes) VALUES (?, ?, ?, ?, ?, ?, ?)"

const totalsQuery = "SELECT COUNT(*), COALESCE(SUM(likes),0), COALESCE(SUM(votes),0) FROM quotes"

func main() {
	dsn := flag.String("mysql", "", "source MySQL DSN")
	out := flag.String("out", "", "destination SQLite file (must not exist)")
	flag.Parse()
	if *dsn == "" || *out == "" {
		flag.Usage()
		os.Exit(1)
	}
	if err := run(context.Background(), *dsn, *out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// errExists is the one failure where -out must not be removed: it isn't ours.
var errExists = errors.New("refusing to overwrite")

type totals struct{ count, likes, votes int64 }

func readTotals(ctx context.Context, db *sql.DB) (totals, error) {
	var t totals
	err := db.QueryRowContext(ctx, totalsQuery).Scan(&t.count, &t.likes, &t.votes)
	return t, err
}

func run(ctx context.Context, dsn, out string) (err error) {
	if _, err := os.Stat(out); err == nil {
		return fmt.Errorf("%w %s", errExists, out)
	}
	// A failed run must not leave a half-written or mismatched database behind.
	defer func() {
		if err != nil {
			os.Remove(out)
			os.Remove(out + "-journal")
		}
	}()

	// No parseTime: dates arrive as raw strings, including 0000-00-00 00:00:00.
	src, err := sql.Open("mysql", dsn)
	if err != nil {
		return fmt.Errorf("open mysql: %w", err)
	}
	defer src.Close()
	if err := src.PingContext(ctx); err != nil {
		return fmt.Errorf("ping mysql: %w", err)
	}

	dst, err := cmdutil.NewSQLitePool(ctx, out)
	if err != nil {
		return err
	}
	defer dst.Close()

	rows, err := src.QueryContext(ctx, "SELECT id, quote, comment, date, ip, likes, votes FROM quotes ORDER BY id")
	if err != nil {
		return fmt.Errorf("read mysql: %w", err)
	}
	defer rows.Close()

	tx, err := dst.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	for rows.Next() {
		var (
			id, likes, votes         int64
			quote, comment, date, ip string
		)
		if err := rows.Scan(&id, &quote, &comment, &date, &ip, &likes, &votes); err != nil {
			return fmt.Errorf("scan: %w", err)
		}
		if _, err := tx.ExecContext(ctx, insertQuery, id, quote, comment, date, ip, likes, votes); err != nil {
			return fmt.Errorf("insert id %d: %w", id, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read mysql: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	want, err := readTotals(ctx, src)
	if err != nil {
		return fmt.Errorf("mysql totals: %w", err)
	}
	got, err := readTotals(ctx, dst)
	if err != nil {
		return fmt.Errorf("sqlite totals: %w", err)
	}
	if got != want {
		return fmt.Errorf("mismatch: mysql count=%d likes=%d votes=%d, sqlite count=%d likes=%d votes=%d",
			want.count, want.likes, want.votes, got.count, got.likes, got.votes)
	}
	fmt.Printf("copied %d quotes, likes=%d votes=%d\n", got.count, got.likes, got.votes)
	return nil
}
