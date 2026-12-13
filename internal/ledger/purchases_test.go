package ledger

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

// migrated is the bytes of a new, migrated database, built once: migrating one
// for every test is most of what the tests cost under the race detector.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "invend-template-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "invend.db")
	d, err := db.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Closing folds the write-ahead log into the file, so it is the whole database.
	if err := d.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// openDB opens a copy of the migrated database that belongs to t alone.
func openDB(t *testing.T) *db.DB {
	t.Helper()
	template, err := migrated()
	if err != nil {
		t.Fatalf("build the template database: %v", err)
	}
	path := filepath.Join(t.TempDir(), "invend.db")
	if err := os.WriteFile(path, template, 0o600); err != nil {
		t.Fatalf("copy the template database: %v", err)
	}
	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	exec(t, d, "INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', zeroblob(32), 1, 0, 0)")
	return d
}

// actor is who the store's writes are made as; openDB holds their user.
var actor = audit.Actor{UserID: 1, Via: audit.ViaSession, SessionID: ptr(int64(10)), Address: "203.0.113.5"}

func ptr[T any](v T) *T { return &v }

func exec(t *testing.T, d *db.DB, query string, args ...any) {
	t.Helper()
	if _, err := d.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// openShop is a database with a USD currency and the items A, B and C, whose
// IDs are 1, 2 and 3.
func openShop(t *testing.T) (*db.DB, *Purchases) {
	t.Helper()
	d := openDB(t)
	exec(t, d, "INSERT INTO currency (id, code, exponent, symbol) VALUES (1, 'USD', 2, '$')")
	for _, sku := range []string{"A", "B", "C"} {
		exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES (?, ?, 0, 0)", sku, "Item "+sku)
	}
	return d, NewPurchases(d)
}

func count(t *testing.T, d *db.DB, table string) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// written counts every table a create writes to.
type written struct{ purchases, lines, stock, keys, actions, effects int }

func writes(t *testing.T, d *db.DB) written {
	t.Helper()
	return written{
		purchases: count(t, d, "purchases"), lines: count(t, d, "purchase_lines"), stock: count(t, d, "item_stock"),
		keys: count(t, d, "idempotency"), actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
	}
}

func stockOf(t *testing.T, d *db.DB, itemID int64) costing.Stock {
	t.Helper()
	var s costing.Stock
	err := d.QueryRowContext(t.Context(), "SELECT quantity, value FROM item_stock WHERE item_id = ?", itemID).Scan(&s.Quantity, &s.Value)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return s
}

func buy(itemID, quantity int64, unitCost string) NewLine {
	return NewLine{ItemID: itemID, Quantity: quantity, UnitCost: unitCost}
}

func fieldNames(t *testing.T, err error) []string {
	t.Helper()
	ve, ok := errors.AsType[*ValidationError](err)
	if !ok {
		t.Fatalf("error %v is not a *ValidationError", err)
	}
	var names []string
	for _, f := range ve.Fields {
		names = append(names, f.Field)
	}
	return names
}

func TestCreateStoresThePurchaseAndBringsItsGoodsIntoStock(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)

	first, replayed, err := s.Create(t.Context(), actor, "", NewPurchase{
		Supplier: "  Acme  ", Note: "  ", Lines: []NewLine{buy(1, 3, "10.00"), buy(2, 5, "0")},
	})
	if err != nil || replayed {
		t.Fatalf("Create = %v, replayed %t", err, replayed)
	}
	if first.ID == 0 || first.Version != 1 || first.Supplier != "Acme" || first.Reference != "" || first.Note != "" {
		t.Errorf("purchase = %+v, want version 1, supplier Acme and nothing else", first)
	}
	if !first.CreatedAt.Equal(first.UpdatedAt) || first.CreatedAt.IsZero() || !first.VoidedAt.IsZero() {
		t.Errorf("times %v, %v, voided %v", first.CreatedAt, first.UpdatedAt, first.VoidedAt)
	}
	if len(first.Lines) != 2 {
		t.Fatalf("%d lines, want 2", len(first.Lines))
	}
	for i, want := range []struct{ item, quantity, cost int64 }{{1, 3, 1000}, {2, 5, 0}} {
		l := first.Lines[i]
		if l.LineNo != int64(i+1) || l.ItemID != want.item || l.Quantity != want.quantity || l.UnitCost != want.cost ||
			l.Returned != 0 || l.Cause != "" || l.Version != 1 || !l.RemovedAt.IsZero() {
			t.Errorf("line %d = %+v, want item %d, quantity %d at %d, version 1", i+1, l, want.item, want.quantity, want.cost)
		}
	}
	var supplierIsNull, noteIsNull bool
	err = d.QueryRowContext(t.Context(), "SELECT supplier IS NULL, note IS NULL FROM purchases").Scan(&supplierIsNull, &noteIsNull)
	if err != nil || supplierIsNull || !noteIsNull {
		t.Errorf("supplier null %t, note null %t, %v; want a stored supplier and an absent note", supplierIsNull, noteIsNull, err)
	}

	// The worked example: 3 at 10.00, then 4 at 11.00.
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3000}) {
		t.Errorf("stock after the first purchase = %+v", got)
	}
	if _, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 4, "11.00")}}); err != nil {
		t.Fatal(err)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 7, Value: 7400}) {
		t.Errorf("stock after the second purchase = %+v, want 7 worth 7400", got)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 5, Value: 0}) {
		t.Errorf("stock of the free item = %+v, want 5 worth 0", got)
	}
	if got := count(t, d, "item_stock"); got != 2 {
		t.Errorf("%d stock rows, want 2: an item with no line gets none", got)
	}
}

func TestCreateRecordsOneActionAndNoEffects(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	p, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	var action, res string
	var resID int64
	var version *int64
	err = d.QueryRowContext(t.Context(), "SELECT action, resource, resource_id, version FROM action_audit").Scan(&action, &res, &resID, &version)
	if err != nil {
		t.Fatal(err)
	}
	if action != "purchase.create" || res != "purchases" || resID != p.ID || version == nil || *version != 1 {
		t.Errorf("action %q on %s %d at %v, want purchase.create on purchases %d at 1", action, res, resID, version, p.ID)
	}
	if got := writes(t, d); got.actions != 1 || got.effects != 0 {
		t.Errorf("writes = %+v, want one action and no effects", got)
	}
}

// The note as a browser sends it, and as it is stored.
const (
	noteSent = "line one\r\nline two\tend"
	noteKept = "line one\nline two\tend"
)

// notesAtTheLimit are a note of 500 code points once its CRLF counts as one,
// and the same with one more.
func notesAtTheLimit() (fits, over string) {
	fits = strings.Repeat("é", 250) + "\r\n" + strings.Repeat("é", 249)
	return fits, fits + "é"
}

func TestCreateAndEditStoreANoteWithLineBreaksAndTabsAsLF(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	fits, over := notesAtTheLimit()

	made, _, err := s.Create(t.Context(), actor, "", NewPurchase{Note: noteSent, Lines: []NewLine{buy(1, 1, "1")}})
	if err != nil || made.Note != noteKept {
		t.Fatalf("Create = %q, %v, want the note %q", made.Note, err, noteKept)
	}
	var stored string
	if err := d.QueryRowContext(t.Context(), "SELECT note FROM purchases WHERE id = ?", made.ID).Scan(&stored); err != nil || stored != noteKept {
		t.Errorf("stored note = %q, %v, want %q", stored, err, noteKept)
	}
	lone, _, err := s.Create(t.Context(), actor, "", NewPurchase{Note: "a\rb", Lines: []NewLine{buy(1, 1, "1")}})
	if err != nil || lone.Note != "a\nb" {
		t.Errorf("Create with a lone CR = %q, %v, want %q", lone.Note, err, "a\nb")
	}

	edited, err := s.Edit(t.Context(), actor, made.ID, PurchaseEdit{Version: 1, Purchase: NewPurchase{Note: " " + fits + " ", Lines: []NewLine{buy(1, 1, "1")}}})
	if err != nil || edited.Note != strings.Replace(fits, "\r\n", "\n", 1) {
		t.Fatalf("Edit = %q, %v, want the note of 500 code points with an LF", edited.Note, err)
	}
	_, err = s.Edit(t.Context(), actor, made.ID, PurchaseEdit{Version: 2, Purchase: NewPurchase{Note: over, Lines: []NewLine{buy(1, 1, "1")}}})
	if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
		t.Errorf("Edit with 501 code points = %v, want the note refused", err)
	}
	_, err = s.Edit(t.Context(), actor, made.ID, PurchaseEdit{Version: 2, Purchase: NewPurchase{Note: "a\x07b", Lines: []NewLine{buy(1, 1, "1")}}})
	if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
		t.Errorf("Edit with a bell = %v, want the note refused", err)
	}
}

func TestCreateAnswersAResendWithCRLFAsAReplay(t *testing.T) {
	t.Parallel()
	_, s := openShop(t)
	in := NewPurchase{Note: noteSent, Lines: []NewLine{buy(1, 1, "1")}}
	first, _, err := s.Create(t.Context(), actor, "key-1", in)
	if err != nil {
		t.Fatal(err)
	}
	in.Note = noteKept
	second, replayed, err := s.Create(t.Context(), actor, "key-1", in)
	if err != nil || !replayed || second.ID != first.ID {
		t.Errorf("Create = %d, replayed %t, %v, want the first purchase %d replayed", second.ID, replayed, err, first.ID)
	}
}

func TestCreateRefusesBadValuesTogetherAndWritesNothing(t *testing.T) {
	t.Parallel()
	tooLong := func(n int) string { return strings.Repeat("a", n) }
	tests := []struct {
		name string
		in   NewPurchase
		want []string
	}{
		{"supplier too long", NewPurchase{Supplier: tooLong(201), Lines: []NewLine{buy(1, 1, "1")}}, []string{"supplier"}},
		{"reference too long", NewPurchase{Reference: tooLong(101), Lines: []NewLine{buy(1, 1, "1")}}, []string{"reference"}},
		{"note too long", NewPurchase{Note: tooLong(501), Lines: []NewLine{buy(1, 1, "1")}}, []string{"note"}},
		{"control character", NewPurchase{Note: "a\x01", Lines: []NewLine{buy(1, 1, "1")}}, []string{"note"}},
		{"nul", NewPurchase{Note: "a\x00b", Lines: []NewLine{buy(1, 1, "1")}}, []string{"note"}},
		{"vertical tab", NewPurchase{Note: "a\vb", Lines: []NewLine{buy(1, 1, "1")}}, []string{"note"}},
		{"line break in the supplier", NewPurchase{Supplier: "a\nb", Lines: []NewLine{buy(1, 1, "1")}}, []string{"supplier"}},
		{"tab in the reference", NewPurchase{Reference: "a\tb", Lines: []NewLine{buy(1, 1, "1")}}, []string{"reference"}},
		{"not utf-8", NewPurchase{Supplier: "\xff", Lines: []NewLine{buy(1, 1, "1")}}, []string{"supplier"}},
		{"no lines", NewPurchase{}, []string{"lines"}},
		{"too many lines", NewPurchase{Lines: slices.Repeat([]NewLine{buy(1, 1, "1")}, 201)}, []string{"lines"}},
		{"unknown item", NewPurchase{Lines: []NewLine{buy(99, 1, "1")}}, []string{"lines/0/item_id"}},
		{"item zero", NewPurchase{Lines: []NewLine{buy(0, 1, "1")}}, []string{"lines/0/item_id"}},
		{"item twice", NewPurchase{Lines: []NewLine{buy(1, 1, "1"), buy(2, 1, "1"), buy(1, 2, "1")}}, []string{"lines/2/item_id"}},
		{"quantity zero", NewPurchase{Lines: []NewLine{buy(1, 0, "1")}}, []string{"lines/0/quantity"}},
		{"negative quantity", NewPurchase{Lines: []NewLine{buy(1, -1, "1")}}, []string{"lines/0/quantity"}},
		{"quantity over the limit", NewPurchase{Lines: []NewLine{buy(1, costing.MaxQuantity+1, "0")}}, []string{"lines/0/quantity"}},
		{"cost not a price", NewPurchase{Lines: []NewLine{buy(1, 1, "abc")}}, []string{"lines/0/unit_cost"}},
		{"cost empty", NewPurchase{Lines: []NewLine{buy(1, 1, "")}}, []string{"lines/0/unit_cost"}},
		{"cost negative", NewPurchase{Lines: []NewLine{buy(1, 1, "-1")}}, []string{"lines/0/unit_cost"}},
		{"cost with too many decimals", NewPurchase{Lines: []NewLine{buy(1, 1, "1.001")}}, []string{"lines/0/unit_cost"}},
		{"unit cost over its limit", NewPurchase{Lines: []NewLine{buy(1, 1, "10000000000.01")}}, []string{"lines/0/unit_cost"}},
		{"unit cost over its limit and quantity over its limit", NewPurchase{Lines: []NewLine{buy(1, 0, "10000000000.01")}},
			[]string{"lines/0/quantity", "lines/0/unit_cost"}},
		{"line value over its limit", NewPurchase{Lines: []NewLine{buy(1, 3, "5000000000.00")}}, []string{"lines/0"}},
		{"line value exactly at its limit passes the value check", NewPurchase{Lines: []NewLine{buy(1, 2, "5000000000.00"), buy(1, 1, "1")}},
			[]string{"lines/1/item_id"}},
		{"every refused field together", NewPurchase{
			Supplier: tooLong(201), Reference: "ok",
			Lines: []NewLine{buy(1, 0, "x"), buy(2, 1, "1"), buy(99, 1, "1.5.5")},
		}, []string{"supplier", "lines/0/quantity", "lines/0/unit_cost", "lines/2/item_id", "lines/2/unit_cost"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s := openShop(t)
			before := writes(t, d)
			_, _, err := s.Create(t.Context(), actor, "a-key", tt.in)
			if err == nil {
				t.Fatal("accepted")
			}
			if got := fieldNames(t, err); !slices.Equal(got, tt.want) {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
			if got := writes(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateWithNoCurrencyRefusesTheFirstUnitCost(t *testing.T) {
	t.Parallel()
	d := openDB(t)
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('A', 'Item A', 0, 0)")
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('B', 'Item B', 0, 0)")
	s := NewPurchases(d)

	_, _, err := s.Create(t.Context(), actor, "k", NewPurchase{Lines: []NewLine{buy(1, 1, "1"), buy(2, 1, "1")}})
	if !errors.Is(err, ErrNoCurrency) {
		t.Fatalf("error = %v, want ErrNoCurrency", err)
	}
	if got := fieldNames(t, err); !slices.Equal(got, []string{"lines/0/unit_cost"}) {
		t.Errorf("fields = %v, want the first unit cost", got)
	}
	if got := writes(t, d); got != (written{}) {
		t.Errorf("writes = %+v, want none", got)
	}
}

func TestCreateRefusesAnArchivedItemForTheWholePurchase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		lines    []NewLine
		archived int64
		wantItem int64
	}{
		{"the only line", []NewLine{buy(2, 1, "1")}, 2, 2},
		{"the second of three", []NewLine{buy(1, 1, "1"), buy(2, 1, "1"), buy(3, 1, "1")}, 2, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s := openShop(t)
			exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", tt.archived)
			before := writes(t, d)
			_, _, err := s.Create(t.Context(), actor, "k", NewPurchase{Lines: tt.lines})
			ae, ok := errors.AsType[*ArchivedError](err)
			if !ok || ae.ItemID != tt.wantItem || ae.SKU != "B" || !errors.Is(err, ErrArchived) {
				t.Fatalf("error = %v, want an ArchivedError naming item %d", err, tt.wantItem)
			}
			if got := writes(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

// refusals lists the lines a joined refusal names, in the order it names
// them: the reason, the line and the item's SKU.
func refusals(err error) []string {
	switch e := err.(type) {
	case *ArchivedError:
		return []string{"archived " + strconv.Itoa(e.Line) + " " + e.SKU}
	case *LimitError:
		return []string{e.Limit + " " + strconv.Itoa(e.Line) + " " + e.SKU}
	case interface{ Unwrap() []error }:
		var out []string
		for _, inner := range e.Unwrap() {
			out = append(out, refusals(inner)...)
		}
		return out
	case interface{ Unwrap() error }:
		return refusals(e.Unwrap())
	}
	return nil
}

func TestCreateChecksThePurchaseWholeBeforeRefusingIt(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id IN (1, 3)")
	exec(t, d, "INSERT INTO item_stock (item_id, quantity, value) VALUES (2, ?, 0)", costing.MaxQuantity-1)
	before := writes(t, d)

	_, _, err := s.Create(t.Context(), actor, "k", NewPurchase{Lines: []NewLine{buy(1, 1, "1"), buy(2, 2, "0"), buy(3, 1, "1")}})
	want := []string{"archived 0 A", "quantity 1 B", "archived 2 C"}
	if got := refusals(err); !slices.Equal(got, want) {
		t.Errorf("refusals = %v, want %v", got, want)
	}
	if !errors.Is(err, ErrArchived) || !errors.Is(err, ErrStockLimit) {
		t.Errorf("error = %v, want it to match ErrArchived and ErrStockLimit", err)
	}
	if got := writes(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestCreateRefusesALineForBothAnArchivedItemAndALimit(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")
	exec(t, d, "INSERT INTO item_stock (item_id, quantity, value) VALUES (2, ?, 0)", costing.MaxQuantity)
	_, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(2, 1, "0")}})
	if got, want := refusals(err), []string{"archived 0 B", "quantity 0 B"}; !slices.Equal(got, want) {
		t.Errorf("refusals = %v, want %v", got, want)
	}
}

func TestCreateRefusesBadValuesBeforeAnArchivedItemOrALimit(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
	_, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, "1"), buy(2, 0, "1")}})
	if got := fieldNames(t, err); !slices.Equal(got, []string{"lines/1/quantity"}) {
		t.Errorf("error = %v, want the bad quantity, not the archived item", err)
	}
}

func TestCreateRefusesWhatWouldPassAStockLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		onHand    costing.Stock
		line      NewLine
		wantLimit string
		wantErr   error
	}{
		{"quantity", costing.Stock{Quantity: costing.MaxQuantity - 1, Value: 0}, buy(2, 2, "0"), LimitQuantity, costing.ErrQuantityLimit},
		{"value", costing.Stock{Quantity: 1, Value: costing.MaxValue}, buy(2, 1, "0.01"), LimitValue, costing.ErrValueLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s := openShop(t)
			exec(t, d, "INSERT INTO item_stock (item_id, quantity, value) VALUES (2, ?, ?)", tt.onHand.Quantity, tt.onHand.Value)
			before := writes(t, d)
			// The first line is fine; its stock must not stay either.
			_, _, err := s.Create(t.Context(), actor, "k", NewPurchase{Lines: []NewLine{buy(1, 1, "1"), tt.line}})
			le, ok := errors.AsType[*LimitError](err)
			if !ok || le.ItemID != 2 || le.SKU != "B" || le.Limit != tt.wantLimit ||
				!errors.Is(err, ErrStockLimit) || !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want a %s LimitError for item 2", err, tt.wantLimit)
			}
			if got := writes(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := stockOf(t, d, 2); got != tt.onHand {
				t.Errorf("stock = %+v, want %+v kept", got, tt.onHand)
			}
		})
	}
}

func TestCreateAnswersARepeatedKeyWithTheFirstPurchase(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	in := NewPurchase{Supplier: "Acme", Lines: []NewLine{buy(1, 3, "10.00")}}
	first, replayed, err := s.Create(t.Context(), actor, "key-1", in)
	if err != nil || replayed {
		t.Fatalf("first Create = %v, replayed %t", err, replayed)
	}
	before := writes(t, d)

	// The same request, spaced differently, after the item was archived.
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
	again := NewPurchase{Supplier: " Acme ", Lines: []NewLine{buy(1, 3, "10.00")}}
	second, replayed, err := s.Create(t.Context(), actor, "key-1", again)
	if err != nil || !replayed {
		t.Fatalf("second Create = %v, replayed %t; want a replay", err, replayed)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("replay = %+v, want %+v", second, first)
	}
	if got := writes(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a replay writes nothing and records no action", got, before)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3000}) {
		t.Errorf("stock = %+v, want it counted once", got)
	}
}

func TestCreateRefusesAKeyUsedForAnotherRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   NewPurchase
	}{
		{"another quantity", NewPurchase{Lines: []NewLine{buy(1, 4, "10.00")}}},
		{"another supplier", NewPurchase{Supplier: "Other", Lines: []NewLine{buy(1, 3, "10.00")}}},
		{"another cost written the same", NewPurchase{Lines: []NewLine{buy(1, 3, "10")}}},
		{"another item", NewPurchase{Lines: []NewLine{buy(2, 3, "10.00")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s := openShop(t)
			if _, _, err := s.Create(t.Context(), actor, "key-1", NewPurchase{Lines: []NewLine{buy(1, 3, "10.00")}}); err != nil {
				t.Fatal(err)
			}
			before := writes(t, d)
			_, _, err := s.Create(t.Context(), actor, "key-1", tt.in)
			if !errors.Is(err, idempotency.ErrKeyReused) {
				t.Errorf("error = %v, want ErrKeyReused", err)
			}
			if got := writes(t, d); got != before {
				t.Errorf("writes = %+v, want %+v", got, before)
			}
		})
	}
}

func TestCreateKeepsNoKeyForARefusedRequest(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	_, _, err := s.Create(t.Context(), actor, "key-1", NewPurchase{Lines: []NewLine{buy(1, 0, "1")}})
	if err == nil {
		t.Fatal("accepted")
	}
	if got := count(t, d, "idempotency"); got != 0 {
		t.Errorf("%d keys kept after a refusal", got)
	}
	// The same key now makes a fresh create, not a replay.
	_, replayed, err := s.Create(t.Context(), actor, "key-1", NewPurchase{Lines: []NewLine{buy(1, 1, "1")}})
	if err != nil || replayed {
		t.Errorf("Create = %v, replayed %t; want a new purchase", err, replayed)
	}
}

func TestCreateRefusesABadKeyAndWritesNothing(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	for _, key := range []string{"has space", "tab\t", strings.Repeat("k", 65), "é"} {
		_, _, err := s.Create(t.Context(), actor, key, NewPurchase{Lines: []NewLine{buy(1, 1, "1")}})
		if !errors.Is(err, idempotency.ErrBadKey) {
			t.Errorf("key %q: error = %v, want ErrBadKey", key, err)
		}
	}
	if got := writes(t, d); got != (written{}) {
		t.Errorf("writes = %+v, want none", got)
	}
}

func TestCreateWithoutAKeyMakesEachRequestANewPurchase(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	in := NewPurchase{Lines: []NewLine{buy(1, 1, "1")}}
	for range 2 {
		if _, replayed, err := s.Create(t.Context(), actor, "", in); err != nil || replayed {
			t.Fatalf("Create = %v, replayed %t", err, replayed)
		}
	}
	if got := writes(t, d); got.purchases != 2 || got.keys != 0 {
		t.Errorf("writes = %+v, want two purchases and no key", got)
	}
}

func TestTwoRequestsWithOneKeyAtOnceEndAsOneCreateAndOneReplay(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	in := NewPurchase{Lines: []NewLine{buy(1, 3, "10.00")}}
	start := make(chan struct{})
	type result struct {
		p        Purchase
		replayed bool
		err      error
	}
	results := make([]result, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			<-start
			results[i].p, results[i].replayed, results[i].err = s.Create(context.Background(), actor, "key-1", in)
		})
	}
	close(start)
	wg.Wait()

	replays := 0
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("request %d: %v", i, r.err)
		}
		if r.replayed {
			replays++
		}
	}
	if replays != 1 {
		t.Errorf("%d replays, want 1", replays)
	}
	if results[0].p.ID != results[1].p.ID {
		t.Errorf("purchases %d and %d, want one", results[0].p.ID, results[1].p.ID)
	}
	if got := writes(t, d); got.purchases != 1 || got.actions != 1 || got.keys != 1 {
		t.Errorf("writes = %+v, want one purchase, one action, one key", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3000}) {
		t.Errorf("stock = %+v, want it counted once", got)
	}
}

func TestCreateWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	before := writes(t, d)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, _, err := s.Create(t.Context(), actor, "key-1", NewPurchase{Lines: []NewLine{buy(1, 1, "1")}})
	if err == nil {
		t.Fatal("the purchase was stored although its audit row could not be written")
	}
	if got := writes(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, stock and key included", got, before)
	}
}
