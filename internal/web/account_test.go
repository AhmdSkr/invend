package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func sessionID(t *testing.T, s *testSite, token string) int64 {
	t.Helper()
	_, sess, err := s.sessions.Lookup(t.Context(), token)
	if err != nil {
		t.Fatalf("look up session: %v", err)
	}
	return sess.ID
}

func endPath(id int64) string { return "/account/sessions/" + strconv.FormatInt(id, 10) + "/end" }

func TestAccountListsSessionsAndMarksThisOne(t *testing.T) {
	s := newSite(t)
	key, here := s.setUp(t)
	other := s.signIn(t, rootName, key)

	rec := s.do(t, http.MethodGet, "/account", nil, here)

	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /account = %d", rec.Code)
	}
	if n := strings.Count(body, "This device"); n != 1 {
		t.Errorf("%d sessions marked current, want 1", n)
	}
	if !strings.Contains(body, `action="`+endPath(sessionID(t, s, other))+`"`) {
		t.Error("the other session has no End button")
	}
	if strings.Contains(body, `action="`+endPath(sessionID(t, s, here))+`"`) {
		t.Error("this session has an End button")
	}
}

func TestEndingASession(t *testing.T) {
	s := newSite(t)
	key, here := s.setUp(t)

	t.Run("another one", func(t *testing.T) {
		other := s.signIn(t, rootName, key)
		wantRedirect(t, s.do(t, http.MethodPost, endPath(sessionID(t, s, other)), url.Values{}, here), "/account")
		if s.signedInWith(t, other) || !s.signedInWith(t, here) {
			t.Error("the wrong session ended")
		}
	})
	t.Run("one already ended", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, endPath(9999), url.Values{}, here), "/account")
	})
	t.Run("a malformed id", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/account/sessions/x/end", url.Values{}, here); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("this one signs out", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, endPath(sessionID(t, s, here)), url.Values{}, here)
		wantRedirect(t, rec, "/sign-in")
		if c := sessionCookieIn(rec); c == nil || c.MaxAge >= 0 {
			t.Errorf("cookie %v was not cleared", c)
		}
		if s.signedInWith(t, here) {
			t.Error("the session still works")
		}
	})
}

func TestEndingAllOtherSessions(t *testing.T) {
	s := newSite(t)
	key, here := s.setUp(t)
	others := []string{s.signIn(t, rootName, key), s.signIn(t, rootName, key)}

	wantRedirect(t, s.do(t, http.MethodPost, "/account/sessions/end-others", url.Values{}, here), "/account")

	if !s.signedInWith(t, here) {
		t.Error("this session ended")
	}
	for i, token := range others {
		if s.signedInWith(t, token) {
			t.Errorf("other session %d still works", i)
		}
	}
}

func TestReplacingTheKey(t *testing.T) {
	s := newSite(t)
	oldKey, here := s.setUp(t)
	other := s.signIn(t, rootName, oldKey)

	rec := s.do(t, http.MethodPost, "/account/key", url.Values{}, here)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /account/key = %d", rec.Code)
	}
	newKey := keyIn(t, rec)
	if newKey == oldKey || !strings.Contains(rec.Body.String(), `href="/account"`) {
		t.Error("no new key, or Continue does not lead back to the account")
	}
	if !s.signedInWith(t, here) || s.signedInWith(t, other) {
		t.Error("want this session kept and the other ended")
	}
	if rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {rootName}, "key": {oldKey}}, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("the old key got %d, want 401", rec.Code)
	}
	s.signIn(t, rootName, newKey)
}
