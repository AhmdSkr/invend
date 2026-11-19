package auth

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

type actionRow struct {
	userID     int64
	via        string
	sessionID  *int64
	tokenID    *int64
	address    *string
	action     string
	resource   string
	resourceID int64
	version    *int64
}

type effectRow struct {
	effect     string
	resource   string
	resourceID int64
}

type subjectRow struct {
	userID int64
	note   string
}

// auditSince reads what the audit holds after the action with ID after.
func auditSince(t *testing.T, d *db.DB, after int64) ([]actionRow, []effectRow, []subjectRow) {
	t.Helper()
	var actions []actionRow
	rows, err := d.QueryContext(t.Context(), `SELECT user_id, via, session_id, token_id, address,
		action, resource, resource_id, version FROM action_audit WHERE id > ? ORDER BY id`, after)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r actionRow
		err := rows.Scan(&r.userID, &r.via, &r.sessionID, &r.tokenID, &r.address,
			&r.action, &r.resource, &r.resourceID, &r.version)
		if err != nil {
			t.Fatal(err)
		}
		actions = append(actions, r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	var effects []effectRow
	rows, err = d.QueryContext(t.Context(),
		"SELECT effect, resource, resource_id FROM system_audit WHERE action_id > ? ORDER BY id", after)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r effectRow
		if err := rows.Scan(&r.effect, &r.resource, &r.resourceID); err != nil {
			t.Fatal(err)
		}
		effects = append(effects, r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	var subjects []subjectRow
	rows, err = d.QueryContext(t.Context(),
		"SELECT user_id, note FROM action_audit_subjects WHERE action_id > ? ORDER BY action_id", after)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r subjectRow
		if err := rows.Scan(&r.userID, &r.note); err != nil {
			t.Fatal(err)
		}
		subjects = append(subjects, r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	return actions, effects, subjects
}

func lastActionID(t *testing.T, d *db.DB) int64 {
	t.Helper()
	var id int64
	if err := d.QueryRowContext(t.Context(), "SELECT coalesce(max(id), 0) FROM action_audit").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// audited is a database with root, and ann with the sessions and tokens a
// test asked for. sessions and tokens are the IDs of ann's live ones; one
// more of each was ended before.
type audited struct {
	d        *db.DB
	users    *Users
	root     User
	ann      User
	who      audit.Actor
	sessions []int64
	tokens   []int64
}

type auditedOptions struct {
	// hasLive gives ann live sessions and tokens, next to an ended session
	// and a revoked token.
	hasLive bool
	// isDeactivated deactivates ann after that, which ends the live ones.
	isDeactivated bool
}

func newAudited(t *testing.T, opts auditedOptions) audited {
	t.Helper()
	d := openDB(t)
	a := audited{d: d, users: NewUsers(d)}
	a.root, _ = newRoot(t, d)
	a.ann, _ = newUser(t, d, "ann")
	a.who = rootActor(t, d)
	if opts.hasLive {
		sessions := NewSessions(d)
		var made []int64
		for range 3 {
			_, sess := newSession(t, d, a.ann)
			made = append(made, sess.ID)
		}
		if err := sessions.End(t.Context(), actorFor(a.ann.ID, made[0]), made[0], a.ann.ID); err != nil {
			t.Fatal(err)
		}
		a.sessions = made[1:]

		tokens := NewTokens(d)
		var issued []int64
		for i := range 3 {
			tok, _, err := tokens.Create(
				t.Context(),
				actorFor(a.ann.ID, 1),
				a.ann,
				fmt.Sprintf("token %d", i),
				ScopeRead,
				ExpiryNone,
			)
			if err != nil {
				t.Fatal(err)
			}
			issued = append(issued, tok.ID)
		}
		if err := tokens.Revoke(t.Context(), actorFor(a.ann.ID, 1), a.ann.ID, issued[0]); err != nil {
			t.Fatal(err)
		}
		a.tokens = issued[1:]
	}
	if opts.isDeactivated {
		if err := a.users.Deactivate(t.Context(), a.who, a.ann.ID, versionOf(t, a.users, a.ann.ID)); err != nil {
			t.Fatal(err)
		}
		a.sessions, a.tokens = nil, nil
	}
	return a
}

// version is ann's version now.
func (a audited) version(t *testing.T) int64 {
	t.Helper()
	return versionOf(t, a.users, a.ann.ID)
}

// userChange is one of the five things root does to another user.
type userChange struct {
	name   string
	action string
	note   string
	// isDeactivated deactivates ann before the change.
	isDeactivated bool
	// hasEffects says whether the change ends sessions and revokes tokens.
	hasEffects bool
	// writes are the audit tables the change writes to when ann has
	// something for it to end.
	writes []string
	// do makes the change and returns the ID of the user it was about.
	do func(t *testing.T, a audited) (int64, error)
}

var userChanges = []userChange{
	{
		name:   "add",
		action: "user.add",
		note:   NoteUserAdded,
		writes: []string{"action_audit", "action_audit_subjects"},
		do: func(t *testing.T, a audited) (int64, error) {
			user, _, err := a.users.Add(t.Context(), a.who, "bob")
			return user.ID, err
		},
	},
	{
		name:   "rename",
		action: "user.rename",
		note:   NoteUserRenamed,
		writes: []string{"action_audit", "action_audit_subjects"},
		do: func(t *testing.T, a audited) (int64, error) {
			return a.ann.ID, a.users.Rename(t.Context(), a.who, a.ann.ID, "anna", a.version(t))
		},
	},
	{
		name:       "deactivate",
		action:     "user.deactivate",
		note:       NoteUserDeactivated,
		hasEffects: true,
		writes:     []string{"action_audit", "system_audit", "action_audit_subjects"},
		do: func(t *testing.T, a audited) (int64, error) {
			return a.ann.ID, a.users.Deactivate(t.Context(), a.who, a.ann.ID, a.version(t))
		},
	},
	{
		name:          "reactivate",
		action:        "user.reactivate",
		note:          NoteUserReactivated,
		isDeactivated: true,
		writes:        []string{"action_audit", "system_audit", "action_audit_subjects"},
		do: func(t *testing.T, a audited) (int64, error) {
			_, err := a.users.Reactivate(t.Context(), a.who, a.ann.ID, a.version(t))
			return a.ann.ID, err
		},
	},
	{
		name:       "new key",
		action:     "user.new_key",
		note:       NoteKeyIssued,
		hasEffects: true,
		writes:     []string{"action_audit", "system_audit", "action_audit_subjects"},
		do: func(t *testing.T, a audited) (int64, error) {
			_, err := a.users.IssueKey(t.Context(), a.who, a.ann.ID, a.version(t))
			return a.ann.ID, err
		},
	},
}

func TestUserChangesRecordOneActionWithItsEffectsAndSubject(t *testing.T) {
	for _, tt := range userChanges {
		for _, hasLive := range []bool{true, false} {
			name := tt.name + " of an account with sessions and tokens"
			if !hasLive {
				name = tt.name + " of an account with neither"
			}
			t.Run(name, func(t *testing.T) {
				a := newAudited(t, auditedOptions{hasLive: hasLive, isDeactivated: tt.isDeactivated})
				before := lastActionID(t, a.d)

				target, err := tt.do(t, a)
				if err != nil {
					t.Fatal(err)
				}

				actions, effects, subjects := auditSince(t, a.d, before)
				version := storedRow(t, a.d, target).Version
				session := *a.who.SessionID
				expected := []actionRow{{
					userID:     a.root.ID,
					via:        audit.ViaSession,
					sessionID:  &session,
					address:    &a.who.Address,
					action:     tt.action,
					resource:   "users",
					resourceID: target,
					version:    &version,
				}}
				if !reflect.DeepEqual(actions, expected) {
					t.Errorf("actions = %+v, want %+v", actions, expected)
				}
				if tt.name == "add" && version != 1 {
					t.Errorf("added user at version %d, want 1", version)
				}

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
					if x.effect != y.effect {
						return cmp.Compare(x.effect, y.effect)
					}
					return int(x.resourceID - y.resourceID)
				}
				slices.SortFunc(effects, byEffect)
				slices.SortFunc(expectedEffects, byEffect)
				if !slices.Equal(effects, expectedEffects) {
					t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
				}

				expectedSubjects := []subjectRow{{userID: target, note: tt.note}}
				if !slices.Equal(subjects, expectedSubjects) {
					t.Errorf("subjects = %+v, want %+v", subjects, expectedSubjects)
				}
			})
		}
	}
}

func TestAnActionOnTheActorThemselfHasNoSubject(t *testing.T) {
	a := newAudited(t, auditedOptions{})
	before := lastActionID(t, a.d)

	tx, err := a.d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := recordUserChange(t.Context(), tx, a.who, "user.rename", a.root, NoteUserRenamed); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	actions, _, subjects := auditSince(t, a.d, before)
	if len(actions) != 1 || len(subjects) != 0 {
		t.Errorf("%d actions and %d subjects, want 1 and none", len(actions), len(subjects))
	}
}

// Everything a change that records nothing could still have written.
var watchedTables = []string{
	"users", "users_history", "sessions", "tokens", "tokens WHERE revoked_at IS NULL",
	"action_audit", "system_audit", "action_audit_subjects",
}

func tableCounts(t *testing.T, d *db.DB) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range watchedTables {
		counts[table] = count(t, d, table)
	}
	return counts
}

func TestAChangeThatIsRefusedOrChangesNothingRecordsNothing(t *testing.T) {
	tests := []struct {
		name string
		opts auditedOptions
		do   func(t *testing.T, a audited) error
		// expected is the error the change ends with.
		expected error
	}{
		{
			name: "rename to the exact current name",
			opts: auditedOptions{hasLive: true},
			do: func(t *testing.T, a audited) error {
				return a.users.Rename(t.Context(), a.who, a.ann.ID, "ann", a.version(t))
			},
		},
		{
			name: "deactivate an account already deactivated",
			opts: auditedOptions{hasLive: true, isDeactivated: true},
			do: func(t *testing.T, a audited) error {
				return a.users.Deactivate(t.Context(), a.who, a.ann.ID, a.version(t))
			},
		},
		{
			name: "add a name taken ignoring case",
			do: func(t *testing.T, a audited) error {
				_, _, err := a.users.Add(t.Context(), a.who, "ANN")
				return err
			},
			expected: ErrNameTaken,
		},
		{
			name: "add an invalid name",
			do: func(t *testing.T, a audited) error {
				_, _, err := a.users.Add(t.Context(), a.who, "no/slash")
				return err
			},
			expected: ErrInvalidUsername,
		},
		{
			name: "rename to a taken name",
			do: func(t *testing.T, a audited) error {
				return a.users.Rename(t.Context(), a.who, a.ann.ID, "root", a.version(t))
			},
			expected: ErrNameTaken,
		},
		{
			name: "rename to an invalid name",
			do: func(t *testing.T, a audited) error {
				return a.users.Rename(t.Context(), a.who, a.ann.ID, "", a.version(t))
			},
			expected: ErrInvalidUsername,
		},
		{
			name: "rename root",
			do: func(t *testing.T, a audited) error {
				return a.users.Rename(t.Context(), a.who, a.root.ID, "boss", versionOf(t, a.users, a.root.ID))
			},
			expected: ErrIsRoot,
		},
		{
			name: "deactivate root",
			do: func(t *testing.T, a audited) error {
				return a.users.Deactivate(t.Context(), a.who, a.root.ID, versionOf(t, a.users, a.root.ID))
			},
			expected: ErrIsRoot,
		},
		{
			name: "reactivate root",
			do: func(t *testing.T, a audited) error {
				_, err := a.users.Reactivate(t.Context(), a.who, a.root.ID, versionOf(t, a.users, a.root.ID))
				return err
			},
			expected: ErrIsRoot,
		},
		{
			name: "issue root a new key",
			do: func(t *testing.T, a audited) error {
				_, err := a.users.IssueKey(t.Context(), a.who, a.root.ID, versionOf(t, a.users, a.root.ID))
				return err
			},
			expected: ErrIsRoot,
		},
		{
			name: "reactivate an active account",
			opts: auditedOptions{hasLive: true},
			do: func(t *testing.T, a audited) error {
				_, err := a.users.Reactivate(t.Context(), a.who, a.ann.ID, a.version(t))
				return err
			},
			expected: ErrActive,
		},
		{
			name: "issue a deactivated account a new key",
			opts: auditedOptions{isDeactivated: true},
			do: func(t *testing.T, a audited) error {
				_, err := a.users.IssueKey(t.Context(), a.who, a.ann.ID, a.version(t))
				return err
			},
			expected: ErrDeactivated,
		},
		{
			name: "rename at a stale version",
			opts: auditedOptions{hasLive: true},
			do: func(t *testing.T, a audited) error {
				return a.users.Rename(t.Context(), a.who, a.ann.ID, "anna", a.version(t)-1)
			},
			expected: ErrStale,
		},
		{
			name: "deactivate at a stale version",
			opts: auditedOptions{hasLive: true},
			do: func(t *testing.T, a audited) error {
				return a.users.Deactivate(t.Context(), a.who, a.ann.ID, a.version(t)-1)
			},
			expected: ErrStale,
		},
		{
			name: "reactivate at a stale version",
			opts: auditedOptions{isDeactivated: true},
			do: func(t *testing.T, a audited) error {
				_, err := a.users.Reactivate(t.Context(), a.who, a.ann.ID, a.version(t)-1)
				return err
			},
			expected: ErrStale,
		},
		{
			name: "issue a new key at a stale version",
			opts: auditedOptions{hasLive: true},
			do: func(t *testing.T, a audited) error {
				_, err := a.users.IssueKey(t.Context(), a.who, a.ann.ID, a.version(t)-1)
				return err
			},
			expected: ErrStale,
		},
		{
			name: "rename an unknown user",
			do: func(t *testing.T, a audited) error {
				return a.users.Rename(t.Context(), a.who, 9999, "anna", 1)
			},
			expected: ErrNoUser,
		},
		{
			name: "deactivate an unknown user",
			do: func(t *testing.T, a audited) error {
				return a.users.Deactivate(t.Context(), a.who, 9999, 1)
			},
			expected: ErrNoUser,
		},
		{
			name: "reactivate an unknown user",
			do: func(t *testing.T, a audited) error {
				_, err := a.users.Reactivate(t.Context(), a.who, 9999, 1)
				return err
			},
			expected: ErrNoUser,
		},
		{
			name: "issue an unknown user a new key",
			do: func(t *testing.T, a audited) error {
				_, err := a.users.IssueKey(t.Context(), a.who, 9999, 1)
				return err
			},
			expected: ErrNoUser,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newAudited(t, tt.opts)
			before := tableCounts(t, a.d)
			ann := storedRow(t, a.d, a.ann.ID)

			if err := tt.do(t, a); !errors.Is(err, tt.expected) {
				t.Fatalf("change = %v, want %v", err, tt.expected)
			}

			if got := tableCounts(t, a.d); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
			if got := storedRow(t, a.d, a.ann.ID); got != ann {
				t.Errorf("ann = %+v, want %+v", got, ann)
			}
		})
	}
}

func TestAChangeWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	for _, tt := range userChanges {
		for _, table := range tt.writes {
			t.Run(tt.name+" with "+table+" refusing rows", func(t *testing.T) {
				a := newAudited(t, auditedOptions{hasLive: true, isDeactivated: tt.isDeactivated})
				if tt.isDeactivated {
					// Reactivating ends a session that should not be there, so
					// the effect has something to write.
					exec(t, a.d, `INSERT INTO sessions (token_hash, user_id, device, created_at, last_used_at,
						expires_at, key_version) VALUES (randomblob(32), ?, 'test', 0, 0, 0, 1)`, a.ann.ID)
				}
				before := tableCounts(t, a.d)
				ann := storedRow(t, a.d, a.ann.ID)
				exec(t, a.d, "CREATE TRIGGER test_refuses BEFORE INSERT ON "+table+
					" BEGIN SELECT RAISE(ABORT, 'refused'); END")

				if _, err := tt.do(t, a); err == nil {
					t.Fatal("the change succeeded although an audit row could not be written")
				}

				if got := tableCounts(t, a.d); !reflect.DeepEqual(got, before) {
					t.Errorf("row counts = %v, want %v", got, before)
				}
				if got := storedRow(t, a.d, a.ann.ID); got != ann {
					t.Errorf("ann = %+v, want %+v", got, ann)
				}
			})
		}
	}
}

// liveSessions signs user in three times and ends the first, so one session
// is already gone, and returns the IDs of the two still live.
func liveSessions(t *testing.T, d *db.DB, user User) []int64 {
	t.Helper()
	var made []int64
	for range 3 {
		_, sess := newSession(t, d, user)
		made = append(made, sess.ID)
	}
	if err := NewSessions(d).End(t.Context(), actorFor(user.ID, made[0]), made[0], user.ID); err != nil {
		t.Fatal(err)
	}
	return made[1:]
}

func TestOwnKeyChangesRecordOneActionWithTheSessionsTheyEnd(t *testing.T) {
	tests := []struct {
		name string
		// isCLI resets root's key from the command line; otherwise ann
		// replaces her own key at her second live session.
		isCLI bool
		// hasOthers gives ann a live session besides the one she keeps.
		hasOthers bool
		action    string
	}{
		{name: "replace key with another live session", hasOthers: true, action: "user.replace_key"},
		{name: "replace key with no other session", action: "user.replace_key"},
		{name: "reset root key from the command line", isCLI: true, action: "user.reset_key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			users := NewUsers(d)
			root, _ := newRoot(t, d)
			ann, _ := newUser(t, d, "ann")
			rootLive := liveSessions(t, d, root)
			annLive := liveSessions(t, d, ann)
			before := lastActionID(t, d)

			var expectedActor actionRow
			var expectedEffects []effectRow
			target := ann.ID
			switch {
			case tt.isCLI:
				target = root.ID
				if _, err := users.ResetRootKey(t.Context()); err != nil {
					t.Fatal(err)
				}
				expectedActor = actionRow{userID: root.ID, via: audit.ViaCLI}
				for _, id := range rootLive {
					expectedEffects = append(expectedEffects, effectRow{"session.ended", "sessions", id})
				}
			default:
				keep := annLive[0]
				who := actorFor(ann.ID, keep)
				if !tt.hasOthers {
					exec(t, d, "DELETE FROM sessions WHERE id = ?", annLive[1])
				} else {
					expectedEffects = append(expectedEffects, effectRow{"session.ended", "sessions", annLive[1]})
				}
				if _, err := users.ReplaceKey(t.Context(), who, ann.ID, keep, ann.Version); err != nil {
					t.Fatal(err)
				}
				expectedActor = actionRow{userID: ann.ID, via: audit.ViaSession, sessionID: &keep, address: &who.Address}
			}

			actions, effects, subjects := auditSince(t, d, before)
			version := storedRow(t, d, target).Version
			expectedActor.action, expectedActor.resource, expectedActor.resourceID = tt.action, "users", target
			expectedActor.version = &version
			if !reflect.DeepEqual(actions, []actionRow{expectedActor}) {
				t.Errorf("actions = %+v, want %+v", actions, expectedActor)
			}
			slices.SortFunc(effects, func(x, y effectRow) int { return cmp.Compare(x.resourceID, y.resourceID) })
			if !slices.Equal(effects, expectedEffects) {
				t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
			}
			if len(subjects) != 0 {
				t.Errorf("subjects = %+v, want none", subjects)
			}
		})
	}
}

func TestResettingTheRootKeyRaisesTheVersionWithExactlyOneAction(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	was := storedRow(t, d, root.ID)
	before := lastActionID(t, d)

	if _, err := NewUsers(d).ResetRootKey(t.Context()); err != nil {
		t.Fatal(err)
	}

	stored := storedRow(t, d, root.ID)
	if stored.Version != was.Version+1 {
		t.Errorf("root at version %d, want %d", stored.Version, was.Version+1)
	}
	actions, _, _ := auditSince(t, d, before)
	if len(actions) != 1 || actions[0].action != "user.reset_key" || actions[0].resourceID != root.ID ||
		actions[0].version == nil || *actions[0].version != stored.Version {
		t.Errorf("actions = %+v, want one user.reset_key of root at version %d", actions, stored.Version)
	}
}

func TestAKeyChangeThatIsRefusedRecordsNothing(t *testing.T) {
	tests := []struct {
		name string
		// prepare changes the database before the refused call.
		prepare func(t *testing.T, d *db.DB, users *Users, ann User, live []int64)
		do      func(t *testing.T, users *Users, ann User, live []int64) error
		// hasNoRoot starts from a database without root.
		hasNoRoot bool
		expected  error
	}{
		{
			name: "replace key at a stale version",
			do: func(t *testing.T, users *Users, ann User, live []int64) error {
				_, err := users.ReplaceKey(t.Context(), actorFor(ann.ID, live[0]), ann.ID, live[0], ann.Version-1)
				return err
			},
			expected: ErrStale,
		},
		{
			name: "replace key keeping a session that has ended",
			prepare: func(t *testing.T, d *db.DB, users *Users, ann User, live []int64) {
				exec(t, d, "DELETE FROM sessions WHERE id = ?", live[0])
			},
			do: func(t *testing.T, users *Users, ann User, live []int64) error {
				_, err := users.ReplaceKey(t.Context(), actorFor(ann.ID, live[0]), ann.ID, live[0], ann.Version)
				return err
			},
			expected: ErrNoSession,
		},
		{
			name: "replace key keeping a session of another account",
			prepare: func(t *testing.T, d *db.DB, users *Users, ann User, live []int64) {
				var rootID int64
				if err := d.QueryRowContext(t.Context(), "SELECT id FROM users WHERE is_root").Scan(&rootID); err != nil {
					t.Fatal(err)
				}
				root, err := users.Get(t.Context(), rootID)
				if err != nil {
					t.Fatal(err)
				}
				_, other := newSession(t, d, root)
				live[0] = other.ID
			},
			do: func(t *testing.T, users *Users, ann User, live []int64) error {
				_, err := users.ReplaceKey(t.Context(), actorFor(ann.ID, live[0]), ann.ID, live[0], ann.Version)
				return err
			},
			expected: ErrNoSession,
		},
		{
			name: "replace key of a deactivated account",
			prepare: func(t *testing.T, d *db.DB, users *Users, ann User, live []int64) {
				if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, ann.Version); err != nil {
					t.Fatal(err)
				}
			},
			do: func(t *testing.T, users *Users, ann User, live []int64) error {
				_, err := users.ReplaceKey(t.Context(), actorFor(ann.ID, live[0]), ann.ID, live[0], ann.Version+1)
				return err
			},
			expected: ErrDeactivated,
		},
		{
			name:      "reset root key with no root",
			hasNoRoot: true,
			do: func(t *testing.T, users *Users, ann User, live []int64) error {
				_, err := users.ResetRootKey(t.Context())
				return err
			},
			expected: ErrNoRoot,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			users := NewUsers(d)
			var ann User
			var live []int64
			if !tt.hasNoRoot {
				ann, _ = newUser(t, d, "ann")
				live = liveSessions(t, d, ann)
			}
			if tt.prepare != nil {
				tt.prepare(t, d, users, ann, live)
			}
			counts := tableCounts(t, d)

			if err := tt.do(t, users, ann, live); !errors.Is(err, tt.expected) {
				t.Fatalf("change = %v, want %v", err, tt.expected)
			}

			if got := tableCounts(t, d); !reflect.DeepEqual(got, counts) {
				t.Errorf("row counts = %v, want %v", got, counts)
			}
		})
	}
}

// setupAddress is the address the setup tests say the request came from.
const setupAddress = "203.0.113.9"

func newSetup() Setup {
	return Setup{Name: "boss", Device: "Firefox on Linux", Address: setupAddress, CurrencyCode: "USD"}
}

func TestSetupRecordsOneActionWithTheCurrencyItSets(t *testing.T) {
	d := openDB(t)

	res, err := NewUsers(d).RunSetup(t.Context(), newSetup())
	if err != nil {
		t.Fatal(err)
	}

	actions, effects, subjects := auditSince(t, d, 0)
	version, session, address := int64(1), res.Session.ID, setupAddress
	expected := []actionRow{{
		userID:     res.User.ID,
		via:        audit.ViaSetup,
		sessionID:  &session,
		address:    &address,
		action:     "setup",
		resource:   "users",
		resourceID: res.User.ID,
		version:    &version,
	}}
	if !reflect.DeepEqual(actions, expected) {
		t.Errorf("actions = %+v, want %+v", actions, expected)
	}
	if expectedEffects := []effectRow{{"currency.set", "currency", 1}}; !slices.Equal(effects, expectedEffects) {
		t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
	}
	if len(subjects) != 0 {
		t.Errorf("subjects = %+v, want none", subjects)
	}
	if !res.User.IsRoot || res.Session.UserID != res.User.ID || res.Key == "" || res.Token == "" {
		t.Errorf("result = %+v, want root with its key and an open session", res)
	}
	var code string
	if err := d.QueryRowContext(t.Context(), "SELECT code FROM currency WHERE id = 1").Scan(&code); err != nil || code != "USD" {
		t.Errorf("currency = %q, %v; want USD", code, err)
	}
	if _, _, err := NewSessions(d).Lookup(t.Context(), res.Token); err != nil {
		t.Errorf("the session setup opened: %v", err)
	}
}

// Everything setup could leave behind.
var setupTables = []string{
	"users", "users_history", "sessions", "currency", "action_audit", "system_audit", "action_audit_subjects",
}

func setupCounts(t *testing.T, d *db.DB) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, table := range setupTables {
		counts[table] = count(t, d, table)
	}
	return counts
}

func TestASetupThatIsRefusedOrInvalidRecordsNothing(t *testing.T) {
	tests := []struct {
		name string
		// isDone sets up once before the call under test.
		isDone bool
		change func(in *Setup)
		// expected is the error the setup ends with, nil for one the test
		// does not name.
		expected error
	}{
		{name: "setup again", isDone: true, expected: ErrRootExists},
		{name: "an invalid name", change: func(in *Setup) { in.Name = "two words" }, expected: ErrInvalidUsername},
		{name: "an unknown currency", change: func(in *Setup) { in.CurrencyCode = "ZZZ" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			users := NewUsers(d)
			if tt.isDone {
				if _, err := users.RunSetup(t.Context(), newSetup()); err != nil {
					t.Fatal(err)
				}
			}
			before := setupCounts(t, d)
			in := newSetup()
			if tt.change != nil {
				tt.change(&in)
			}

			_, err := users.RunSetup(t.Context(), in)

			if err == nil || (tt.expected != nil && !errors.Is(err, tt.expected)) {
				t.Fatalf("setup = %v, want %v", err, tt.expected)
			}
			if got := setupCounts(t, d); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestAKeyChangeOrSetupWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	tests := []struct {
		name string
		// start returns the database to change and the change itself.
		start func(t *testing.T) (*db.DB, func() error)
		// watch counts what must stay as it was.
		watch func(t *testing.T, d *db.DB) map[string]int
		// isKeyChange says the keys must also stay as they were.
		isKeyChange bool
	}{
		{
			name: "replace key",
			start: func(t *testing.T) (*db.DB, func() error) {
				d := openDB(t)
				ann, _ := newUser(t, d, "ann")
				live := liveSessions(t, d, ann)
				return d, func() error {
					_, err := NewUsers(d).ReplaceKey(t.Context(), actorFor(ann.ID, live[0]), ann.ID, live[0], ann.Version)
					return err
				}
			},
			watch:       tableCounts,
			isKeyChange: true,
		},
		{
			name: "reset root key",
			start: func(t *testing.T) (*db.DB, func() error) {
				d := openDB(t)
				root, _ := newRoot(t, d)
				liveSessions(t, d, root)
				return d, func() error {
					_, err := NewUsers(d).ResetRootKey(t.Context())
					return err
				}
			},
			watch:       tableCounts,
			isKeyChange: true,
		},
		{
			name: "setup",
			start: func(t *testing.T) (*db.DB, func() error) {
				d := openDB(t)
				return d, func() error {
					_, err := NewUsers(d).RunSetup(t.Context(), newSetup())
					return err
				}
			},
			watch: setupCounts,
		},
	}
	for _, tt := range tests {
		for _, table := range []string{"action_audit", "system_audit"} {
			t.Run(tt.name+" with "+table+" refusing rows", func(t *testing.T) {
				d, change := tt.start(t)
				before := tt.watch(t, d)
				keys := storedKeys(t, d)
				exec(t, d, "CREATE TRIGGER test_refuses BEFORE INSERT ON "+table+
					" BEGIN SELECT RAISE(ABORT, 'refused'); END")

				if err := change(); err == nil {
					t.Fatal("the change succeeded although an audit row could not be written")
				}

				if got := tt.watch(t, d); !reflect.DeepEqual(got, before) {
					t.Errorf("row counts = %v, want %v", got, before)
				}
				if got := storedKeys(t, d); got != keys {
					t.Errorf("keys = %q, want %q", got, keys)
				}
			})
		}
	}
}

// storedKeys is every user's key hash, key version and version in order, so
// a test can see that no key moved.
func storedKeys(t *testing.T, d *db.DB) string {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT hex(key_hash), key_version, version FROM users ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out string
	for rows.Next() {
		var hash string
		var keyVersion, version int64
		if err := rows.Scan(&hash, &keyVersion, &version); err != nil {
			t.Fatal(err)
		}
		out += fmt.Sprintf("%s|%d|%d;", hash, keyVersion, version)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
