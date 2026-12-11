package web

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

func TestSessionCookieAttributes(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	code := s.setupCode(t)
	rec := s.do(t, http.MethodPost, "/setup", map[string][]string{"code": {code}, "username": {rootName}, "currency": {"USD"}}, "")

	tests := []struct {
		name   string
		maxAge string
	}{
		{name: sessionCookie, maxAge: "Max-Age=2592000"},
		{name: keyCookie, maxAge: "Max-Age=300"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var raw string
			for _, line := range rec.Header().Values("Set-Cookie") {
				if strings.HasPrefix(line, tt.name+"=") {
					raw = line
				}
			}
			for _, want := range []string{tt.name + "=", "Path=/", tt.maxAge, "HttpOnly", "Secure", "SameSite=Lax"} {
				if !strings.Contains(raw, want) {
					t.Errorf("Set-Cookie %q is missing %q", raw, want)
				}
			}
			if strings.Contains(raw, "Domain") || strings.Contains(raw, "Expires") {
				t.Errorf("Set-Cookie %q names a domain or an expiry", raw)
			}
		})
	}
}

func TestPagesNeedASession(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	key, token := s.setUp(t)
	// Every route behind requireSession.
	routes := []struct {
		method string
		target string
	}{
		{http.MethodGet, "/"},
		{http.MethodGet, "/key"},
		{http.MethodGet, "/account"},
		{http.MethodPost, "/sign-out"},
		{http.MethodPost, "/account/key"},
		{http.MethodPost, endPath(sessionID(t, s, token))},
		{http.MethodPost, "/account/sessions/end-others"},
		{http.MethodGet, "/users"},
		{http.MethodPost, "/users"},
		{http.MethodPost, "/users/1/key"},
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
	t.Parallel()
	d := openDB(t)
	var logs bytes.Buffer
	h, err := Routes(t.Context(), Options{
		Check:    d.Check,
		Users:    auth.NewUsers(d),
		Sessions: auth.NewSessions(d),
		Currency: catalog.NewCurrency(d),
		// httptest requests come from 192.0.2.1.
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")},
		Logger:         slog.New(slog.NewTextHandler(&logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	const header = "203.0.113.7, sent-by-a-client"
	form := url.Values{"code": {"WRONGWRONGWRONGWRONG"}, "username": {rootName}, "currency": {"USD"}}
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
	t.Parallel()
	s := newSite(t)
	_, token := s.setUp(t)

	rec := s.do(t, http.MethodGet, "/", nil, token)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `action="/sign-out"`) {
		t.Errorf("GET / = %d, want the home page with the sidebar", rec.Code)
	}
}

// doHTMX sends one request as htmx would, or as the browser itself would
// when htmx is false. token is a session.
func (s *testSite) doHTMX(t *testing.T, method, target, token string, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, body)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", "table-users")
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// wantHXRedirect checks an answer telling htmx to load to in full: 200, no
// body to swap, and nothing a cache may keep.
func wantHXRedirect(t *testing.T, rec *httptest.ResponseRecorder, to string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("HX-Redirect"); got != to {
		t.Errorf("HX-Redirect = %q, want %q", got, to)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("body = %q, want none", rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Location"); got != "" {
		t.Errorf("Location = %q, want none", got)
	}
}

func TestSignedOutHTMXIsSentToSignIn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	tests := []struct {
		name      string
		method    string
		token     string
		wantClear bool
	}{
		{name: "a GET with no cookie", method: http.MethodGet},
		{name: "a GET with a cookie for no session", method: http.MethodGet, token: "made-up", wantClear: true},
		{name: "a POST with a cookie for no session", method: http.MethodPost, token: "made-up", wantClear: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := "/account"
			if tt.method == http.MethodPost {
				target = "/account/key"
			}
			rec := s.doHTMX(t, tt.method, target, tt.token, true)

			wantHXRedirect(t, rec, "/sign-in")
			c := sessionCookieIn(rec)
			if cleared := c != nil && c.MaxAge < 0; cleared != tt.wantClear {
				t.Errorf("cleared the cookie = %v, want %v", cleared, tt.wantClear)
			}
		})
	}
}

func TestHTMXGetOfAnErrorLoadsTheWholePage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, token := s.setUp(t)
	tests := []struct {
		name   string
		target string
		token  string
		want   string
	}{
		{name: "signed in", target: "/no/such/page?fruit.page=2&q=a%26b", token: token, want: "/no/such/page?fruit.page=2&q=a%26b"},
		{name: "signed out", target: "/no/such/page", want: "/no/such/page"},
		{name: "a path naming another host", target: "//evil.example/x", token: token, want: "/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantHXRedirect(t, s.doHTMX(t, http.MethodGet, tt.target, tt.token, true), tt.want)
		})
	}
}

// Requests htmx did not send, and htmx requests other than GET, still get the
// redirect or error page they always did.
func TestRequestsOutsideTheHTMXRulesAreUnchanged(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, token := s.setUp(t)
	tests := []struct {
		name       string
		method     string
		target     string
		token      string
		htmx       bool
		wantStatus int
		wantIn     string // in the body, or the Location of a redirect
	}{
		{name: "signed out", method: http.MethodGet, target: "/account", wantStatus: http.StatusSeeOther, wantIn: "/sign-in"},
		{name: "an unknown page", method: http.MethodGet, target: "/no/such/page", token: token, wantStatus: http.StatusNotFound, wantIn: "Page not found"},
		{name: "an htmx POST to an unknown page", method: http.MethodPost, target: "/no/such/page", token: token, htmx: true, wantStatus: http.StatusNotFound, wantIn: "Page not found"},
		{name: "a signed-in htmx page", method: http.MethodGet, target: "/account", token: token, htmx: true, wantStatus: http.StatusOK, wantIn: "<html"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.doHTMX(t, tt.method, tt.target, tt.token, tt.htmx)

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := rec.Header().Get("HX-Redirect"); got != "" {
				t.Errorf("HX-Redirect = %q, want none", got)
			}
			if got := rec.Body.String() + rec.Header().Get("Location"); !strings.Contains(got, tt.wantIn) {
				t.Errorf("answer is missing %q", tt.wantIn)
			}
		})
	}
}

// A throttled form says how long to wait, from the same seconds as
// Retry-After, rounded up to whole minutes from a minute on.
func TestTooManyAttemptsSaysHowLongToWait(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		wait     time.Duration
		expected string
	}{
		{name: "under a second", wait: 200 * time.Millisecond, expected: "Try again in 1 second."},
		{name: "seconds round up", wait: 29*time.Second + time.Millisecond, expected: "Try again in 30 seconds."},
		{name: "just under a minute", wait: 59 * time.Second, expected: "Try again in 59 seconds."},
		{name: "one minute", wait: time.Minute, expected: "Try again in 1 minute."},
		{name: "minutes round up", wait: 61 * time.Second, expected: "Try again in 2 minutes."},
		{name: "the longest pause", wait: 15 * time.Minute, expected: "Try again in 15 minutes."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			got := tooManyAttemptsFor(setRetryAfter(rec, tt.wait))
			if want := "Too many attempts. " + tt.expected; got != want {
				t.Errorf("message = %q, want %q (Retry-After %s)", got, want, rec.Header().Get("Retry-After"))
			}
		})
	}
}

// wantWaitSaid checks a 429 form page says, inline, the wait its Retry-After
// header gives.
func wantWaitSaid(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	secs, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || secs < 1 {
		t.Fatalf("Retry-After = %q, want whole seconds", rec.Header().Get("Retry-After"))
	}
	want := `<div role="alert" class="alert alert-error mb-2"><span>` + tooManyAttemptsFor(secs) + `</span></div>`
	if !strings.Contains(rec.Body.String(), want) {
		t.Errorf("the page does not say %q in its card", tooManyAttemptsFor(secs))
	}
}
