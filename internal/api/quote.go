package api

import "time"

type Quote struct {
	Date    time.Time
	Quote   string
	Comment string
	ID      int
	Likes   int
	Votes   int
}

// page is the data for index.html.
type page struct {
	Title    string
	Heading  string
	Active   string // current nav item: latest, top or random
	Message  string // shown when there are no quotes
	Quotes   []Quote
	HasPrev  bool
	HasNext  bool
	PrevPage int
	NextPage int
	Endpoint string // path the pagination links point to
	Form     quoteForm
	FormOnly bool // show only the form, for fixing errors
}

type quoteForm struct {
	Quote        string
	Comment      string
	QuoteError   string
	CommentError string
}
