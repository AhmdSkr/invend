package ledger

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

// openWasteStore is openShop with waste too.
func openWasteStore(t *testing.T) (*db.DB, *Purchases, *Wastes) {
	t.Helper()
	d, p := openShop(t)
	return d, p, NewWastes(d)
}

// wasteWritten counts every table a waste's create writes to, and the stock
// it changes.
type wasteWritten struct {
	wastes, lines, keys, actions, effects int
	stock                                 [3]costing.Stock
}

func wasteWrites(t *testing.T, d *db.DB) wasteWritten {
	t.Helper()
	return wasteWritten{
		wastes: count(t, d, "wastes"), lines: count(t, d, "waste_lines"),
		keys: count(t, d, "idempotency"), actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [3]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2), stockOf(t, d, 3)},
	}
}

func discard(itemID, quantity int64) NewWasteLine {
	return NewWasteLine{ItemID: itemID, Quantity: quantity}
}

func TestCreateWasteStoresTheWasteAndTakesItsGoodsOutOfStock(t *testing.T) {
	t.Parallel()
	d, p, w := openWasteStore(t)
	if _, _, err := p.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 10, "5.00")}}); err != nil {
		t.Fatal(err)
	}
	before := count(t, d, "action_audit")

	waste, replayed, err := w.Create(t.Context(), actor, "", NewWaste{Note: "  spoiled  ", Lines: []NewWasteLine{discard(1, 2)}})
	if err != nil || replayed {
		t.Fatalf("Create = %v, replayed %t", err, replayed)
	}
	if waste.ID == 0 || waste.Version != 1 || waste.Note != "spoiled" || waste.TotalCost != 1000 {
		t.Errorf("waste = %+v, want version 1, note spoiled and a cost of 1000", waste)
	}
	if !waste.CreatedAt.Equal(waste.UpdatedAt) || waste.CreatedAt.IsZero() || !waste.VoidedAt.IsZero() {
		t.Errorf("times %v, %v, voided %v", waste.CreatedAt, waste.UpdatedAt, waste.VoidedAt)
	}
	if len(waste.Lines) != 1 {
		t.Fatalf("%d lines, want 1", len(waste.Lines))
	}
	l := waste.Lines[0]
	if l.LineNo != 1 || l.ItemID != 1 || l.Quantity != 2 || l.LineCost != 1000 || l.Cause != "" || l.Version != 1 ||
		!l.RemovedAt.IsZero() || l.ItemSKU != "A" || l.ItemName != "Item A" {
		t.Errorf("line = %+v, want item 1, quantity 2 costing 1000, version 1", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 8, Value: 4000}) {
		t.Errorf("stock = %+v, want 8 worth 4000", got)
	}

	var action, res string
	var resID int64
	var version *int64
	err = d.QueryRowContext(t.Context(),
		"SELECT action, resource, resource_id, version FROM action_audit WHERE action LIKE 'waste.%'").
		Scan(&action, &res, &resID, &version)
	if err != nil {
		t.Fatal(err)
	}
	if action != "waste.create" || res != "waste" || resID != waste.ID || version == nil || *version != 1 {
		t.Errorf("action %q on %s %d at %v, want waste.create on waste %d at 1", action, res, resID, version, waste.ID)
	}
	if got := count(t, d, "action_audit"); got != before+1 {
		t.Errorf("%d actions, want %d: one more", got, before+1)
	}
}

func TestCreateWasteStoresANoteWithLineBreaksAndTabsAsLF(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	waste, _, err := w.Create(t.Context(), actor, "", NewWaste{Note: "a\r\nb\rc\td", Lines: []NewWasteLine{discard(1, 1)}})
	if err != nil {
		t.Fatal(err)
	}
	if waste.Note != "a\nb\nc\td" {
		t.Errorf("note = %q, want %q", waste.Note, "a\nb\nc\td")
	}
}

func TestCreateWasteRefusesBadValuesTogetherAndWritesNothing(t *testing.T) {
	t.Parallel()
	manyLines := func(n int) []NewWasteLine {
		lines := make([]NewWasteLine, n)
		for i := range lines {
			lines[i] = discard(1, 1)
		}
		return lines
	}
	tests := []struct {
		name string
		in   NewWaste
		want []string
	}{
		{"empty note", NewWaste{Lines: []NewWasteLine{discard(1, 1)}}, []string{"note"}},
		{"blank note", NewWaste{Note: " \t\n ", Lines: []NewWasteLine{discard(1, 1)}}, []string{"note"}},
		{"note of 501 characters", NewWaste{Note: strings.Repeat("é", 501), Lines: []NewWasteLine{discard(1, 1)}}, []string{"note"}},
		{"control character in the note", NewWaste{Note: "a\x07b", Lines: []NewWasteLine{discard(1, 1)}}, []string{"note"}},
		{"no lines", NewWaste{Note: "x"}, []string{"lines"}},
		{"201 lines", NewWaste{Note: "x", Lines: manyLines(201)}, []string{"lines"}},
		{"duplicate item", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 1), discard(1, 1)}}, []string{"lines/1/item_id"}},
		{"quantity 0", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 0)}}, []string{"lines/0/quantity"}},
		{"quantity over the limit", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, costing.MaxQuantity+1)}}, []string{"lines/0/quantity"}},
		{"unknown item", NewWaste{Note: "x", Lines: []NewWasteLine{discard(99, 1)}}, []string{"lines/0/item_id"}},
		{"everything at once", NewWaste{Lines: []NewWasteLine{discard(99, 0)}}, []string{"note", "lines/0/item_id", "lines/0/quantity"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, w := openWasteStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
			before := wasteWrites(t, d)
			_, _, err := w.Create(t.Context(), actor, "k", tt.in)
			if got := fieldNames(t, err); !slices.Equal(got, tt.want) {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
			if got := wasteWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateWasteChecksTheWasteWholeBeforeRefusingIt(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	stock(t, d, 2, costing.Stock{Quantity: 2, Value: 200})
	stock(t, d, 3, costing.Stock{Quantity: 1, Value: 100})
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id IN (1, 3)")
	before := wasteWrites(t, d)

	tests := []struct {
		name string
		in   NewWaste
		want []string
	}{
		{
			"archived items and a shortfall, in line order",
			NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 1), discard(2, 3), discard(3, 2)}},
			[]string{"archived 0 A", "stock 1 B 2", "archived 2 C", "stock 2 C 1"},
		},
		{
			"a bad note does not hide the lines",
			NewWaste{Lines: []NewWasteLine{discard(1, 1), discard(2, 3)}},
			[]string{"archived 0 A", "stock 1 B 2"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := w.Create(t.Context(), actor, "k", tt.in)
			if got := saleRefusals(err); !slices.Equal(got, tt.want) {
				t.Errorf("refusals = %v, want %v", got, tt.want)
			}
			if !errors.Is(err, ErrArchived) || !errors.Is(err, ErrNotEnoughStock) {
				t.Errorf("error = %v, want it to match ErrArchived and ErrNotEnoughStock", err)
			}
			if got := wasteWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateWasteNamesTheShortfallOfEachLine(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	stock(t, d, 2, costing.Stock{Quantity: 2, Value: 200})
	_, _, err := w.Create(t.Context(), actor, "", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 6), discard(2, 3)}})
	lineErrs := LineErrors(err)
	if len(lineErrs) != 2 {
		t.Fatalf("%d line errors in %v, want 2", len(lineErrs), err)
	}
	for i, want := range []StockError{
		{Line: 0, ItemID: 1, SKU: "A", Unit: "pcs", OnHand: 5},
		{Line: 1, ItemID: 2, SKU: "B", Unit: "pcs", OnHand: 2},
	} {
		got, ok := lineErrs[i].(*StockError)
		if !ok || *got != want {
			t.Errorf("line error %d = %#v, want %+v", i, lineErrs[i], want)
		}
	}
}

func TestCreateWasteWithNoCurrencyIsRefusedWithAPlainReason(t *testing.T) {
	t.Parallel()
	d := openDB(t)
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('A', 'Item A', 0, 0)")
	w := NewWastes(d)

	_, _, err := w.Create(t.Context(), actor, "k", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 1)}})
	if !errors.Is(err, ErrNoCurrency) {
		t.Fatalf("error = %v, want ErrNoCurrency", err)
	}
	ve, _ := errors.AsType[*ValidationError](err)
	want := "no waste can be entered until root sets the currency"
	if ve == nil || len(ve.Fields) != 1 || ve.Fields[0].Reason != want {
		t.Errorf("error = %v, want the one reason %q", err, want)
	}
	if got := wasteWrites(t, d); got != (wasteWritten{}) {
		t.Errorf("writes = %+v, want none", got)
	}
}

func TestCreateWasteAnswersARepeatedKeyWithTheFirstWaste(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	in := NewWaste{Note: "spoiled", Lines: []NewWasteLine{discard(1, 3)}}
	first, replayed, err := w.Create(t.Context(), actor, "key-1", in)
	if err != nil || replayed {
		t.Fatalf("first Create = %v, replayed %t", err, replayed)
	}
	before := wasteWrites(t, d)

	// The same request, spaced differently, after the item was archived.
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
	again := NewWaste{Note: " spoiled ", Lines: []NewWasteLine{discard(1, 3)}}
	second, replayed, err := w.Create(t.Context(), actor, "key-1", again)
	if err != nil || !replayed {
		t.Fatalf("second Create = %v, replayed %t; want a replay", err, replayed)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("replay = %+v, want %+v", second, first)
	}
	if got := wasteWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a replay writes nothing", got, before)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 200}) {
		t.Errorf("stock = %+v, want it taken once", got)
	}
}

func TestCreateWasteRefusesAKeyUsedForAnotherRequestAndABadKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		key  string
		in   NewWaste
		want error
	}{
		{"another quantity", "key-1", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 2)}}, idempotency.ErrKeyReused},
		{"another note", "key-1", NewWaste{Note: "y", Lines: []NewWasteLine{discard(1, 1)}}, idempotency.ErrKeyReused},
		{"another item", "key-1", NewWaste{Note: "x", Lines: []NewWasteLine{discard(2, 1)}}, idempotency.ErrKeyReused},
		{"a key of the wrong shape", "bad key\n", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 1)}}, idempotency.ErrBadKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, w := openWasteStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
			stock(t, d, 2, costing.Stock{Quantity: 5, Value: 500})
			if _, _, err := w.Create(t.Context(), actor, "key-1", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 1)}}); err != nil {
				t.Fatal(err)
			}
			before := wasteWrites(t, d)
			_, _, err := w.Create(t.Context(), actor, tt.key, tt.in)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if got := wasteWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v", got, before)
			}
		})
	}
}

func TestWasteAppearsInTheItemsLedgerWithANegativeQuantity(t *testing.T) {
	t.Parallel()
	_, p, w := openWasteStore(t)
	if _, _, err := p.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 10, "5.00")}}); err != nil {
		t.Fatal(err)
	}
	waste, _, err := w.Create(t.Context(), actor, "", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	for _, view := range []View{Recorded, Corrected} {
		t.Run(string(view), func(t *testing.T) {
			rows, _, err := p.LedgerRows(t.Context(), 1, view, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			var found []LedgerRow
			for _, r := range rows {
				if r.Kind == "waste" {
					found = append(found, r)
				}
			}
			if len(found) != 1 {
				t.Fatalf("%d waste rows in %+v, want 1", len(found), rows)
			}
			r := found[0]
			if r.DocumentID != waste.ID || r.LineNo != 1 || r.Version != 1 || r.Quantity != -2 || r.Balance != 8 {
				t.Errorf("row = %+v, want waste %d line 1 version 1, quantity -2, balance 8", r, waste.ID)
			}
		})
	}
}
