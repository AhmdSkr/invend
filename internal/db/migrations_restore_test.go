package db_test

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func TestMigratingToRestoreKeepsLinesHistoryViewsAndTriggers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0004_effect_versions.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		setUSD,
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (2, 'KIT-2', 'Kit', 0, 0)",
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (1, 1, 100, 100)",
		"INSERT INTO sales (id, version, created_at, updated_at) VALUES (1, 1, 200, 200)",
		"INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 10, 10, 1, 100, 100)",
		"INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (2, 1, 2, 2, 5, 4, 1, 100, 100)",
		"UPDATE purchase_lines SET quantity = 8, returned = 2, cause = 'return', version = 2, updated_at = 300 WHERE id = 1",
		"UPDATE purchase_lines SET removed_at = 400, cause = 'void', version = 2, updated_at = 400 WHERE id = 2",
		"INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 4, 25, 40, 1, 200, 200)",
		"INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (2, 1, 2, 2, 2, 25, 8, 1, 200, 200)",
		"UPDATE sale_lines SET unit_price = 30, line_cost = 36, cause = 'recost', version = 2, updated_at = 250 WHERE id = 1",
		"UPDATE sale_lines SET quantity = 3, refunded = 1, cause = 'refund', version = 3, updated_at = 300 WHERE id = 1",
		"UPDATE sale_lines SET removed_at = 400, cause = 'void', version = 2, updated_at = 400 WHERE id = 2",
		// A line's cost cannot change without a currency, so it goes last.
		"DELETE FROM currency",
	} {
		if _, err := old.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	snapshots := map[string]string{
		"purchase lines":        "SELECT * FROM purchase_lines ORDER BY id",
		"purchase line history": "SELECT * FROM purchase_lines_history ORDER BY history_id",
		"sale lines":            "SELECT * FROM sale_lines ORDER BY id",
		"sale line history":     "SELECT * FROM sale_lines_history ORDER BY history_id",
		"counters":              "SELECT name, seq FROM sqlite_sequence WHERE name LIKE '%lines_history' ORDER BY name",
		"corrected view":        "SELECT * FROM ledger_corrected ORDER BY item_id, kind, document_id, line_no",
		"recorded view":         "SELECT * FROM ledger_recorded ORDER BY item_id, kind, document_id, line_no, version",
		"indexes":               "SELECT name, tbl_name, sql FROM sqlite_schema WHERE type = 'index' AND sql IS NOT NULL ORDER BY name",
		"views":                 "SELECT name, sql FROM sqlite_schema WHERE type = 'view' ORDER BY name",
	}
	before := map[string][]string{}
	for name, query := range snapshots {
		before[name] = rowsOf(t, old, query)
		if len(before[name]) == 0 {
			t.Fatalf("%s: the setup left nothing to compare", name)
		}
	}
	triggersBefore := triggersOf(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0005_restore.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	for _, name := range slices.Sorted(maps.Keys(snapshots)) {
		t.Run(name+" are as they were", func(t *testing.T) {
			if got := rowsOf(t, d, snapshots[name]); !slices.Equal(got, before[name]) {
				t.Errorf("rows =\n%q\nwant\n%q", got, before[name])
			}
		})
	}

	t.Run("every trigger is kept as it was", func(t *testing.T) {
		after := triggersOf(t, d)
		if len(after) != len(triggersBefore) {
			t.Errorf("%d triggers, want %d", len(after), len(triggersBefore))
		}
		for _, name := range slices.Sorted(maps.Keys(triggersBefore)) {
			sql, ok := after[name]
			switch {
			case isCurrencyGuard(name):
				// Made again for item history by a later migration.
			case !ok:
				t.Errorf("trigger %s is gone", name)
			case sql != triggersBefore[name]:
				t.Errorf("trigger %s is now\n%s\nwas\n%s", name, sql, triggersBefore[name])
			}
		}
	})

	runEach(t, d, []allowedCase{
		{"add a purchase line with no currency", insertLine(1, lineSet{"line_no": "3", "item_id": "2"}), false},
		{"change a purchase line's cost with no currency", "UPDATE purchase_lines SET unit_cost = 5, version = 3 WHERE id = 1", false},
		{"add a sale line with no currency", insertSaleLine(1, lineSet{"line_no": "3", "item_id": "2"}), false},
		{"change a sale line's price with no currency", "UPDATE sale_lines SET unit_price = 40, version = 4 WHERE id = 1", false},
		{"set the currency", setUSD, true},

		{"add a purchase line with cause restore", insertLine(1, lineSet{"line_no": "3", "item_id": "2", "cause": "'restore'"}), true},
		{"add a purchase line with another cause", insertLine(1, lineSet{"line_no": "4", "item_id": "2", "cause": "'other'", "removed_at": "5"}), false},
		{"add a purchase line with a sale's cause", insertLine(1, lineSet{"line_no": "4", "item_id": "2", "cause": "'refund'", "removed_at": "5"}), false},
		{"set a purchase line's cause to restore", "UPDATE purchase_lines SET cause = 'restore', quantity = 9, version = 3, updated_at = 500 WHERE id = 1", true},
		{"set a purchase line's cause to another", "UPDATE purchase_lines SET cause = 'other', version = 4 WHERE id = 1", false},
		{"leave a purchase line's version alone", "UPDATE purchase_lines SET quantity = 7 WHERE id = 1", false},
		{"set the version a purchase line has", "UPDATE purchase_lines SET quantity = 7, version = 3 WHERE id = 1", false},
		{"change a purchase line's item", "UPDATE purchase_lines SET item_id = 2, version = 4 WHERE id = 1", false},
		{"delete a purchase line", "DELETE FROM purchase_lines WHERE id = 1", false},
		{"change purchase line history", "UPDATE purchase_lines_history SET quantity = 1", false},
		{"delete purchase line history", "DELETE FROM purchase_lines_history", false},
		{"change a purchase line's cost with a currency", "UPDATE purchase_lines SET unit_cost = 5, version = 4 WHERE id = 1", true},

		{"add a sale line with cause restore", insertSaleLine(1, lineSet{"line_no": "3", "item_id": "2", "cause": "'restore'"}), true},
		{"add a sale line with another cause", insertSaleLine(1, lineSet{"line_no": "4", "item_id": "2", "cause": "'other'", "removed_at": "5"}), false},
		{"add a sale line with a purchase's cause", insertSaleLine(1, lineSet{"line_no": "4", "item_id": "2", "cause": "'return'", "removed_at": "5"}), false},
		{"set a sale line's cause to restore", "UPDATE sale_lines SET cause = 'restore', version = 4, updated_at = 500 WHERE id = 1", true},
		{"set a sale line's cause to another", "UPDATE sale_lines SET cause = 'other', version = 5 WHERE id = 1", false},
		{"leave a sale line's version alone", "UPDATE sale_lines SET quantity = 2 WHERE id = 1", false},
		{"set the version a sale line has", "UPDATE sale_lines SET quantity = 2, version = 4 WHERE id = 1", false},
		{"change a sale line's item", "UPDATE sale_lines SET item_id = 2, version = 5 WHERE id = 1", false},
		{"delete a sale line", "DELETE FROM sale_lines WHERE id = 1", false},
		{"change sale line history", "UPDATE sale_lines_history SET quantity = 1", false},
		{"delete sale line history", "DELETE FROM sale_lines_history", false},
		{"change a sale line's price with a currency", "UPDATE sale_lines SET unit_price = 40, version = 5 WHERE id = 1", true},
	})

	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{
			"a purchase line's kept versions continue the history numbers",
			"SELECT history_id, version, quantity, coalesce(cause, 'none') FROM purchase_lines_history WHERE id = 1 ORDER BY version",
			[]string{"1|1|10|none", "3|2|8|return", "4|3|9|restore"},
		},
		{
			"a sale line's kept versions continue the history numbers",
			"SELECT history_id, version, unit_price, coalesce(cause, 'none') FROM sale_lines_history WHERE id = 1 ORDER BY version",
			[]string{"1|1|25|none", "2|2|30|recost", "4|3|30|refund", "5|4|30|restore"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsOf(t, d, tt.query); !slices.Equal(got, tt.want) {
				t.Errorf("rows = %q, want %q", got, tt.want)
			}
		})
	}
}
