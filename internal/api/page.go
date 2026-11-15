package api

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
)

const (
	defaultLimit = 50
	maxLimit     = 100
)

// pageRequest is which page of a list a request asks for: up to limit
// records whose ID is above after.
type pageRequest struct {
	after int64
	limit int
}

// page is a list's body. Next is the path and query of the following page,
// absent on the last.
type page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next,omitempty"`
}

var (
	errBadQuery = &problem{
		status: http.StatusBadRequest,
		detail: "The query string could not be read: it has a bad escape or a semicolon.",
	}
	errBadLimit = &problem{
		status: http.StatusBadRequest,
		detail: "limit must be a whole number from 1 to 100, given once.",
	}
	errBadCursor = &problem{
		status: http.StatusBadRequest,
		detail: "cursor must be one this API gave in next, given once.",
	}
)

// readPage reads limit and cursor from r's query. Either may be left out;
// one given but unreadable, or given twice, is a 400 problem, and so is a
// query string that can't be read at all, rather than its bad parts being
// dropped unseen.
func readPage(r *http.Request) (pageRequest, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return pageRequest{}, errBadQuery
	}
	p := pageRequest{limit: defaultLimit}
	if values, ok := q["limit"]; ok {
		n, err := strconv.Atoi(values[0])
		if len(values) != 1 || err != nil || n < 1 || n > maxLimit {
			return pageRequest{}, errBadLimit
		}
		p.limit = n
	}
	if values, ok := q["cursor"]; ok {
		id, ok := decodeCursor(values[0])
		if len(values) != 1 || !ok {
			return pageRequest{}, errBadCursor
		}
		p.after = id
	}
	return p, nil
}

// newPage makes the body for rows, read with limit p.limit+1: a row past the
// limit is dropped and shows there is a next page, which starts after the
// last row kept. idOf gives a row's ID.
func newPage[T any](r *http.Request, p pageRequest, rows []T, idOf func(T) int64) page[T] {
	if len(rows) <= p.limit {
		return page[T]{Items: rows}
	}
	rows = rows[:p.limit]
	q := r.URL.Query()
	q.Set("cursor", encodeCursor(idOf(rows[len(rows)-1])))
	return page[T]{Items: rows, Next: r.URL.Path + "?" + q.Encode()}
}

// A cursor is the last ID seen, in base64url, so clients treat it as opaque
// and it can change form later without breaking them.
func encodeCursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(id, 10)))
}

// decodeCursor returns the ID in cursor, and false for anything
// encodeCursor would not have made.
func decodeCursor(cursor string) (int64, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, false
	}
	id, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || id < 1 || encodeCursor(id) != cursor {
		return 0, false
	}
	return id, true
}
