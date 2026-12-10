package audit_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

// openAudit opens a fully migrated database holding users 1 (root) and 2.
func openAudit(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	for _, s := range []string{
		"INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', zeroblob(32), 1, 0, 0)",
		"INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (2, 'ann', x'0000000000000000000000000000000000000000000000000000000000000001', 0, 0, 0)",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return d
}

func ptr(n int64) *int64 { return &n }

func begin(t *testing.T, d *db.DB) *sql.Tx {
	t.Helper()
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func count(t *testing.T, q queryer, table string) int {
	t.Helper()
	var n int
	if err := q.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var (
	session = audit.Actor{UserID: 1, Via: audit.ViaSession, SessionID: ptr(10), Address: "203.0.113.5"}
	token   = audit.Actor{UserID: 1, Via: audit.ViaToken, TokenID: ptr(20), TokenLabel: "backup"}
	cli     = audit.Actor{UserID: 1, Via: audit.ViaCLI}
	setup   = audit.Actor{UserID: 1, Via: audit.ViaSetup, SessionID: ptr(11)}

	editItem = audit.Action{Name: "item.edit", Resource: "items", ResourceID: 5}
)

func TestRecord(t *testing.T) {
	tests := []struct {
		name    string
		who     audit.Actor
		action  audit.Action
		wantErr error
	}{
		{"session", session, editItem, nil},
		{"token", token, editItem, nil},
		{"cli", cli, editItem, nil},
		{"setup", setup, audit.Action{Name: "setup", Resource: "users", ResourceID: 1}, nil},
		{"session without address", audit.Actor{UserID: 1, Via: audit.ViaSession, SessionID: ptr(10)}, editItem, nil},
		{"with a version", session, audit.Action{Name: "item.edit", Resource: "items", ResourceID: 5, Version: ptr(2)}, nil},
		{"no user", audit.Actor{Via: audit.ViaCLI}, editItem, audit.ErrInvalidActor},
		{"unknown via", audit.Actor{UserID: 1, Via: "web"}, editItem, audit.ErrInvalidActor},
		{"session without session id", audit.Actor{UserID: 1, Via: audit.ViaSession}, editItem, audit.ErrInvalidActor},
		{"session with token id", audit.Actor{UserID: 1, Via: audit.ViaSession, SessionID: ptr(1), TokenID: ptr(2)}, editItem, audit.ErrInvalidActor},
		{"session with token label", audit.Actor{UserID: 1, Via: audit.ViaSession, SessionID: ptr(1), TokenLabel: "x"}, editItem, audit.ErrInvalidActor},
		{"token without token id", audit.Actor{UserID: 1, Via: audit.ViaToken, TokenLabel: "x"}, editItem, audit.ErrInvalidActor},
		{"token without label", audit.Actor{UserID: 1, Via: audit.ViaToken, TokenID: ptr(2)}, editItem, audit.ErrInvalidActor},
		{"token with session id", audit.Actor{UserID: 1, Via: audit.ViaToken, TokenID: ptr(2), TokenLabel: "x", SessionID: ptr(1)}, editItem, audit.ErrInvalidActor},
		{"token label too long", audit.Actor{UserID: 1, Via: audit.ViaToken, TokenID: ptr(2), TokenLabel: strings.Repeat("x", 65)}, editItem, audit.ErrInvalidActor},
		{"cli with session id", audit.Actor{UserID: 1, Via: audit.ViaCLI, SessionID: ptr(1)}, editItem, audit.ErrInvalidActor},
		{"cli with token id", audit.Actor{UserID: 1, Via: audit.ViaCLI, TokenID: ptr(1)}, editItem, audit.ErrInvalidActor},
		{"cli with token label", audit.Actor{UserID: 1, Via: audit.ViaCLI, TokenLabel: "x"}, editItem, audit.ErrInvalidActor},
		{"cli with address", audit.Actor{UserID: 1, Via: audit.ViaCLI, Address: "203.0.113.5"}, editItem, audit.ErrInvalidActor},
		{"setup without session id", audit.Actor{UserID: 1, Via: audit.ViaSetup}, editItem, audit.ErrInvalidActor},
		{"setup with token id", audit.Actor{UserID: 1, Via: audit.ViaSetup, SessionID: ptr(1), TokenID: ptr(2)}, editItem, audit.ErrInvalidActor},
		{"unknown action", session, audit.Action{Name: "item.explode", Resource: "items"}, audit.ErrUnknownAction},
		{"empty action", session, audit.Action{Resource: "items"}, audit.ErrUnknownAction},
		{"wrong resource", session, audit.Action{Name: "item.edit", Resource: "users", ResourceID: 5}, audit.ErrWrongResource},
		{"zero version", session, audit.Action{Name: "item.edit", Resource: "items", Version: ptr(0)}, audit.ErrInvalidVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openAudit(t)
			tx := begin(t, d)
			rec, err := audit.Record(t.Context(), tx, tt.who, tt.action)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			want := 0
			if tt.wantErr == nil {
				want = 1
				if rec == nil || rec.ID() < 1 {
					t.Errorf("recorded %v, want an action with an ID", rec)
				}
			} else if rec != nil {
				t.Errorf("recorded %v with an error", rec)
			}
			if n := count(t, tx, "action_audit"); n != want {
				t.Errorf("%d rows, want %d", n, want)
			}
		})
	}
}

func TestRecordKeepsWhatItWasGiven(t *testing.T) {
	d := openAudit(t)
	tx := begin(t, d)
	if _, err := audit.Record(t.Context(), tx, token, audit.Action{Name: "token.revoke", Resource: "tokens", ResourceID: 7, Version: ptr(3)}); err != nil {
		t.Fatal(err)
	}
	var (
		user, resourceID, version, tokenID, at int64
		via, label, action, resource           string
		sessionID                              sql.NullInt64
		address                                sql.NullString
	)
	err := tx.QueryRowContext(t.Context(),
		"SELECT user_id, via, session_id, token_id, token_label, address, action, resource, resource_id, version, at FROM action_audit").
		Scan(&user, &via, &sessionID, &tokenID, &label, &address, &action, &resource, &resourceID, &version, &at)
	if err != nil {
		t.Fatal(err)
	}
	if user != 1 || via != "token" || sessionID.Valid || tokenID != 20 || label != "backup" || address.Valid ||
		action != "token.revoke" || resource != "tokens" || resourceID != 7 || version != 3 || at <= 0 {
		t.Errorf("row %d %s %v %d %s %v %s %s %d %d %d", user, via, sessionID, tokenID, label, address, action, resource, resourceID, version, at)
	}
}

func TestEveryKnownActionRecords(t *testing.T) {
	known := map[string]string{
		"setup":           "users",
		"session.sign_in": "sessions", "session.sign_out": "sessions", "session.end": "sessions", "session.end_others": "sessions",
		"token.create": "tokens", "token.revoke": "tokens",
		"user.add": "users", "user.rename": "users", "user.deactivate": "users", "user.reactivate": "users",
		"user.new_key": "users", "user.replace_key": "users", "user.reset_key": "users",
		"item.create": "items", "item.edit": "items", "item.archive": "items", "item.unarchive": "items",
		"item.set_image": "items", "item.remove_image": "items",
		"purchase.create": "purchases", "purchase.edit": "purchases", "purchase.void": "purchases",
		"purchase.restore": "purchases", "sale.create": "sales", "sale.edit": "sales", "sale.void": "sales",
		"sale.restore":  "sales",
		"refund.create": "refunds", "refund.edit": "refunds", "refund.void": "refunds",
		"return.create": "returns", "return.edit": "returns", "return.void": "returns",
		"currency.update": "currency",
		"waste.create":    "waste", "waste.edit": "waste", "waste.void": "waste", "waste.restore": "waste",
		"stocktake.create": "stocktakes", "stocktake.edit": "stocktakes", "stocktake.void": "stocktakes", "stocktake.restore": "stocktakes",
	}
	d := openAudit(t)
	tx := begin(t, d)
	for name, resource := range known {
		t.Run(name, func(t *testing.T) {
			if _, err := audit.Record(t.Context(), tx, session, audit.Action{Name: name, Resource: resource, ResourceID: 1}); err != nil {
				t.Errorf("error %v", err)
			}
			for _, other := range []string{"users", "sessions", "tokens", "items", "currency", "purchases", "refunds", "returns", "sales"} {
				if other == resource {
					continue
				}
				if _, err := audit.Record(t.Context(), tx, session, audit.Action{Name: name, Resource: other}); !errors.Is(err, audit.ErrWrongResource) {
					t.Errorf("on %s: error %v, want %v", other, err, audit.ErrWrongResource)
				}
			}
		})
	}
	if n := count(t, tx, "action_audit"); n != len(known) {
		t.Errorf("%d rows, want %d", n, len(known))
	}
}

func TestRecorded_Effect(t *testing.T) {
	tests := []struct {
		name     string
		effect   string
		resource string
		wantErr  error
	}{
		{"valid", "token.revoked", "tokens", nil},
		{"longest", strings.Repeat("e", 40), "tokens", nil},
		{"empty", "", "tokens", audit.ErrInvalidEffect},
		{"too long", strings.Repeat("e", 41), "tokens", audit.ErrInvalidEffect},
		{"no resource", "token.revoked", "", audit.ErrInvalidResource},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openAudit(t)
			tx := begin(t, d)
			rec, err := audit.Record(t.Context(), tx, session, editItem)
			if err != nil {
				t.Fatal(err)
			}
			if err := rec.Effect(t.Context(), tx, tt.effect, tt.resource, 9); !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			want := 0
			if tt.wantErr == nil {
				want = 1
			}
			if n := count(t, tx, "system_audit"); n != want {
				t.Errorf("%d rows, want %d", n, want)
			}
		})
	}
}

func TestRecorded_VersionedEffect(t *testing.T) {
	tests := []struct {
		name    string
		effect  audit.VersionedEffect
		want    string
		wantErr error
	}{
		{"valid", audit.VersionedEffect{Effect: "sale.created", Resource: "sales", ResourceID: 9, Version: 1}, "sale.created|sales|9|1", nil},
		{"a later version", audit.VersionedEffect{Effect: "sale.edited", Resource: "sales", ResourceID: 9, Version: 3}, "sale.edited|sales|9|3", nil},
		{"version zero", audit.VersionedEffect{Effect: "sale.created", Resource: "sales", ResourceID: 9}, "", audit.ErrInvalidVersion},
		{"a negative version", audit.VersionedEffect{Effect: "sale.created", Resource: "sales", ResourceID: 9, Version: -1}, "", audit.ErrInvalidVersion},
		{"empty", audit.VersionedEffect{Resource: "sales", ResourceID: 9, Version: 1}, "", audit.ErrInvalidEffect},
		{"too long", audit.VersionedEffect{Effect: strings.Repeat("e", 41), Resource: "sales", ResourceID: 9, Version: 1}, "", audit.ErrInvalidEffect},
		{"no resource", audit.VersionedEffect{Effect: "sale.created", ResourceID: 9, Version: 1}, "", audit.ErrInvalidResource},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openAudit(t)
			tx := begin(t, d)
			rec, err := audit.Record(t.Context(), tx, session, editItem)
			if err != nil {
				t.Fatal(err)
			}
			if err := rec.VersionedEffect(t.Context(), tx, tt.effect); !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if n := count(t, tx, "system_audit"); n != 0 {
					t.Errorf("%d rows, want 0", n)
				}
				return
			}
			var got string
			err = tx.QueryRowContext(t.Context(),
				"SELECT effect || '|' || resource || '|' || resource_id || '|' || version FROM system_audit").Scan(&got)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("effect %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAnEffectWithoutAVersionHoldsNone(t *testing.T) {
	d := openAudit(t)
	tx := begin(t, d)
	rec, err := audit.Record(t.Context(), tx, session, editItem)
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Effect(t.Context(), tx, "token.revoked", "tokens", 9); err != nil {
		t.Fatal(err)
	}
	var version sql.NullInt64
	if err := tx.QueryRowContext(t.Context(), "SELECT version FROM system_audit").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version.Valid {
		t.Errorf("version %d, want NULL", version.Int64)
	}
}

func TestRecorded_Subject(t *testing.T) {
	tests := []struct {
		name    string
		user    int64
		note    string
		wantErr error
	}{
		{"valid", 2, "renamed", nil},
		{"longest note", 2, strings.Repeat("n", 80), nil},
		{"the actor", 1, "renamed", audit.ErrActorAsSubject},
		{"empty note", 2, "", audit.ErrInvalidNote},
		{"note too long", 2, strings.Repeat("n", 81), audit.ErrInvalidNote},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openAudit(t)
			tx := begin(t, d)
			rec, err := audit.Record(t.Context(), tx, session, audit.Action{Name: "user.rename", Resource: "users", ResourceID: 2})
			if err != nil {
				t.Fatal(err)
			}
			if err := rec.Subject(t.Context(), tx, tt.user, tt.note); !errors.Is(err, tt.wantErr) {
				t.Fatalf("error %v, want %v", err, tt.wantErr)
			}
			want := 0
			if tt.wantErr == nil {
				want = 1
			}
			if n := count(t, tx, "action_audit_subjects"); n != want {
				t.Errorf("%d rows, want %d", n, want)
			}
		})
	}
}

func TestASubjectIsRecordedOnlyOncePerAction(t *testing.T) {
	d := openAudit(t)
	tx := begin(t, d)
	rec, err := audit.Record(t.Context(), tx, session, audit.Action{Name: "user.rename", Resource: "users", ResourceID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Subject(t.Context(), tx, 2, "first"); err != nil {
		t.Fatal(err)
	}
	if err := rec.Subject(t.Context(), tx, 2, "second"); err == nil {
		t.Error("a second row for the same user and action was accepted")
	}
	other, err := audit.Record(t.Context(), tx, session, audit.Action{Name: "user.rename", Resource: "users", ResourceID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Subject(t.Context(), tx, 2, "another action"); err != nil {
		t.Errorf("the same user under another action: %v", err)
	}
}

func TestEffectsAndSubjectsBelongToTheirAction(t *testing.T) {
	d := openAudit(t)
	tx := begin(t, d)
	first, err := audit.Record(t.Context(), tx, session, audit.Action{Name: "user.deactivate", Resource: "users", ResourceID: 2})
	if err != nil {
		t.Fatal(err)
	}
	second, err := audit.Record(t.Context(), tx, token, audit.Action{Name: "token.revoke", Resource: "tokens", ResourceID: 3})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID() == second.ID() {
		t.Fatalf("both actions have ID %d", first.ID())
	}
	if err := first.Effect(t.Context(), tx, "session.ended", "sessions", 4); err != nil {
		t.Fatal(err)
	}
	if err := second.Effect(t.Context(), tx, "token.revoked", "tokens", 3); err != nil {
		t.Fatal(err)
	}
	if err := first.Subject(t.Context(), tx, 2, "deactivated"); err != nil {
		t.Fatal(err)
	}

	// Each result is its text and the action's ID, to compare with the two returned.
	got := func(query string) []string {
		rows, err := tx.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id int64
			var text string
			if err := rows.Scan(&id, &text); err != nil {
				t.Fatal(err)
			}
			out = append(out, text+"@"+strconv.FormatInt(id, 10))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	id1, id2 := strconv.FormatInt(first.ID(), 10), strconv.FormatInt(second.ID(), 10)
	if effects, want := got("SELECT action_id, effect FROM system_audit ORDER BY id"), []string{"session.ended@" + id1, "token.revoked@" + id2}; !slices.Equal(effects, want) {
		t.Errorf("effects %v, want %v", effects, want)
	}
	if subjects, want := got("SELECT action_id, note FROM action_audit_subjects"), []string{"deactivated@" + id1}; !slices.Equal(subjects, want) {
		t.Errorf("subjects %v, want %v", subjects, want)
	}
}

func TestARolledBackTransactionLeavesNothing(t *testing.T) {
	d := openAudit(t)
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := audit.Record(t.Context(), tx, session, audit.Action{Name: "user.rename", Resource: "users", ResourceID: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Effect(t.Context(), tx, "user.renamed", "users", 2); err != nil {
		t.Fatal(err)
	}
	if err := rec.Subject(t.Context(), tx, 2, "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"action_audit", "system_audit", "action_audit_subjects"} {
		if n := count(t, d, table); n != 0 {
			t.Errorf("%s has %d rows after a rollback", table, n)
		}
	}
}

// insertAction starts a valid session action for the tests that write rows
// directly; the caller adds the version and the closing parenthesis.
const insertAction = "INSERT INTO action_audit (at, user_id, via, session_id, action, resource, resource_id, version) VALUES (0, 1, 'session', 1, 'item.edit', 'items', 5, "

type allowedCase struct {
	name    string
	stmt    string
	allowed bool
}

func runEach(t *testing.T, d *db.DB, tests []allowedCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), tt.stmt)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
}

func TestActionAuditChecksItsColumns(t *testing.T) {
	const cols = "INSERT INTO action_audit (at, user_id, via, session_id, token_id, token_label, address, action, resource, resource_id) VALUES "
	runEach(t, openAudit(t), []allowedCase{
		{"session", cols + "(0, 1, 'session', 1, NULL, NULL, '203.0.113.5', 'a', 'items', 1)", true},
		{"token", cols + "(0, 1, 'token', NULL, 2, 'backup', '203.0.113.5', 'a', 'items', 1)", true},
		{"cli", cols + "(0, 1, 'cli', NULL, NULL, NULL, NULL, 'a', 'items', 1)", true},
		{"setup", cols + "(0, 1, 'setup', 3, NULL, NULL, NULL, 'a', 'users', 1)", true},
		{"unknown via", cols + "(0, 1, 'web', 1, NULL, NULL, NULL, 'a', 'items', 1)", false},
		{"session without a session", cols + "(0, 1, 'session', NULL, NULL, NULL, NULL, 'a', 'items', 1)", false},
		{"session with a token", cols + "(0, 1, 'session', 1, 2, NULL, NULL, 'a', 'items', 1)", false},
		{"token without a token", cols + "(0, 1, 'token', NULL, NULL, 'x', NULL, 'a', 'items', 1)", false},
		{"token without a label", cols + "(0, 1, 'token', NULL, 2, NULL, NULL, 'a', 'items', 1)", false},
		{"token with a session", cols + "(0, 1, 'token', 1, 2, 'x', NULL, 'a', 'items', 1)", false},
		{"token with an empty label", cols + "(0, 1, 'token', NULL, 2, '', NULL, 'a', 'items', 1)", false},
		{"cli with a session", cols + "(0, 1, 'cli', 1, NULL, NULL, NULL, 'a', 'items', 1)", false},
		{"cli with a token", cols + "(0, 1, 'cli', NULL, 2, NULL, NULL, 'a', 'items', 1)", false},
		{"cli with a label", cols + "(0, 1, 'cli', NULL, NULL, 'x', NULL, 'a', 'items', 1)", false},
		{"cli with an address", cols + "(0, 1, 'cli', NULL, NULL, NULL, '203.0.113.5', 'a', 'items', 1)", false},
		{"setup without a session", cols + "(0, 1, 'setup', NULL, NULL, NULL, NULL, 'a', 'users', 1)", false},
		{"setup with a token", cols + "(0, 1, 'setup', 3, 2, NULL, NULL, 'a', 'users', 1)", false},
		{"empty address", cols + "(0, 1, 'session', 1, NULL, NULL, '', 'a', 'items', 1)", false},
		{"empty action", cols + "(0, 1, 'cli', NULL, NULL, NULL, NULL, '', 'items', 1)", false},
		{"no resource ID", "INSERT INTO action_audit (at, user_id, via, action, resource) VALUES (0, 1, 'cli', 'a', 'items')", false},
		{"version 0", insertAction + "0)", false},
	})
}

func TestEffectsAndSubjectsCheckTheirColumns(t *testing.T) {
	d := openAudit(t)
	if _, err := d.ExecContext(t.Context(), insertAction+"NULL)"); err != nil {
		t.Fatal(err)
	}
	runEach(t, d, []allowedCase{
		{"effect", "INSERT INTO system_audit (action_id, at, effect, resource, resource_id) VALUES (1, 0, 'a', 'items', 1)", true},
		{"effect of an unknown action", "INSERT INTO system_audit (action_id, at, effect, resource, resource_id) VALUES (99, 0, 'a', 'items', 1)", false},
		{"empty effect", "INSERT INTO system_audit (action_id, at, effect, resource, resource_id) VALUES (1, 0, '', 'items', 1)", false},
		{"long effect", "INSERT INTO system_audit (action_id, at, effect, resource, resource_id) VALUES (1, 0, '" + strings.Repeat("e", 41) + "', 'items', 1)", false},
		{"subject", "INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (1, 2, 'a')", true},
		{"subject twice", "INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (1, 2, 'b')", false},
		{"subject of an unknown action", "INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (99, 1, 'a')", false},
		{"unknown subject user", "INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (1, 99, 'a')", false},
		{"empty note", "INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (1, 1, '')", false},
		{"long note", "INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (1, 1, '" + strings.Repeat("n", 81) + "')", false},
	})
}

func TestAuditRowsRefuseUpdateAndDelete(t *testing.T) {
	d := openAudit(t)
	for _, s := range []string{
		insertAction + "NULL)",
		"INSERT INTO system_audit (action_id, at, effect, resource, resource_id) VALUES (1, 0, 'a', 'items', 1)",
		"INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (1, 2, 'a')",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	runEach(t, d, []allowedCase{
		{"update an action", "UPDATE action_audit SET action = 'x'", false},
		{"delete an action", "DELETE FROM action_audit", false},
		{"update an effect", "UPDATE system_audit SET effect = 'x'", false},
		{"delete an effect", "DELETE FROM system_audit", false},
		{"update a subject", "UPDATE action_audit_subjects SET note = 'x'", false},
		{"delete a subject", "DELETE FROM action_audit_subjects", false},
		{"replace an action", "INSERT OR REPLACE INTO action_audit (id, at, user_id, via, action, resource, resource_id) VALUES (1, 0, 1, 'cli', 'a', 'items', 1)", false},
	})
	for _, table := range []string{"action_audit", "system_audit", "action_audit_subjects"} {
		if n := count(t, d, table); n != 1 {
			t.Errorf("%s has %d rows, want 1", table, n)
		}
	}
}

func TestAVersionHasAtMostOneAction(t *testing.T) {
	runEach(t, openAudit(t), []allowedCase{
		{"first action of version 2", insertAction + "2)", true},
		{"second for the same version", insertAction + "2)", false},
		{"next version", insertAction + "3)", true},
		{"no version", insertAction + "NULL)", true},
		{"another with no version", insertAction + "NULL)", true},
		{"another resource ID", strings.Replace(insertAction, "'items', 5", "'items', 6", 1) + "2)", true},
		{"another resource", strings.Replace(insertAction, "'items', 5", "'users', 5", 1) + "2)", true},
	})
}

func TestAuditHoldsOntoItsUsers(t *testing.T) {
	d := openAudit(t)
	for _, s := range []string{
		insertAction + "NULL)",
		"INSERT INTO action_audit_subjects (action_id, user_id, note) VALUES (1, 2, 'a')",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	// The schema forbids deleting users; the test needs the trigger gone to
	// exercise the foreign keys.
	if _, err := d.ExecContext(t.Context(), "DROP TRIGGER users_never_deleted"); err != nil {
		t.Fatal(err)
	}
	runEach(t, d, []allowedCase{
		{"action by an unknown user", strings.Replace(insertAction, "(0, 1, 'session'", "(0, 99, 'session'", 1) + "NULL)", false},
		{"delete the user who acted", "DELETE FROM users WHERE id = 1", false},
		{"delete a subject user", "DELETE FROM users WHERE id = 2", false},
	})
}
