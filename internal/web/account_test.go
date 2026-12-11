package web

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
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
	t.Parallel()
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
	t.Parallel()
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
			says: "your current key stops working. Your API tokens keep working.", action: "/account/key", confirm: "btn-primary",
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestReplacingTheKeyAfterThisSessionEndedSignsIn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, here := s.setUp(t)
	read := httptest.NewRequest(http.MethodGet, "/account", nil)
	read.AddCookie(session(here))
	who, ok, err := s.site.lookup(read)
	if err != nil || !ok {
		t.Fatalf("lookup = %v, %v", ok, err)
	}
	form := url.Values{"version": {strconv.FormatInt(who.user.Version, 10)}}
	req := httptest.NewRequest(http.MethodPost, "/account/key", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(session(here))
	// Another device ends this session after the request was let through.
	if err := s.sessions.End(t.Context(), s.actor(t), who.session.ID, who.user.ID); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	s.site.replaceKey(rec, req.WithContext(context.WithValue(req.Context(), currentUserKey{}, who)))

	wantRedirect(t, rec, "/sign-in")
	if c := sessionCookieIn(rec); c == nil || c.MaxAge >= 0 {
		t.Errorf("cookie %v was not cleared", c)
	}
	if keyCookieIn(rec) != nil {
		t.Error("a key waits for a session that has ended")
	}
}

func TestAFailedAccountPageLeavesTheRefusalWaiting(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, here := s.setUp(t)
	refused := s.do(t, http.MethodPost, "/account/tokens", url.Values{"label": {" "}, "scope": {"read"}, "expiry": {"30"}}, here)
	c := refusalCookieIn(refused)
	if c == nil {
		t.Fatal("no refusal cookie")
	}

	failed := s.serveFailing(t, s.site.account, "/account", here, c)
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("got %d, want 500", failed.Code)
	}
	if got := refusalCookieIn(failed); got != nil {
		t.Errorf("the failed page set the refusal cookie %v", got)
	}

	s.wantTokenRefused(t, refused, here, "A label is 1 to 64 characters")
}

func TestAccountChangesKeepTheTokensTablePage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	key, here := s.setUp(t)
	s.makeTokens(t, s.userOf(t, here), tablePageSize+5)
	other := s.signIn(t, rootName, key)

	body := s.do(t, http.MethodGet, "/account?tokens.page=2", nil, here).Body.String()
	field := `<input type="hidden" name="tokens.page" value="2">`
	for _, action := range []string{"/account/sessions/end-others", endPath(sessionID(t, s, other)), "/account/key"} {
		if !strings.Contains(body, `action="`+action+`">`+field) {
			t.Errorf("the form for %s does not send the tokens table's page", action)
		}
	}

	page := url.Values{"tokens.page": {"2"}}
	wantRedirect(t, s.do(t, http.MethodPost, endPath(sessionID(t, s, other)), page, here), "/account?tokens.page=2")
	s.signIn(t, rootName, key)
	wantRedirect(t, s.do(t, http.MethodPost, "/account/sessions/end-others", page, here), "/account?tokens.page=2")
	rec := s.postForKey(t, "/account/key", page, here)
	if !strings.Contains(rec.Body.String(), `<a href="/account?tokens.page=2" class="btn btn-primary btn-sm">Continue</a>`) {
		t.Error("Continue after a new key does not lead back to the tokens table's page")
	}
}

func TestTheReplaceKeyFormCarriesTheUsersVersion(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, here := s.setUp(t)
	version := s.userOf(t, here).Version

	body := s.do(t, http.MethodGet, "/account", nil, here).Body.String()

	want := `<input type="hidden" name="version" value="` + strconv.FormatInt(version, 10) + `">`
	form, _, _ := strings.Cut(body[strings.Index(body, `action="/account/key"`):], "</form>")
	if !strings.Contains(form, want) {
		t.Errorf("replace key form = %s, want %s", form, want)
	}
}

func TestAStaleReplaceKeyFormIsRefusedAndChangesNothing(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	oldKey, here := s.setUp(t)
	other := s.signIn(t, rootName, oldKey)
	stale := s.userOf(t, here).Version

	// Another change to the account lands after the page was read.
	rec := s.do(t, http.MethodPost, "/account/key", url.Values{}, other)
	keyIn(t, s.followToKey(t, rec, other))
	if s.userOf(t, other).Version == stale {
		t.Fatal("the version did not move")
	}
	before := s.userOf(t, other)

	rec = s.do(t, http.MethodPost, "/account/key", url.Values{"version": {strconv.FormatInt(stale, 10)}}, other)

	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account" || refusalCookieIn(rec) == nil {
		t.Fatalf("got %d to %q, want a refusal to /account", rec.Code, rec.Header().Get("Location"))
	}
	page := s.doWith(t, http.MethodGet, "/account", nil, session(other), refusalCookieIn(rec))
	if !inErrorToast(page.Body.String(), accountStale) {
		t.Errorf("the account page does not say %q in a toast", accountStale)
	}
	if got := s.userOf(t, other); got != before {
		t.Errorf("user = %+v, want it unchanged at %+v", got, before)
	}
}

func TestReplacingTheOwnKeyRecordsOneActionWithTheSessionsItEnds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// others is how many other live sessions the account has.
		others int
	}{
		{name: "with two other live sessions", others: 2},
		{name: "with no other session"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			key, here := s.setUp(t)
			var otherIDs []int64
			for range tt.others {
				other := s.signIn(t, rootName, key)
				_, sess, err := s.sessions.Lookup(t.Context(), other)
				if err != nil {
					t.Fatal(err)
				}
				otherIDs = append(otherIDs, sess.ID)
			}
			// One session that ended before is no effect of the change.
			gone := s.signIn(t, rootName, key)
			if _, sess, err := s.sessions.Lookup(t.Context(), gone); err != nil {
				t.Fatal(err)
			} else if err := s.sessions.End(t.Context(), s.actor(t), sess.ID, sess.UserID); err != nil {
				t.Fatal(err)
			}
			user, sess, err := s.sessions.Lookup(t.Context(), here)
			if err != nil {
				t.Fatal(err)
			}
			before := s.lastActionID(t)

			rec := s.postForKey(t, "/account/key", url.Values{}, here)

			if rec.Code != http.StatusOK {
				t.Fatalf("replace key = %d, want 200", rec.Code)
			}
			rows := s.auditRows(t)
			version := s.userOf(t, here).Version
			expected := auditRow{
				UserID:     user.ID,
				Via:        audit.ViaSession,
				SessionID:  sql.NullInt64{Int64: sess.ID, Valid: true},
				Address:    sql.NullString{String: "192.0.2.1", Valid: true},
				Action:     "user.replace_key",
				Resource:   "users",
				ResourceID: user.ID,
				Version:    sql.NullInt64{Int64: version, Valid: true},
			}
			if got := rows[len(rows)-1]; len(rows) != int(before)+1 || !reflect.DeepEqual(got, expected) {
				t.Errorf("audit rows = %+v, want one more row %+v", rows, expected)
			}
			effects, subjects := s.auditAfter(t, before)
			var expectedEffects []effectRow
			for _, id := range otherIDs {
				expectedEffects = append(expectedEffects, effectRow{"session.ended", "sessions", id})
			}
			slices.SortFunc(effects, func(x, y effectRow) int { return cmp.Compare(x.ResourceID, y.ResourceID) })
			if !slices.Equal(effects, expectedEffects) {
				t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
			}
			if len(subjects) != 0 {
				t.Errorf("subjects = %+v, want none", subjects)
			}
		})
	}
}

func TestAKeyReplacementThatIsRefusedRecordsNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		form func(version int64) url.Values
		// expected is the status of the answer.
		expected int
	}{
		{
			name:     "a version that no longer matches",
			form:     func(version int64) url.Values { return url.Values{"version": {strconv.FormatInt(version+1, 10)}} },
			expected: http.StatusSeeOther,
		},
		{
			name:     "a version that is not a number",
			form:     func(int64) url.Values { return url.Values{"version": {"x"}} },
			expected: http.StatusBadRequest,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			key, here := s.setUp(t)
			s.signIn(t, rootName, key)
			before := s.userTableCounts(t)

			rec := s.do(t, http.MethodPost, "/account/key", tt.form(s.userOf(t, here).Version), here)

			if rec.Code != tt.expected {
				t.Errorf("status = %d, want %d", rec.Code, tt.expected)
			}
			if got := s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}
