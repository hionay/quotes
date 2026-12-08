package repository

import (
	"time"
)

const dateLayout = "2006-01-02 15:04:05"

func parseDate(dateStr string) time.Time {
	if dateStr == "0000-00-00 00:00:00" {
		return time.Time{}
	}
	t, err := time.Parse(dateLayout, dateStr)
	if err != nil {
		return time.Time{}
	}
	return t
}
