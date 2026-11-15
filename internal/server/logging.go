package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// logControl is how a handler speaks to the request log. It travels in the
// request's context, so middleware wrapping the response can't get in the way.
type logControl struct {
	skip    bool
	userID  int64  // 0 while no one is signed in; IDs start at 1
	tokenID int64  // 0 unless an API token was accepted
	path    string // replaces the path in the log line when set
}

type logControlKey struct{}

// SkipRequestLog keeps the current request out of the request log, for a handler
// whose requests are noise. It still counts as running.
func SkipRequestLog(ctx context.Context) {
	if control, ok := ctx.Value(logControlKey{}).(*logControl); ok {
		control.skip = true
	}
}

// LogUser names the signed-in user in the current request's log line, by ID
// only: a name can change, and nothing secret belongs in the log.
func LogUser(ctx context.Context, userID int64) {
	if control, ok := ctx.Value(logControlKey{}).(*logControl); ok {
		control.userID = userID
	}
}

// LogToken names the API token that authenticated the current request, by ID
// only: the token itself must never reach the log.
func LogToken(ctx context.Context, tokenID int64) {
	if control, ok := ctx.Value(logControlKey{}).(*logControl); ok {
		control.tokenID = tokenID
	}
}

// LogPath replaces the path in the current request's log line, for a handler
// that found something secret in the path as sent.
func LogPath(ctx context.Context, path string) {
	if control, ok := ctx.Value(logControlKey{}).(*logControl); ok {
		control.path = path
	}
}

// logRequests logs one line per request with its status, size and duration, so
// the ones that were rejected leave a trace too.
//
// It logs the path and never the query string: search text and anything else
// a client puts there must not reach the log.
//
// The method and path are read up front because the line must name the request
// that arrived, whatever a handler then does to it. Only LogPath changes the
// path logged, to hide a secret in it.
//
// A panic passing through here writes no line: the response never finished, so
// there is no status to report.
func logRequests(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path, started := r.Method, r.URL.Path, time.Now()

			control := &logControl{}
			r = r.WithContext(context.WithValue(r.Context(), logControlKey{}, control))
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			if control.skip {
				return
			}
			if control.path != "" {
				path = control.path
			}
			attrs := []any{
				"method", method,
				"path", path,
				"status", rec.status,
				"size", rec.size,
				"duration", time.Since(started),
			}
			if control.userID != 0 {
				attrs = append(attrs, "user_id", control.userID)
			}
			if control.tokenID != 0 {
				attrs = append(attrs, "token_id", control.tokenID)
			}
			logger.InfoContext(r.Context(), "request", attrs...)
		})
	}
}

// statusRecorder remembers what a handler sent so the log can report it.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	size        int
	wroteHeader bool
}

// WriteHeader keeps only the first status, because that is the one the client
// receives: net/http ignores any later call.
func (r *statusRecorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.status = status
		r.wroteHeader = true
	}
	r.ResponseWriter.WriteHeader(status)
}

// Unwrap lets http.ResponseController reach the real writer, so wrapping it
// here doesn't take away flushing and per-request deadlines.
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	n, err := r.ResponseWriter.Write(b)
	r.size += n
	return n, err
}
