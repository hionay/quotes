package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hionay/quotes/internal/cmdutil"
	"github.com/hionay/quotes/internal/config"
	"github.com/hionay/quotes/internal/domain"
)

// newTestServer returns the real handler with the real templates and an empty
// database.
func newTestServer(t *testing.T) (http.Handler, *API) {
	t.Helper()
	t.Chdir("../..")
	db, err := cmdutil.NewSQLitePool(t.Context(), filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := NewAPI(config.NewConfig(), slog.New(slog.DiscardHandler), db)
	return a.srv.Handler, a
}

func addQuotes(t *testing.T, a *API, n int) {
	t.Helper()
	date := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range n {
		if err := a.quoteRepo.Create(t.Context(), &domain.Quote{Quote: fmt.Sprintf("q%d", i+1), Date: date}); err != nil {
			t.Fatal(err)
		}
	}
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	return serve(h, httptest.NewRequest(http.MethodGet, target, nil))
}

func formRequest(target, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func TestRoutes(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	tests := []struct {
		method, target string
		want           int
	}{
		{http.MethodGet, "/", http.StatusOK},
		{http.MethodHead, "/", http.StatusOK},
		{http.MethodGet, "/top", http.StatusOK},
		{http.MethodGet, "/random", http.StatusOK},
		{http.MethodGet, "/quote/1", http.StatusOK},
		{http.MethodGet, "/favicon.ico", http.StatusOK},
		{http.MethodGet, "/static/favicon.ico", http.StatusOK},
		{http.MethodGet, "/nope", http.StatusNotFound},
		{http.MethodGet, "/quote/999", http.StatusNotFound},
		{http.MethodGet, "/quote/abc", http.StatusBadRequest},
		{http.MethodPost, "/", http.StatusMethodNotAllowed},
		{http.MethodGet, "/add", http.StatusMethodNotAllowed},
		{http.MethodGet, "/vote?id=1&type=up", http.StatusMethodNotAllowed},
		{http.MethodPost, "/vote?id=1&type=up", http.StatusSeeOther},
		{http.MethodPost, "/vote?id=999&type=up", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			if w := serve(h, httptest.NewRequest(tt.method, tt.target, nil)); w.Code != tt.want {
				t.Errorf("status = %d; want %d", w.Code, tt.want)
			}
		})
	}
}

func TestGetVoteDoesNotVote(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	get(h, "/vote?id=1&type=up")
	q, err := a.quoteRepo.GetByID(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if q.Votes != 0 {
		t.Errorf("votes = %d; want 0", q.Votes)
	}
}

func TestVoteReadsFormBody(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	if w := serve(h, formRequest("/vote", "id=1&type=down")); w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d; want %d", w.Code, http.StatusSeeOther)
	}
	q, err := a.quoteRepo.GetByID(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if q.Likes != -1 {
		t.Errorf("likes = %d; want -1", q.Likes)
	}
}

func TestResponseHeaders(t *testing.T) {
	h, _ := newTestServer(t)
	for _, target := range []string{"/", "/nope", "/static/site.webmanifest"} {
		header := get(h, target).Header()
		for name, want := range map[string]string{
			"X-Content-Type-Options": "nosniff",
			"X-Frame-Options":        "DENY",
			"Referrer-Policy":        "same-origin",
			"Cache-Control":          "no-cache",
			"Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; " +
				"connect-src 'self'; manifest-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'",
		} {
			if got := header.Get(name); got != want {
				t.Errorf("GET %s: %s = %q; want %q", target, name, got, want)
			}
		}
	}
	if got, want := get(h, "/").Header().Get("Content-Type"), "text/html; charset=utf-8"; got != want {
		t.Errorf("Content-Type = %q; want %q", got, want)
	}
}

func TestCrossOriginPost(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	for site, want := range map[string]int{
		"cross-site":  http.StatusForbidden,
		"same-origin": http.StatusSeeOther,
	} {
		r := formRequest("/add", "quote=x")
		r.Header.Set("Sec-Fetch-Site", site)
		if w := serve(h, r); w.Code != want {
			t.Errorf("%s: status = %d; want %d", site, w.Code, want)
		}
	}
}

func TestAddQuoteValidation(t *testing.T) {
	h, a := newTestServer(t)
	form := func(quote, comment string) string {
		return url.Values{"quote": {quote}, "comment": {comment}}.Encode()
	}
	tests := []struct {
		name, body string
		want       int
	}{
		{"missing quote", "", http.StatusUnprocessableEntity},
		{"blank quote", form(" \r\n\t", "c"), http.StatusUnprocessableEntity},
		{"longest quote and comment", form(strings.Repeat("😀", 10000), strings.Repeat("😀", 500)), http.StatusSeeOther},
		{"quote too long", form(strings.Repeat("a", 10001), ""), http.StatusUnprocessableEntity},
		{"comment too long", form("q", strings.Repeat("a", 501)), http.StatusUnprocessableEntity},
		{"malformed body", "quote=%zz", http.StatusBadRequest},
		{"oversized body", form(strings.Repeat("a", 128<<10), ""), http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if w := serve(h, formRequest("/add", tt.body)); w.Code != tt.want {
				t.Errorf("status = %d; want %d", w.Code, tt.want)
			}
		})
	}
	quotes, err := a.quoteRepo.GetLatest(t.Context(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(quotes) != 1 {
		t.Errorf("%d quotes stored; want only the valid one", len(quotes))
	}
}

func TestAddQuoteMultipart(t *testing.T) {
	h, _ := newTestServer(t)
	for _, tt := range []struct {
		quote string
		want  int
	}{
		{"hello", http.StatusSeeOther},
		{strings.Repeat("a", 128<<10), http.StatusRequestEntityTooLarge},
	} {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		if err := mw.WriteField("quote", tt.quote); err != nil {
			t.Fatal(err)
		}
		mw.Close()
		r := httptest.NewRequest(http.MethodPost, "/add", &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		if w := serve(h, r); w.Code != tt.want {
			t.Errorf("%d byte quote: status = %d; want %d", len(tt.quote), w.Code, tt.want)
		}
	}
}

func TestOversizedVoteDoesNotVote(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	w := serve(h, formRequest("/vote?id=1&type=up", "x="+strings.Repeat("a", 128<<10)))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d; want %d", w.Code, http.StatusRequestEntityTooLarge)
	}
	q, err := a.quoteRepo.GetByID(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if q.Votes != 0 {
		t.Errorf("votes = %d; want 0", q.Votes)
	}
}

func TestRandomWithoutQuotes(t *testing.T) {
	h, _ := newTestServer(t)
	w := get(h, "/random")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; want %d", w.Code, http.StatusOK)
	}
	if strings.Contains(w.Body.String(), "<article") {
		t.Error("page shows a quote; want none")
	}
}

func TestPagination(t *testing.T) {
	cardRe := regexp.MustCompile(`<article id="quote-(\d+)"`)
	for _, tt := range []struct {
		quotes int
		pages  []int // cards on each page
	}{
		{10, []int{10}},
		{11, []int{10, 1}},
		{21, []int{10, 10, 1}},
	} {
		for _, path := range []string{"/", "/top"} {
			t.Run(fmt.Sprintf("%d quotes on %s", tt.quotes, path), func(t *testing.T) {
				h, a := newTestServer(t)
				addQuotes(t, a, tt.quotes)
				var seen []string
				for i, want := range tt.pages {
					page := i + 1
					body := get(h, fmt.Sprintf("%s?page=%d", path, page)).Body.String()
					cards := cardRe.FindAllStringSubmatch(body, -1)
					if len(cards) != want {
						t.Errorf("page %d has %d quotes; want %d", page, len(cards), want)
					}
					for _, c := range cards {
						seen = append(seen, c[1])
					}
					hasNext := strings.Contains(body, fmt.Sprintf("%s?page=%d", path, page+1))
					if wantNext := page < len(tt.pages); hasNext != wantNext {
						t.Errorf("page %d links to the next page: %t; want %t", page, hasNext, wantNext)
					}
				}
				// All quotes tie on date and likes, so the newest ID comes first.
				var want []string
				for id := tt.quotes; id > 0; id-- {
					want = append(want, fmt.Sprint(id))
				}
				if !slices.Equal(seen, want) {
					t.Errorf("quotes across pages = %v; want %v", seen, want)
				}
			})
		}
	}
}

func TestRepositoryErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want map[string]int
	}{
		{"no rows", fmt.Errorf("quote not found: %w", sql.ErrNoRows), map[string]int{
			"view": http.StatusNotFound, "vote": http.StatusNotFound, "random": http.StatusOK,
		}},
		{"other", errors.New("disk failure"), map[string]int{
			"view": http.StatusInternalServerError, "vote": http.StatusInternalServerError, "random": http.StatusInternalServerError,
		}},
	} {
		repo := &mockRepo{
			GetByIDFunc:   func(context.Context, int) (*domain.Quote, error) { return nil, tt.err },
			GetRandomFunc: func(context.Context) (*domain.Quote, error) { return nil, tt.err },
			LikeQuoteFunc: func(context.Context, int) error { return nil },
		}
		a := &API{
			logger:    slog.New(slog.DiscardHandler),
			quoteRepo: repo,
			tmpl:      template.Must(template.New("index.html").Parse(`ok`)),
		}
		for name, req := range map[string]struct {
			h http.HandlerFunc
			r *http.Request
		}{
			"view":   {a.viewHandler, httptest.NewRequest(http.MethodGet, "/quote/1", nil)},
			"vote":   {a.voteHandler, httptest.NewRequest(http.MethodPost, "/vote?id=1&type=up", nil)},
			"random": {a.randomHandler, httptest.NewRequest(http.MethodGet, "/random", nil)},
		} {
			if w := serve(req.h, req.r); w.Code != tt.want[name] {
				t.Errorf("%s with %s error: status = %d; want %d", name, tt.name, w.Code, tt.want[name])
			}
		}
	}
}

func TestRenderFailureSendsNoPartialPage(t *testing.T) {
	a := &API{
		logger: slog.New(slog.DiscardHandler),
		quoteRepo: &mockRepo{GetRandomFunc: func(context.Context) (*domain.Quote, error) {
			return &domain.Quote{ID: 1}, nil
		}},
		tmpl: template.Must(template.New("index.html").Parse(`partial {{index .Quotes 5}}`)),
	}
	w := serve(http.HandlerFunc(a.randomHandler), httptest.NewRequest(http.MethodGet, "/random", nil))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d; want %d", w.Code, http.StatusInternalServerError)
	}
	if strings.Contains(w.Body.String(), "partial") {
		t.Errorf("body = %q; want no partial page", w.Body.String())
	}
}

func TestPageTitles(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	currentRe := regexp.MustCompile(`<a href="([^"]+)" aria-current="page">`)
	h1Re := regexp.MustCompile(`<h1[^>]*>([^<]*)</h1>`)
	for _, tt := range []struct {
		target, title, heading, current string
	}{
		{"/", "Quotes", "Latest quotes", "/"},
		{"/top", "Top quotes · Quotes", "Top quotes", "/top"},
		{"/random", "Random quote · Quotes", "Random quote", "/random"},
		{"/quote/1", "Quote #1 · Quotes", "Quote #1", ""},
		{"/quote/999", "Not found · Quotes", "Quote not found", ""},
	} {
		t.Run(tt.target, func(t *testing.T) {
			body := get(h, tt.target).Body.String()
			if want := "<title>" + tt.title + "</title>"; !strings.Contains(body, want) {
				t.Errorf("page has no %q", want)
			}
			if got := h1Re.FindAllStringSubmatch(body, -1); len(got) != 1 || got[0][1] != tt.heading {
				t.Errorf("h1 = %q; want one, %q", got, tt.heading)
			}
			var current string
			if m := currentRe.FindStringSubmatch(body); m != nil {
				current = m[1]
			}
			if current != tt.current {
				t.Errorf("current nav link = %q; want %q", current, tt.current)
			}
		})
	}
}

// The CSP blocks inline styles, inline scripts and other origins.
func TestPagesFollowCSP(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	for _, target := range []string{"/", "/quote/999"} {
		body := get(h, target).Body.String()
		for _, re := range []string{
			`<(script|link)[^>]*(https?:)?//`, `<script(?:>|[^>]*[^>]>[^<])`, `<style`, `\sstyle=`, `\son[a-z]+=`, `data:`,
		} {
			if m := regexp.MustCompile(re).FindString(body); m != "" {
				t.Errorf("GET %s contains %q", target, m)
			}
		}
		assets := regexp.MustCompile(`(?:src|href)="(/static/[^"]+)"`).FindAllStringSubmatch(body, -1)
		if len(assets) < 3 {
			t.Errorf("GET %s has %d static assets; want the stylesheet, scripts and icons", target, len(assets))
		}
		for _, m := range assets {
			if w := get(h, m[1]); w.Code != http.StatusOK {
				t.Errorf("GET %s = %d; want %d", m[1], w.Code, http.StatusOK)
			}
		}
	}
}

func TestManifest(t *testing.T) {
	h, _ := newTestServer(t)
	w := get(h, "/static/site.webmanifest")
	if got, want := w.Header().Get("Content-Type"), "application/manifest+json"; got != want {
		t.Errorf("Content-Type = %q; want %q", got, want)
	}
	var m struct {
		Name      string `json:"name"`
		ShortName string `json:"short_name"`
		Icons     []struct{ Src string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "Quotes" || m.ShortName != "Quotes" {
		t.Errorf("names = %q, %q; want Quotes", m.Name, m.ShortName)
	}
	if len(m.Icons) == 0 {
		t.Error("manifest has no icons")
	}
	for _, icon := range m.Icons {
		if w := get(h, icon.Src); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
			t.Errorf("icon %s: status = %d, type = %q", icon.Src, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestInvalidFormKeepsText(t *testing.T) {
	h, _ := newTestServer(t)
	for _, tt := range []struct {
		name, quote, comment string
		messages             []string
		focus                string
	}{
		{"blank quote", " ", "my <b>comment", []string{"Enter a quote."}, "quote"},
		{"long quote", strings.Repeat("a", 10001), "", []string{"Keep the quote under 10,000 characters."}, "quote"},
		{"long comment", "my quote", strings.Repeat("a", 501), []string{"Keep the comment under 500 characters."}, "comment"},
		{"both", "", strings.Repeat("a", 501), []string{"Enter a quote.", "Keep the comment under 500 characters."}, "quote"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := serve(h, formRequest("/add", url.Values{"quote": {tt.quote}, "comment": {tt.comment}}.Encode()))
			if w.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d; want %d", w.Code, http.StatusUnprocessableEntity)
			}
			body := w.Body.String()
			for _, want := range append(tt.messages,
				"<title>Error: Add a quote · Quotes</title>",
				template.HTMLEscapeString(strings.TrimSpace(tt.quote)),
				template.HTMLEscapeString(tt.comment),
			) {
				if !strings.Contains(body, want) {
					t.Errorf("page does not contain %.80q", want)
				}
			}
			if got := strings.Count(body, `aria-invalid="true"`); got != len(tt.messages) {
				t.Errorf("%d fields are marked invalid; want %d", got, len(tt.messages))
			}
			focused := regexp.MustCompile(`name="(\w+)"[^>]*\sautofocus`).FindAllStringSubmatch(body, -1)
			if len(focused) != 1 || focused[0][1] != tt.focus {
				t.Errorf("autofocus on %q; want only %q", focused, tt.focus)
			}
			if got := strings.Count(body, "<h1"); got != 1 {
				t.Errorf("page has %d h1 elements; want 1", got)
			}
		})
	}
}

func TestVoteResponse(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)

	r := formRequest("/vote", "id=1&type=up")
	r.Header.Set("HX-Request", "true")
	w := serve(h, r)
	text := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(w.Body.String(), "")
	if got := strings.Join(strings.Fields(text), " "); w.Code != http.StatusOK || got != "Score 1" {
		t.Errorf("htmx vote = %d %q; want 200 with only the score", w.Code, got)
	}

	w = serve(h, formRequest("/vote", "id=1&type=up"))
	if got := w.Header().Get("Location"); w.Code != http.StatusSeeOther || got != "/quote/1" {
		t.Errorf("plain vote = %d to %q; want 303 to /quote/1", w.Code, got)
	}
}

func TestEmptyStates(t *testing.T) {
	h, _ := newTestServer(t)
	for target, want := range map[string]string{
		"/":           "No quotes yet. Add the first one.",
		"/random":     "No quotes yet. Add the first one.",
		"/top?page=3": "No more quotes.",
	} {
		if body := get(h, target).Body.String(); !strings.Contains(body, want) {
			t.Errorf("GET %s does not say %q", target, want)
		}
	}
}

func TestQuoteWithoutDateLinksByNumber(t *testing.T) {
	h, a := newTestServer(t)
	if err := a.quoteRepo.Create(t.Context(), &domain.Quote{Quote: "old"}); err != nil {
		t.Fatal(err)
	}
	body := get(h, "/").Body.String()
	if strings.Contains(body, "<time") || !regexp.MustCompile(`<a href="/quote/1"[^>]*>#1</a>`).MatchString(body) {
		t.Error("a quote without a date should link as #1 and have no <time>")
	}
}

// Screen reader users can list links and buttons without the text around them.
func TestCardControlsNameTheirQuote(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 2)
	body := get(h, "/").Body.String()
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?s)<(?:button type="button"|a href="/quote/)[^>]*>(.*?)</(?:button|a)>`).FindAllStringSubmatch(body, -1) {
		name := strings.TrimSpace(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(m[1], ""))
		if seen[name] {
			t.Errorf("two controls are named %q", name)
		}
		seen[name] = true
	}
	if len(seen) != 4 {
		t.Errorf("names = %v; want 4", seen)
	}
}

// Without these, voting reloads the page, or htmx adds a <style> that the CSP blocks.
func TestHtmxWiring(t *testing.T) {
	h, a := newTestServer(t)
	addQuotes(t, a, 1)
	body := get(h, "/").Body.String()
	for _, want := range []string{
		`hx-post="/vote" hx-target="#score-1" hx-swap="innerHTML"`,
		`<output id="score-1">`,
		`<meta name="htmx-config" content='{"includeIndicatorStyles":false,"allowEval":false}'>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page has no %s", want)
		}
	}
}
