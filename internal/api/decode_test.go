package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/problem"
)

func TestDecodeJSON(t *testing.T) {
	type note struct {
		Text  string `json:"text"`
		Count int    `json:"count"`
	}
	big := `{"text":"` + strings.Repeat("x", 1<<20) + `"}`

	tests := []struct {
		name        string
		contentType string
		body        string
		want        int // 0 for success
	}{
		{"one object", "application/json", `{"text":"hi","count":2}`, 0},
		{"with a charset", "application/json; charset=utf-8", `{"text":"hi"}`, 0},
		{"media type in upper case", "Application/JSON", `{"text":"hi"}`, 0},
		{"trailing whitespace", "application/json", "{\"text\":\"hi\"}\n \t", 0},
		{"no content type", "", `{"text":"hi"}`, http.StatusUnsupportedMediaType},
		{"plain text", "text/plain", `{"text":"hi"}`, http.StatusUnsupportedMediaType},
		{"a form", "application/x-www-form-urlencoded", `text=hi`, http.StatusUnsupportedMediaType},
		{"a json suffix", "application/problem+json", `{"text":"hi"}`, http.StatusUnsupportedMediaType},
		{"an unreadable content type", "application/json; =", `{"text":"hi"}`, http.StatusUnsupportedMediaType},
		{"an unknown field", "application/json", `{"text":"hi","admin":true}`, http.StatusBadRequest},
		{"a second value", "application/json", `{"text":"hi"}{"text":"again"}`, http.StatusBadRequest},
		{"an empty second value", "application/json", `{"text":"hi"} {}`, http.StatusBadRequest},
		{"trailing garbage", "application/json", `{"text":"hi"} x`, http.StatusBadRequest},
		{"a stray brace", "application/json", `{"text":"hi"}}`, http.StatusBadRequest},
		{"invalid json", "application/json", `{"text":}`, http.StatusBadRequest},
		{"cut short", "application/json", `{"text":"hi"`, http.StatusBadRequest},
		{"empty", "application/json", ``, http.StatusBadRequest},
		{"the wrong type", "application/json", `{"count":"two"}`, http.StatusBadRequest},
		{"not an object", "application/json", `[1,2]`, http.StatusBadRequest},
		{"null", "application/json", `null`, http.StatusBadRequest},
		{"null after whitespace", "application/json", " \t\n null", http.StatusBadRequest},
		{"a string", "application/json", `"hi"`, http.StatusBadRequest},
		{"a number", "application/json", `2`, http.StatusBadRequest},
		{"true", "application/json", `true`, http.StatusBadRequest},
		{"leading whitespace", "application/json", " \t\n" + `{"text":"hi"}`, 0},
		{"too large", "application/json", big, http.StatusRequestEntityTooLarge},
		{"too large after a value", "application/json", `{"text":"hi"}` + strings.Repeat(" ", 1<<20), http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v1/x", strings.NewReader(tt.body))
			r.Body = http.MaxBytesReader(rec, r.Body, maxBodyBytes)
			if tt.contentType != "" {
				r.Header.Set("Content-Type", tt.contentType)
			}

			var got note
			err := decodeJSON(r, &got)
			if tt.want == 0 {
				if err != nil || got.Text != "hi" {
					t.Errorf("decodeJSON = %+v, %v; want text hi and no error", got, err)
				}
				return
			}
			p, ok := errors.AsType[*problem.Problem](err)
			if !ok {
				t.Fatalf("decodeJSON error = %v, want a problem", err)
			}
			if p.Status != tt.want {
				t.Errorf("status = %d, want %d (%s)", p.Status, tt.want, p.Detail)
			}
		})
	}
}
