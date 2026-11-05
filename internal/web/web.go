// Package web owns Invend's routes.
package web

import (
	"io"
	"net/http"

	"github.com/AhmdSkr/invend/internal/server"
)

// Routes returns every route.
func Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", health)
	return mux
}

// health answers the container's liveness probe. It says only "ok": it is
// open to anyone, so naming the version would tell attackers what to target.
// A failed write means the client has gone, so there is nobody to tell.
//
// It stays out of the request log: a container probe every few seconds would
// otherwise bury the requests people actually read the log for.
func health(w http.ResponseWriter, r *http.Request) {
	server.SkipRequestLog(r.Context())
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "ok")
}
