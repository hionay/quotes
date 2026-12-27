package api

import "time"

const (
	apiReadTimeout     = 10 * time.Second
	apiWriteTimeout    = 30 * time.Second
	apiIdleTimeout     = 120 * time.Second
	apiShutdownTimeout = 30 * time.Second
)

const defaultLimit = 10

const (
	// maxBodyBytes fits the longest quote and comment: percent-encoding takes up
	// to 12 bytes per character.
	maxBodyBytes  = 128 << 10
	maxQuoteLen   = 10_000 // characters
	maxCommentLen = 500    // characters
)
