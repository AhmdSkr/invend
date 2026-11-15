package api

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReadPage(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		want    pageRequest
		wantErr bool
	}{
		{"defaults", "", pageRequest{limit: 50}, false},
		{"a limit", "limit=7", pageRequest{limit: 7}, false},
		{"the smallest limit", "limit=1", pageRequest{limit: 1}, false},
		{"the largest limit", "limit=100", pageRequest{limit: 100}, false},
		{"a cursor", "cursor=" + encodeCursor(42), pageRequest{after: 42, limit: 50}, false},
		{"both", "limit=3&cursor=" + encodeCursor(9), pageRequest{after: 9, limit: 3}, false},
		{"a zero limit", "limit=0", pageRequest{}, true},
		{"a limit over 100", "limit=101", pageRequest{}, true},
		{"a negative limit", "limit=-1", pageRequest{}, true},
		{"a word for a limit", "limit=ten", pageRequest{}, true},
		{"an empty limit", "limit=", pageRequest{}, true},
		{"two limits", "limit=1&limit=2", pageRequest{}, true},
		{"an empty cursor", "cursor=", pageRequest{}, true},
		{"a made-up cursor", "cursor=!!!", pageRequest{}, true},
		{"a bare number", "cursor=42", pageRequest{}, true},
		{"a padded cursor", "cursor=NDI=", pageRequest{}, true},
		{"a cursor for zero", "cursor=" + encodeCursorText("0"), pageRequest{}, true},
		{"a cursor for a negative id", "cursor=" + encodeCursorText("-5"), pageRequest{}, true},
		{"a cursor with a leading zero", "cursor=" + encodeCursorText("042"), pageRequest{}, true},
		{"two cursors", "cursor=" + encodeCursor(1) + "&cursor=" + encodeCursor(2), pageRequest{}, true},
		{"a cursor after a semicolon", "cursor=" + encodeCursor(1) + ";", pageRequest{}, true},
		{"a bad escape in the cursor", "cursor=%zz", pageRequest{}, true},
		{"a limit before a semicolon", "limit=500;x=1", pageRequest{}, true},
		{"a bad escape elsewhere", "limit=5&q=%zz", pageRequest{}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/users?"+tt.query, nil)
			got, err := readPage(r)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("readPage = %+v, want a 400 problem", got)
				}
				if p, ok := errors.AsType[*problem](err); !ok || p.status != http.StatusBadRequest {
					t.Errorf("error = %v, want a 400 problem", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("readPage = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestNewPageLinksTheNextPageOnlyWhenThereIsOne(t *testing.T) {
	ids := func(n int) []int64 {
		rows := []int64{}
		for i := range n {
			rows = append(rows, int64(i+1))
		}
		return rows
	}
	id := func(n int64) int64 { return n }
	r := httptest.NewRequest(http.MethodGet, "/api/v1/users?limit=2&q=x", nil)
	p := pageRequest{limit: 2}

	tests := []struct {
		name      string
		rows      []int64
		wantItems int
		wantNext  string
	}{
		{"no rows", ids(0), 0, ""},
		{"fewer than the limit", ids(1), 1, ""},
		{"exactly the limit", ids(2), 2, ""},
		{"one past the limit", ids(3), 2, "/api/v1/users?cursor=" + encodeCursor(2) + "&limit=2&q=x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newPage(r, p, tt.rows, id)
			if len(got.Items) != tt.wantItems || got.Next != tt.wantNext {
				t.Errorf("newPage = %d items, next %q; want %d, %q", len(got.Items), got.Next, tt.wantItems, tt.wantNext)
			}
		})
	}
}

// encodeCursorText encodes text as a cursor would be, to make cursors
// encodeCursor never would.
func encodeCursorText(text string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(text))
}
