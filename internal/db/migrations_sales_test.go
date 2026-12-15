package db_test

import (
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/AhmdSkr/invend/internal/db"
)

// manySales makes sales 1 to 60, so a case can use a sale of its own and not
// meet another case's lines.
const manySales = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 60)
	INSERT INTO sales (id, version, created_at, updated_at) SELECT i, 1, 0, 0 FROM n`

var saleLineColumns = []string{"line_no", "item_id", "quantity", "refunded", "unit_price", "line_cost", "cause", "version", "removed_at"}

var saleLineDefaults = lineSet{
	"line_no": "1", "item_id": "1", "quantity": "1", "refunded": "0", "unit_price": "1", "line_cost": "0",
	"cause": "NULL", "version": "1", "removed_at": "NULL",
}

// insertSaleLine returns a statement adding a line to a sale; set replaces
// the default of any column it names.
func insertSaleLine(sale int, set lineSet) string {
	cols := []string{"sale_id", "created_at", "updated_at"}
	vals := []string{strconv.Itoa(sale), "0", "0"}
	for _, c := range saleLineColumns {
		v, ok := set[c]
		if !ok {
			v = saleLineDefaults[c]
		}
		cols = append(cols, c)
		vals = append(vals, v)
	}
	return "INSERT INTO sale_lines (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")"
}

func TestSaleColumnsAreChecked(t *testing.T) {
	d := openItems(t)
	const insert = "INSERT INTO sales (version, created_at, updated_at, "
	runEach(t, d, []allowedCase{
		{"an empty client", insert + "client) VALUES (1, 0, 0, '')", false},
		{"an empty reference", insert + "reference) VALUES (1, 0, 0, '')", false},
		{"an empty note", insert + "note) VALUES (1, 0, 0, '')", false},
		{"no version", "INSERT INTO sales (created_at, updated_at) VALUES (0, 0)", false},
		{"version zero", "INSERT INTO sales (version, created_at, updated_at) VALUES (0, 0, 0)", false},
		{"no created time", "INSERT INTO sales (version, updated_at) VALUES (1, 0)", false},
		{"no updated time", "INSERT INTO sales (version, created_at) VALUES (1, 0)", false},
		{"no optional fields", "INSERT INTO sales (version, created_at, updated_at) VALUES (1, 0, 0)", true},
		{"every optional field", insert + "client, reference, note, voided_at) VALUES (1, 0, 0, 'Ann', 'REC-1', 'paid', 5)", true},
	})
}

func TestSaleLineColumnsAreChecked(t *testing.T) {
	d := openItems(t, setUSD, manySales)
	tests := []allowedCase{
		{"quantity zero", insertSaleLine(1, lineSet{"quantity": "0"}), false},
		{"a negative quantity", insertSaleLine(2, lineSet{"quantity": "-1"}), false},
		{"quantity over the limit", insertSaleLine(3, lineSet{"quantity": "1000000001"}), false},
		{"quantity as text", insertSaleLine(4, lineSet{"quantity": "'two'"}), false},
		{"quantity at the limit", insertSaleLine(5, lineSet{"quantity": "1000000000"}), true},
		{"refunded over the quantity", insertSaleLine(6, lineSet{"quantity": "3", "refunded": "4"}), false},
		{"a negative refunded", insertSaleLine(7, lineSet{"refunded": "-1"}), false},
		{"all refunded", insertSaleLine(8, lineSet{"quantity": "3", "refunded": "3"}), true},
		{"price zero", insertSaleLine(9, lineSet{"unit_price": "0"}), false},
		{"a negative price", insertSaleLine(10, lineSet{"unit_price": "-1"}), false},
		{"price over the limit", insertSaleLine(11, lineSet{"unit_price": "1000000000001"}), false},
		{"price as text", insertSaleLine(12, lineSet{"unit_price": "'ten'"}), false},
		{"price at the limit", insertSaleLine(13, lineSet{"unit_price": "1000000000000"}), true},
		{"a product at the limit", insertSaleLine(14, lineSet{"quantity": "2", "unit_price": "500000000000"}), true},
		{"a product one over the limit", insertSaleLine(15, lineSet{"quantity": "2", "unit_price": "500000000001"}), false},
		{"the largest quantity at the price that fits", insertSaleLine(16, lineSet{"quantity": "1000000000", "unit_price": "1000"}), true},
		{"the largest quantity one price step over", insertSaleLine(17, lineSet{"quantity": "1000000000", "unit_price": "1001"}), false},
		{"a product too big for an integer", insertSaleLine(18, lineSet{"quantity": "1000000000", "unit_price": "1000000000000"}), false},
		{"no line cost", insertSaleLine(19, lineSet{"line_cost": "NULL"}), false},
		{"a negative line cost", insertSaleLine(20, lineSet{"line_cost": "-1"}), false},
		{"line cost over the limit", insertSaleLine(21, lineSet{"line_cost": "9007199254740992"}), false},
		{"line cost as text", insertSaleLine(22, lineSet{"line_cost": "'ten'"}), false},
		{"line cost at the limit", insertSaleLine(23, lineSet{"line_cost": "9007199254740991"}), true},
		{"line number zero", insertSaleLine(24, lineSet{"line_no": "0"}), false},
		{"line number 201", insertSaleLine(25, lineSet{"line_no": "201"}), false},
		{"line number 200", insertSaleLine(26, lineSet{"line_no": "200"}), true},
		{"line number 1", insertSaleLine(27, lineSet{"line_no": "1"}), true},
		{"cause edit", insertSaleLine(28, lineSet{"cause": "'edit'"}), true},
		{"cause refund", insertSaleLine(29, lineSet{"cause": "'refund'"}), true},
		{"cause recost", insertSaleLine(30, lineSet{"cause": "'recost'"}), true},
		{"cause void", insertSaleLine(31, lineSet{"cause": "'void'"}), true},
		{"a purchase's cause", insertSaleLine(32, lineSet{"cause": "'return'"}), false},
		{"another cause", insertSaleLine(33, lineSet{"cause": "'other'"}), false},
		{"an empty cause", insertSaleLine(34, lineSet{"cause": "''"}), false},
		{"version zero", insertSaleLine(35, lineSet{"version": "0"}), false},
		{"a line starting past version one", insertSaleLine(36, lineSet{"version": "3"}), true},
		{"a missing item", insertSaleLine(37, lineSet{"item_id": "99"}), false},
		{"a missing sale", insertSaleLine(99, lineSet{}), false},
		{"a removed line", insertSaleLine(38, lineSet{"removed_at": "5", "cause": "'edit'"}), true},
	}
	runEach(t, d, tests)

	t.Run("no version", func(t *testing.T) {
		_, err := d.ExecContext(t.Context(),
			"INSERT INTO sale_lines (sale_id, line_no, item_id, quantity, unit_price, line_cost, created_at, updated_at) VALUES (39, 1, 1, 1, 1, 0, 0, 0)")
		if err == nil {
			t.Error("a line with no version was stored")
		}
	})
}

func TestSaleLinesAreUniqueOnNumberAndOnLiveItem(t *testing.T) {
	const insertItem3 = "INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (3, 'KIT-3', 'Kit', 0, 0)"
	d := openItems(t, setUSD, insertItem3, manySales, insertSaleLine(1, lineSet{"line_no": "1", "item_id": "1"}))
	runEach(t, d, []allowedCase{
		{"the same item on another line", insertSaleLine(1, lineSet{"line_no": "2", "item_id": "1"}), false},
		{"the same number for another item", insertSaleLine(1, lineSet{"line_no": "1", "item_id": "2"}), false},
		{"another item on another line", insertSaleLine(1, lineSet{"line_no": "2", "item_id": "2"}), true},
		{"the same item in another sale", insertSaleLine(2, lineSet{"line_no": "1", "item_id": "1"}), true},
		{"remove the first line", "UPDATE sale_lines SET removed_at = 5, version = 2 WHERE sale_id = 1 AND line_no = 1", true},
		{"the item again once its line is removed", insertSaleLine(1, lineSet{"line_no": "3", "item_id": "1"}), true},
		{"the removed line's number for another item", insertSaleLine(1, lineSet{"line_no": "1", "item_id": "3"}), false},
		{"the item a third time", insertSaleLine(1, lineSet{"line_no": "4", "item_id": "1"}), false},
	})
}

func TestSaleUpdatesMustRaiseTheVersion(t *testing.T) {
	d := openItems(t, setUSD, manySales, insertSaleLine(1, lineSet{}))
	t.Run("sales", func(t *testing.T) {
		runEach(t, d, []allowedCase{
			{"leave the version alone", "UPDATE sales SET note = 'a' WHERE id = 1", false},
			{"set the version it has", "UPDATE sales SET note = 'a', version = 1 WHERE id = 1", false},
			{"raise it by two", "UPDATE sales SET note = 'a', version = 3 WHERE id = 1", true},
			{"lower it", "UPDATE sales SET note = 'b', version = 2 WHERE id = 1", false},
			{"keep it", "UPDATE sales SET note = 'b', version = 3 WHERE id = 1", false},
			{"raise it by one", "UPDATE sales SET note = 'b', version = 4 WHERE id = 1", true},
			{"change no field and no version", "UPDATE sales SET id = id WHERE id = 1", false},
		})
		if got, want := rowsOf(t, d, "SELECT version FROM sales_history WHERE id = 1 ORDER BY version"), []string{"1", "3"}; !slices.Equal(got, want) {
			t.Errorf("history versions = %v, want %v: only accepted updates are kept", got, want)
		}
		if got := rowsOf(t, d, "SELECT version FROM sales WHERE id = 1"); !slices.Equal(got, []string{"4"}) {
			t.Errorf("version = %v, want the 4 the code set", got)
		}
	})
	t.Run("lines", func(t *testing.T) {
		runEach(t, d, []allowedCase{
			{"leave the version alone", "UPDATE sale_lines SET quantity = 2 WHERE sale_id = 1", false},
			{"set the version it has", "UPDATE sale_lines SET quantity = 2, version = 1 WHERE sale_id = 1", false},
			{"raise it by two", "UPDATE sale_lines SET quantity = 2, version = 3 WHERE sale_id = 1", true},
			{"lower it", "UPDATE sale_lines SET quantity = 3, version = 2 WHERE sale_id = 1", false},
			{"keep it", "UPDATE sale_lines SET quantity = 3, version = 3 WHERE sale_id = 1", false},
			{"raise it by one", "UPDATE sale_lines SET quantity = 3, version = 4 WHERE sale_id = 1", true},
		})
		if got, want := rowsOf(t, d, "SELECT version FROM sale_lines_history ORDER BY version"), []string{"1", "3"}; !slices.Equal(got, want) {
			t.Errorf("history versions = %v, want %v: only accepted updates are kept", got, want)
		}
		if got := rowsOf(t, d, "SELECT version FROM sale_lines"); !slices.Equal(got, []string{"4"}) {
			t.Errorf("version = %v, want the 4 the code set", got)
		}
	})
}

func TestASaleUpdateKeepsItsOldRowInHistory(t *testing.T) {
	d := openItems(t, setUSD,
		"INSERT INTO sales (id, client, reference, note, voided_at, version, created_at, updated_at) VALUES (1, 'Ann', 'REC-1', 'paid', 9, 1, 7, 8)",
		"INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause, version, removed_at, created_at, updated_at) VALUES (1, 1, 2, 2, 5, 1, 250, 900, 'edit', 1, 6, 7, 8)",
	)
	for _, s := range []string{
		"UPDATE sales SET client = 'Zed', note = NULL, version = 2, updated_at = 99 WHERE id = 1",
		"UPDATE sale_lines SET quantity = 4, unit_price = 300, line_cost = 800, cause = 'refund', refunded = 0, removed_at = NULL, version = 2, updated_at = 99 WHERE id = 1",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}

	tests := []struct {
		name  string
		query string
		want  string
	}{
		{"the sale kept", "SELECT id, client, reference, note, voided_at, version, created_at, updated_at FROM sales_history", "1|Ann|REC-1|paid|9|1|7|8"},
		{"the sale now", "SELECT id, client, reference, note, voided_at, version, created_at, updated_at FROM sales", "1|Zed|REC-1|<nil>|9|2|7|99"},
		{"the line kept", "SELECT id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause, version, removed_at, created_at, updated_at FROM sale_lines_history", "1|1|2|2|5|1|250|900|edit|1|6|7|8"},
		{"the line now", "SELECT id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, cause, version, removed_at, created_at, updated_at FROM sale_lines", "1|1|2|2|4|0|300|800|refund|2|<nil>|7|99"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsOf(t, d, tt.query); !slices.Equal(got, []string{tt.want}) {
				t.Errorf("rows = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestASaleLineKeepsItsItem(t *testing.T) {
	d := openItems(t, setUSD, manySales, insertSaleLine(1, lineSet{}),
		insertSaleLine(2, lineSet{"removed_at": "5"}))
	runEach(t, d, []allowedCase{
		{"move a line to another item", "UPDATE sale_lines SET item_id = 2, version = 2 WHERE sale_id = 1", false},
		{"move a removed line to another item", "UPDATE sale_lines SET item_id = 2, version = 2 WHERE sale_id = 2", false},
		{"set the item it has", "UPDATE sale_lines SET item_id = 1, version = 2 WHERE sale_id = 1", true},
	})
	if got := rowsOf(t, d, "SELECT item_id FROM sale_lines ORDER BY sale_id"); !slices.Equal(got, []string{"1", "1"}) {
		t.Errorf("items = %v, want 1 and 1", got)
	}
}

func TestSaleRowsAreNeverDeletedAndHistoryIsKeptAsWritten(t *testing.T) {
	d := openItems(t, setUSD, manySales, insertSaleLine(1, lineSet{}),
		"UPDATE sales SET note = 'a', version = 2 WHERE id = 1",
		"UPDATE sale_lines SET quantity = 2, version = 2 WHERE sale_id = 1",
	)
	runEach(t, d, []allowedCase{
		{"delete a sale", "DELETE FROM sales WHERE id = 1", false},
		{"delete every sale", "DELETE FROM sales", false},
		{"replace a sale", "INSERT OR REPLACE INTO sales (id, version, created_at, updated_at) VALUES (1, 5, 0, 0)", false},
		{"delete a line", "DELETE FROM sale_lines", false},
		{"replace a line", "INSERT OR REPLACE INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 9, 1, 0, 5, 0, 0)", false},
		{"change sale history", "UPDATE sales_history SET note = 'x'", false},
		{"delete sale history", "DELETE FROM sales_history", false},
		{"replace sale history", "INSERT OR REPLACE INTO sales_history (id, version, created_at, updated_at) VALUES (1, 1, 0, 0)", false},
		{"repeat a sale version in history", "INSERT INTO sales_history (id, version, created_at, updated_at) VALUES (1, 1, 0, 0)", false},
		{"change line history", "UPDATE sale_lines_history SET quantity = 9", false},
		{"delete line history", "DELETE FROM sale_lines_history", false},
		{"replace line history", "INSERT OR REPLACE INTO sale_lines_history (id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 1, 0, 1, 0, 1, 0, 0)", false},
		{"repeat a line version in history", "INSERT INTO sale_lines_history (id, sale_id, line_no, item_id, quantity, refunded, unit_price, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 1, 0, 1, 0, 1, 0, 0)", false},
	})
	tests := []struct {
		query string
		want  string
	}{
		{"SELECT count(*) FROM sales", "60"},
		{"SELECT count(*) FROM sales_history", "1"},
		{"SELECT quantity || ':' || version FROM sale_lines", "2:2"},
		{"SELECT count(*) FROM sale_lines_history", "1"},
	}
	for _, tt := range tests {
		if got := rowsOf(t, d, tt.query); !slices.Equal(got, []string{tt.want}) {
			t.Errorf("%s = %q, want %q", tt.query, got, tt.want)
		}
	}
}

func TestSalesHoldOntoTheirLinesAndItems(t *testing.T) {
	d := openItems(t, setUSD, manySales, insertSaleLine(1, lineSet{}),
		// Without the delete triggers only the references stand in the way.
		"DROP TRIGGER sales_never_deleted",
		"DROP TRIGGER items_never_deleted",
	)
	runEach(t, d, []allowedCase{
		{"delete a sale with a line", "DELETE FROM sales WHERE id = 1", false},
		{"delete an item on a line", "DELETE FROM items WHERE id = 1", false},
		{"move a line to a missing sale", "UPDATE sale_lines SET sale_id = 99, version = 2", false},
		{"move a line to a missing item", "UPDATE sale_lines SET item_id = 99, version = 2", false},
	})
}

func TestNoSalePriceIsStoredBeforeTheCurrencyIsSet(t *testing.T) {
	d := openItems(t, manySales)
	runEach(t, d, []allowedCase{
		{"add a line", insertSaleLine(1, lineSet{}), false},
		{"set the currency", setUSD, true},
		{"add a line once it is set", insertSaleLine(1, lineSet{}), true},
		{"remove the currency", "DELETE FROM currency", true},
		{"change a price", "UPDATE sale_lines SET unit_price = 5, version = 2", false},
		{"change what is not a price", "UPDATE sale_lines SET quantity = 2, version = 2", true},
		{"add another line", insertSaleLine(1, lineSet{"line_no": "2", "item_id": "2"}), false},
		{"set the currency again", setUSD, true},
		{"change a price once it is set", "UPDATE sale_lines SET unit_price = 5, version = 3 WHERE line_no = 1", true},
	})
}

// migrationsThrough returns the built-in migrations named up to last.
func migrationsThrough(t *testing.T, last string) fstest.MapFS {
	t.Helper()
	all := db.Migrations()
	names, err := fs.Glob(all, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	for _, name := range names {
		if name > last {
			continue
		}
		body, err := fs.ReadFile(all, name)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = &fstest.MapFile{Data: body}
	}
	return out
}

// triggersOf returns each trigger's name mapped to its SQL.
func triggersOf(t *testing.T, d *db.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, row := range rowsOf(t, d, "SELECT name || '|' || sql FROM sqlite_schema WHERE type = 'trigger'") {
		name, sql, _ := strings.Cut(row, "|")
		out[name] = sql
	}
	return out
}

func TestMigratingToSalesGivesEveryItemAUnitAndKeepsItsRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0002_purchases.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		setUSD,
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		"INSERT INTO items (id, sku, name, unit, created_at, updated_at) VALUES (2, 'KIT-2', 'Kit', 'box', 0, 0)",
		"INSERT INTO items (id, sku, name, unit, created_at, updated_at) VALUES (3, 'KIT-3', 'Kit', '', 0, 0)",
		"INSERT INTO item_tags (item_id, tag) VALUES (1, 'red'), (2, 'blue')",
		// Keeps item 1's first version, with no unit, in history.
		"UPDATE items SET name = 'Kit one' WHERE id = 1",
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (1, 1, 0, 0)",
		"INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (1, 1, 1, 3, 10, 1, 0, 0)",
		"INSERT INTO item_stock (item_id, quantity, value) VALUES (1, 3, 30)",
	} {
		if _, err := old.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	before := triggersOf(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0003_sales.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{"items have a unit and keep their version", "SELECT id, name, unit, version FROM items ORDER BY id", []string{"1|Kit one|pcs|2", "2|Kit|box|1", "3|Kit|pcs|1"}},
		{"history has a unit and no new row", "SELECT id, name, unit, version, tags FROM items_history ORDER BY history_id", []string{"1|Kit|pcs|1|red"}},
		{"tags still join their items", "SELECT i.id, t.tag FROM item_tags AS t JOIN items AS i ON i.id = t.item_id ORDER BY i.id", []string{"1|red", "2|blue"}},
		{"purchase lines still join their items", "SELECT i.sku, l.quantity FROM purchase_lines AS l JOIN items AS i ON i.id = l.item_id", []string{"KIT-1|3"}},
		{"stock still joins its item", "SELECT i.sku, s.quantity, s.value FROM item_stock AS s JOIN items AS i ON i.id = s.item_id", []string{"KIT-1|3|30"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsOf(t, d, tt.query); !slices.Equal(got, tt.want) {
				t.Errorf("rows = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("every trigger is kept as it was", func(t *testing.T) {
		after := triggersOf(t, d)
		for _, name := range slices.Sorted(maps.Keys(before)) {
			sql, ok := after[name]
			switch {
			case isCurrencyGuard(name):
				// Made again for item history by a later migration.
			case !ok:
				t.Errorf("trigger %s is gone", name)
			case sql != before[name]:
				t.Errorf("trigger %s is now\n%s\nwas\n%s", name, sql, before[name])
			}
		}
	})

	runEach(t, d, []allowedCase{
		{"an item with no unit", "INSERT INTO items (sku, name, unit, created_at, updated_at) VALUES ('A', 'Kit', NULL, 0, 0)", false},
		{"an item with an empty unit", "INSERT INTO items (sku, name, unit, created_at, updated_at) VALUES ('B', 'Kit', '', 0, 0)", false},
		{"an item with a blank unit", "INSERT INTO items (sku, name, unit, created_at, updated_at) VALUES ('C', 'Kit', '  ', 0, 0)", false},
		{"empty a unit", "UPDATE items SET unit = '' WHERE id = 2", false},
		{"an item given no unit counts in pieces", "INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (4, 'D', 'Kit', 0, 0)", true},
		{"a tag on a missing item", "INSERT INTO item_tags (item_id, tag) VALUES (99, 'red')", false},
	})
	if got := rowsOf(t, d, "SELECT unit FROM items WHERE id = 4"); !slices.Equal(got, []string{"pcs"}) {
		t.Errorf("unit = %q, want pcs", got)
	}

	t.Run("an item update still keeps its old row", func(t *testing.T) {
		if _, err := d.ExecContext(t.Context(), "UPDATE items SET unit = 'kg' WHERE id = 2"); err != nil {
			t.Fatal(err)
		}
		if got, want := rowsOf(t, d, "SELECT unit, version, tags FROM items_history WHERE id = 2"), []string{"box|1|blue"}; !slices.Equal(got, want) {
			t.Errorf("history = %q, want %q", got, want)
		}
		if got := rowsOf(t, d, "SELECT unit, version FROM items WHERE id = 2"); !slices.Equal(got, []string{"kg|2"}) {
			t.Errorf("item = %q, want kg at version 2", got)
		}
	})
}

func TestLedgerViewsTakeSalesOut(t *testing.T) {
	d := openItems(t, setUSD,
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (1, 1, 100, 100)",
		"INSERT INTO sales (id, version, created_at, updated_at) VALUES (1, 1, 200, 200)",
		// The purchase line and the sale line share an ID; they are still two lines.
		"INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 10, 10, 1, 100, 100)",
		"INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 4, 25, 40, 1, 200, 200)",
		// A new price only, then fewer sold, then a second item sold and removed.
		"UPDATE sale_lines SET unit_price = 30, version = 2, updated_at = 250 WHERE id = 1",
		"UPDATE sale_lines SET quantity = 3, line_cost = 30, version = 3, updated_at = 300 WHERE id = 1",
		"INSERT INTO sale_lines (id, sale_id, line_no, item_id, quantity, unit_price, line_cost, version, created_at, updated_at) VALUES (2, 1, 2, 2, 2, 25, 0, 3, 300, 300)",
		"UPDATE sale_lines SET removed_at = 400, cause = 'edit', version = 4, updated_at = 400 WHERE id = 2",
	)

	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{
			"corrected has the live sale line taken out at its sale's date",
			"SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_corrected ORDER BY item_id, at",
			[]string{
				"1|purchase|1|1|1|100|10",
				"1|sale|1|1|3|200|-3",
			},
		},
		{
			"recorded has each change of a sale line's quantity, signs reversed",
			"SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_recorded ORDER BY item_id, at, kind",
			[]string{
				"1|purchase|1|1|1|100|10",
				"1|sale|1|1|1|200|-4",
				"1|sale|1|1|3|300|1",
				"2|sale|1|2|3|300|-2",
				"2|sale|1|2|4|400|2",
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

	// Ten bought and three sold leave seven of item 1; item 2's sale was
	// removed.
	held := []string{"1|7", "2|0"}
	for _, view := range []string{"ledger_corrected", "ledger_recorded"} {
		t.Run(view+" sums to what is on hand", func(t *testing.T) {
			got := rowsOf(t, d, fmt.Sprintf(`SELECT i.id, coalesce(sum(v.quantity), 0)
				FROM items AS i LEFT JOIN %s AS v ON v.item_id = i.id GROUP BY i.id ORDER BY i.id`, view))
			if !slices.Equal(got, held) {
				t.Errorf("sums = %q, want %q", got, held)
			}
		})
	}
}
