// Package web owns Invend's routes.
package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/AhmdSkr/invend/internal/server"
)

// healthCheckTimeout stays under the healthcheck command's own timeout, so a
// slow database is answered as unavailable instead of as no answer at all.
const healthCheckTimeout = 2 * time.Second

// Routes returns every route. check reports whether the database is usable; it
// is a function rather than the database itself so the routes can be tested
// without one.
func Routes(check func(context.Context) error, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /health", health(check, logger))
	return mux
}

// health answers the container's liveness probe. It says only "ok" or
// "unavailable": it is open to anyone, so naming the version or the cause
// would tell attackers what to target. The cause goes to the log instead.
// A failed write means the client has gone, so there is nobody to tell.
//
// A healthy answer stays out of the request log: a container probe every few
// seconds would otherwise bury the requests people actually read the log for.
// A failing one stays in, because then it is news.
func health(check func(context.Context) error, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), healthCheckTimeout)
		defer cancel()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")

		if err := check(ctx); err != nil {
			logger.ErrorContext(r.Context(), "health check failed", "error", err)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "unavailable")
			return
		}
		server.SkipRequestLog(r.Context())
		_, _ = io.WriteString(w, "ok")
	}
}
