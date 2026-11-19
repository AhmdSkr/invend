package auth

import (
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

// tokenActor is ann acting through a token of her own, as the API does.
func tokenActor(t *testing.T, d *db.DB, ann User) audit.Actor {
	t.Helper()
	tok, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "ci", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}
	return audit.Actor{UserID: ann.ID, Via: audit.ViaToken, TokenID: &tok.ID, TokenLabel: "ci", Address: "203.0.113.5"}
}

func TestTokenActionsRecordOneAction(t *testing.T) {
	tests := []struct {
		name string
		// isViaToken makes the actor a token of ann's rather than her
		// session.
		isViaToken bool
		// isRevoke revokes ann's token instead of making one.
		isRevoke bool
	}{
		{name: "make a token through a session"},
		{name: "make a token through a token", isViaToken: true},
		{name: "revoke a token through a session", isRevoke: true},
		{name: "revoke a token through a token", isViaToken: true, isRevoke: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			newRoot(t, d)
			ann, _ := newUser(t, d, "ann")
			who := actorFor(ann.ID, 1)
			if tt.isViaToken {
				who = tokenActor(t, d, ann)
			}
			target, _, err := NewTokens(d).Create(t.Context(), who, ann, "target", ScopeRead, ExpiryNone)
			if err != nil {
				t.Fatal(err)
			}
			before := lastActionID(t, d)

			expected := actionRow{
				userID: ann.ID, via: who.Via, sessionID: who.SessionID, tokenID: who.TokenID,
				address: &who.Address, action: "token.create", resource: "tokens",
			}
			if tt.isRevoke {
				expected.action, expected.resourceID = "token.revoke", target.ID
				if err := NewTokens(d).Revoke(t.Context(), who, ann.ID, target.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				made, secret, err := NewTokens(d).Create(t.Context(), who, ann, "sync", ScopeReadWrite, Expiry90Days)
				if err != nil {
					t.Fatal(err)
				}
				expected.resourceID = made.ID
				var hash []byte
				if err := d.QueryRowContext(t.Context(), "SELECT hash FROM tokens WHERE id = ?", made.ID).Scan(&hash); err != nil {
					t.Fatal(err)
				}
				text := auditText(t, d)
				for _, secretText := range []string{secret, strings.TrimPrefix(secret, tokenPrefix), hex.EncodeToString(hash)} {
					if strings.Contains(text, secretText) {
						t.Errorf("the audit holds the token's secret or hash")
					}
				}
			}

			actions, effects, subjects := auditSince(t, d, before)
			if !reflect.DeepEqual(actions, []actionRow{expected}) {
				t.Errorf("actions = %+v, want %+v", actions, expected)
			}
			if len(effects) != 0 || len(subjects) != 0 {
				t.Errorf("effects %+v and subjects %+v, want none", effects, subjects)
			}
			var label *string
			err = d.QueryRowContext(t.Context(),
				"SELECT token_label FROM action_audit WHERE id > ?", before).Scan(&label)
			if err != nil {
				t.Fatal(err)
			}
			if tt.isViaToken != (label != nil && *label == "ci") {
				t.Errorf("token label = %v, want %q only for a token actor", label, "ci")
			}
		})
	}
}

func TestTokenActionsThatChangeNothingOrAreRefusedRecordNothing(t *testing.T) {
	tests := []struct {
		name string
		// do acts on ann's token, given root's and one of ann's already
		// revoked.
		do      func(t *testing.T, d *db.DB, root, ann User, rootTok, annTok, revoked Token) error
		wantErr error
	}{
		{
			name: "revoking a token already revoked",
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, revoked Token) error {
				return NewTokens(d).Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, revoked.ID)
			},
		},
		{
			name: "revoking a token that is not the user's",
			do: func(t *testing.T, d *db.DB, root, ann User, rootTok, _, _ Token) error {
				return NewTokens(d).Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, rootTok.ID)
			},
			wantErr: ErrNoToken,
		},
		{
			name: "root revoking a user's token already revoked",
			do: func(t *testing.T, d *db.DB, root, ann User, _, _, revoked Token) error {
				return NewTokens(d).Revoke(t.Context(), actorFor(root.ID, 1), ann.ID, revoked.ID)
			},
		},
		{
			name: "root revoking a token that is not the user's",
			do: func(t *testing.T, d *db.DB, root, ann User, rootTok, _, _ Token) error {
				return NewTokens(d).Revoke(t.Context(), actorFor(root.ID, 1), ann.ID, rootTok.ID)
			},
			wantErr: ErrNoToken,
		},
		{
			name: "revoking a token that does not exist",
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, _ Token) error {
				return NewTokens(d).Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, 9999)
			},
			wantErr: ErrNoToken,
		},
		{
			name: "making a token with no label",
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, _ Token) error {
				_, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, " ", ScopeRead, ExpiryNone)
				return err
			},
			wantErr: ErrInvalidLabel,
		},
		{
			name: "making a token with an unknown scope",
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, _ Token) error {
				_, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "ci", "admin", ExpiryNone)
				return err
			},
			wantErr: ErrInvalidScope,
		},
		{
			name: "making a token with no expiry chosen",
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, _ Token) error {
				_, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "ci", ScopeRead, 0)
				return err
			},
			wantErr: ErrInvalidExpiry,
		},
		{
			name: "making a token as a deactivated user",
			do: func(t *testing.T, d *db.DB, _, ann User, _, _, _ Token) error {
				_, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "ci", ScopeRead, ExpiryNone)
				return err
			},
			wantErr: ErrDeactivated,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			root, _ := newRoot(t, d)
			ann, _ := newUser(t, d, "ann")
			tokens := NewTokens(d)
			rootTok, _, err := tokens.Create(t.Context(), actorFor(root.ID, 1), root, "root", ScopeRead, ExpiryNone)
			if err != nil {
				t.Fatal(err)
			}
			annTok, _, err := tokens.Create(t.Context(), actorFor(ann.ID, 1), ann, "ann", ScopeRead, ExpiryNone)
			if err != nil {
				t.Fatal(err)
			}
			revoked, _, err := tokens.Create(t.Context(), actorFor(ann.ID, 1), ann, "old", ScopeRead, ExpiryNone)
			if err != nil {
				t.Fatal(err)
			}
			if err := tokens.Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, revoked.ID); err != nil {
				t.Fatal(err)
			}
			if tt.wantErr == ErrDeactivated {
				exec(t, d, "UPDATE users SET deactivated_at = 1 WHERE id = ?", ann.ID)
			}
			before := tableCounts(t, d)

			err = tt.do(t, d, root, ann, rootTok, annTok, revoked)

			if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if got := tableCounts(t, d); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestATokenActionWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	tests := []struct {
		name string
		do   func(t *testing.T, d *db.DB, ann User, live Token) error
	}{
		{
			name: "make a token",
			do: func(t *testing.T, d *db.DB, ann User, _ Token) error {
				_, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "sync", ScopeRead, ExpiryNone)
				return err
			},
		},
		{
			name: "revoke a token",
			do: func(t *testing.T, d *db.DB, ann User, live Token) error {
				return NewTokens(d).Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, live.ID)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			newRoot(t, d)
			ann, _ := newUser(t, d, "ann")
			live, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "live", ScopeRead, ExpiryNone)
			if err != nil {
				t.Fatal(err)
			}
			before := tableCounts(t, d)
			exec(t, d, "CREATE TRIGGER test_refuses BEFORE INSERT ON action_audit"+
				" BEGIN SELECT RAISE(ABORT, 'refused'); END")

			if err := tt.do(t, d, ann, live); err == nil {
				t.Fatal("the action succeeded although an audit row could not be written")
			}

			if got := tableCounts(t, d); !reflect.DeepEqual(got, before) {
				t.Errorf("row counts = %v, want %v", got, before)
			}
		})
	}
}

func TestRevokingATokenNamesItsOwnerAsSubjectOnlyWhenRootRevokesIt(t *testing.T) {
	tests := []struct {
		name string
		// isByRoot makes root the actor rather than ann herself.
		isByRoot bool
		expected []subjectRow
	}{
		{name: "root revoking a user's token names the owner", isByRoot: true},
		{name: "a user revoking their own token names no one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			root, _ := newRoot(t, d)
			ann, _ := newUser(t, d, "ann")
			target, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "target", ScopeRead, ExpiryNone)
			if err != nil {
				t.Fatal(err)
			}
			who := actorFor(ann.ID, 1)
			expected := []subjectRow(nil)
			if tt.isByRoot {
				who = actorFor(root.ID, 7)
				expected = []subjectRow{{userID: ann.ID, note: "Token revoked by root"}}
			}
			before := lastActionID(t, d)

			if err := NewTokens(d).Revoke(t.Context(), who, ann.ID, target.ID); err != nil {
				t.Fatal(err)
			}

			actions, effects, subjects := auditSince(t, d, before)
			if len(actions) != 1 || actions[0].action != "token.revoke" || actions[0].resourceID != target.ID {
				t.Errorf("actions = %+v, want one token.revoke of token %d", actions, target.ID)
			}
			if len(effects) != 0 {
				t.Errorf("effects = %+v, want none", effects)
			}
			if !reflect.DeepEqual(subjects, expected) {
				t.Errorf("subjects = %+v, want %+v", subjects, expected)
			}
		})
	}
}

func TestRootRevokingATokenWhoseSubjectRowCannotBeWrittenLeavesTheTokenLive(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	ann, _ := newUser(t, d, "ann")
	live, _, err := NewTokens(d).Create(t.Context(), actorFor(ann.ID, 1), ann, "live", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}
	before := tableCounts(t, d)
	exec(t, d, "CREATE TRIGGER test_refuses BEFORE INSERT ON action_audit_subjects"+
		" BEGIN SELECT RAISE(ABORT, 'refused'); END")

	if err := NewTokens(d).Revoke(t.Context(), actorFor(root.ID, 1), ann.ID, live.ID); err == nil {
		t.Fatal("the revoke succeeded although its subject row could not be written")
	}

	if got := tableCounts(t, d); !reflect.DeepEqual(got, before) {
		t.Errorf("row counts = %v, want %v", got, before)
	}
}
