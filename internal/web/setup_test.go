package web

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
)

func TestEveryPageLeadsToSetupUntilRootExists(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	s := newSite(t)
	code := s.setupCode(t)

	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {strings.ToLower(code)}, "username": {rootName}, "currency": {"USD"}}, "")

	token := tokenIn(t, rec)
	page := s.followToKey(t, rec, token)
	key := keyIn(t, page)
	if !strings.Contains(page.Body.String(), `<a href="/" class="btn btn-primary btn-sm">Continue</a>`) {
		t.Error("the key page does not continue to /")
	}
	if !s.signedInWith(t, token) {
		t.Error("setup did not sign in")
	}
	wantKeyGone(t, s.doWith(t, http.MethodGet, "/key", nil, &http.Cookie{Name: sessionCookie, Value: token}, keyCookieIn(rec)))
	s.signIn(t, rootName, key)

	t.Run("the code stops working", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {"second"}, "currency": {"USD"}}, "")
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
		wantRedirect(t, again.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {"second"}, "currency": {"USD"}}, ""), "/")
		if n := countUsers(t, s); n != 1 {
			t.Errorf("%d users, want 1", n)
		}
	})
}

func TestAUsedSetupCodeIsRefusedByTheCodeCheck(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	code := s.setupCode(t)
	s.setUp(t)

	// Get past the shortcut that sends everyone home once setup is done,
	// as a request that passed it just before would be.
	s.site.setup.done.Store(false)
	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {"second"}, "currency": {"USD"}}, "")

	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "Wrong setup code.") {
		t.Errorf("got %d, want 401 for a wrong code", rec.Code)
	}
	if n := countUsers(t, s); n != 1 {
		t.Errorf("%d users, want 1", n)
	}
}

// gatedBody holds a request in its handler: the first read closes reached,
// then waits for release.
type gatedBody struct {
	io.Reader
	once             sync.Once
	reached, release chan struct{}
}

func (g *gatedBody) Read(p []byte) (int, error) {
	g.once.Do(func() {
		close(g.reached)
		<-g.release
	})
	return g.Reader.Read(p)
}

func TestSetupLosingTheRaceCreatesNothing(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	code := s.setupCode(t)
	form := url.Values{"code": {code}, "username": {"second"}, "currency": {"USD"}}
	body := &gatedBody{Reader: strings.NewReader(form.Encode()), reached: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(body.release) })
	defer release()
	req := httptest.NewRequest(http.MethodPost, "/setup", body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loser := httptest.NewRecorder()
	served := make(chan struct{})
	go func() {
		defer close(served)
		s.h.ServeHTTP(loser, req)
	}()

	// The loser is past the check for a finished setup, reading its form,
	// when the winner finishes; it then finds the code cleared.
	<-body.reached
	s.setUp(t)
	release()
	<-served

	wantRedirect(t, loser, "/")
	if sessionCookieIn(loser) != nil {
		t.Error("the loser was signed in")
	}
	if n := countUsers(t, s); n != 1 {
		t.Errorf("%d users, want 1", n)
	}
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
	t.Parallel()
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

			rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {tt.code(code)}, "username": {tt.username}, "currency": {"USD"}}, "")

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
	t.Parallel()
	s := newSite(t)
	code := s.setupCode(t)
	wrong := url.Values{"code": {"WRONGWRONGWRONGWRONG"}, "username": {rootName}, "currency": {"USD"}}
	for range 5 {
		if rec := s.do(t, http.MethodPost, "/setup", wrong, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("guess = %d, want 401", rec.Code)
		}
	}

	rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {rootName}, "currency": {"USD"}}, "")

	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("got %d with Retry-After %q, want 429 with one", rec.Code, rec.Header().Get("Retry-After"))
	}
	wantWaitSaid(t, rec)
	if countUsers(t, s) != 0 {
		t.Error("a throttled attempt created root")
	}
}

func TestSetupRecordsOneActionAtTheSessionItOpens(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		isTrusted bool
		header    string
		// expected is the address the throttle counts the request against.
		expected string
	}{
		{name: "a direct request", expected: "192.0.2.1"},
		{name: "a client behind a trusted proxy", isTrusted: true, header: "198.51.100.9", expected: "198.51.100.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			if tt.isTrusted {
				// httptest requests come from 192.0.2.1.
				s.site.trusted = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
				s.forwardedFor(tt.header)
			}

			_, token := s.setUp(t)

			user, sess, err := s.sessions.Lookup(t.Context(), token)
			if err != nil {
				t.Fatal(err)
			}
			expected := []auditRow{{
				UserID:     user.ID,
				Via:        audit.ViaSetup,
				SessionID:  sql.NullInt64{Int64: sess.ID, Valid: true},
				Address:    sql.NullString{String: tt.expected, Valid: true},
				Action:     "setup",
				Resource:   "users",
				ResourceID: user.ID,
				Version:    sql.NullInt64{Int64: 1, Valid: true},
			}}
			if got := s.auditRows(t); !reflect.DeepEqual(got, expected) {
				t.Errorf("audit rows = %+v, want %+v", got, expected)
			}
			effects, subjects := s.auditAfter(t, 0)
			if expectedEffects := []effectRow{{"currency.set", "currency", 1}}; !slices.Equal(effects, expectedEffects) {
				t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
			}
			if len(subjects) != 0 {
				t.Errorf("subjects = %+v, want none", subjects)
			}
		})
	}
}

func TestARefusedSetupRecordsNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		form func(code string) url.Values
		// isDone finishes a first setup before the request.
		isDone bool
		// isPastShortcut sends the request past the check for a finished
		// setup, as one already under way would be.
		isPastShortcut bool
	}{
		{name: "a wrong code", form: func(string) url.Values {
			return url.Values{"code": {"WRONGWRONGWRONGWRONG"}, "username": {"second"}, "currency": {"USD"}}
		}},
		{name: "a bad username", form: func(code string) url.Values {
			return url.Values{"code": {code}, "username": {"two words"}, "currency": {"USD"}}
		}},
		{name: "an unknown currency", form: func(code string) url.Values {
			return url.Values{"code": {code}, "username": {"second"}, "currency": {"ZZZ"}}
		}},
		{name: "a setup that is already done", isDone: true, form: func(code string) url.Values {
			return url.Values{"code": {code}, "username": {"second"}, "currency": {"USD"}}
		}},
		{name: "a used code", isDone: true, isPastShortcut: true, form: func(code string) url.Values {
			return url.Values{"code": {code}, "username": {"second"}, "currency": {"USD"}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			code := s.setupCode(t)
			if tt.isDone {
				s.setUp(t)
			}
			before := s.userTableCounts(t)
			before["currency"] = s.tableCount(t, "currency")
			if tt.isPastShortcut {
				s.site.setup.done.Store(false)
			}

			rec := s.do(t, http.MethodPost, "/setup", tt.form(code), "")

			if sessionCookieIn(rec) != nil {
				t.Error("a refused setup signed in")
			}
			got := s.userTableCounts(t)
			got["currency"] = s.tableCount(t, "currency")
			if !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestASetupWhoseAuditRowCannotBeWrittenLeavesNothingAndKeepsTheCode(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"action_audit", "system_audit"} {
		t.Run(table+" refusing rows", func(t *testing.T) {
			s := newSite(t)
			code := s.setupCode(t)
			if _, err := s.db.ExecContext(t.Context(), "CREATE TRIGGER test_refuses BEFORE INSERT ON "+table+
				" BEGIN SELECT RAISE(ABORT, 'refused'); END"); err != nil {
				t.Fatal(err)
			}

			rec := s.do(t, http.MethodPost, "/setup", url.Values{"code": {code}, "username": {rootName}, "currency": {"USD"}}, "")

			if rec.Code != http.StatusInternalServerError || sessionCookieIn(rec) != nil {
				t.Errorf("got %d with a session cookie %v, want 500 and none", rec.Code, sessionCookieIn(rec) != nil)
			}
			for _, name := range []string{"users", "sessions", "currency", "action_audit", "system_audit"} {
				if n := s.tableCount(t, name); n != 0 {
					t.Errorf("%d rows left in %s, want none", n, name)
				}
			}
			if s.site.setup.done.Load() {
				t.Error("a failed setup finished setup")
			}
		})
	}
}
