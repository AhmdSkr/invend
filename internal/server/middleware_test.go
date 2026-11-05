package server

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestChainMakesTheFirstListedMiddlewareTheOutermost(t *testing.T) {
	var calls []string
	named := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, name+" in")
				next.ServeHTTP(w, r)
				calls = append(calls, name+" out")
			})
		}
	}

	tests := []struct {
		name       string
		middleware []Middleware
		want       []string
	}{
		{
			name: "no middleware leaves the handler alone",
			want: []string{"handler"},
		},
		{
			name:       "one middleware wraps the handler",
			middleware: []Middleware{named("only")},
			want:       []string{"only in", "handler", "only out"},
		},
		{
			name:       "several middleware nest in the order listed",
			middleware: []Middleware{named("first"), named("second"), named("third")},
			want: []string{
				"first in", "second in", "third in",
				"handler",
				"third out", "second out", "first out",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls = nil
			handler := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				calls = append(calls, "handler")
			}), tt.middleware...)

			handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items", nil))

			if !slices.Equal(calls, tt.want) {
				t.Errorf("calls = %q, want %q", calls, tt.want)
			}
		})
	}
}
