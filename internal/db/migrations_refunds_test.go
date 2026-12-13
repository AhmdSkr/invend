package db_test

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func TestMigratingToRefundsKeepsLedgerRowsAndData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0005_restore.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		setUSD,
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (2, 'KIT-2', 'Kit', 0, 0)",
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (1, 1, 100, 100)",
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (2, 1, 150, 150)",
		"INSERT INTO sales (id, version, created_at, updated_at) VALUES (1, 1, 200, 200)",
		"INSERT INTO sales (id, version, created_at, updated_at) VALUES (2, 1, 250, 250)",
		"INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 10, 10, 1, 100, 100)",
		"INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (2, 1, 2, 2, 5, 4, 1, 100, 100)",
		"INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (3, 2, 1, 2, 6, 3, 1, 150, 150)",
		"UPDATE purchase_lines SET quantity = 8, returned = 2, cause = 'return', version = 2, updated_at = 300 WHERE id = 1",
		// Purchase 2 is voided.
		"UPDATE purchases SET voided_at = 450, version = 2, updated_at = 450 WHERE id = 2",
		"UPDATE purchase_lines SET removed_at = 450, cause = 'void', version = 2, updated_at = 450 WHERE id = 3",
		"INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 4, 25, 40, 1, 200, 200)",
		"INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (2, 2, 1, 2, 2, 25, 8, 1, 250, 250)",
		"UPDATE sale_lines SET quantity = 3, refunded = 1, cause = 'refund', version = 2, updated_at = 300 WHERE id = 1",
		// Sale 2 is voided, then restored.
		"UPDATE sales SET voided_at = 400, version = 2, updated_at = 400 WHERE id = 2",
		"UPDATE sale_lines SET removed_at = 400, cause = 'void', version = 2, updated_at = 400 WHERE id = 2",
		"UPDATE sales SET voided_at = NULL, version = 3, updated_at = 500 WHERE id = 2",
		"UPDATE sale_lines SET removed_at = NULL, cause = 'restore', version = 3, updated_at = 500 WHERE id = 2",
	} {
		if _, err := old.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	snapshots := map[string]string{
		"items":                 "SELECT * FROM items ORDER BY id",
		"purchases":             "SELECT * FROM purchases ORDER BY id",
		"purchase history":      "SELECT * FROM purchases_history ORDER BY history_id",
		"purchase lines":        "SELECT * FROM purchase_lines ORDER BY id",
		"purchase line history": "SELECT * FROM purchase_lines_history ORDER BY history_id",
		"sales":                 "SELECT * FROM sales ORDER BY id",
		"sale history":          "SELECT * FROM sales_history ORDER BY history_id",
		"sale lines":            "SELECT * FROM sale_lines ORDER BY id",
		"sale line history":     "SELECT * FROM sale_lines_history ORDER BY history_id",
		"corrected view rows":   "SELECT * FROM ledger_corrected ORDER BY item_id, kind, document_id, line_no",
		"recorded view rows":    "SELECT * FROM ledger_recorded ORDER BY item_id, kind, document_id, line_no, version",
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

	d, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0006_refunds_returns.sql"))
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
			if after[name] != triggersBefore[name] && !isCurrencyGuard(name) {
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

// returnTables names the tables and columns of a document that undoes part of
// another: a refund of a sale, or a return of a purchase.
type returnTables struct {
	name      string
	header    string
	lines     string
	source    string
	document  string
	target    string
	headerLog string
	linesLog  string
}

var refundTables = returnTables{
	name:      "refunds",
	header:    "refunds",
	lines:     "refund_lines",
	source:    "sale_id",
	document:  "refund_id",
	target:    "sale_line_id",
	headerLog: "refunds_history",
	linesLog:  "refund_lines_history",
}

var returnTablesOfPurchases = returnTables{
	name:      "purchase returns",
	header:    "purchase_returns",
	lines:     "purchase_return_lines",
	source:    "purchase_id",
	document:  "purchase_return_id",
	target:    "purchase_line_id",
	headerLog: "purchase_returns_history",
	linesLog:  "purchase_return_lines_history",
}

// insertHeader returns a statement adding document id, of source, made at 300.
func (k returnTables) insertHeader(id, source int) string {
	return fmt.Sprintf("INSERT INTO %s (id, %s, version, created_at, updated_at) VALUES (%d, %d, 1, 300, 300)",
		k.header, k.source, id, source)
}

// insertLine returns a statement adding a live line of quantity 1, made at
// 300, to document doc; cause is SQL, as NULL or 'restore'.
func (k returnTables) insertLine(doc, lineNo, target, item int, cause string) string {
	return fmt.Sprintf("INSERT INTO %s (%s, line_no, %s, item_id, quantity, cause, version, created_at, updated_at) VALUES (%d, %d, %d, %d, 1, %s, 1, 300, 300)",
		k.lines, k.document, k.target, doc, lineNo, target, item, cause)
}

// openSources opens a database with purchases and sales 1 and 2. Line 1 of
// each first document holds item 1, line 2 item 2; line 3 is the second
// document's, of item 1.
func openSources(t *testing.T) *db.DB {
	t.Helper()
	return openItems(t, setUSD,
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (1, 1, 100, 100), (2, 1, 100, 100)",
		"INSERT INTO sales (id, version, created_at, updated_at) VALUES (1, 1, 200, 200), (2, 1, 200, 200)",
		`INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at)
			VALUES (1, 1, 1, 1, 10, 10, 1, 100, 100), (2, 1, 2, 2, 10, 10, 1, 100, 100), (3, 2, 1, 1, 5, 10, 1, 100, 100)`,
		`INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at)
			VALUES (1, 1, 1, 1, 4, 25, 40, 1, 200, 200), (2, 1, 2, 2, 2, 25, 20, 1, 200, 200), (3, 2, 1, 1, 1, 25, 10, 1, 200, 200)`,
	)
}

func TestRefundAndReturnRowsAreChecked(t *testing.T) {
	for _, k := range []returnTables{refundTables, returnTablesOfPurchases} {
		t.Run(k.name, func(t *testing.T) {
			d := openSources(t)
			runEach(t, d, []allowedCase{
				{"an empty note", fmt.Sprintf("INSERT INTO %s (%s, note, version, created_at, updated_at) VALUES (1, '', 1, 0, 0)", k.header, k.source), false},
				{"a missing source", k.insertHeader(1, 99), false},
				{"a document", k.insertHeader(1, 1), true},
				{"a line naming a line of its source", k.insertLine(1, 1, 1, 1, "NULL"), true},
				{"a line naming a line of another source", k.insertLine(1, 2, 3, 1, "NULL"), false},
				{"a line with an item not its target's", k.insertLine(1, 2, 2, 1, "NULL"), false},
				{"a line naming a missing line", k.insertLine(1, 2, 99, 1, "NULL"), false},
				{"a second live line for the same target", k.insertLine(1, 2, 1, 1, "NULL"), false},
				{"another cause", k.insertLine(1, 2, 2, 2, "'bogus'"), false},
				{"remove the first line", fmt.Sprintf("UPDATE %s SET removed_at = 400, cause = 'edit', version = 2, updated_at = 400 WHERE id = 1", k.lines), true},
				{"the target again once its line is removed", k.insertLine(1, 2, 1, 1, "'restore'"), true},
				{"the removed line's number again", k.insertLine(1, 1, 2, 2, "NULL"), false},
			})
			want := []string{"1|1|1|1|1|edit|2|400", "2|2|1|1|1|restore|1|<nil>"}
			query := fmt.Sprintf("SELECT id, line_no, %s, item_id, quantity, cause, version, removed_at FROM %s ORDER BY id", k.target, k.lines)
			if got := rowsOf(t, d, query); !slices.Equal(got, want) {
				t.Errorf("lines = %q, want %q", got, want)
			}
		})
	}
}

func TestRefundAndReturnUpdatesKeepHistory(t *testing.T) {
	for _, k := range []returnTables{refundTables, returnTablesOfPurchases} {
		t.Run(k.name, func(t *testing.T) {
			d := openSources(t)
			for _, s := range []string{k.insertHeader(1, 1), k.insertHeader(2, 1), k.insertLine(1, 1, 1, 1, "NULL")} {
				if _, err := d.ExecContext(t.Context(), s); err != nil {
					t.Fatalf("%s: %v", s, err)
				}
			}
			runEach(t, d, []allowedCase{
				{"leave a document's version alone", fmt.Sprintf("UPDATE %s SET note = 'a' WHERE id = 1", k.header), false},
				{"raise a document's version", fmt.Sprintf("UPDATE %s SET note = 'a', version = 2, updated_at = 500 WHERE id = 1", k.header), true},
				{"move a document to another source", fmt.Sprintf("UPDATE %s SET %s = 2, version = 3 WHERE id = 1", k.header, k.source), false},
				{"leave a line's version alone", fmt.Sprintf("UPDATE %s SET quantity = 2 WHERE id = 1", k.lines), false},
				{"raise a line's version", fmt.Sprintf("UPDATE %s SET quantity = 2, cause = 'edit', version = 2, updated_at = 500 WHERE id = 1", k.lines), true},
				{"move a line to another document", fmt.Sprintf("UPDATE %s SET %s = 2, version = 3 WHERE id = 1", k.lines, k.document), false},
				{"move a line to another target", fmt.Sprintf("UPDATE %s SET %s = 2, version = 3 WHERE id = 1", k.lines, k.target), false},
				{"move a line to another item", fmt.Sprintf("UPDATE %s SET item_id = 2, version = 3 WHERE id = 1", k.lines), false},
				{"delete a document", fmt.Sprintf("DELETE FROM %s WHERE id = 1", k.header), false},
				{"delete a line", "DELETE FROM " + k.lines, false},
				{"change document history", fmt.Sprintf("UPDATE %s SET note = 'x'", k.headerLog), false},
				{"delete document history", "DELETE FROM " + k.headerLog, false},
				{"change line history", fmt.Sprintf("UPDATE %s SET quantity = 9", k.linesLog), false},
				{"delete line history", "DELETE FROM " + k.linesLog, false},
			})

			tests := []struct {
				name  string
				query string
				want  string
			}{
				{"the document kept", fmt.Sprintf("SELECT id, %s, note, voided_at, version, created_at, updated_at FROM %s", k.source, k.headerLog), "1|1|<nil>|<nil>|1|300|300"},
				{"the document now", fmt.Sprintf("SELECT id, %s, note, voided_at, version, created_at, updated_at FROM %s WHERE id = 1", k.source, k.header), "1|1|a|<nil>|2|300|500"},
				{"the line kept", fmt.Sprintf("SELECT id, %s, line_no, %s, item_id, quantity, cause, version, removed_at, created_at, updated_at FROM %s", k.document, k.target, k.linesLog), "1|1|1|1|1|1|<nil>|1|<nil>|300|300"},
				{"the line now", fmt.Sprintf("SELECT id, %s, line_no, %s, item_id, quantity, cause, version, removed_at, created_at, updated_at FROM %s", k.document, k.target, k.lines), "1|1|1|1|1|2|edit|2|<nil>|300|500"},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					if got := rowsOf(t, d, tt.query); !slices.Equal(got, []string{tt.want}) {
						t.Errorf("rows = %q, want %q", got, tt.want)
					}
				})
			}
		})
	}
}

func TestLedgerViewsBringRefundsBackAndTakeReturnsOut(t *testing.T) {
	d := openSources(t)
	for _, s := range []string{
		refundTables.insertHeader(1, 1),
		returnTablesOfPurchases.insertHeader(1, 1),
		"INSERT INTO refund_lines (id, refund_id, line_no, sale_line_id, item_id, quantity, version, created_at, updated_at) VALUES (1, 1, 1, 1, 1, 3, 1, 300, 300)",
		"INSERT INTO purchase_return_lines (id, purchase_return_id, line_no, purchase_line_id, item_id, quantity, version, created_at, updated_at) VALUES (1, 1, 1, 1, 1, 2, 1, 300, 300)",
		// What a sale line counts as refunded moves no stock of its own.
		"UPDATE sale_lines SET refunded = 3, cause = 'refund', version = 2, updated_at = 300 WHERE id = 1",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	// The first documents only: the second ones are not refunded or returned.
	const (
		corrected = "SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_corrected WHERE item_id = 1 AND document_id = 1 ORDER BY at, kind"
		recorded  = "SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_recorded WHERE item_id = 1 AND document_id = 1 ORDER BY at, kind, version"
	)
	// Corrected shows the sale line's current version; recorded has no row for
	// the version that changed only what is refunded.
	views := []struct {
		name  string
		query string
		want  []string
	}{
		{
			"live lines in corrected",
			corrected,
			[]string{"1|purchase|1|1|1|100|10", "1|sale|1|1|2|200|-4", "1|refund|1|1|1|300|3", "1|return|1|1|1|300|-2"},
		},
		{
			"live lines in recorded",
			recorded,
			[]string{"1|purchase|1|1|1|100|10", "1|sale|1|1|1|200|-4", "1|refund|1|1|1|300|3", "1|return|1|1|1|300|-2"},
		},
	}
	for _, v := range views {
		t.Run(v.name, func(t *testing.T) {
			if got := rowsOf(t, d, v.query); !slices.Equal(got, v.want) {
				t.Errorf("rows =\n%q\nwant\n%q", got, v.want)
			}
		})
	}

	for _, s := range []string{
		"UPDATE refunds SET voided_at = 500, version = 2, updated_at = 500 WHERE id = 1",
		"UPDATE refund_lines SET removed_at = 500, cause = 'void', version = 2, updated_at = 500 WHERE id = 1",
		"UPDATE purchase_returns SET voided_at = 600, version = 2, updated_at = 600 WHERE id = 1",
		"UPDATE purchase_return_lines SET removed_at = 600, cause = 'void', version = 2, updated_at = 600 WHERE id = 1",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{
			"corrected drops voided lines",
			corrected,
			[]string{"1|purchase|1|1|1|100|10", "1|sale|1|1|2|200|-4"},
		},
		{
			"recorded keeps each first row and reverses it when voided",
			recorded,
			[]string{
				"1|purchase|1|1|1|100|10",
				"1|sale|1|1|1|200|-4",
				"1|refund|1|1|1|300|3",
				"1|return|1|1|1|300|-2",
				"1|refund|1|1|2|500|-3",
				"1|return|1|1|2|600|2",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsOf(t, d, tt.query); !slices.Equal(got, tt.want) {
				t.Errorf("rows =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}
