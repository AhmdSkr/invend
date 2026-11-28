package db_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

const (
	// manyPurchases makes purchases 1 to 40, so a case can use a purchase of
	// its own and not meet another case's lines.
	manyPurchases = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 40)
		INSERT INTO purchases (id, version, created_at, updated_at) SELECT i, 1, 0, 0 FROM n`
	// moreItems makes items 3 to 12 beside the two openItems makes.
	moreItems = `WITH RECURSIVE n(i) AS (SELECT 3 UNION ALL SELECT i + 1 FROM n WHERE i < 12)
		INSERT INTO items (id, sku, name, created_at, updated_at) SELECT i, 'KIT-' || i, 'Kit', 0, 0 FROM n`
	oneKitInStock = "INSERT INTO item_stock (item_id, quantity, value) VALUES (1, 3, 3000)"
)

type lineSet map[string]string

var lineColumns = []string{"line_no", "item_id", "quantity", "returned", "unit_cost", "cause", "version", "removed_at"}

var lineDefaults = lineSet{
	"line_no": "1", "item_id": "1", "quantity": "1", "returned": "0", "unit_cost": "0",
	"cause": "NULL", "version": "1", "removed_at": "NULL",
}

// insertLine returns a statement adding a line to a purchase; set replaces
// the default of any column it names.
func insertLine(purchase int, set lineSet) string {
	cols := []string{"purchase_id", "created_at", "updated_at"}
	vals := []string{strconv.Itoa(purchase), "0", "0"}
	for _, c := range lineColumns {
		v, ok := set[c]
		if !ok {
			v = lineDefaults[c]
		}
		cols = append(cols, c)
		vals = append(vals, v)
	}
	return "INSERT INTO purchase_lines (" + strings.Join(cols, ", ") + ") VALUES (" + strings.Join(vals, ", ") + ")"
}

// rowsOf runs query and returns each row as its columns joined by "|".
func rowsOf(t *testing.T, d *db.DB, query string) []string {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			parts[i] = fmt.Sprint(v)
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPurchaseColumnsAreChecked(t *testing.T) {
	d := openItems(t)
	const insert = "INSERT INTO purchases (version, created_at, updated_at, "
	runEach(t, d, []allowedCase{
		{"an empty supplier", insert + "supplier) VALUES (1, 0, 0, '')", false},
		{"an empty reference", insert + "reference) VALUES (1, 0, 0, '')", false},
		{"an empty note", insert + "note) VALUES (1, 0, 0, '')", false},
		{"no version", "INSERT INTO purchases (created_at, updated_at) VALUES (0, 0)", false},
		{"version zero", "INSERT INTO purchases (version, created_at, updated_at) VALUES (0, 0, 0)", false},
		{"no created time", "INSERT INTO purchases (version, updated_at) VALUES (1, 0)", false},
		{"no updated time", "INSERT INTO purchases (version, created_at) VALUES (1, 0)", false},
		{"no optional fields", "INSERT INTO purchases (version, created_at, updated_at) VALUES (1, 0, 0)", true},
		{"every optional field", insert + "supplier, reference, note, voided_at) VALUES (1, 0, 0, 'Acme', 'INV-1', 'late', 5)", true},
	})
}

func TestPurchaseLineColumnsAreChecked(t *testing.T) {
	d := openItems(t, setUSD, manyPurchases)
	tests := []allowedCase{
		{"quantity zero", insertLine(1, lineSet{"quantity": "0"}), false},
		{"a negative quantity", insertLine(2, lineSet{"quantity": "-1"}), false},
		{"quantity over the limit", insertLine(3, lineSet{"quantity": "1000000001"}), false},
		{"quantity as text", insertLine(4, lineSet{"quantity": "'two'"}), false},
		{"quantity at the limit with no cost", insertLine(5, lineSet{"quantity": "1000000000"}), true},
		{"returned over the quantity", insertLine(6, lineSet{"quantity": "3", "returned": "4"}), false},
		{"a negative returned", insertLine(7, lineSet{"returned": "-1"}), false},
		{"all returned", insertLine(8, lineSet{"quantity": "3", "returned": "3"}), true},
		{"a negative cost", insertLine(9, lineSet{"unit_cost": "-1"}), false},
		{"cost over the limit", insertLine(10, lineSet{"unit_cost": "1000000000001"}), false},
		{"cost as text", insertLine(11, lineSet{"unit_cost": "'ten'"}), false},
		{"cost at the limit", insertLine(12, lineSet{"unit_cost": "1000000000000"}), true},
		{"a product at the limit", insertLine(13, lineSet{"quantity": "2", "unit_cost": "500000000000"}), true},
		{"a product one over the limit", insertLine(14, lineSet{"quantity": "2", "unit_cost": "500000000001"}), false},
		{"the largest quantity at the cost that fits", insertLine(15, lineSet{"quantity": "1000000000", "unit_cost": "1000"}), true},
		{"the largest quantity one cost step over", insertLine(16, lineSet{"quantity": "1000000000", "unit_cost": "1001"}), false},
		{"a product too big for an integer", insertLine(17, lineSet{"quantity": "1000000000", "unit_cost": "1000000000000"}), false},
		{"line number zero", insertLine(18, lineSet{"line_no": "0"}), false},
		{"line number 201", insertLine(19, lineSet{"line_no": "201"}), false},
		{"line number 200", insertLine(20, lineSet{"line_no": "200"}), true},
		{"line number 1", insertLine(21, lineSet{"line_no": "1"}), true},
		{"cause edit", insertLine(22, lineSet{"cause": "'edit'"}), true},
		{"cause return", insertLine(23, lineSet{"cause": "'return'"}), true},
		{"cause void", insertLine(24, lineSet{"cause": "'void'"}), true},
		{"another cause", insertLine(25, lineSet{"cause": "'other'"}), false},
		{"an empty cause", insertLine(26, lineSet{"cause": "''"}), false},
		{"version zero", insertLine(27, lineSet{"version": "0"}), false},
		{"a line starting past version one", insertLine(28, lineSet{"version": "3"}), true},
		{"a missing item", insertLine(29, lineSet{"item_id": "99"}), false},
		{"a missing purchase", insertLine(99, lineSet{}), false},
		{"a removed line", insertLine(30, lineSet{"removed_at": "5", "cause": "'edit'"}), true},
	}
	runEach(t, d, tests)

	t.Run("no version", func(t *testing.T) {
		_, err := d.ExecContext(t.Context(),
			"INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, unit_cost, created_at, updated_at) VALUES (31, 1, 1, 1, 0, 0, 0)")
		if err == nil {
			t.Error("a line with no version was stored")
		}
	})
}

func TestPurchaseLinesAreUniqueOnNumberAndOnLiveItem(t *testing.T) {
	const insertItem3 = "INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (3, 'KIT-3', 'Kit', 0, 0)"
	d := openItems(t, setUSD, insertItem3, manyPurchases, insertLine(1, lineSet{"line_no": "1", "item_id": "1"}))
	runEach(t, d, []allowedCase{
		{"the same item on another line", insertLine(1, lineSet{"line_no": "2", "item_id": "1"}), false},
		{"the same number for another item", insertLine(1, lineSet{"line_no": "1", "item_id": "2"}), false},
		{"another item on another line", insertLine(1, lineSet{"line_no": "2", "item_id": "2"}), true},
		{"the same item in another purchase", insertLine(2, lineSet{"line_no": "1", "item_id": "1"}), true},
		{"remove the first line", "UPDATE purchase_lines SET removed_at = 5, version = 2 WHERE purchase_id = 1 AND line_no = 1", true},
		{"the item again once its line is removed", insertLine(1, lineSet{"line_no": "3", "item_id": "1"}), true},
		{"the removed line's number for another item", insertLine(1, lineSet{"line_no": "1", "item_id": "3"}), false},
		{"the item a third time", insertLine(1, lineSet{"line_no": "4", "item_id": "1"}), false},
	})
}

func TestPurchaseUpdatesMustRaiseTheVersion(t *testing.T) {
	d := openItems(t, setUSD, manyPurchases, insertLine(1, lineSet{}))
	t.Run("purchases", func(t *testing.T) {
		runEach(t, d, []allowedCase{
			{"leave the version alone", "UPDATE purchases SET note = 'a' WHERE id = 1", false},
			{"set the version it has", "UPDATE purchases SET note = 'a', version = 1 WHERE id = 1", false},
			{"raise it by two", "UPDATE purchases SET note = 'a', version = 3 WHERE id = 1", true},
			{"lower it", "UPDATE purchases SET note = 'b', version = 2 WHERE id = 1", false},
			{"keep it", "UPDATE purchases SET note = 'b', version = 3 WHERE id = 1", false},
			{"raise it by one", "UPDATE purchases SET note = 'b', version = 4 WHERE id = 1", true},
			{"change no field and no version", "UPDATE purchases SET id = id WHERE id = 1", false},
		})
		if got, want := rowsOf(t, d, "SELECT version FROM purchases_history WHERE id = 1 ORDER BY version"), []string{"1", "3"}; !slices.Equal(got, want) {
			t.Errorf("history versions = %v, want %v: only accepted updates are kept", got, want)
		}
		if got := rowsOf(t, d, "SELECT version FROM purchases WHERE id = 1"); !slices.Equal(got, []string{"4"}) {
			t.Errorf("version = %v, want the 4 the code set", got)
		}
	})
	t.Run("lines", func(t *testing.T) {
		runEach(t, d, []allowedCase{
			{"leave the version alone", "UPDATE purchase_lines SET quantity = 2 WHERE purchase_id = 1", false},
			{"set the version it has", "UPDATE purchase_lines SET quantity = 2, version = 1 WHERE purchase_id = 1", false},
			{"raise it by two", "UPDATE purchase_lines SET quantity = 2, version = 3 WHERE purchase_id = 1", true},
			{"lower it", "UPDATE purchase_lines SET quantity = 3, version = 2 WHERE purchase_id = 1", false},
			{"keep it", "UPDATE purchase_lines SET quantity = 3, version = 3 WHERE purchase_id = 1", false},
			{"raise it by one", "UPDATE purchase_lines SET quantity = 3, version = 4 WHERE purchase_id = 1", true},
		})
		if got, want := rowsOf(t, d, "SELECT version FROM purchase_lines_history ORDER BY version"), []string{"1", "3"}; !slices.Equal(got, want) {
			t.Errorf("history versions = %v, want %v: only accepted updates are kept", got, want)
		}
		if got := rowsOf(t, d, "SELECT version FROM purchase_lines"); !slices.Equal(got, []string{"4"}) {
			t.Errorf("version = %v, want the 4 the code set", got)
		}
	})
}

func TestAPurchaseUpdateKeepsItsOldRowInHistory(t *testing.T) {
	d := openItems(t, setUSD,
		"INSERT INTO purchases (id, supplier, reference, note, voided_at, version, created_at, updated_at) VALUES (1, 'Acme', 'INV-1', 'late', 9, 1, 7, 8)",
		"INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause, version, removed_at, created_at, updated_at) VALUES (1, 1, 2, 2, 5, 1, 250, 'edit', 1, 6, 7, 8)",
	)
	for _, s := range []string{
		"UPDATE purchases SET supplier = 'Zed', note = NULL, version = 2, updated_at = 99 WHERE id = 1",
		"UPDATE purchase_lines SET quantity = 4, unit_cost = 300, cause = 'return', returned = 0, removed_at = NULL, version = 2, updated_at = 99 WHERE id = 1",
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
		{"the purchase kept", "SELECT id, supplier, reference, note, voided_at, version, created_at, updated_at FROM purchases_history", "1|Acme|INV-1|late|9|1|7|8"},
		{"the purchase now", "SELECT id, supplier, reference, note, voided_at, version, created_at, updated_at FROM purchases", "1|Zed|INV-1|<nil>|9|2|7|99"},
		{"the line kept", "SELECT id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause, version, removed_at, created_at, updated_at FROM purchase_lines_history", "1|1|2|2|5|1|250|edit|1|6|7|8"},
		{"the line now", "SELECT id, purchase_id, line_no, item_id, quantity, returned, unit_cost, cause, version, removed_at, created_at, updated_at FROM purchase_lines", "1|1|2|2|4|0|300|return|2|<nil>|7|99"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rowsOf(t, d, tt.query); !slices.Equal(got, []string{tt.want}) {
				t.Errorf("rows = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAPurchaseLineKeepsItsItem(t *testing.T) {
	d := openItems(t, setUSD, manyPurchases, insertLine(1, lineSet{}),
		insertLine(2, lineSet{"removed_at": "5"}))
	runEach(t, d, []allowedCase{
		{"move a line to another item", "UPDATE purchase_lines SET item_id = 2, version = 2 WHERE purchase_id = 1", false},
		{"move a removed line to another item", "UPDATE purchase_lines SET item_id = 2, version = 2 WHERE purchase_id = 2", false},
		{"set the item it has", "UPDATE purchase_lines SET item_id = 1, version = 2 WHERE purchase_id = 1", true},
	})
	if got := rowsOf(t, d, "SELECT item_id FROM purchase_lines ORDER BY purchase_id"); !slices.Equal(got, []string{"1", "1"}) {
		t.Errorf("items = %v, want 1 and 1", got)
	}
}

func TestPurchaseRowsAreNeverDeletedAndHistoryIsKeptAsWritten(t *testing.T) {
	d := openItems(t, setUSD, manyPurchases, insertLine(1, lineSet{}),
		"UPDATE purchases SET note = 'a', version = 2 WHERE id = 1",
		"UPDATE purchase_lines SET quantity = 2, version = 2 WHERE purchase_id = 1",
	)
	runEach(t, d, []allowedCase{
		{"delete a purchase", "DELETE FROM purchases WHERE id = 1", false},
		{"delete every purchase", "DELETE FROM purchases", false},
		{"replace a purchase", "INSERT OR REPLACE INTO purchases (id, version, created_at, updated_at) VALUES (1, 5, 0, 0)", false},
		{"delete a line", "DELETE FROM purchase_lines", false},
		{"replace a line", "INSERT OR REPLACE INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 9, 0, 5, 0, 0)", false},
		{"change purchase history", "UPDATE purchases_history SET note = 'x'", false},
		{"delete purchase history", "DELETE FROM purchases_history", false},
		{"replace purchase history", "INSERT OR REPLACE INTO purchases_history (id, version, created_at, updated_at) VALUES (1, 1, 0, 0)", false},
		{"repeat a purchase version in history", "INSERT INTO purchases_history (id, version, created_at, updated_at) VALUES (1, 1, 0, 0)", false},
		{"change line history", "UPDATE purchase_lines_history SET quantity = 9", false},
		{"delete line history", "DELETE FROM purchase_lines_history", false},
		{"replace line history", "INSERT OR REPLACE INTO purchase_lines_history (id, purchase_id, line_no, item_id, quantity, returned, unit_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 1, 0, 0, 1, 0, 0)", false},
		{"repeat a line version in history", "INSERT INTO purchase_lines_history (id, purchase_id, line_no, item_id, quantity, returned, unit_cost, version, created_at, updated_at) VALUES (1, 1, 1, 1, 1, 0, 0, 1, 0, 0)", false},
	})
	tests := []struct {
		query string
		want  string
	}{
		{"SELECT count(*) FROM purchases", "40"},
		{"SELECT count(*) FROM purchases_history", "1"},
		{"SELECT quantity || ':' || version FROM purchase_lines", "2:2"},
		{"SELECT count(*) FROM purchase_lines_history", "1"},
	}
	for _, tt := range tests {
		if got := rowsOf(t, d, tt.query); !slices.Equal(got, []string{tt.want}) {
			t.Errorf("%s = %q, want %q", tt.query, got, tt.want)
		}
	}
}

func TestPurchasesHoldOntoTheirLinesAndItems(t *testing.T) {
	d := openItems(t, setUSD, manyPurchases, insertLine(1, lineSet{}),
		// Without the delete triggers only the references stand in the way.
		"DROP TRIGGER purchases_never_deleted",
		"DROP TRIGGER items_never_deleted",
	)
	runEach(t, d, []allowedCase{
		{"delete a purchase with a line", "DELETE FROM purchases WHERE id = 1", false},
		{"delete an item on a line", "DELETE FROM items WHERE id = 1", false},
		{"move a line to a missing purchase", "UPDATE purchase_lines SET purchase_id = 99, version = 2", false},
		{"move a line to a missing item", "UPDATE purchase_lines SET item_id = 99, version = 2", false},
	})
}

func TestNoCostIsStoredBeforeTheCurrencyIsSet(t *testing.T) {
	d := openItems(t, manyPurchases)
	runEach(t, d, []allowedCase{
		{"add a line", insertLine(1, lineSet{}), false},
		{"set the currency", setUSD, true},
		{"add a line once it is set", insertLine(1, lineSet{}), true},
		{"remove the currency", "DELETE FROM currency", true},
		{"change a cost", "UPDATE purchase_lines SET unit_cost = 5, version = 2", false},
		{"change what is not a cost", "UPDATE purchase_lines SET quantity = 2, version = 2", true},
		{"add another line", insertLine(1, lineSet{"line_no": "2", "item_id": "2"}), false},
		{"set the currency again", setUSD, true},
		{"change a cost once it is set", "UPDATE purchase_lines SET unit_cost = 5, version = 3 WHERE line_no = 1", true},
	})
}

func TestItemStockIsChecked(t *testing.T) {
	d := openItems(t, setUSD, moreItems)
	const insert = "INSERT INTO item_stock (item_id, quantity, value) VALUES "
	runEach(t, d, []allowedCase{
		{"a negative quantity", insert + "(3, -1, 0)", false},
		{"quantity over the limit", insert + "(3, 1000000001, 0)", false},
		{"quantity as text", insert + "(3, 'two', 0)", false},
		{"quantity at the limit", insert + "(3, 1000000000, 0)", true},
		{"a negative value", insert + "(4, 1, -1)", false},
		{"value over the limit", insert + "(4, 1, 9007199254740992)", false},
		{"value at the limit", insert + "(4, 1, 9007199254740991)", true},
		{"value with no quantity", insert + "(5, 0, 1)", false},
		{"no quantity and no value", insert + "(5, 0, 0)", true},
		{"a missing item", insert + "(99, 1, 1)", false},
		{"a second row for an item", insert + "(3, 1, 1)", false},
		{"take the quantity to zero and keep the value", "UPDATE item_stock SET quantity = 0 WHERE item_id = 4", false},
		{"take the quantity past the limit", "UPDATE item_stock SET quantity = 1000000001 WHERE item_id = 3", false},
		{"take the quantity and the value to zero", "UPDATE item_stock SET quantity = 0, value = 0 WHERE item_id = 4", true},
		{"give a row with no quantity a value", "UPDATE item_stock SET value = 5 WHERE item_id = 4", false},
	})
}

func TestItemStockHoldsOntoItsItem(t *testing.T) {
	d := openItems(t, setUSD, oneKitInStock,
		// Without the delete trigger only the reference stands in the way.
		"DROP TRIGGER items_never_deleted",
	)
	runEach(t, d, []allowedCase{
		{"delete an item with stock", "DELETE FROM items WHERE id = 1", false},
		{"move stock to a missing item", "UPDATE item_stock SET item_id = 99", false},
	})
}

func TestCurrencyIsFixedOnceStockIsStored(t *testing.T) {
	t.Run("with stock and no price", func(t *testing.T) {
		d := openItems(t, setUSD, oneKitInStock)
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'EUR'", false},
			{"change the exponent", "UPDATE currency SET exponent = 3", false},
			{"replace the row", "INSERT OR REPLACE INTO currency (id, code, exponent, symbol) VALUES (1, 'EUR', 2, '€')", false},
			{"remove the currency", "DELETE FROM currency", false},
			{"set the code it has", "UPDATE currency SET code = 'USD', exponent = 2", true},
			{"change the symbol", "UPDATE currency SET symbol = 'US$', version = version + 1", true},
		})
		if got := rowsOf(t, d, "SELECT code FROM currency"); !slices.Equal(got, []string{"USD"}) {
			t.Errorf("code = %v, want USD", got)
		}
	})
	t.Run("with stock of nothing", func(t *testing.T) {
		d := openItems(t, setUSD, "INSERT INTO item_stock (item_id, quantity, value) VALUES (1, 0, 0)")
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'EUR'", false},
			{"remove the currency", "DELETE FROM currency", false},
		})
	})
	t.Run("without stock or a price", func(t *testing.T) {
		d := openItems(t, setUSD)
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'JPY', exponent = 0", true},
			{"remove the currency", "DELETE FROM currency", true},
		})
	})
	t.Run("once the stock rows are gone", func(t *testing.T) {
		d := openItems(t, setUSD, oneKitInStock, "DELETE FROM item_stock")
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'EUR'", true},
		})
	})
	t.Run("a price still holds it", func(t *testing.T) {
		d := openItems(t, setUSD, priceKit)
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'EUR'", false},
			{"remove the currency", "DELETE FROM currency", false},
			{"replace the row", "INSERT OR REPLACE INTO currency (id, code, exponent, symbol) VALUES (1, 'EUR', 2, '€')", false},
		})
	})
}

func TestIdempotencyKeysAreChecked(t *testing.T) {
	const (
		user1    = "INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', randomblob(32), 1, 0, 0)"
		user2    = "INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (2, 'ann', randomblob(32), 0, 0, 0)"
		insert   = "INSERT INTO idempotency (user_id, key, request_hash, resource, resource_id) VALUES "
		hash     = "zeroblob(32)"
		resource = "'purchases', 1"
	)
	row := func(user int, key, requestHash, res string) string {
		return fmt.Sprintf("%s(%d, %s, %s, %s)", insert, user, key, requestHash, res)
	}
	d := openItems(t, user1, user2)
	runEach(t, d, []allowedCase{
		{"an empty key", row(1, "''", hash, resource), false},
		{"a key of 65 characters", row(1, "'"+strings.Repeat("a", 65)+"'", hash, resource), false},
		{"a key of 64 characters", row(1, "'"+strings.Repeat("a", 64)+"'", hash, resource), true},
		{"a key of one character", row(1, "'a'", hash, resource), true},
		{"all the visible punctuation", row(1, "'!~}{\"#'", hash, resource), true},
		{"a key with a space", row(1, "'a b'", hash, resource), false},
		{"a key with a tab", row(1, "'a' || char(9)", hash, resource), false},
		{"a key with a newline", row(1, "'a' || char(10)", hash, resource), false},
		{"a key with a letter outside ASCII", row(1, "'café'", hash, resource), false},
		{"no key", row(1, "NULL", hash, resource), false},
		{"the same key for the same user", row(1, "'a'", hash, resource), false},
		{"the same key for another user", row(2, "'a'", hash, resource), true},
		{"a missing user", row(99, "'b'", hash, resource), false},
		{"a hash of 31 bytes", row(1, "'c'", "zeroblob(31)", resource), false},
		{"a hash of 33 bytes", row(1, "'c'", "zeroblob(33)", resource), false},
		{"a hash as text", row(1, "'c'", "'"+strings.Repeat("0", 32)+"'", resource), false},
		{"no hash", row(1, "'c'", "NULL", resource), false},
		{"no resource", row(1, "'c'", hash, "NULL, 1"), false},
		{"an empty resource", row(1, "'c'", hash, "'', 1"), false},
		{"no resource ID", row(1, "'c'", hash, "'purchases', NULL"), false},
		{"a whole row", row(1, "'c'", hash, resource), true},
	})
}

func TestLedgerViewsReadStockMovements(t *testing.T) {
	line := func(id, purchase, lineNo, item, quantity, at int) string {
		return fmt.Sprintf(`INSERT INTO purchase_lines (id, purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at)
			VALUES (%d, %d, %d, %d, %d, 10, 1, %d, %d)`, id, purchase, lineNo, item, quantity, at, at)
	}
	change := func(id int, set string, version, at int) string {
		return fmt.Sprintf("UPDATE purchase_lines SET %s, version = %d, updated_at = %d WHERE id = %d", set, version, at, id)
	}
	d := openItems(t, setUSD,
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (3, 'KIT-3', 'Kit', 0, 0)",
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (1, 4, 100, 170)",
		"INSERT INTO purchases (id, version, created_at, updated_at) VALUES (2, 1, 200, 200)",
		// Item 1 in purchase 1: 5, a new cost only, up to 8, down to 6.
		line(1, 1, 1, 1, 5, 100),
		change(1, "unit_cost = 12", 2, 150),
		change(1, "quantity = 8", 3, 160),
		change(1, "quantity = 6", 4, 170),
		// Item 3 bought and then removed.
		line(2, 1, 2, 3, 4, 100),
		change(2, "removed_at = 180, cause = 'edit'", 2, 180),
		// Item 1 again in purchase 2, never changed.
		line(3, 2, 1, 1, 2, 200),
		// Item 2 changed at version 4: a line's versions have gaps, since other
		// lines of its document share the numbering.
		line(4, 2, 2, 2, 3, 200),
		change(4, "quantity = 7", 4, 300),
	)

	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{
			"corrected has the live lines at their document's date",
			"SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_corrected ORDER BY item_id, document_id, line_no",
			[]string{
				"1|purchase|1|1|4|100|6",
				"1|purchase|2|1|1|200|2",
				"2|purchase|2|2|4|200|7",
			},
		},
		{
			"recorded has each change of a line's quantity at the time it was made",
			"SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_recorded ORDER BY item_id, at, document_id, line_no, version",
			[]string{
				"1|purchase|1|1|1|100|5",
				"1|purchase|1|1|3|160|3",
				"1|purchase|1|1|4|170|-2",
				"1|purchase|2|1|1|200|2",
				"2|purchase|2|2|1|200|3",
				"2|purchase|2|2|4|300|4",
				"3|purchase|1|2|1|100|4",
				"3|purchase|1|2|2|180|-4",
			},
		},
		{
			"recorded read for one item",
			"SELECT item_id, kind, document_id, line_no, version, at, quantity FROM ledger_recorded WHERE item_id = 3 ORDER BY at",
			[]string{
				"3|purchase|1|2|1|100|4",
				"3|purchase|1|2|2|180|-4",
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

	// Each view sums, per item, to what the lines hold now: a removed line
	// holds nothing.
	held := rowsOf(t, d, `SELECT item_id, sum(CASE WHEN removed_at IS NULL THEN quantity ELSE 0 END)
		FROM purchase_lines GROUP BY item_id ORDER BY item_id`)
	if want := []string{"1|8", "2|7", "3|0"}; !slices.Equal(held, want) {
		t.Fatalf("lines hold %q, want %q", held, want)
	}
	for _, view := range []string{"ledger_corrected", "ledger_recorded"} {
		t.Run(view+" sums to the lines", func(t *testing.T) {
			got := rowsOf(t, d, fmt.Sprintf(`SELECT i.id, coalesce(sum(v.quantity), 0)
				FROM items AS i LEFT JOIN %s AS v ON v.item_id = i.id GROUP BY i.id ORDER BY i.id`, view))
			if !slices.Equal(got, held) {
				t.Errorf("sums = %q, want %q", got, held)
			}
		})
	}
}
