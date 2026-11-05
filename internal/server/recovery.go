package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
)

// recoverPanics turns a panicking handler into a logged 500, so the client gets
// an answer and the middleware above it sees a response like any other. The
// panic value stays in the log: it can hold internals a client must not read.
//
// http.ErrAbortHandler is a handler cutting its response off on purpose, so it
// goes on to net/http unlogged.
//
// Once the response has started, its status is gone and a 500 can't replace it.
// Returning normally would end the body cleanly and let the client take a
// partial one as complete, so the connection is aborted instead.
func recoverPanics(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			response := &startWatcher{ResponseWriter: w}
			defer func() {
				value := recover()
				if value == nil {
					return
				}
				// Compared directly because that is how net/http recognises
				// it: a wrapped one would be reported there as a real panic.
				if value == http.ErrAbortHandler {
					panic(value)
				}

				logger.ErrorContext(r.Context(), "handler panicked",
					"method", r.Method,
					"path", r.URL.Path,
					"panic", fmt.Sprint(value),
					"stack", string(debug.Stack()),
				)

				if response.started {
					panic(http.ErrAbortHandler)
				}
				// http.Error also drops headers that described the body the
				// handler never finished, such as its length.
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
			}()

			next.ServeHTTP(response, r)
		})
	}
}

// startWatcher notices when a response starts, which is when its status is no
// longer ours to choose.
type startWatcher struct {
	http.ResponseWriter
	started bool
}

func (w *startWatcher) WriteHeader(status int) {
	w.started = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *startWatcher) Write(b []byte) (int, error) {
	w.started = true
	return w.ResponseWriter.Write(b)
}

// FlushError catches a flush here rather than leaving it to Unwrap, because a
// flush sends the headers, and through Unwrap it would do so unseen.
func (w *startWatcher) FlushError() error {
	w.started = true
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the real writer, so wrapping it
// here doesn't take away per-request deadlines.
func (w *startWatcher) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
