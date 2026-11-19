package auth

import (
	"cmp"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

// auditText is every text and ID the audit holds, as one string.
func auditText(t *testing.T, d *db.DB) string {
	t.Helper()
	var text string
	err := d.QueryRowContext(t.Context(), `SELECT
		coalesce((SELECT group_concat(via || '|' || user_id || '|' || coalesce(session_id, '') || '|' ||
			coalesce(token_id, '') || '|' || coalesce(token_label, '') || '|' || coalesce(address, '') || '|' ||
			action || '|' || resource || '|' || resource_id, ';') FROM action_audit), '') ||
		coalesce((SELECT group_concat(effect || '|' || resource || '|' || resource_id, ';') FROM system_audit), '') ||
		coalesce((SELECT group_concat(note, ';') FROM action_audit_subjects), '')`).Scan(&text)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestSessionActionsRecordOneAction(t *testing.T) {
	tests := []struct {
		name string
		// do acts on root's sessions, given root's three live ones, and
		// returns the action row and effects expected.
		do func(t *testing.T, d *db.DB, root User, live []Session, tokens []string) (actionRow, []effectRow)
	}{
		{
			name: "sign in",
			do: func(t *testing.T, d *db.DB, root User, _ []Session, _ []string) (actionRow, []effectRow) {
				who := audit.Actor{UserID: root.ID, Via: audit.ViaSession, Address: "203.0.113.5"}
				token, sess, err := NewSessions(d).Create(t.Context(), who, root, "Firefox on Linux")
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(auditText(t, d), token) {
					t.Error("the audit holds the session token")
				}
				address := "203.0.113.5"
				return actionRow{
					userID: root.ID, via: audit.ViaSession, sessionID: &sess.ID, address: &address,
					action: "session.sign_in", resource: "sessions", resourceID: sess.ID,
				}, nil
			},
		},
		{
			name: "sign out",
			do: func(t *testing.T, d *db.DB, root User, live []Session, tokens []string) (actionRow, []effectRow) {
				who := actorFor(root.ID, live[0].ID)
				if err := NewSessions(d).EndToken(t.Context(), who, tokens[0]); err != nil {
					t.Fatal(err)
				}
				return actionRow{
					userID: root.ID, via: audit.ViaSession, sessionID: &live[0].ID, address: &who.Address,
					action: "session.sign_out", resource: "sessions", resourceID: live[0].ID,
				}, nil
			},
		},
		{
			name: "end one session",
			do: func(t *testing.T, d *db.DB, root User, live []Session, _ []string) (actionRow, []effectRow) {
				who := actorFor(root.ID, live[0].ID)
				if err := NewSessions(d).End(t.Context(), who, live[1].ID, root.ID); err != nil {
					t.Fatal(err)
				}
				return actionRow{
					userID: root.ID, via: audit.ViaSession, sessionID: &live[0].ID, address: &who.Address,
					action: "session.end", resource: "sessions", resourceID: live[1].ID,
				}, nil
			},
		},
		{
			name: "end all other sessions",
			do: func(t *testing.T, d *db.DB, root User, live []Session, _ []string) (actionRow, []effectRow) {
				who := actorFor(root.ID, live[0].ID)
				if err := NewSessions(d).EndOthers(t.Context(), who, root.ID, live[0].ID); err != nil {
					t.Fatal(err)
				}
				return actionRow{
					userID: root.ID, via: audit.ViaSession, sessionID: &live[0].ID, address: &who.Address,
					action: "session.end_others", resource: "sessions", resourceID: live[0].ID,
				}, []effectRow{
					{"session.ended", "sessions", live[1].ID},
					{"session.ended", "sessions", live[2].ID},
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			root, _ := newRoot(t, d)
			var live []Session
			var tokens []string
			for range 3 {
				token, sess := newSession(t, d, root)
				live, tokens = append(live, sess), append(tokens, token)
			}
			before := lastActionID(t, d)

			expected, expectedEffects := tt.do(t, d, root, live, tokens)

			actions, effects, subjects := auditSince(t, d, before)
			if !reflect.DeepEqual(actions, []actionRow{expected}) {
				t.Errorf("actions = %+v, want %+v", actions, expected)
			}
			slices.SortFunc(effects, func(x, y effectRow) int { return cmp.Compare(x.resourceID, y.resourceID) })
			if !slices.Equal(effects, expectedEffects) {
				t.Errorf("effects = %+v, want %+v", effects, expectedEffects)
			}
			if len(subjects) != 0 {
				t.Errorf("subjects = %+v, want none", subjects)
			}
			for _, token := range tokens {
				if strings.Contains(auditText(t, d), token) {
					t.Error("the audit holds a session token")
				}
			}
		})
	}
}

func TestSessionActionsThatChangeNothingOrAreRefusedRecordNothing(t *testing.T) {
	tests := []struct {
		name string
		// prepare changes the database before the counts are taken.
		prepare func(t *testing.T, d *db.DB, root, ann User, live Session)
		// do acts on root's one live session and ann's, given a session of
		// root's that has ended.
		do      func(t *testing.T, d *db.DB, root, ann User, live, annLive, gone Session) error
		wantErr error
	}{
		{
			name: "signing in with a deactivated user",
			prepare: func(t *testing.T, d *db.DB, _, ann User, _ Session) {
				exec(t, d, "UPDATE users SET deactivated_at = 1 WHERE id = ?", ann.ID)
			},
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, _ Session) error {
				who := audit.Actor{UserID: ann.ID, Via: audit.ViaSession, Address: "203.0.113.5"}
				_, _, err := NewSessions(d).Create(t.Context(), who, ann, "Firefox on Linux")
				return err
			},
			wantErr: ErrNoUser,
		},
		{
			name: "signing in after the key changed",
			prepare: func(t *testing.T, d *db.DB, _, ann User, _ Session) {
				exec(t, d, "UPDATE users SET key_version = key_version + 1 WHERE id = ?", ann.ID)
			},
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, _ Session) error {
				who := audit.Actor{UserID: ann.ID, Via: audit.ViaSession, Address: "203.0.113.5"}
				_, _, err := NewSessions(d).Create(t.Context(), who, ann, "Firefox on Linux")
				return err
			},
			wantErr: ErrKeyChanged,
		},
		{
			name: "ending a session that is not the user's",
			do: func(t *testing.T, d *db.DB, root, _ User, _, annLive, _ Session) error {
				return NewSessions(d).End(t.Context(), actorFor(root.ID, 1), annLive.ID, root.ID)
			},
			wantErr: ErrNoSession,
		},
		{
			name: "ending a session already gone",
			do: func(t *testing.T, d *db.DB, root, _ User, _, _, gone Session) error {
				return NewSessions(d).End(t.Context(), actorFor(root.ID, 1), gone.ID, root.ID)
			},
			wantErr: ErrNoSession,
		},
		{
			name: "ending the other sessions when there are none",
			prepare: func(t *testing.T, d *db.DB, root, _ User, live Session) {
				exec(t, d, "DELETE FROM sessions WHERE user_id = ? AND id <> ?", root.ID, live.ID)
			},
			do: func(t *testing.T, d *db.DB, root, _ User, live, _, _ Session) error {
				return NewSessions(d).EndOthers(t.Context(), actorFor(root.ID, live.ID), root.ID, live.ID)
			},
		},
		{
			name: "signing out with a token that matches no session",
			do: func(t *testing.T, d *db.DB, root, _ User, live, _, _ Session) error {
				return NewSessions(d).EndToken(t.Context(), actorFor(root.ID, live.ID), "no such token")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			root, _ := newRoot(t, d)
			ann, _ := newUser(t, d, "ann")
			_, live := newSession(t, d, root)
			_, annLive := newSession(t, d, ann)
			goneToken, gone := newSession(t, d, root)
			if err := NewSessions(d).EndToken(t.Context(), actorFor(root.ID, gone.ID), goneToken); err != nil {
				t.Fatal(err)
			}
			if tt.prepare != nil {
				tt.prepare(t, d, root, ann, live)
			}
			before := tableCounts(t, d)

			err := tt.do(t, d, root, ann, live, annLive, gone)

			if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			counts := tableCounts(t, d)
			if !reflect.DeepEqual(counts, before) {
				t.Errorf("row counts = %v, want %v", counts, before)
			}
		})
	}
}

func TestSessionActionsWhoseAuditRowCannotBeWrittenLeaveNothingBehind(t *testing.T) {
	tests := []struct {
		name  string
		table string
		do    func(t *testing.T, d *db.DB, root User, live []Session, tokens []string) error
	}{
		{
			name:  "sign in",
			table: "action_audit",
			do: func(t *testing.T, d *db.DB, root User, _ []Session, _ []string) error {
				who := audit.Actor{UserID: root.ID, Via: audit.ViaSession, Address: "203.0.113.5"}
				_, _, err := NewSessions(d).Create(t.Context(), who, root, "Firefox on Linux")
				return err
			},
		},
		{
			name:  "sign out",
			table: "action_audit",
			do: func(t *testing.T, d *db.DB, root User, live []Session, tokens []string) error {
				return NewSessions(d).EndToken(t.Context(), actorFor(root.ID, live[0].ID), tokens[0])
			},
		},
		{
			name:  "end one session",
			table: "action_audit",
			do: func(t *testing.T, d *db.DB, root User, live []Session, _ []string) error {
				return NewSessions(d).End(t.Context(), actorFor(root.ID, live[0].ID), live[1].ID, root.ID)
			},
		},
		{
			name:  "end other sessions with the action refused",
			table: "action_audit",
			do: func(t *testing.T, d *db.DB, root User, live []Session, _ []string) error {
				return NewSessions(d).EndOthers(t.Context(), actorFor(root.ID, live[0].ID), root.ID, live[0].ID)
			},
		},
		{
			name:  "end other sessions with the effects refused",
			table: "system_audit",
			do: func(t *testing.T, d *db.DB, root User, live []Session, _ []string) error {
				return NewSessions(d).EndOthers(t.Context(), actorFor(root.ID, live[0].ID), root.ID, live[0].ID)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			root, _ := newRoot(t, d)
			var live []Session
			var tokens []string
			for range 3 {
				token, sess := newSession(t, d, root)
				live, tokens = append(live, sess), append(tokens, token)
			}
			before := tableCounts(t, d)
			exec(t, d, "CREATE TRIGGER test_refuses BEFORE INSERT ON "+tt.table+
				" BEGIN SELECT RAISE(ABORT, 'refused'); END")

			if err := tt.do(t, d, root, live, tokens); err == nil {
				t.Fatal("the action succeeded although an audit row could not be written")
			}

			if got := tableCounts(t, d); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}
