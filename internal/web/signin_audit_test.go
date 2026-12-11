package web

import (
	"database/sql"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
)

// sessionAudit is a site with root set up and signed in at one session.
type sessionAudit struct {
	s    *testSite
	key  string
	root string
	user auth.User
	sess auth.Session
}

func newSessionAudit(t *testing.T) sessionAudit {
	t.Helper()
	s := newSite(t)
	key, root := s.setUp(t)
	user, sess, err := s.sessions.Lookup(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	return sessionAudit{s: s, key: key, root: root, user: user, sess: sess}
}

// actionsAfter is the action rows after the first n.
func (s *testSite) actionsAfter(t *testing.T, n int) []auditRow {
	t.Helper()
	rows := s.auditRows(t)
	if n > len(rows) {
		t.Fatalf("%d audit rows, want at least %d", len(rows), n)
	}
	return rows[n:]
}

// wantNoSecrets fails if any text the audit holds contains one of secrets.
func (s *testSite) wantNoSecrets(t *testing.T, secrets ...string) {
	t.Helper()
	var dump string
	err := s.db.QueryRowContext(t.Context(), `SELECT
		coalesce((SELECT group_concat(via || '|' || user_id || '|' || coalesce(session_id, '') || '|' ||
			coalesce(token_id, '') || '|' || coalesce(token_label, '') || '|' || coalesce(address, '') || '|' ||
			action || '|' || resource || '|' || resource_id, ';') FROM action_audit), '') ||
		coalesce((SELECT group_concat(effect || '|' || resource || '|' || resource_id, ';') FROM system_audit), '') ||
		coalesce((SELECT group_concat(note, ';') FROM action_audit_subjects), '')`).Scan(&dump)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(dump, secret) {
			t.Errorf("the audit holds a secret: %q", dump)
		}
	}
}

func TestSigningInRecordsOneActionUnderTheNewSession(t *testing.T) {
	t.Parallel()
	a := newSessionAudit(t)
	before := len(a.s.auditRows(t))
	effectsBefore := a.s.tableCount(t, "system_audit")

	rec := a.s.do(t, http.MethodPost, "/sign-in", url.Values{"username": {rootName}, "key": {a.key}}, "")

	wantRedirect(t, rec, "/")
	token := tokenIn(t, rec)
	_, sess, err := a.s.sessions.Lookup(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	expected := auditRow{
		UserID:     a.user.ID,
		Via:        audit.ViaSession,
		SessionID:  sql.NullInt64{Int64: sess.ID, Valid: true},
		Address:    sql.NullString{String: "192.0.2.1", Valid: true},
		Action:     "session.sign_in",
		Resource:   "sessions",
		ResourceID: sess.ID,
	}
	if got := a.s.actionsAfter(t, before); !reflect.DeepEqual(got, []auditRow{expected}) {
		t.Errorf("audit rows = %+v, want %+v", got, expected)
	}
	if got := a.s.tableCount(t, "system_audit"); got != effectsBefore {
		t.Errorf("%d effects, want %d", got, effectsBefore)
	}
	a.s.wantNoSecrets(t, a.key, token, a.root)
}

func TestSigningOutRecordsOneAction(t *testing.T) {
	t.Parallel()
	a := newSessionAudit(t)
	before := len(a.s.auditRows(t))

	rec := a.s.do(t, http.MethodPost, "/sign-out", url.Values{}, a.root)

	wantRedirect(t, rec, "/sign-in")
	expected := auditRow{
		UserID:     a.user.ID,
		Via:        audit.ViaSession,
		SessionID:  sql.NullInt64{Int64: a.sess.ID, Valid: true},
		Address:    sql.NullString{String: "192.0.2.1", Valid: true},
		Action:     "session.sign_out",
		Resource:   "sessions",
		ResourceID: a.sess.ID,
	}
	if got := a.s.actionsAfter(t, before); !reflect.DeepEqual(got, []auditRow{expected}) {
		t.Errorf("audit rows = %+v, want %+v", got, expected)
	}
}

func TestARefusedSignInRecordsNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare returns the form to send.
		prepare func(t *testing.T, a sessionAudit) url.Values
		status  int
	}{
		{
			name: "a wrong key",
			prepare: func(t *testing.T, a sessionAudit) url.Values {
				return url.Values{"username": {rootName}, "key": {"inu_" + strings.Repeat("0", 64)}}
			},
			status: http.StatusUnauthorized,
		},
		{
			name: "an unknown user",
			prepare: func(t *testing.T, a sessionAudit) url.Values {
				return url.Values{"username": {"nobody"}, "key": {a.key}}
			},
			status: http.StatusUnauthorized,
		},
		{
			name: "a username no account could have",
			prepare: func(t *testing.T, a sessionAudit) url.Values {
				return url.Values{"username": {a.key}, "key": {a.key}}
			},
			status: http.StatusUnauthorized,
		},
		{
			name: "a deactivated user with the right key",
			prepare: func(t *testing.T, a sessionAudit) url.Values {
				id, key := a.s.addUser(t, a.root, "clerk")
				wantRedirect(t, a.s.do(t, http.MethodPost, userPath(id, "deactivate"), url.Values{}, a.root), "/users")
				return url.Values{"username": {"clerk"}, "key": {key}}
			},
			status: http.StatusUnauthorized,
		},
		{
			name: "a throttled attempt with the right key",
			prepare: func(t *testing.T, a sessionAudit) url.Values {
				wrong := url.Values{"username": {rootName}, "key": {"wrong"}}
				for range 5 {
					a.s.do(t, http.MethodPost, "/sign-in", wrong, "")
				}
				return url.Values{"username": {rootName}, "key": {a.key}}
			},
			status: http.StatusTooManyRequests,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newSessionAudit(t)
			form := tt.prepare(t, a)
			before := a.s.userTableCounts(t)

			rec := a.s.do(t, http.MethodPost, "/sign-in", form, "")

			if rec.Code != tt.status || sessionCookieIn(rec) != nil {
				t.Errorf("got %d, cookie %v; want %d and no session", rec.Code, sessionCookieIn(rec), tt.status)
			}
			if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}
