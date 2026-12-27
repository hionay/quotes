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
