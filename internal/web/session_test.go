package web

import (
	"net/http"
	"strings"
	"testing"
)

func TestSessionCookieAttributes(t *testing.T) {
	s := newSite(t)
	code := s.setupCode(t)
	rec := s.do(t, http.MethodPost, "/setup", map[string][]string{"code": {code}, "username": {rootName}}, "")

	raw := rec.Header().Get("Set-Cookie")
	for _, want := range []string{sessionCookie + "=", "Path=/", "Max-Age=2592000", "HttpOnly", "Secure", "SameSite=Lax"} {
		if !strings.Contains(raw, want) {
			t.Errorf("Set-Cookie %q is missing %q", raw, want)
		}
	}
	if strings.Contains(raw, "Domain") || strings.Contains(raw, "Expires") {
		t.Errorf("Set-Cookie %q names a domain or an expiry", raw)
	}
}

func TestPagesNeedASession(t *testing.T) {
	s := newSite(t)
	s.setUp(t)
	tests := []struct {
		name      string
		token     string
		wantClear bool
	}{
		{name: "no cookie"},
		{name: "a cookie for no session", token: "made-up", wantClear: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, target := range []string{"/", "/account"} {
				rec := s.do(t, http.MethodGet, target, nil, tt.token)
				wantRedirect(t, rec, "/sign-in")
				c := sessionCookieIn(rec)
				if cleared := c != nil && c.MaxAge < 0; cleared != tt.wantClear {
					t.Errorf("GET %s cleared the cookie = %v, want %v", target, cleared, tt.wantClear)
				}
			}
		})
	}
}

func TestHomeRendersInTheLayout(t *testing.T) {
	s := newSite(t)
	_, token := s.setUp(t)

	rec := s.do(t, http.MethodGet, "/", nil, token)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `action="/sign-out"`) {
		t.Errorf("GET / = %d, want the home page with the sidebar", rec.Code)
	}
}
