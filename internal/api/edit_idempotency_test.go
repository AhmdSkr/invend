package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sendKeyed is sendJSON with keys as the Idempotency-Key header values,
// none when keys is nil.
func (f *fixture) sendKeyed(method, target, secret, body, ifMatch string, keys []string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("If-Match", ifMatch)
	if keys != nil {
		r.Header["Idempotency-Key"] = keys
	}
	return f.serve(r)
}

// editKeys are the keys an edit or a void is sent with: the ones a create
// would take, and the ones it would refuse.
var editKeys = []struct {
	name string
	keys []string
}{
	{"a valid key", []string{"key-1"}},
	{"an empty key", []string{""}},
	{"a space", []string{"a b"}},
	{"a key of 65 characters", []string{strings.Repeat("k", 65)}},
	{"two keys", []string{"one", "two"}},
}

func TestPutTakesNoIdempotencyKey(t *testing.T) {
	routes := []struct {
		name string
		// start makes the document and returns its path and the two bodies
		// that each change it.
		start func(s shop) (path string, first, second string)
	}{
		{"a purchase", func(s shop) (string, string, string) {
			p := s.buy(s.a, 4, "11.00")
			return purchasePath(p.ID), oneLine(s.a, 4, "12.00"), oneLine(s.a, 4, "13.00")
		}},
		{"a sale", func(s shop) (string, string, string) {
			s.buy(s.a, 10, "10.00")
			sale := s.sell(s.a, 2, "20.00")
			return salePath(sale.ID), oneSaleLine(s.a, 3, "21.00"), oneSaleLine(s.a, 4, "22.00")
		}},
	}
	for _, route := range routes {
		for _, tt := range editKeys {
			t.Run(route.name+" with "+tt.name, func(t *testing.T) {
				s := newShop(t)
				path, first, second := route.start(s)

				one := s.sendKeyed(http.MethodPut, path, s.secret, first, `"1"`, tt.keys)
				if body := readJSON(t, one); body["version"] != 2.0 {
					t.Errorf("first version = %v, want 2", body["version"])
				}
				two := s.sendKeyed(http.MethodPut, path, s.secret, second, `"2"`, tt.keys)
				if body := readJSON(t, two); body["version"] != 3.0 {
					t.Errorf("second version = %v, want 3: both edits applied", body["version"])
				}
				for i, rec := range []*httptest.ResponseRecorder{one, two} {
					if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
						t.Errorf("edit %d: Idempotent-Replayed = %q, want none", i+1, got)
					}
				}
				if got := two.Header().Get("ETag"); got != `"3"` {
					t.Errorf("ETag = %q, want %q", got, `"3"`)
				}
				if got := readJSON(t, s.get(path, s.secret)); got["version"] != 3.0 {
					t.Errorf("stored version = %v, want 3", got["version"])
				}
			})
		}
	}
}

func TestVoidTakesNoIdempotencyKey(t *testing.T) {
	routes := []struct {
		name string
		// start makes the document and returns the path of its void route.
		start func(s shop) string
	}{
		{"a purchase", func(s shop) string { return purchasePath(s.buy(s.a, 3, "10.00").ID) + "/void" }},
		{"a sale", func(s shop) string {
			s.buy(s.a, 5, "10.00")
			return salePath(s.sell(s.a, 3, "20.00").ID) + "/void"
		}},
	}
	for _, route := range routes {
		for _, tt := range editKeys {
			t.Run(route.name+" with "+tt.name, func(t *testing.T) {
				s := newShop(t)
				target := route.start(s)

				one := s.sendKeyed(http.MethodPost, target, s.secret, "", `"1"`, tt.keys)
				if body := readJSON(t, one); body["version"] != 2.0 || body["voided_at"] == nil {
					t.Errorf("first answer = %v, want the voided document at version 2", body)
				}
				two := s.sendKeyed(http.MethodPost, target, s.secret, "", `"2"`, tt.keys)
				readProblem(t, two, http.StatusConflict)
				for i, rec := range []*httptest.ResponseRecorder{one, two} {
					if got := rec.Header().Get("Idempotent-Replayed"); got != "" {
						t.Errorf("void %d: Idempotent-Replayed = %q, want none", i+1, got)
					}
				}
			})
		}
	}
}
