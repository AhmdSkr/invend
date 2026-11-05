package server

import (
	"net/http"
	"slices"
)

// Middleware wraps a handler with one job of its own.
type Middleware func(http.Handler) http.Handler

// Chain wraps h in middleware. The first one listed is the outermost: it sees
// the request first and the response last, the way the list reads.
func Chain(h http.Handler, middleware ...Middleware) http.Handler {
	for _, wrap := range slices.Backward(middleware) {
		h = wrap(h)
	}
	return h
}
