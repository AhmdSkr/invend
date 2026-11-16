package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// problem is an error the client caused, answered as an RFC 9457 problem
// with its status and detail. Its detail is written for the client, so it
// must never carry an internal cause.
type problem struct {
	status int
	detail string
	// fields names each refused field of a 422.
	fields []fieldProblem
}

func (p *problem) Error() string {
	return fmt.Sprintf("%d: %s", p.status, p.detail)
}

// problemBody is the RFC 9457 document. type is always about:blank, so title
// is the status's own text.
type problemBody struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
	// Errors lists the refused fields of a 422, and is absent otherwise.
	Errors []fieldProblem `json:"errors,omitempty"`
}

var (
	errNotFound = &problem{status: http.StatusNotFound, detail: "There is nothing at this path."}
	errServer   = &problem{
		status: http.StatusInternalServerError,
		detail: "The server could not answer this request.",
	}
)

// methodNotAllowed answers a method the path doesn't take, and names those it
// does in Allow.
func methodNotAllowed(w http.ResponseWriter, method string, allowed []string) *problem {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	return &problem{
		status: http.StatusMethodNotAllowed,
		detail: fmt.Sprintf("This path does not take %s.", method),
	}
}

// fail answers err: a *problem as itself, and anything else as a 500 whose
// cause goes to the log only. Once the response has started its status is
// gone and a problem would only be appended to the body, so err is logged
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
	if p, ok := errors.AsType[*problem](err); ok {
		writeProblem(w, p)
		return
	}
	a.o.Logger.ErrorContext(r.Context(), "api request failed",
		"method", r.Method,
		"path", r.URL.Path,
		"error", err,
	)
	writeProblem(w, errServer)
}

// writeProblem sends p. Headers that described a body a handler never
// finished, such as its length, are dropped.
func writeProblem(w http.ResponseWriter, p *problem) {
	// Marshalling strings and ints cannot fail.
	body, _ := json.Marshal(problemBody{
		Type:   "about:blank",
		Title:  http.StatusText(p.status),
		Status: p.status,
		Detail: p.detail,
		Errors: p.fields,
	})
	h := w.Header()
	h.Del("Content-Length")
	h.Del("Content-Encoding")
	h.Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.status)
	// A failed write means the client has gone, so there is nobody to tell.
	_, _ = w.Write(body)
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
