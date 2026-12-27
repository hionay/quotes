package api

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hionay/quotes/internal/config"
	"github.com/hionay/quotes/internal/domain"
	"github.com/hionay/quotes/internal/repository"
)

// brRe matches the line breaks found in stored quotes: "<br>" variants with an
// optional CR before and an optional newline after.
var brRe = regexp.MustCompile(`(?i)\r?<br\s*(?:\\?/)?>(?:\r?\n)?`)

type API struct {
	srv       *http.Server
	logger    *slog.Logger
	quoteRepo domain.QuoteRepository
	tmpl      *template.Template
}

func NewAPI(cfg *config.Config, logger *slog.Logger, db repository.Connection) *API {
	tmpl := template.Must(template.New("").ParseGlob("templates/*.html"))
	api := &API{
		logger:    logger,
		quoteRepo: repository.NewQuoteRepository(db),
		tmpl:      tmpl,
	}

	mux := http.NewServeMux()
	mux.Handle("GET /{$}", api.listHandler(api.quoteRepo.GetLatest))
	mux.Handle("GET /top", api.listHandler(api.quoteRepo.GetTop))
	mux.HandleFunc("GET /random", api.randomHandler)
	mux.HandleFunc("GET /quote/{id}", api.viewHandler)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.Dir("static"))))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "static/favicon.ico")
	})
	mux.HandleFunc("POST /add", api.addQuote)
	mux.HandleFunc("POST /vote", api.voteHandler)

	api.srv = &http.Server{
		Addr:         ":" + strconv.Itoa(cfg.ServerPort()),
		Handler:      commonMiddleware(http.NewCrossOriginProtection().Handler(mux)),
		ReadTimeout:  apiReadTimeout,
		WriteTimeout: apiWriteTimeout,
		IdleTimeout:  apiIdleTimeout,
	}
	return api
}

// commonMiddleware sets the headers every response needs and limits the size of
// request bodies.
func commonMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-cache")
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

func (a *API) ListenAndServe() error {
	err := a.srv.ListenAndServe()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	a.logger.Info("Server stopped")
	return nil
}

func (a *API) Shutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), apiShutdownTimeout)
	defer cancel()
	return a.srv.Shutdown(ctx)
}

func (a *API) listHandler(
	fetch func(ctx context.Context, offset, limit int) ([]*domain.Quote, error),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page := parsePage(r)
		// The extra row only tells whether there is a next page.
		q, err := fetch(r.Context(), (page-1)*defaultLimit, defaultLimit+1)
		if err != nil {
			a.error(w, http.StatusInternalServerError, "fetching quotes", err)
			return
		}
		hasNext := len(q) > defaultLimit
		if hasNext {
			q = q[:defaultLimit]
		}
		vms := toViewModels(q)
		a.render(w, http.StatusOK, "index.html", map[string]any{
			"Quotes":   vms,
			"HasPrev":  page > 1,
			"HasNext":  hasNext,
			"PrevPage": page - 1,
			"NextPage": page + 1,
			"Endpoint": path.Clean(r.URL.Path),
		})
	}
}

func (a *API) randomHandler(w http.ResponseWriter, r *http.Request) {
	quote, err := a.quoteRepo.GetRandom(r.Context())
	if errors.Is(err, sql.ErrNoRows) {
		a.render(w, http.StatusOK, "index.html", map[string]any{})
		return
	}
	if err != nil {
		a.error(w, http.StatusInternalServerError, "fetching random quote", err)
		return
	}
	vms := toViewModels([]*domain.Quote{quote})
	a.render(w, http.StatusOK, "index.html", map[string]any{"Quotes": vms})
}

func (a *API) voteHandler(w http.ResponseWriter, r *http.Request) {
	if !a.parseForm(w, r) {
		return
	}
	id, vote, err := parseVote(r)
	if err != nil {
		a.error(w, http.StatusBadRequest, "invalid vote request", err)
		return
	}
	action := map[string]func(context.Context, int) error{
		"up":   a.quoteRepo.LikeQuote,
		"down": a.quoteRepo.DislikeQuote,
	}[vote]

	if err := action(r.Context(), id); err != nil {
		a.error(w, http.StatusInternalServerError, "applying vote", err)
		return
	}

	quote, err := a.quoteRepo.GetByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		a.error(w, http.StatusNotFound, "quote not found", err)
		return
	}
	if err != nil {
		a.error(w, http.StatusInternalServerError, "fetching updated quote", err)
		return
	}
	vm := toViewModels([]*domain.Quote{quote})[0]
	a.render(w, http.StatusOK, "quote-card.html", vm)
}

func (a *API) viewHandler(w http.ResponseWriter, r *http.Request) {
	parts := strings.TrimPrefix(r.URL.Path, "/quote/")
	id, err := strconv.Atoi(parts)
	if err != nil {
		a.error(w, http.StatusBadRequest, "invalid quote ID", err)
		return
	}
	quote, err := a.quoteRepo.GetByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		a.error(w, http.StatusNotFound, "quote not found", err)
		return
	}
	if err != nil {
		a.error(w, http.StatusInternalServerError, "fetching quote", err)
		return
	}
	vms := toViewModels([]*domain.Quote{quote})
	a.render(w, http.StatusOK, "index.html", map[string]any{"Quotes": vms})
}

func (a *API) addQuote(w http.ResponseWriter, r *http.Request) {
	if !a.parseForm(w, r) {
		return
	}
	quote := &domain.Quote{
		Quote:   normalizeInput(r.FormValue("quote")),
		Comment: normalizeInput(r.FormValue("comment")),
		Date:    time.Now(),
		IP:      r.RemoteAddr,
	}
	if msg := validateQuote(quote); msg != "" {
		a.error(w, http.StatusUnprocessableEntity, msg, nil)
		return
	}
	if err := a.quoteRepo.Create(r.Context(), quote); err != nil {
		a.error(w, http.StatusInternalServerError, "adding quote", err)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// parseForm reads a urlencoded or multipart body. If it can't, it answers the
// request and returns false. r.FormValue alone would ignore the error.
func (a *API) parseForm(w http.ResponseWriter, r *http.Request) bool {
	err := r.ParseForm()
	if err == nil {
		err = r.ParseMultipartForm(maxBodyBytes)
	}
	if err == nil || errors.Is(err, http.ErrNotMultipart) {
		return true
	}
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		a.error(w, http.StatusRequestEntityTooLarge, "request too large", err)
	} else {
		a.error(w, http.StatusBadRequest, "invalid form", err)
	}
	return false
}

func (a *API) render(w http.ResponseWriter, status int, tpl string, data any) {
	var buf bytes.Buffer
	if err := a.tmpl.ExecuteTemplate(&buf, tpl, data); err != nil {
		a.error(w, http.StatusInternalServerError, "rendering "+tpl, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		a.logger.Error("writing response", slog.Any("error", err))
	}
}

func (a *API) error(w http.ResponseWriter, status int, msg string, err error) {
	http.Error(w, msg, status)
	if err != nil {
		a.logger.Error(msg, slog.Any("error", err))
	}
}

func parsePage(r *http.Request) int {
	if p := r.URL.Query().Get("page"); p != "" {
		if i, err := strconv.Atoi(p); err == nil && i > 0 {
			return i
		}
	}
	return 1
}

func parseVote(r *http.Request) (id int, vote string, _ error) {
	vote = r.FormValue("type")
	if vote != "up" && vote != "down" {
		return 0, "", errors.New("must be up or down")
	}
	idStr := r.FormValue("id")
	id, err := strconv.Atoi(idStr)
	return id, vote, err
}

// validateQuote returns a message for the user, or "" if the quote is valid.
func validateQuote(q *domain.Quote) string {
	switch {
	case q.Quote == "":
		return "Enter a quote."
	case utf8.RuneCountInString(q.Quote) > maxQuoteLen:
		return "Keep the quote under 10,000 characters."
	case utf8.RuneCountInString(q.Comment) > maxCommentLen:
		return "Keep the comment under 500 characters."
	}
	return ""
}

func toViewModels(quotes []*domain.Quote) []Quote {
	vms := make([]Quote, len(quotes))
	for i, q := range quotes {
		vms[i] = Quote{
			ID:      q.ID,
			Quote:   plainText(q.Quote),
			Comment: plainText(q.Comment),
			Date:    q.Date,
			Likes:   q.Likes,
			Votes:   q.Votes,
		}
	}
	return vms
}

// normalizeInput turns the CRLF line breaks of submitted forms into LF and trims
// surrounding whitespace.
func normalizeInput(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

// plainText converts a stored quote to plain text. Older rows hold HTML line
// breaks and entities. The result is not safe HTML: templates must escape it.
func plainText(s string) string {
	s = brRe.ReplaceAllString(s, "\n")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return html.UnescapeString(s)
}
