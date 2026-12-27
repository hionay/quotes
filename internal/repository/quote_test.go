package repository_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hionay/quotes/internal/cmdutil"
	"github.com/hionay/quotes/internal/domain"
	"github.com/hionay/quotes/internal/repository"
)

func newDB(t *testing.T, path string) (*repository.QuoteRepository, *sql.DB) {
	t.Helper()
	db, err := cmdutil.NewSQLitePool(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return repository.NewQuoteRepository(db), db
}

func tempDB(t *testing.T) (*repository.QuoteRepository, *sql.DB) {
	return newDB(t, filepath.Join(t.TempDir(), "q.db"))
}

func mustCreate(t *testing.T, r *repository.QuoteRepository, date time.Time) {
	t.Helper()
	if err := r.Create(context.Background(), &domain.Quote{Quote: "q", Date: date}); err != nil {
		t.Fatal(err)
	}
}

func ids(qs []*domain.Quote) []int {
	var out []int
	for _, q := range qs {
		out = append(out, q.ID)
	}
	return out
}

func TestCreateAndGetByID(t *testing.T) {
	ctx := context.Background()
	r, _ := tempDB(t)
	in := &domain.Quote{
		Quote:   "merhaba <br /> dünya ğüşıöçİ",
		Comment: "yorum",
		Date:    time.Date(2026, 12, 8, 15, 4, 5, 0, time.FixedZone("TRT", 3*3600)),
		IP:      "1.2.3.4",
	}
	if err := r.Create(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := r.GetByID(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Quote != in.Quote || got.Comment != in.Comment || got.IP != in.IP || got.Likes != 0 || got.Votes != 0 {
		t.Fatalf("got %+v", got)
	}
	if want := time.Date(2026, 12, 8, 12, 4, 5, 0, time.UTC); !got.Date.Equal(want) {
		t.Fatalf("date = %v, want %v", got.Date, want)
	}
}

func TestGetByIDNotFound(t *testing.T) {
	r, _ := tempDB(t)
	if _, err := r.GetByID(context.Background(), 999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("err = %v", err)
	}
}

func TestGetLatestPaging(t *testing.T) {
	ctx := context.Background()
	r, _ := tempDB(t)
	for _, y := range []int{2020, 2021, 2022} {
		mustCreate(t, r, time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC))
	}
	p1, err := r.GetLatest(ctx, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := r.GetLatest(ctx, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(p1), []int{3, 2}) || !slices.Equal(ids(p2), []int{1}) {
		t.Fatalf("pages = %v %v", ids(p1), ids(p2))
	}
}

func TestTiesSortNewestIDFirst(t *testing.T) {
	ctx := context.Background()
	r, _ := tempDB(t)
	for range 3 {
		mustCreate(t, r, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	}
	latest, err := r.GetLatest(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	top, err := r.GetTop(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{3, 2, 1}; !slices.Equal(ids(latest), want) || !slices.Equal(ids(top), want) {
		t.Fatalf("latest = %v, top = %v, want %v", ids(latest), ids(top), want)
	}
}

func TestGetTopAndVotes(t *testing.T) {
	ctx := context.Background()
	r, _ := tempDB(t)
	for range 3 {
		mustCreate(t, r, time.Now())
	}
	for _, err := range []error{r.LikeQuote(ctx, 2), r.LikeQuote(ctx, 2), r.DislikeQuote(ctx, 1)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	top, err := r.GetTop(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(top), []int{2, 3, 1}) {
		t.Fatalf("top = %v", ids(top))
	}
	if q := top[0]; q.Likes != 2 || q.Votes != 2 {
		t.Fatalf("id 2 = %+v", q)
	}
	if q := top[2]; q.Likes != -1 || q.Votes != 1 {
		t.Fatalf("id 1 = %+v", q)
	}
}

func TestGetRandom(t *testing.T) {
	ctx := context.Background()
	r, _ := tempDB(t)
	if _, err := r.GetRandom(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("empty err = %v", err)
	}
	mustCreate(t, r, time.Now())
	q, err := r.GetRandom(ctx)
	if err != nil || q.ID != 1 {
		t.Fatalf("q = %+v, err = %v", q, err)
	}
}

func TestZeroDate(t *testing.T) {
	ctx := context.Background()
	r, db := tempDB(t)
	if _, err := db.ExecContext(ctx, "INSERT INTO quotes (id, quote, comment, date, ip) VALUES (5, 'eski', '', '0000-00-00 00:00:00', '')"); err != nil {
		t.Fatal(err)
	}
	mustCreate(t, r, time.Now())
	q, err := r.GetByID(ctx, 5)
	if err != nil || !q.Date.IsZero() {
		t.Fatalf("q = %+v, err = %v", q, err)
	}
	latest, err := r.GetLatest(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids(latest), []int{6, 5}) {
		t.Fatalf("latest = %v", ids(latest))
	}
}

func TestConcurrentLikes(t *testing.T) {
	ctx := context.Background()
	r, _ := tempDB(t)
	mustCreate(t, r, time.Now())
	errs := make([]error, 20)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { errs[i] = r.LikeQuote(ctx, 1) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	q, err := r.GetByID(ctx, 1)
	if err != nil || q.Likes != 20 || q.Votes != 20 {
		t.Fatalf("q = %+v, err = %v", q, err)
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.db")
	r, db := newDB(t, path)
	mustCreate(t, r, time.Now())
	db.Close()
	r, _ = newDB(t, path)
	if _, err := r.GetByID(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
}

func TestNewSQLitePoolReadOnlyDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "q.db")
	_, db := newDB(t, path)
	db.Close()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	db, err := cmdutil.NewSQLitePool(context.Background(), path)
	if err == nil {
		db.Close()
		t.Fatal("want error for existing db in read-only dir")
	}
}

func TestNewSQLitePoolBadDir(t *testing.T) {
	db, err := cmdutil.NewSQLitePool(context.Background(), filepath.Join(t.TempDir(), "missing", "q.db"))
	if err == nil {
		db.Close()
		t.Fatal("want error")
	}
}
