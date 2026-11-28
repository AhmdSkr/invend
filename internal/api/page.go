package api

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/problem"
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
	errBadQuery = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "The query string could not be read: it has a bad escape or a semicolon.",
	}
	errBadLimit = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "limit must be a whole number from 1 to 100, given once.",
	}
	errBadCursor = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "cursor must be one this API gave in next, given once.",
	}
)

// readPage reads limit and cursor from r's query. Either may be left out;
// one given but unreadable, or given twice, is a 400 problem, and so is a
// query string that can't be read at all, rather than its bad parts being
// dropped unseen.
func readPage(r *http.Request) (pageRequest, error) {
	limit, cursor, hasCursor, err := readLimitAndCursor(r)
	if err != nil {
		return pageRequest{}, err
	}
	p := pageRequest{limit: limit}
	if hasCursor {
		id, ok := decodeCursor(cursor)
		if !ok {
			return pageRequest{}, errBadCursor
		}
		p.after = id
	}
	return p, nil
}

// readLimitAndCursor reads limit and cursor from r's query as readPage does,
// but leaves the cursor as sent for a list whose cursor is not one ID.
// hasCursor is false when there is none. A cursor given twice is a 400
// problem, whatever it holds.
func readLimitAndCursor(r *http.Request) (limit int, cursor string, hasCursor bool, err error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, "", false, errBadQuery
	}
	limit = defaultLimit
	if values, ok := q["limit"]; ok {
		n, err := strconv.Atoi(values[0])
		if len(values) != 1 || err != nil || n < 1 || n > maxLimit {
			return 0, "", false, errBadLimit
		}
		limit = n
	}
	if values, ok := q["cursor"]; ok {
		if len(values) != 1 {
			return 0, "", false, errBadCursor
		}
		return limit, values[0], true, nil
	}
	return limit, "", false, nil
}

// newPage makes the body for rows, read with limit p.limit+1: a row past the
// limit is dropped and shows there is a next page, which starts after the
// last row kept. idOf gives a row's ID.
func newPage[T any](r *http.Request, p pageRequest, rows []T, idOf func(T) int64) page[T] {
	return newPageBy(r, p.limit, rows, func(row T) string { return encodeCursor(idOf(row)) })
}

// newPageBy is newPage for a list whose cursor is made by cursorOf from the
// last row kept.
func newPageBy[T any](r *http.Request, limit int, rows []T, cursorOf func(T) string) page[T] {
	if len(rows) <= limit {
		return page[T]{Items: rows}
	}
	rows = rows[:limit]
	q := r.URL.Query()
	q.Set("cursor", cursorOf(rows[len(rows)-1]))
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

// maxCursorMillis bounds a time in a cursor to what a time can hold and be
// turned back into milliseconds.
const maxCursorMillis = 1 << 50

// encodeParts makes a cursor of several parts, which hold no dot.
func encodeParts(parts ...string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, ".")))
}

// decodeParts returns the n parts in cursor, and false for anything
// encodeParts would not have made.
func decodeParts(cursor string, n int) ([]string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, false
	}
	parts := strings.Split(string(raw), ".")
	if len(parts) != n || encodeParts(parts...) != cursor {
		return nil, false
	}
	return parts, true
}

// wholeNumbers reads each of parts as canonicalID does.
func wholeNumbers(parts []string) ([]int64, bool) {
	numbers := make([]int64, len(parts))
	for i, part := range parts {
		n, ok := canonicalID(part)
		if !ok {
			return nil, false
		}
		numbers[i] = n
	}
	return numbers, true
}
