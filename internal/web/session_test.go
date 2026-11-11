package web

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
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
	key, token := s.setUp(t)
	// Every route behind requireSession.
	routes := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/"},
		{http.MethodGet, "/account"},
		{http.MethodPost, "/sign-out"},
		{http.MethodPost, "/account/key"},
		{http.MethodPost, endPath(sessionID(t, s, token))},
		{http.MethodPost, "/account/sessions/end-others"},
	}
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
			for _, route := range routes {
				var form url.Values
				if route.method == http.MethodPost {
					form = url.Values{}
				}
				rec := s.do(t, route.method, route.target, form, tt.token)
				wantRedirect(t, rec, "/sign-in")
				c := sessionCookieIn(rec)
				if cleared := c != nil && c.MaxAge < 0; cleared != tt.wantClear {
					t.Errorf("%s %s cleared the cookie = %v, want %v", route.method, route.target, cleared, tt.wantClear)
				}
			}
		})
	}

	// None of the refused requests ended the session or replaced the key.
	if !s.signedInWith(t, token) {
		t.Error("the session ended")
	}
	s.signIn(t, rootName, key)
}

func TestUnreadableForwardedForIsLoggedWithoutTheHeader(t *testing.T) {
	d := openDB(t)
	var logs bytes.Buffer
	h, err := Routes(t.Context(), Options{
		Check:    d.Check,
		Users:    auth.NewUsers(d),
		Sessions: auth.NewSessions(d),
		// httptest requests come from 192.0.2.1.
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")},
		Logger:         slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	const header = "203.0.113.7, sent-by-a-client"
	form := url.Values{"code": {"WRONGWRONGWRONGWRONG"}, "username": {rootName}}
	req := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-For", header)

	h.ServeHTTP(httptest.NewRecorder(), req)

	want := `level=WARN msg="unreadable X-Forwarded-For from trusted proxy" proxy=192.0.2.1`
	if !strings.Contains(logs.String(), want) {
		t.Errorf("log %q is missing %q", logs.String(), want)
	}
	if strings.Contains(logs.String(), "sent-by-a-client") || strings.Contains(logs.String(), "203.0.113.7") {
		t.Errorf("log %q contains the header", logs.String())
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
