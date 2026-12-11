package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
)

func TestSignInWithTheKeyStartsANewSession(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	key, first := s.setUp(t)

	rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {strings.ToUpper(rootName)}, "key": {key}}, "")

	wantRedirect(t, rec, "/")
	token := tokenIn(t, rec)
	if token == first {
		t.Error("signing in reused a token")
	}
	if !s.signedInWith(t, token) {
		t.Error("the new session does not work")
	}
	_, sess, err := s.sessions.Lookup(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	if sess.Device != "Firefox on Linux" {
		t.Errorf("device = %q, want Firefox on Linux", sess.Device)
	}
}

func TestSignInIgnoresSpaceAroundTheUsername(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	key, _ := s.setUp(t)
	s.signIn(t, " \t"+rootName+" ", key)
}

func TestSignInFailuresAllLookTheSame(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	key, root := s.setUp(t)
	goneID, goneKey := s.addUser(t, root, "xyzzy")
	wantRedirect(t, s.do(t, http.MethodPost, userPath(goneID, "deactivate"), url.Values{}, root), "/users")
	_, apiToken, err := s.tokens.Create(
		t.Context(),
		s.actor(t),
		s.userOf(t, root),
		"ci",
		auth.ScopeReadWrite,
		auth.ExpiryNone,
	)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		username string
		key      string
	}{
		{name: "a wrong key", username: rootName, key: "inu_" + strings.Repeat("0", 64)},
		{name: "a wrong username", username: "nobody", key: key},
		{name: "a deactivated user's right key", username: "xyzzy", key: goneKey},
		{name: "the owner's API token as the key", username: rootName, key: apiToken},
	}
	var bodies []string
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {tt.username}, "key": {tt.key}}, "")
			if rec.Code != http.StatusUnauthorized || sessionCookieIn(rec) != nil {
				t.Errorf("got %d, cookie %v; want 401 and no session", rec.Code, sessionCookieIn(rec))
			}
			// The username typed is kept in the form; nothing else may differ.
			bodies = append(bodies, strings.ReplaceAll(rec.Body.String(), tt.username, ""))
		})
	}
	for i := 1; i < len(bodies); i++ {
		if bodies[i] != bodies[0] {
			t.Errorf("failures differ:\n%s\n---\n%s", bodies[0], bodies[i])
		}
	}
}

func TestAKeyTypedAsTheUsernameIsNeverLoggedOrEchoed(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	key, _ := s.setUp(t)
	for range 5 {
		rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {key}, "key": {key}}, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt = %d, want 401", rec.Code)
		}
		if strings.Contains(rec.Body.String(), key) {
			t.Fatal("the key typed as the username was sent back in the page")
		}
	}

	logs := s.logs.String()
	// The attempts reached a limit, so the throttle did log, under the
	// placeholder rather than what was typed.
	if !strings.Contains(logs, `account="`+invalidUsernameAccount+`"`) {
		t.Errorf("no limit logged for the placeholder account in %q", logs)
	}
	if strings.Contains(logs, key) {
		t.Errorf("the key is in the log %q", logs)
	}
}

func TestRepeatedSignInFailuresAreAnswered429(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	key, _ := s.setUp(t)
	wrong := url.Values{"username": {rootName}, "key": {"wrong"}}
	for range 5 {
		if rec := s.do(t, http.MethodPost, "/sign-in", wrong, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt = %d, want 401", rec.Code)
		}
	}

	// Even the right key waits: the throttle is checked before the key.
	rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {rootName}, "key": {key}}, "")

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	wantWaitSaid(t, rec)
	if sessionCookieIn(rec) != nil {
		t.Error("the refusal signed in")
	}
}

func TestSignedInVisitorsSkipTheSignInPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, token := s.setUp(t)

	wantRedirect(t, s.do(t, http.MethodGet, "/sign-in", nil, token), "/")
	if rec := s.do(t, http.MethodGet, "/sign-in", nil, ""); rec.Code != http.StatusOK {
		t.Errorf("signed out GET /sign-in = %d, want 200", rec.Code)
	}
}

func TestSignOutEndsTheSessionOnTheServer(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, token := s.setUp(t)

	rec := s.do(t, http.MethodPost, "/sign-out", url.Values{}, token)

	wantRedirect(t, rec, "/sign-in")
	if c := sessionCookieIn(rec); c == nil || c.MaxAge >= 0 {
		t.Errorf("cookie %v was not cleared", c)
	}
	if s.signedInWith(t, token) {
		t.Error("the old cookie still works")
	}
}
