package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/AhmdSkr/invend/internal/problem"
)

var (
	errNotFound = &problem.Problem{Status: http.StatusNotFound, Detail: "There is nothing at this path."}
	errServer   = &problem.Problem{
		Status: http.StatusInternalServerError,
		Detail: "The server could not answer this request.",
	}
)

// methodNotAllowed answers a method the path doesn't take, and names those it
// does in Allow.
func methodNotAllowed(w http.ResponseWriter, method string, allowed []string) *problem.Problem {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	return &problem.Problem{
		Status: http.StatusMethodNotAllowed,
		Detail: fmt.Sprintf("This path does not take %s.", method),
	}
}

// fail answers err: a *problem.Problem as itself, and anything else as a 500
// whose cause goes to the log only. Once the response has started its status
// is gone and a problem would only be appended to the body, so err is logged
// and the connection aborted instead.
func (a *api) fail(w http.ResponseWriter, r *http.Request, err error) {
	if watched, ok := w.(*startWatcher); ok && watched.started {
		a.o.Logger.ErrorContext(r.Context(), "api request failed after its response started",
			"method", r.Method,
			"path", r.URL.Path,
			"error", err,
		)
		panic(http.ErrAbortHandler)
	}
	if p, ok := errors.AsType[*problem.Problem](err); ok {
		problem.Write(w, p)
		return
	}
	a.o.Logger.ErrorContext(r.Context(), "api request failed",
		"method", r.Method,
		"path", r.URL.Path,
		"error", err,
	)
	problem.Write(w, errServer)
}

// writeJSON sends v as a 200. A value that can't be encoded is a bug, and
// comes back as an error before anything is sent.
func writeJSON(w http.ResponseWriter, v any) error {
	return writeJSONStatus(w, http.StatusOK, v)
}

// writeJSONStatus sends v with status, as writeJSON does.
func writeJSONStatus(w http.ResponseWriter, status int, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode response: %w", err)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A failed write means the client has gone, so there is nobody to tell.
	_, _ = w.Write(body)
	return nil
}
