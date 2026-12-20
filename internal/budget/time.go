// Package budget defines the time allowed for a synchronous Water read and its delivery.
package budget

import "time"

const (
	// Query is shared by the whole read, including all pages and parallel sources.
	Query = 50 * time.Second
	// Write includes the request body read and response serialization.
	Write = Query + 15*time.Second
	// Client leaves room for the server to deliver a timeout or partial result.
	Client = Write + 5*time.Second
)
