package web

import (
	"cmp"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
)

type effectRow struct {
	Effect     string
	Resource   string
	ResourceID int64
}

type subjectRow struct {
	UserID int64
	Note   string
}

// auditAfter reads the effects and subjects of the actions after action
// after.
func (s *testSite) auditAfter(t *testing.T, after int64) ([]effectRow, []subjectRow) {
	t.Helper()
	var effects []effectRow
	rows, err := s.db.QueryContext(t.Context(),
		"SELECT effect, resource, resource_id FROM system_audit WHERE action_id > ?", after)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r effectRow
		if err := rows.Scan(&r.Effect, &r.Resource, &r.ResourceID); err != nil {
			t.Fatal(err)
		}
		effects = append(effects, r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	var subjects []subjectRow
	rows, err = s.db.QueryContext(t.Context(),
		"SELECT user_id, note FROM action_audit_subjects WHERE action_id > ?", after)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r subjectRow
		if err := rows.Scan(&r.UserID, &r.Note); err != nil {
			t.Fatal(err)
		}
		subjects = append(subjects, r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	return effects, subjects
}

// lastActionID is the ID of the newest action row, 0 when there is none.
func (s *testSite) lastActionID(t *testing.T) int64 {
	t.Helper()
	var id int64
	err := s.db.QueryRowContext(t.Context(), "SELECT coalesce(max(id), 0) FROM action_audit").Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// tableCount counts the rows of table, or of a table with a condition after
// its name.
func (s *testSite) tableCount(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var watchedUserTables = []string{
	"users", "users_history", "sessions", "tokens", "tokens WHERE revoked_at IS NULL",
	"action_audit", "system_audit", "action_audit_subjects",
}

func (s *testSite) userTableCounts(t *testing.T) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range watchedUserTables {
		counts[table] = s.tableCount(t, table)
	}
	return counts
}

// userByName is the ID of the user called name.
func (s *testSite) userByName(t *testing.T, name string) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRowContext(t.Context(), "SELECT id FROM users WHERE name = ?", name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// auditedUsers is a site with root signed in and clerk, who has two live sessions
// and two live tokens next to an ended session and a revoked token.
type auditedUsers struct {
	t        *testing.T
	s        *testSite
	root     string
	rootUser auth.User
	rootSess auth.Session
	clerkID  int64
	sessions []int64
	tokens   []int64
}

func newAuditedUsers(t *testing.T, isDeactivated bool) auditedUsers {
	t.Helper()
	s := newSite(t)
	_, root := s.setUp(t)
	a := auditedUsers{t: t, s: s, root: root}
	var err error
	if a.rootUser, a.rootSess, err = s.sessions.Lookup(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	id, key := s.addUser(t, root, "clerk")
	a.clerkID = id
	for range 3 {
		s.signIn(t, "clerk", key)
	}
	live, err := s.sessions.List(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.sessions.End(t.Context(), s.actor(t), live[0].ID, id); err != nil {
		t.Fatal(err)
	}
	for _, sess := range live[1:] {
		a.sessions = append(a.sessions, sess.ID)
	}
	// Two renames put clerk past version 1, so there is an older version for
	// a form to be stale at.
	for _, name := range []string{"clerk2", "clerk"} {
		if err := s.site.users.Rename(t.Context(), s.actor(t), id, name, s.storedUser(t, id).Version); err != nil {
			t.Fatal(err)
		}
	}
	clerk := s.storedUser(t, id)
	var issued []int64
	for i := range 3 {
		tok, _, err := s.tokens.Create(
			t.Context(),
			s.actor(t),
			clerk,
			fmt.Sprintf("token %d", i),
			auth.ScopeRead,
			auth.ExpiryNone,
		)
		if err != nil {
			t.Fatal(err)
		}
		issued = append(issued, tok.ID)
	}
	if err := s.tokens.Revoke(t.Context(), s.actor(t), id, issued[0]); err != nil {
		t.Fatal(err)
	}
	a.tokens = issued[1:]
	if isDeactivated {
		if err := s.site.users.Deactivate(t.Context(), s.actor(t), id, clerk.Version); err != nil {
			t.Fatal(err)
		}
		a.sessions, a.tokens = nil, nil
	}
	return a
}

// userForm is one of the five forms of the users page.
type userForm struct {
	name   string
	action string
	note   string
	// target is the name of the user the form is about.
	target string
	// isDeactivated deactivates clerk before the form is sent.
	isDeactivated bool
	hasEffects    bool
	// writes are the audit tables the form's change writes to.
	writes []string
	send   func(a auditedUsers) *httptest.ResponseRecorder
}

var userForms = []userForm{
	{
		name:   "add",
		action: "user.add",
		note:   auth.NoteUserAdded,
		target: "dana",
		writes: []string{"action_audit", "action_audit_subjects"},
		send: func(a auditedUsers) *httptest.ResponseRecorder {
			return a.post("/users", url.Values{"username": {"dana"}})
		},
	},
	{
		name:   "rename",
		action: "user.rename",
		note:   auth.NoteUserRenamed,
		target: "cashier",
		writes: []string{"action_audit", "action_audit_subjects"},
		send: func(a auditedUsers) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "rename"), url.Values{"username": {"cashier"}})
		},
	},
	{
		name:       "deactivate",
		action:     "user.deactivate",
		note:       auth.NoteUserDeactivated,
		target:     "clerk",
		hasEffects: true,
		writes:     []string{"action_audit", "system_audit", "action_audit_subjects"},
		send: func(a auditedUsers) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "deactivate"), url.Values{})
		},
	},
	{
		name:          "reactivate",
		action:        "user.reactivate",
		note:          auth.NoteUserReactivated,
		target:        "clerk",
		isDeactivated: true,
		writes:        []string{"action_audit", "system_audit", "action_audit_subjects"},
		send: func(a auditedUsers) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "reactivate"), url.Values{})
		},
	},
	{
		name:       "new key",
		action:     "user.new_key",
		note:       auth.NoteKeyIssued,
		target:     "clerk",
		hasEffects: true,
		writes:     []string{"action_audit", "system_audit", "action_audit_subjects"},
		send: func(a auditedUsers) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "key"), url.Values{})
		},
	},
}

func (a auditedUsers) post(target string, form url.Values) *httptest.ResponseRecorder {
	return a.s.do(a.t, http.MethodPost, target, form, a.root)
}

func (a auditedUsers) exec(query string, args ...any) {
	a.t.Helper()
	if _, err := a.s.db.ExecContext(a.t.Context(), query, args...); err != nil {
		a.t.Fatal(err)
	}
}

func TestUserFormsRecordOneActionWithItsEffectsAndSubject(t *testing.T) {
	t.Parallel()
	for _, tt := range userForms {
		for _, hasLive := range []bool{true, false} {
			name := tt.name + " of an account with sessions and tokens"
			if !hasLive {
				name = tt.name + " of an account with neither"
			}
			t.Run(name, func(t *testing.T) {
				a := newAuditedUsers(t, tt.isDeactivated)
				if !hasLive {
					a.exec("DELETE FROM sessions WHERE user_id = ?", a.clerkID)
					a.exec("UPDATE tokens SET revoked_at = 1 WHERE user_id = ?", a.clerkID)
					a.sessions, a.tokens = nil, nil
				}
				before := a.s.lastActionID(t)
				rows := len(a.s.auditRows(t))

				rec := tt.send(a)

				if rec.Code != http.StatusSeeOther {
					t.Fatalf("status = %d, want 303: %s", rec.Code, rec.Body.String())
				}
				got := a.s.auditRows(t)
				if len(got) != rows+1 {
					t.Fatalf("%d audit rows, want %d", len(got), rows+1)
				}
				target := a.s.userByName(t, tt.target)
				session := a.rootSess.ID
				expected := auditRow{
					UserID:     a.rootUser.ID,
					Via:        audit.ViaSession,
					SessionID:  sql.NullInt64{Int64: session, Valid: true},
					Address:    sql.NullString{String: "192.0.2.1", Valid: true},
					Action:     tt.action,
					Resource:   "users",
					ResourceID: target,
					Version:    sql.NullInt64{Int64: a.s.storedUser(t, target).Version, Valid: true},
				}
				if row := got[len(got)-1]; !reflect.DeepEqual(row, expected) {
					t.Errorf("audit row %+v, want %+v", row, expected)
				}
				if tt.name == "add" && expected.Version.Int64 != 1 {
					t.Errorf("added user at version %d, want 1", expected.Version.Int64)
				}

				effects, subjects := a.s.auditAfter(t, before)
				var expectedEffects []effectRow
				if tt.hasEffects {
					for _, id := range a.tokens {
						expectedEffects = append(expectedEffects, effectRow{"token.revoked", "tokens", id})
					}
					for _, id := range a.sessions {
						expectedEffects = append(expectedEffects, effectRow{"session.ended", "sessions", id})
					}
				}
				byEffect := func(x, y effectRow) int {
					return cmp.Or(cmp.Compare(x.Effect, y.Effect), cmp.Compare(x.ResourceID, y.ResourceID))
				}
				slices.SortFunc(effects, byEffect)
				slices.SortFunc(expectedEffects, byEffect)
				if !slices.Equal(effects, expectedEffects) {
					t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
				}
				expectedSubjects := []subjectRow{{UserID: target, Note: tt.note}}
				if !slices.Equal(subjects, expectedSubjects) {
					t.Errorf("subjects = %+v, want %+v", subjects, expectedSubjects)
				}
			})
		}
	}
}

func TestUserFormsThatChangeNothingOrAreRefusedRecordNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		isDeactivated bool
		send          func(a auditedUsers, rootID int64) *httptest.ResponseRecorder
	}{
		{"rename to the exact current name", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "rename"), url.Values{"username": {"clerk"}})
		}},
		{"deactivate an account already deactivated", true, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "deactivate"), url.Values{})
		}},
		{"add a name taken", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post("/users", url.Values{"username": {"CLERK"}})
		}},
		{"add an invalid name", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post("/users", url.Values{"username": {"no/slash"}})
		}},
		{"rename to a taken name", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "rename"), url.Values{"username": {rootName}})
		}},
		{"rename to an invalid name", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "rename"), url.Values{"username": {"no/slash"}})
		}},
		{"rename root", false, func(a auditedUsers, rootID int64) *httptest.ResponseRecorder {
			return a.post(userPath(rootID, "rename"), url.Values{"username": {"boss"}})
		}},
		{"deactivate root", false, func(a auditedUsers, rootID int64) *httptest.ResponseRecorder {
			return a.post(userPath(rootID, "deactivate"), url.Values{})
		}},
		{"reactivate root", false, func(a auditedUsers, rootID int64) *httptest.ResponseRecorder {
			return a.post(userPath(rootID, "reactivate"), url.Values{})
		}},
		{"issue root a new key", false, func(a auditedUsers, rootID int64) *httptest.ResponseRecorder {
			return a.post(userPath(rootID, "key"), url.Values{})
		}},
		{"reactivate an active account", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "reactivate"), url.Values{})
		}},
		{"issue a deactivated account a new key", true, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "key"), url.Values{})
		}},
		{"rename at a stale version", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "rename"), a.stale(url.Values{"username": {"cashier"}}))
		}},
		{"deactivate at a stale version", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "deactivate"), a.stale(url.Values{}))
		}},
		{"reactivate at a stale version", true, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "reactivate"), a.stale(url.Values{}))
		}},
		{"issue a new key at a stale version", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(a.clerkID, "key"), a.stale(url.Values{}))
		}},
		{"rename an unknown user", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(9999, "rename"), url.Values{"username": {"someone"}})
		}},
		{"deactivate an unknown user", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(9999, "deactivate"), url.Values{})
		}},
		{"reactivate an unknown user", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(9999, "reactivate"), url.Values{})
		}},
		{"issue an unknown user a new key", false, func(a auditedUsers, _ int64) *httptest.ResponseRecorder {
			return a.post(userPath(9999, "key"), url.Values{})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAuditedUsers(t, tt.isDeactivated)
			before := a.s.userTableCounts(t)
			clerk := a.s.storedUser(t, a.clerkID)

			rec := tt.send(a, a.rootUser.ID)

			if rec.Code != http.StatusSeeOther && rec.Code != http.StatusNotFound {
				t.Errorf("status = %d, want a redirect or the 404 page", rec.Code)
			}
			if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
			if got := a.s.storedUser(t, a.clerkID); got != clerk {
				t.Errorf("clerk = %+v, want %+v", got, clerk)
			}
		})
	}
}

// stale makes form carry a version clerk has moved past.
func (a auditedUsers) stale(form url.Values) url.Values {
	form.Set("version", strconv.FormatInt(a.s.storedUser(a.t, a.clerkID).Version-1, 10))
	return form
}

func TestAUserFormWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	for _, tt := range userForms {
		for _, table := range tt.writes {
			t.Run(tt.name+" with "+table+" refusing rows", func(t *testing.T) {
				a := newAuditedUsers(t, tt.isDeactivated)
				if tt.isDeactivated {
					// Reactivating ends a session that should not be there, so
					// the effect has something to write.
					a.exec(`INSERT INTO sessions (token_hash, user_id, device, created_at, last_used_at,
						expires_at, key_version) VALUES (randomblob(32), ?, 'test', 0, 0, 0, 1)`, a.clerkID)
				}
				before := a.s.userTableCounts(t)
				clerk := a.s.storedUser(t, a.clerkID)
				a.exec("CREATE TRIGGER test_refuses BEFORE INSERT ON " + table +
					" BEGIN SELECT RAISE(ABORT, 'refused'); END")

				rec := tt.send(a)

				if rec.Code != http.StatusInternalServerError {
					t.Errorf("status = %d, want 500", rec.Code)
				}
				if got := a.s.userTableCounts(t); !reflect.DeepEqual(got, before) {
					t.Errorf("row counts = %v, want %v", got, before)
				}
				if got := a.s.storedUser(t, a.clerkID); got != clerk {
					t.Errorf("clerk = %+v, want %+v", got, clerk)
				}
			})
		}
	}
}
