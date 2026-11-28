package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/AhmdSkr/invend/internal/problem"
)

// decodeJSON reads r's body into dst, strictly: it must be sent as
// application/json (415 otherwise) and hold exactly one JSON object with no
// field dst lacks (400 otherwise; null, an array or any other value is not
// an object). A body over the size limit gets 413. Every refusal is a
// *problem.
func decodeJSON(r *http.Request, dst any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return &problem.Problem{
			Status: http.StatusUnsupportedMediaType,
			Detail: "The body must be JSON, sent as Content-Type: application/json.",
		}
	}

	// The value is read whole first, so its kind is known before it is
	// decoded: null would otherwise decode into dst as nothing at all. The
	// decoder starts a value at its first byte, past any whitespace.
	dec := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		return bodyProblem(err)
	}
	// Anything but the end of the body after the value is refused, a second
	// value included.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		if tooLarge(err) {
			return bodyProblem(err)
		}
		return &problem.Problem{Status: http.StatusBadRequest, Detail: "The body must hold exactly one JSON value."}
	}
	if raw[0] != '{' {
		return &problem.Problem{Status: http.StatusBadRequest, Detail: "The body must be a JSON object."}
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(dst); err != nil {
		return bodyProblem(err)
	}
	return nil
}

// bodyProblem says what was wrong with a body the decoder refused, without
// echoing the decoder's own words.
func bodyProblem(err error) *problem.Problem {
	var syntax *json.SyntaxError
	switch {
	case tooLarge(err):
		return &problem.Problem{Status: http.StatusRequestEntityTooLarge, Detail: "The body is larger than 1 MB."}
	case errors.Is(err, io.EOF):
		return &problem.Problem{Status: http.StatusBadRequest, Detail: "The body is empty."}
	case errors.As(err, &syntax), errors.Is(err, io.ErrUnexpectedEOF):
		return &problem.Problem{Status: http.StatusBadRequest, Detail: "The body is not valid JSON."}
	}
	return &problem.Problem{Status: http.StatusBadRequest, Detail: "The body does not match what this request takes."}
}

func tooLarge(err error) bool {
	var maxBytes *http.MaxBytesError
	return errors.As(err, &maxBytes)
}
