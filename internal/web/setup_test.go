package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestEveryPageLeadsToSetupUntilRootExists(t *testing.T) {
	s := newSite(t)
	tests := []struct {
		name   string
		method string
		target string
		form   url.Values
	}{
		{name: "home", method: http.MethodGet, target: "/"},
		{name: "sign-in", method: http.MethodGet, target: "/sign-in"},
		{name: "a sign-in attempt", method: http.MethodPost, target: "/sign-in", form: url.Values{"username": {"a"}}},
		{name: "account", method: http.MethodGet, target: "/account"},
		{name: "an unknown page", method: http.MethodGet, target: "/nope"},
		{name: "a wrong method", method: http.MethodGet, target: "/sign-out"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantRedirect(t, s.do(t, tt.method, tt.target, tt.form, ""), "/setup")
		})
	}

	css, err := siteStatic.url("app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/health", "/setup", css} {
		if rec := s.do(t, http.MethodGet, target, nil, ""); rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", target, rec.Code)
		}
	}
}

func TestSetupCreatesRootOnceAndSignsIn(t *testing.T) {
	s := newSite(t)
	code := s.setupCode(t)

	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {strings.ToLower(code)}, "username": {rootName}}, "")

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /setup = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	key, token := keyIn(t, rec), tokenIn(t, rec)
	if !strings.Contains(rec.Body.String(), `href="/"`) {
		t.Error("the key page does not continue to /")
	}
	if !s.signedInWith(t, token) {
		t.Error("setup did not sign in")
	}
	s.signIn(t, rootName, key)

	t.Run("the code stops working", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {"second"}}, "")
		wantRedirect(t, rec, "/")
		if n := countUsers(t, s); n != 1 {
			t.Errorf("%d users, want 1", n)
		}
	})
	t.Run("the form is gone", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, "/setup", nil, ""), "/")
	})
	t.Run("a restart makes no code and allows no setup", func(t *testing.T) {
		again := siteOver(t, s.db)
		if setupCodeLine.MatchString(again.logs.String()) {
			t.Errorf("a code was logged with root present: %q", again.logs.String())
		}
		wantRedirect(t, again.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {"second"}}, ""), "/")
		if n := countUsers(t, s); n != 1 {
			t.Errorf("%d users, want 1", n)
		}
	})
}

func countUsers(t *testing.T, s *testSite) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM users").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSetupRefusesBadInput(t *testing.T) {
	tests := []struct {
		name       string
		code       func(right string) string
		username   string
		wantStatus int
	}{
		{name: "a wrong code", code: func(string) string { return "WRONGWRONGWRONGWRONG" }, username: rootName, wantStatus: http.StatusUnauthorized},
		{name: "no code", code: func(string) string { return "" }, username: rootName, wantStatus: http.StatusUnauthorized},
		{name: "a bad username", code: func(right string) string { return right }, username: "two words", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			code := s.setupCode(t)

			rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {tt.code(code)}, "username": {tt.username}}, "")

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if sessionCookieIn(rec) != nil || countUsers(t, s) != 0 {
				t.Error("a refused setup signed in or made an account")
			}
			// The right code still works afterwards.
			s.setUp(t)
		})
	}
}

func TestSetupCodeGuessesAreThrottled(t *testing.T) {
	s := newSite(t)
	code := s.setupCode(t)
	wrong := url.Values{"code": {"WRONGWRONGWRONGWRONG"}, "username": {rootName}}
	for range 5 {
		if rec := s.do(t, http.MethodPost, "/setup", wrong, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("guess = %d, want 401", rec.Code)
		}
	}

	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {rootName}}, "")

	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("got %d with Retry-After %q, want 429 with one", rec.Code, rec.Header().Get("Retry-After"))
	}
	if countUsers(t, s) != 0 {
		t.Error("a throttled attempt created root")
	}
}
