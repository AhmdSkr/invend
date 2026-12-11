package web

import (
	"database/sql"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
)

func sessionPath(id int64, action string) string {
	return "/account/sessions/" + strconv.FormatInt(id, 10) + "/" + action
}

// signInAgain signs root in at another device and returns that session's ID.
func (a sessionAudit) signInAgain(t *testing.T) int64 {
	t.Helper()
	_, sess, err := a.s.sessions.Lookup(t.Context(), a.s.signIn(t, rootName, a.key))
	if err != nil {
		t.Fatal(err)
	}
	return sess.ID
}

func (a sessionAudit) row(action string, resourceID int64) auditRow {
	return auditRow{
		UserID:     a.user.ID,
		Via:        audit.ViaSession,
		SessionID:  sql.NullInt64{Int64: a.sess.ID, Valid: true},
		Address:    sql.NullString{String: "192.0.2.1", Valid: true},
		Action:     action,
		Resource:   "sessions",
		ResourceID: resourceID,
	}
}

func TestEndingSessionsRecordsOneAction(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// others is how many other sessions root has.
		others int
		// target is the path posted to, given root's current session and the
		// others.
		target     func(a sessionAudit, others []int64) string
		action     string
		resourceID func(a sessionAudit, others []int64) int64
		// ended is the sessions the effects name, given the other sessions.
		ended func(others []int64) []int64
	}{
		{
			name:       "ending another session",
			others:     2,
			target:     func(_ sessionAudit, others []int64) string { return sessionPath(others[0], "end") },
			action:     "session.end",
			resourceID: func(_ sessionAudit, others []int64) int64 { return others[0] },
		},
		{
			name:       "ending the current session",
			others:     1,
			target:     func(a sessionAudit, _ []int64) string { return sessionPath(a.sess.ID, "end") },
			action:     "session.end",
			resourceID: func(a sessionAudit, _ []int64) int64 { return a.sess.ID },
		},
		{
			name:       "ending all other sessions",
			others:     2,
			target:     func(_ sessionAudit, _ []int64) string { return "/account/sessions/end-others" },
			action:     "session.end_others",
			resourceID: func(a sessionAudit, _ []int64) int64 { return a.sess.ID },
			ended:      func(others []int64) []int64 { return others },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newSessionAudit(t)
			var others []int64
			for range tt.others {
				others = append(others, a.signInAgain(t))
			}
			target := tt.target(a, others)
			before := len(a.s.auditRows(t))
			lastAction := a.s.lastActionID(t)

			rec := a.s.do(t, http.MethodPost, target, url.Values{}, a.root)

			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			expected := a.row(tt.action, tt.resourceID(a, others))
			if got := a.s.actionsAfter(t, before); !reflect.DeepEqual(got, []auditRow{expected}) {
				t.Errorf("audit rows = %+v, want %+v", got, expected)
			}
			effects, _ := a.s.auditAfter(t, lastAction)
			var expectedEffects []effectRow
			if tt.ended != nil {
				for _, id := range tt.ended(others) {
					expectedEffects = append(expectedEffects, effectRow{"session.ended", "sessions", id})
				}
			}
			if !reflect.DeepEqual(effects, expectedEffects) {
				t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
			}
		})
	}
}

func TestEndingSessionsThatChangeNothingOrAreRefusedRecordsNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// send makes the request, given the ID of an ended session.
		send   func(t *testing.T, a sessionAudit, gone int64) *http.Response
		status int
	}{
		{
			name: "a session already gone",
			send: func(t *testing.T, a sessionAudit, gone int64) *http.Response {
				return a.s.do(t, http.MethodPost, sessionPath(gone, "end"), url.Values{}, a.root).Result()
			},
			status: http.StatusSeeOther,
		},
		{
			name: "a session that never existed",
			send: func(t *testing.T, a sessionAudit, _ int64) *http.Response {
				return a.s.do(t, http.MethodPost, sessionPath(9999, "end"), url.Values{}, a.root).Result()
			},
			status: http.StatusSeeOther,
		},
		{
			name: "a session id that is not a number",
			send: func(t *testing.T, a sessionAudit, _ int64) *http.Response {
				return a.s.do(t, http.MethodPost, "/account/sessions/x/end", url.Values{}, a.root).Result()
			},
			status: http.StatusNotFound,
		},
		{
			name: "ending the other sessions when there are none",
			send: func(t *testing.T, a sessionAudit, _ int64) *http.Response {
				return a.s.do(t, http.MethodPost, "/account/sessions/end-others", url.Values{}, a.root).Result()
			},
			status: http.StatusSeeOther,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newSessionAudit(t)
			gone := a.signInAgain(t)
			wantRedirect(t, a.s.do(t, http.MethodPost, sessionPath(gone, "end"), url.Values{}, a.root), "/account")
			before := a.s.userTableCounts(t)

			res := tt.send(t, a, gone)

			if res.StatusCode != tt.status {
				t.Errorf("status = %d, want %d", res.StatusCode, tt.status)
			}
			if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestSessionActionsWhoseAuditRowCannotBeWrittenLeaveNothingBehind(t *testing.T) {
	t.Parallel()
	const endOthers = "/account/sessions/end-others"
	tests := []struct {
		name  string
		table string
		// target is the path posted to, given the ID of another session.
		target func(other int64) string
	}{
		{"sign in", "action_audit", func(int64) string { return "/sign-in" }},
		{"sign out", "action_audit", func(int64) string { return "/sign-out" }},
		{"end another session", "action_audit", func(other int64) string { return sessionPath(other, "end") }},
		{"end other sessions with the action refused", "action_audit", func(int64) string { return endOthers }},
		{"end other sessions with the effects refused", "system_audit", func(int64) string { return endOthers }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newSessionAudit(t)
			other := a.signInAgain(t)
			before := a.s.userTableCounts(t)
			if _, err := a.s.db.ExecContext(t.Context(), "CREATE TRIGGER test_refuses BEFORE INSERT ON "+tt.table+
				" BEGIN SELECT RAISE(ABORT, 'refused'); END"); err != nil {
				t.Fatal(err)
			}
			form := url.Values{}
			token := a.root
			if tt.target(other) == "/sign-in" {
				form, token = url.Values{"username": {rootName}, "key": {a.key}}, ""
			}

			rec := a.s.do(t, http.MethodPost, tt.target(other), form, token)

			if rec.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", rec.Code)
			}
			if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestReplacingTheKeyWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"action_audit", "system_audit"} {
		t.Run(table+" refusing rows", func(t *testing.T) {
			a := newSessionAudit(t)
			a.signInAgain(t)
			before := a.s.userTableCounts(t)
			root := a.s.storedUser(t, a.user.ID)
			if _, err := a.s.db.ExecContext(t.Context(), "CREATE TRIGGER test_refuses BEFORE INSERT ON "+table+
				" BEGIN SELECT RAISE(ABORT, 'refused'); END"); err != nil {
				t.Fatal(err)
			}

			rec := a.s.do(t, http.MethodPost, "/account/key", url.Values{}, a.root)

			if rec.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", rec.Code)
			}
			if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
			if got := a.s.storedUser(t, a.user.ID); got != root {
				t.Errorf("root = %+v, want %+v", got, root)
			}
		})
	}
}
