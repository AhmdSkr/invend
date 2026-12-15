package db_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func TestMigratingToEffectVersionsKeepsOldEffectsWithNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0003_sales.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', randomblob(32), 1, 0, 0)",
		"INSERT INTO action_audit (id, at, user_id, via, session_id, action, resource, resource_id) VALUES (1, 0, 1, 'session', 1, 'sale.create', 'sales', 7)",
		"INSERT INTO system_audit (id, action_id, at, effect, resource, resource_id) VALUES (1, 1, 0, 'session.ended', 'sessions', 4)",
	} {
		if _, err := old.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	before := triggersOf(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0004_effect_versions.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	if got, want := rowsOf(t, d, "SELECT id, effect, coalesce(version, 'NULL') FROM system_audit"), []string{"1|session.ended|NULL"}; !slices.Equal(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}

	runEach(t, d, []allowedCase{
		{"an effect with a version", "INSERT INTO system_audit (id, action_id, at, effect, resource, resource_id, version) VALUES (2, 1, 0, 'sale.created', 'sales', 7, 1)", true},
		{"an effect with no version", "INSERT INTO system_audit (id, action_id, at, effect, resource, resource_id) VALUES (3, 1, 0, 'session.ended', 'sessions', 5)", true},
		{"version zero", "INSERT INTO system_audit (action_id, at, effect, resource, resource_id, version) VALUES (1, 0, 'sale.created', 'sales', 7, 0)", false},
		{"version as text", "INSERT INTO system_audit (action_id, at, effect, resource, resource_id, version) VALUES (1, 0, 'sale.created', 'sales', 7, 'one')", false},
		{"change a version", "UPDATE system_audit SET version = 2 WHERE id = 2", false},
	})
	if got, want := rowsOf(t, d, "SELECT id, coalesce(version, 'NULL') FROM system_audit ORDER BY id"), []string{"1|NULL", "2|1", "3|NULL"}; !slices.Equal(got, want) {
		t.Errorf("rows = %q, want %q", got, want)
	}

	t.Run("an effect is found by its resource's version", func(t *testing.T) {
		if got, want := rowsOf(t, d, "SELECT name FROM pragma_index_info('system_audit_resource') ORDER BY seqno"), []string{"resource", "resource_id", "version"}; !slices.Equal(got, want) {
			t.Errorf("index columns = %q, want %q", got, want)
		}
	})

	t.Run("every trigger is kept as it was", func(t *testing.T) {
		after := triggersOf(t, d)
		for name, sql := range before {
			if after[name] != sql && !isCurrencyGuard(name) {
				t.Errorf("trigger %s is now\n%s\nwas\n%s", name, after[name], sql)
			}
		}
	})
}
