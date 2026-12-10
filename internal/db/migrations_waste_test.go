package db_test

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func TestMigratingToWasteAndStocktakesKeepsLedgerRowsAndData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0006_refunds_returns.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		setUSD,
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (1, 1, 100, 100)",
		"INSERT INTO sales (id, version, created_at, updated_at) VALUES (1, 1, 200, 200)",
		`INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at)
			VALUES (1, 1, 1, 1, 10, 10, 1, 100, 100)`,
		`INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at)
			VALUES (1, 1, 1, 1, 4, 25, 40, 1, 200, 200)`,
		"INSERT INTO refunds (id, sale_id, version, created_at, updated_at) VALUES (1, 1, 1, 300, 300)",
		`INSERT INTO refund_lines (id, refund_id, line_no, sale_line_id, item_id, quantity, version, created_at, updated_at)
			VALUES (1, 1, 1, 1, 1, 1, 1, 300, 300)`,
		"UPDATE sale_lines SET quantity = 3, cause = 'edit', version = 2, updated_at = 400 WHERE id = 1",
	} {
		if _, err := old.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	snapshots := map[string]string{
		"items":               "SELECT * FROM items ORDER BY id",
		"purchase lines":      "SELECT * FROM purchase_lines ORDER BY id",
		"sale lines":          "SELECT * FROM sale_lines ORDER BY id",
		"sale line history":   "SELECT * FROM sale_lines_history ORDER BY history_id",
		"refund lines":        "SELECT * FROM refund_lines ORDER BY id",
		"corrected view rows": "SELECT * FROM ledger_corrected ORDER BY item_id, kind, document_id, line_no",
		"recorded view rows":  "SELECT * FROM ledger_recorded ORDER BY item_id, kind, document_id, line_no, version",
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

	d, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0007_waste_stocktakes.sql"))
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
		for _, name := range slices.Sorted(maps.Keys(triggersBefore)) {
			if after[name] != triggersBefore[name] {
				t.Errorf("trigger %s is now\n%s\nwas\n%s", name, after[name], triggersBefore[name])
			}
		}
	})

	t.Run("no foreign key is broken", func(t *testing.T) {
		if got := rowsOf(t, d, "PRAGMA foreign_key_check"); len(got) != 0 {
			t.Errorf("broken references = %q", got)
		}
	})
}

const (
	insertWaste = "INSERT INTO wastes (id, note, version, created_at, updated_at) VALUES (1, 'spoiled', 1, 300, 300)"

	insertStocktake = "INSERT INTO stocktakes (id, note, version, created_at, updated_at) VALUES (1, 'count', 1, 300, 300)"

	insertWasteLine = `INSERT INTO waste_lines (id, waste_id, line_no, item_id, quantity, line_cost, version, created_at, updated_at)
		VALUES (1, 1, 1, 1, 2, 20, 1, 300, 300)`

	insertStocktakeLine = `INSERT INTO stocktake_lines
		(id, stocktake_id, line_no, item_id, expected, counted, unit_cost, line_cost, version, created_at, updated_at)
		VALUES (1, 1, 1, 1, 5, 7, 10, 20, 1, 300, 300)`
)

func TestWasteAndStocktakeRowsAreChecked(t *testing.T) {
	tests := []struct {
		name    string
		stmt    string
		allowed bool
	}{
		{"a waste", "INSERT INTO wastes (note, version, created_at, updated_at) VALUES ('spoiled', 1, 0, 0)", true},
		{"a waste with an empty note", "INSERT INTO wastes (note, version, created_at, updated_at) VALUES ('', 1, 0, 0)", false},
		{"a waste with no note", "INSERT INTO wastes (version, created_at, updated_at) VALUES (1, 0, 0)", false},
		{"a waste with version zero", "INSERT INTO wastes (note, version, created_at, updated_at) VALUES ('a', 0, 0, 0)", false},
		{"a stocktake", "INSERT INTO stocktakes (note, version, created_at, updated_at) VALUES ('count', 1, 0, 0)", true},
		{"a stocktake with an empty note", "INSERT INTO stocktakes (note, version, created_at, updated_at) VALUES ('', 1, 0, 0)", false},
		{"a stocktake with no note", "INSERT INTO stocktakes (version, created_at, updated_at) VALUES (1, 0, 0)", false},
		{"a stocktake with version zero", "INSERT INTO stocktakes (note, version, created_at, updated_at) VALUES ('a', 0, 0, 0)", false},
		{"a waste line", insertWasteLine, true},
		{
			"a waste line of quantity zero",
			"UPDATE waste_lines SET quantity = 0, version = 2 WHERE id = 1",
			false,
		},
		{
			"a waste line number zero",
			"UPDATE waste_lines SET line_no = 0, version = 2 WHERE id = 1",
			false,
		},
		{
			"a waste line number 201",
			"UPDATE waste_lines SET line_no = 201, version = 2 WHERE id = 1",
			false,
		},
		{
			"a waste line number 200",
			"UPDATE waste_lines SET line_no = 200, version = 2 WHERE id = 1",
			true,
		},
		{
			"a waste line with another cause",
			"UPDATE waste_lines SET cause = 'bogus', version = 2 WHERE id = 1",
			false,
		},
		{
			"a waste line with a restore cause",
			"UPDATE waste_lines SET cause = 'restore', version = 2 WHERE id = 1",
			true,
		},
		{
			"a waste line with a negative cost",
			"UPDATE waste_lines SET line_cost = -1, version = 2 WHERE id = 1",
			false,
		},
		{
			"a second live waste line for an item",
			`INSERT INTO waste_lines (waste_id, line_no, item_id, quantity, line_cost, version, created_at, updated_at)
				VALUES (1, 2, 1, 1, 1, 1, 0, 0)`,
			false,
		},
		{
			"a waste line for another item",
			`INSERT INTO waste_lines (waste_id, line_no, item_id, quantity, line_cost, version, created_at, updated_at)
				VALUES (1, 2, 2, 1, 1, 1, 0, 0)`,
			true,
		},
		{
			"a waste line moved to another item",
			"UPDATE waste_lines SET item_id = 2, version = 2 WHERE id = 1",
			false,
		},
		{"a stocktake line", insertStocktakeLine, true},
		{
			"a stocktake line with a negative count",
			"UPDATE stocktake_lines SET counted = -1, unit_cost = NULL, version = 2 WHERE id = 1",
			false,
		},
		{
			"a stocktake line with a negative expectation",
			"UPDATE stocktake_lines SET expected = -1, version = 2 WHERE id = 1",
			false,
		},
		{
			"a stocktake line number zero",
			"UPDATE stocktake_lines SET line_no = 0, version = 2 WHERE id = 1",
			false,
		},
		{
			"a stocktake line number 201",
			"UPDATE stocktake_lines SET line_no = 201, version = 2 WHERE id = 1",
			false,
		},
		{
			"a stocktake line with another cause",
			"UPDATE stocktake_lines SET cause = 'bogus', version = 2 WHERE id = 1",
			false,
		},
		{
			"a cost on a count equal to the expectation",
			"UPDATE stocktake_lines SET counted = 5, version = 2 WHERE id = 1",
			false,
		},
		{
			"a cost on a count below the expectation",
			"UPDATE stocktake_lines SET counted = 4, version = 2 WHERE id = 1",
			false,
		},
		{
			"no cost on a count below the expectation",
			"UPDATE stocktake_lines SET counted = 4, unit_cost = NULL, version = 2 WHERE id = 1",
			true,
		},
		{
			"no cost on a count equal to the expectation",
			"UPDATE stocktake_lines SET counted = 5, unit_cost = NULL, version = 2 WHERE id = 1",
			true,
		},
		{
			"a unit cost over the limit",
			"UPDATE stocktake_lines SET unit_cost = 1000000000001, version = 2 WHERE id = 1",
			false,
		},
		{
			"a negative unit cost",
			"UPDATE stocktake_lines SET unit_cost = -1, version = 2 WHERE id = 1",
			false,
		},
		{
			"a stocktake line moved to another item",
			"UPDATE stocktake_lines SET item_id = 2, version = 2 WHERE id = 1",
			false,
		},
		{
			"a second live stocktake line for an item",
			`INSERT INTO stocktake_lines (stocktake_id, line_no, item_id, expected, counted, line_cost, version, created_at, updated_at)
				VALUES (1, 2, 1, 1, 1, 0, 1, 0, 0)`,
			false,
		},
		{"leaving a waste's version alone", "UPDATE wastes SET note = 'a' WHERE id = 1", false},
		{"deleting a waste", "DELETE FROM wastes WHERE id = 1", false},
		{"deleting a waste line", "DELETE FROM waste_lines WHERE id = 1", false},
		{"leaving a stocktake's version alone", "UPDATE stocktakes SET note = 'a' WHERE id = 1", false},
		{"deleting a stocktake", "DELETE FROM stocktakes WHERE id = 1", false},
		{"deleting a stocktake line", "DELETE FROM stocktake_lines WHERE id = 1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setup := []string{setUSD, insertWaste, insertStocktake}
			if tt.stmt != insertWasteLine && tt.stmt != insertStocktakeLine {
				setup = append(setup, insertWasteLine, insertStocktakeLine)
			}
			d := openItems(t, setup...)
			_, err := d.ExecContext(t.Context(), tt.stmt)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
}

func TestWasteAndStocktakeCostsNeedTheCurrency(t *testing.T) {
	tests := []struct {
		name    string
		setup   []string
		stmt    string
		allowed bool
	}{
		{"a waste line before the currency", []string{insertWaste}, insertWasteLine, false},
		{"a waste line after the currency", []string{setUSD, insertWaste}, insertWasteLine, true},
		{"a stocktake line before the currency", []string{insertStocktake}, insertStocktakeLine, false},
		{"a stocktake line after the currency", []string{setUSD, insertStocktake}, insertStocktakeLine, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openItems(t, tt.setup...)
			_, err := d.ExecContext(t.Context(), tt.stmt)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
}

func TestWasteAndStocktakeUpdatesKeepHistory(t *testing.T) {
	d := openItems(t, setUSD, insertWaste, insertStocktake, insertWasteLine, insertStocktakeLine,
		"UPDATE wastes SET note = 'lost', voided_at = 500, version = 2, updated_at = 500 WHERE id = 1",
		"UPDATE waste_lines SET quantity = 3, line_cost = 30, cause = 'edit', version = 2, updated_at = 500 WHERE id = 1",
		"UPDATE stocktakes SET note = 'recount', version = 2, updated_at = 500 WHERE id = 1",
		"UPDATE stocktake_lines SET counted = 8, cause = 'edit', version = 2, updated_at = 500 WHERE id = 1",
	)

	tests := []struct {
		name  string
		query string
		want  string
	}{
		{"the waste kept", "SELECT id, note, voided_at, version, created_at, updated_at FROM wastes_history", "1|spoiled|<nil>|1|300|300"},
		{"the waste now", "SELECT id, note, voided_at, version, created_at, updated_at FROM wastes", "1|lost|500|2|300|500"},
		{
			"the waste line kept",
			"SELECT id, waste_id, line_no, item_id, quantity, line_cost, cause, version, removed_at FROM waste_lines_history",
			"1|1|1|1|2|20|<nil>|1|<nil>",
		},
		{
			"the waste line now",
			"SELECT id, waste_id, line_no, item_id, quantity, line_cost, cause, version, removed_at FROM waste_lines",
			"1|1|1|1|3|30|edit|2|<nil>",
		},
		{"the stocktake kept", "SELECT id, note, voided_at, version, created_at, updated_at FROM stocktakes_history", "1|count|<nil>|1|300|300"},
		{"the stocktake now", "SELECT id, note, voided_at, version, created_at, updated_at FROM stocktakes", "1|recount|<nil>|2|300|500"},
		{
			"the stocktake line kept",
			"SELECT id, stocktake_id, line_no, item_id, expected, counted, unit_cost, line_cost, cause, version FROM stocktake_lines_history",
			"1|1|1|1|5|7|10|20|<nil>|1",
		},
		{
			"the stocktake line now",
			"SELECT id, stocktake_id, line_no, item_id, expected, counted, unit_cost, line_cost, cause, version FROM stocktake_lines",
			"1|1|1|1|5|8|10|20|edit|2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsOf(t, d, tt.query); !slices.Equal(got, []string{tt.want}) {
				t.Errorf("rows = %q, want %q", got, tt.want)
			}
		})
	}

	immutable := []struct {
		name string
		stmt string
	}{
		{"changing waste history", "UPDATE wastes_history SET note = 'x'"},
		{"deleting waste history", "DELETE FROM wastes_history"},
		{"changing waste line history", "UPDATE waste_lines_history SET quantity = 9"},
		{"deleting waste line history", "DELETE FROM waste_lines_history"},
		{"changing stocktake history", "UPDATE stocktakes_history SET note = 'x'"},
		{"deleting stocktake history", "DELETE FROM stocktakes_history"},
		{"changing stocktake line history", "UPDATE stocktake_lines_history SET counted = 9"},
		{"deleting stocktake line history", "DELETE FROM stocktake_lines_history"},
	}
	for _, tt := range immutable {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			if _, err := d.ExecContext(t.Context(), tt.stmt); err == nil {
				t.Error("allowed, want refused")
			}
		})
	}
}

func TestLedgerViewsTakeWasteOutAndSetStocktakeChanges(t *testing.T) {
	d := openItems(t, setUSD,
		"INSERT INTO wastes (id, note, version, created_at, updated_at) VALUES (1, 'spoiled', 1, 300, 300)",
		"INSERT INTO stocktakes (id, note, version, created_at, updated_at) VALUES (1, 'count', 1, 400, 400)",
		"INSERT INTO waste_lines (id, waste_id, line_no, item_id, quantity, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 2, 20, 1, 300, 300)",
		// Item 1 was found short; item 2 was found as expected, so moves nothing.
		"INSERT INTO stocktake_lines (id, stocktake_id, line_no, item_id, expected, counted, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 5, 3, 0, 1, 400, 400)",
		"INSERT INTO stocktake_lines (id, stocktake_id, line_no, item_id, expected, counted, line_cost, version, created_at, updated_at) VALUES (2, 1, 2, 2, 5, 5, 0, 1, 400, 400)",
	)
	const (
		corrected = "SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_corrected ORDER BY item_id, at, kind"
		recorded  = "SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_recorded ORDER BY item_id, at, kind, version"
	)
	steps := []struct {
		name      string
		stmts     []string
		corrected []string
		recorded  []string
	}{
		{
			"lines as made",
			nil,
			[]string{"1|waste|1|1|1|300|-2", "1|stocktake|1|1|1|400|-2"},
			[]string{"1|waste|1|1|1|300|-2", "1|stocktake|1|1|1|400|-2"},
		},
		{
			"a stocktake line found more",
			[]string{"UPDATE stocktake_lines SET counted = 9, unit_cost = 10, line_cost = 40, cause = 'edit', version = 2, updated_at = 500 WHERE id = 1"},
			[]string{"1|waste|1|1|1|300|-2", "1|stocktake|1|1|2|400|4"},
			[]string{"1|waste|1|1|1|300|-2", "1|stocktake|1|1|1|400|-2", "1|stocktake|1|1|2|500|6"},
		},
		{
			"a stocktake line found less where none was found",
			[]string{"UPDATE stocktake_lines SET counted = 4, cause = 'edit', version = 2, updated_at = 600 WHERE id = 2"},
			[]string{"1|waste|1|1|1|300|-2", "1|stocktake|1|1|2|400|4", "2|stocktake|1|2|2|400|-1"},
			[]string{
				"1|waste|1|1|1|300|-2", "1|stocktake|1|1|1|400|-2", "1|stocktake|1|1|2|500|6",
				"2|stocktake|1|2|2|600|-1",
			},
		},
		{
			"a recost of a waste line moves nothing",
			[]string{"UPDATE waste_lines SET line_cost = 25, cause = 'recost', version = 2, updated_at = 700 WHERE id = 1"},
			[]string{"1|waste|1|1|2|300|-2", "1|stocktake|1|1|2|400|4", "2|stocktake|1|2|2|400|-1"},
			[]string{
				"1|waste|1|1|1|300|-2", "1|stocktake|1|1|1|400|-2", "1|stocktake|1|1|2|500|6",
				"2|stocktake|1|2|2|600|-1",
			},
		},
		{
			"voided lines",
			[]string{
				"UPDATE waste_lines SET removed_at = 800, cause = 'void', version = 3, updated_at = 800 WHERE id = 1",
				"UPDATE stocktake_lines SET removed_at = 800, cause = 'void', version = 3, updated_at = 800 WHERE id = 1",
			},
			[]string{"2|stocktake|1|2|2|400|-1"},
			[]string{
				"1|waste|1|1|1|300|-2", "1|stocktake|1|1|1|400|-2", "1|stocktake|1|1|2|500|6",
				"2|stocktake|1|2|2|600|-1", "1|waste|1|1|3|800|2", "1|stocktake|1|1|3|800|-4",
			},
		},
	}
	// The steps build on each other, and each states what both views hold then.
	for _, step := range steps {
		for _, s := range step.stmts {
			if _, err := d.ExecContext(t.Context(), s); err != nil {
				t.Fatalf("%s: %s: %v", step.name, s, err)
			}
		}
		t.Run(step.name+" in corrected", func(t *testing.T) {
			if got := rowsOf(t, d, corrected); !slices.Equal(got, step.corrected) {
				t.Errorf("rows =\n%q\nwant\n%q", got, step.corrected)
			}
		})
		t.Run(step.name+" in recorded", func(t *testing.T) {
			got := rowsOf(t, d, recorded)
			slices.Sort(got)
			want := slices.Sorted(slices.Values(step.recorded))
			if !slices.Equal(got, want) {
				t.Errorf("rows =\n%q\nwant\n%q", got, want)
			}
		})
	}
}
