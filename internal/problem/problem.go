// Package problem answers an error the client caused as an RFC 9457 problem,
// for the API and for the few JSON endpoints the pages call.
package problem

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// Problem is an error the client caused, answered with its status and
// detail. Its detail is written for the client, so it must never carry an
// internal cause.
type Problem struct {
	Status int
	Detail string
	// Fields names each refused field or line of a refused request, such as a 422
	// or a 409.
	Fields []Field
}

func (p *Problem) Error() string {
	return fmt.Sprintf("%d: %s", p.Status, p.Detail)
}

// Field is one refused field or line of a refused request, such as a 422 or a
// 409.
type Field struct {
	Pointer string `json:"pointer"`
	Detail  string `json:"detail"`
}

// Body is the RFC 9457 document. Type is always about:blank, so Title is the
// status's own text.
type Body struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
	// Errors lists the refused fields or lines of a refused request, such as a
	// 422 or a 409, and is absent otherwise.
	Errors []Field `json:"errors,omitempty"`
}

// Write sends p. Headers that described a body a handler never finished,
// such as its length, are dropped.
func Write(w http.ResponseWriter, p *Problem) {
	// Marshalling strings and ints cannot fail.
	body, _ := json.Marshal(Body{
		Type:   "about:blank",
		Title:  http.StatusText(p.Status),
		Status: p.Status,
		Detail: p.Detail,
		Errors: p.Fields,
	})
	h := w.Header()
	h.Del("Content-Length")
	h.Del("Content-Encoding")
	h.Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	// A failed write means the client has gone, so there is nobody to tell.
	_, _ = w.Write(body)
}
