package web

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func tokenRevokePath(id int64) string {
	return "/account/tokens/" + strconv.FormatInt(id, 10) + "/revoke"
}

// tokenRow is the audit row of root acting on token id through their session.
func (a sessionAudit) tokenRow(action string, id int64) auditRow {
	row := a.row(action, id)
	row.Resource = "tokens"
	return row
}

func TestMakingATokenRecordsOneActionWithNoSecret(t *testing.T) {
	t.Parallel()
	a := newSessionAudit(t)
	before := len(a.s.auditRows(t))
	lastAction := a.s.lastActionID(t)

	rec := a.s.do(t, http.MethodPost, "/account/tokens",
		url.Values{"label": {"sync"}, "scope": {"read-write"}, "expiry": {"90"}}, a.root)

	wantRedirect(t, rec, "/token")
	page := a.s.doWith(t, http.MethodGet, "/token", nil, session(a.root), tokenCookieIn(rec))
	m := tokenValue.FindStringSubmatch(page.Body.String())
	if m == nil {
		t.Fatalf("no token on the page: %s", page.Body.String())
	}
	var id int64
	var hash []byte
	err := a.s.db.QueryRowContext(t.Context(), "SELECT id, hash FROM tokens").Scan(&id, &hash)
	if err != nil {
		t.Fatal(err)
	}
	expected := []auditRow{a.tokenRow("token.create", id)}
	if got := a.s.actionsAfter(t, before); !reflect.DeepEqual(got, expected) {
		t.Errorf("audit rows = %+v, want %+v", got, expected)
	}
	if effects, subjects := a.s.auditAfter(t, lastAction); len(effects) != 0 || len(subjects) != 0 {
		t.Errorf("effects %+v and subjects %+v, want none", effects, subjects)
	}
	a.s.wantNoSecrets(t, m[1], strings.TrimPrefix(m[1], "int_"), hex.EncodeToString(hash),
		strings.ToUpper(hex.EncodeToString(hash)), a.root)
}

func TestRevokingATokenRecordsOneAction(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// byRoot revokes one of the clerk's tokens from root's own session.
		byRoot bool
		// expected is the subject rows the revoke leaves: the owner, named
		// only when root revokes another user's token.
		expected func(ownerID int64) []subjectRow
	}{
		{name: "one of the actor's own tokens", expected: func(int64) []subjectRow { return nil }},
		{
			name: "another user's token by root", byRoot: true,
			expected: func(ownerID int64) []subjectRow {
				return []subjectRow{{UserID: ownerID, Note: "Token revoked by root"}}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newSessionAudit(t)
			clerkID, _ := a.s.addUser(t, a.root, "clerk")
			owner := a.user
			target := tokenRevokePath
			if tt.byRoot {
				clerk := a.s.storedUser(t, clerkID)
				owner = clerk
				target = func(id int64) string {
					return userPath(clerkID, "tokens/"+strconv.FormatInt(id, 10)+"/revoke")
				}
			}
			toks := a.s.makeTokens(t, owner, 2)
			before := len(a.s.auditRows(t))
			lastAction := a.s.lastActionID(t)

			rec := a.s.do(t, http.MethodPost, target(toks[1].ID), url.Values{}, a.root)

			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			expected := []auditRow{a.tokenRow("token.revoke", toks[1].ID)}
			if got := a.s.actionsAfter(t, before); !reflect.DeepEqual(got, expected) {
				t.Errorf("audit rows = %+v, want %+v", got, expected)
			}
			effects, subjects := a.s.auditAfter(t, lastAction)
			if len(effects) != 0 {
				t.Errorf("effects %+v, want none", effects)
			}
			if expected := tt.expected(owner.ID); !slices.Equal(subjects, expected) {
				t.Errorf("subjects %+v, want %+v", subjects, expected)
			}
		})
	}
}

func TestATokenRequestThatChangesNothingOrIsRefusedRecordsNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// send makes the request, given a token of root's already revoked and
		// one of the clerk's.
		send   func(t *testing.T, a sessionAudit, revoked, theirs int64) *httptest.ResponseRecorder
		status int
	}{
		{
			name: "revoking a token already revoked",
			send: func(t *testing.T, a sessionAudit, revoked, _ int64) *httptest.ResponseRecorder {
				return a.s.do(t, http.MethodPost, tokenRevokePath(revoked), url.Values{}, a.root)
			},
			status: http.StatusSeeOther,
		},
		{
			name: "revoking a token that is not the actor's",
			send: func(t *testing.T, a sessionAudit, _, theirs int64) *httptest.ResponseRecorder {
				return a.s.do(t, http.MethodPost, tokenRevokePath(theirs), url.Values{}, a.root)
			},
			status: http.StatusNotFound,
		},
		{
			name: "revoking a token that does not exist",
			send: func(t *testing.T, a sessionAudit, _, _ int64) *httptest.ResponseRecorder {
				return a.s.do(t, http.MethodPost, tokenRevokePath(9999), url.Values{}, a.root)
			},
			status: http.StatusNotFound,
		},
		{
			name: "making a token with no label",
			send: func(t *testing.T, a sessionAudit, _, _ int64) *httptest.ResponseRecorder {
				return a.s.do(t, http.MethodPost, "/account/tokens",
					url.Values{"label": {"  "}, "scope": {"read"}, "expiry": {"90"}}, a.root)
			},
			status: http.StatusSeeOther,
		},
		{
			name: "making a token with no expiry chosen",
			send: func(t *testing.T, a sessionAudit, _, _ int64) *httptest.ResponseRecorder {
				return a.s.do(t, http.MethodPost, "/account/tokens",
					url.Values{"label": {"sync"}, "scope": {"read"}}, a.root)
			},
			status: http.StatusSeeOther,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newSessionAudit(t)
			clerkID, _ := a.s.addUser(t, a.root, "clerk")
			mine := a.s.makeTokens(t, a.user, 1)[0].ID
			theirs := a.s.makeTokens(t, a.s.storedUser(t, clerkID), 1)[0].ID
			wantRedirect(t, a.s.do(t, http.MethodPost, tokenRevokePath(mine), url.Values{}, a.root), "/account")
			before := a.s.userTableCounts(t)

			rec := tt.send(t, a, mine, theirs)

			if rec.Code != tt.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.status)
			}
			if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestATokenActionWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// send makes the request, given a live token of root's.
		send func(t *testing.T, a sessionAudit, live int64) *httptest.ResponseRecorder
	}{
		{
			name: "make a token",
			send: func(t *testing.T, a sessionAudit, _ int64) *httptest.ResponseRecorder {
				return a.s.do(t, http.MethodPost, "/account/tokens",
					url.Values{"label": {"sync"}, "scope": {"read"}, "expiry": {"90"}}, a.root)
			},
		},
		{
			name: "revoke a token",
			send: func(t *testing.T, a sessionAudit, live int64) *httptest.ResponseRecorder {
				return a.s.do(t, http.MethodPost, tokenRevokePath(live), url.Values{}, a.root)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newSessionAudit(t)
			live := a.s.makeTokens(t, a.user, 1)[0].ID
			before := a.s.userTableCounts(t)
			const trigger = "CREATE TRIGGER test_refuses BEFORE INSERT ON action_audit" +
				" BEGIN SELECT RAISE(ABORT, 'refused'); END"
			if _, err := a.s.db.ExecContext(t.Context(), trigger); err != nil {
				t.Fatal(err)
			}

			rec := tt.send(t, a, live)

			if rec.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", rec.Code)
			}
			if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestRootRevokingATokenWhoseSubjectRowCannotBeWrittenLeavesTheTokenLive(t *testing.T) {
	t.Parallel()
	a := newSessionAudit(t)
	clerkID, _ := a.s.addUser(t, a.root, "clerk")
	live := a.s.makeTokens(t, a.s.storedUser(t, clerkID), 1)[0].ID
	before := a.s.userTableCounts(t)
	const trigger = "CREATE TRIGGER test_refuses BEFORE INSERT ON action_audit_subjects" +
		" BEGIN SELECT RAISE(ABORT, 'refused'); END"
	if _, err := a.s.db.ExecContext(t.Context(), trigger); err != nil {
		t.Fatal(err)
	}

	rec := a.s.do(t, http.MethodPost, userPath(clerkID, "tokens/"+strconv.FormatInt(live, 10)+"/revoke"),
		url.Values{}, a.root)

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
	if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
		t.Errorf("row counts = %v, want %v", got, before)
	}
}
