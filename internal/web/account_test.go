package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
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

// Each change on the account page takes two steps: its button opens a modal
// dialog, and only the Confirm there posts, to the same route as before.
func TestAccountChangesAreConfirmedInADialog(t *testing.T) {
	body := renderPage(t, accountPage{viewer: viewer{Username: rootName}, Sessions: []sessionRow{
		{ID: 1, Device: "Chrome on Windows", Started: signedIn, LastUsed: signedIn, Current: true},
		{ID: 42, Device: "Firefox on Linux", Started: signedIn, LastUsed: signedIn.Add(2 * time.Hour)},
		{ID: 43, Device: "Firefox on Linux", Started: signedIn.Add(24 * time.Hour), LastUsed: signedIn.Add(25 * time.Hour)},
	}}).Body.String()
	// Two sessions on the same kind of device are told apart by when each
	// started and was last used.
	endOne := `Firefox on Linux, started <time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time>` +
		` and last used <time datetime="2026-03-01T11:30:00Z">1 Mar 2026, 11:30 UTC</time>, will be signed out.`
	endAnother := `Firefox on Linux, started <time datetime="2026-03-02T09:30:00Z">2 Mar 2026, 09:30 UTC</time>` +
		` and last used <time datetime="2026-03-02T10:30:00Z">2 Mar 2026, 10:30 UTC</time>, will be signed out.`

	tests := []struct {
		name   string
		dialog confirmDialog
	}{
		{name: "end all other sessions", dialog: confirmDialog{
			id: "confirm-end-others", trigger: "End all other sessions", title: "End all other sessions",
			says: "Every device but this one", action: "/account/sessions/end-others", confirm: "btn-error",
		}},
		{name: "end one session", dialog: confirmDialog{
			id: "confirm-end-42", trigger: "End", title: "End session",
			says: endOne, action: endPath(42), confirm: "btn-error",
		}},
		{name: "end another session", dialog: confirmDialog{
			id: "confirm-end-43", trigger: "End", title: "End session",
			says: endAnother, action: endPath(43), confirm: "btn-error",
		}},
		{name: "replace the key", dialog: confirmDialog{
			id: "confirm-replace-key", trigger: "Replace key", title: "Replace your key",
			says: "your current key stops working", action: "/account/key", confirm: "btn-primary",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantConfirmDialog(t, body, tt.dialog)
		})
	}
	// The new token form is the one account form posted without a dialog.
	if n := strings.Count(body, `<form method="post" action="/account`) - 1; n != len(tests) {
		t.Errorf("%d account forms besides the new token form, want only the %d confirmed ones", n, len(tests))
	}
	if strings.Contains(body, "<details") {
		t.Error("the account page still has a dropdown")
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

	rec := s.postForKey(t, "/account/key", url.Values{}, here)

	newKey := keyIn(t, rec)
	body := rec.Body.String()
	if newKey == oldKey || !strings.Contains(body, `<a href="/account" class="btn btn-primary btn-sm">Continue</a>`) {
		t.Error("no new key, or Continue does not lead back to the account")
	}
	if !strings.Contains(body, "Your new access key") || strings.Contains(body, "Give it to") {
		t.Error("the key page does not speak of the key as the user's own")
	}
	if !s.signedInWith(t, here) || s.signedInWith(t, other) {
		t.Error("want this session kept and the other ended")
	}
	if rec := s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {rootName}, "key": {oldKey}}, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("the old key got %d, want 401", rec.Code)
	}
	s.signIn(t, rootName, newKey)
}
