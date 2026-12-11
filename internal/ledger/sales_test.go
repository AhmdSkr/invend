package ledger

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

// openStore is openShop with sales too.
func openStore(t *testing.T) (*db.DB, *Purchases, *Sales) {
	t.Helper()
	d, p := openShop(t)
	return d, p, NewSales(d)
}

// stock sets what itemID has on hand.
func stock(t *testing.T, d *db.DB, itemID int64, s costing.Stock) {
	t.Helper()
	exec(t, d, "INSERT INTO item_stock (item_id, quantity, value) VALUES (?, ?, ?)", itemID, s.Quantity, s.Value)
}

// saleWritten counts every table a sale's create writes to, and the stock it
// changes.
type saleWritten struct {
	sales, lines, keys, actions, effects int
	stock                                [3]costing.Stock
}

func saleWrites(t *testing.T, d *db.DB) saleWritten {
	t.Helper()
	return saleWritten{
		sales: count(t, d, "sales"), lines: count(t, d, "sale_lines"),
		keys: count(t, d, "idempotency"), actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [3]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2), stockOf(t, d, 3)},
	}
}

func sell(itemID, quantity int64, unitPrice string) NewSaleLine {
	return NewSaleLine{ItemID: itemID, Quantity: quantity, UnitPrice: unitPrice}
}

// lineCosts are the stored costs of the sale's lines, in line order.
func lineCosts(t *testing.T, d *db.DB, saleID int64) []int64 {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT line_cost FROM sale_lines WHERE sale_id = ? ORDER BY line_no", saleID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	costs := []int64{}
	for rows.Next() {
		var c int64
		if err := rows.Scan(&c); err != nil {
			t.Fatal(err)
		}
		costs = append(costs, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return costs
}

func TestCreateSaleStoresTheSaleAndTakesItsGoodsOutOfStock(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 4, Value: 0})

	sale, replayed, err := s.Create(t.Context(), actor, "", NewSale{
		Client: "  Bob  ", Note: "  ", Lines: []NewSaleLine{sell(1, 3, "2.50"), sell(2, 4, "0.01")},
	})
	if err != nil || replayed {
		t.Fatalf("Create = %v, replayed %t", err, replayed)
	}
	if sale.ID == 0 || sale.Version != 1 || sale.Client != "Bob" || sale.Reference != "" || sale.Note != "" {
		t.Errorf("sale = %+v, want version 1, client Bob and nothing else", sale)
	}
	if !sale.CreatedAt.Equal(sale.UpdatedAt) || sale.CreatedAt.IsZero() || !sale.VoidedAt.IsZero() {
		t.Errorf("times %v, %v, voided %v", sale.CreatedAt, sale.UpdatedAt, sale.VoidedAt)
	}
	if len(sale.Lines) != 2 {
		t.Fatalf("%d lines, want 2", len(sale.Lines))
	}
	for i, want := range []struct{ item, quantity, price int64 }{{1, 3, 250}, {2, 4, 1}} {
		l := sale.Lines[i]
		if l.LineNo != int64(i+1) || l.ItemID != want.item || l.Quantity != want.quantity || l.UnitPrice != want.price ||
			l.Refunded != 0 || l.Cause != "" || l.Version != 1 || !l.RemovedAt.IsZero() {
			t.Errorf("line %d = %+v, want item %d, quantity %d at %d, version 1", i+1, l, want.item, want.quantity, want.price)
		}
	}
	if sale.Total != 754 {
		t.Errorf("total = %d, want 754", sale.Total)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 7, Value: 700}) {
		t.Errorf("stock of item 1 = %+v, want 7 worth 700", got)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{}) {
		t.Errorf("stock of item 2 = %+v, want none", got)
	}
	if got := lineCosts(t, d, sale.ID); !slices.Equal(got, []int64{300, 0}) {
		t.Errorf("line costs = %v, want [300 0]", got)
	}

	var action, res string
	var resID int64
	var version *int64
	err = d.QueryRowContext(t.Context(), "SELECT action, resource, resource_id, version FROM action_audit").Scan(&action, &res, &resID, &version)
	if err != nil {
		t.Fatal(err)
	}
	if action != "sale.create" || res != "sales" || resID != sale.ID || version == nil || *version != 1 {
		t.Errorf("action %q on %s %d at %v, want sale.create on sales %d at 1", action, res, resID, version, sale.ID)
	}
	if got := saleWrites(t, d); got.actions != 1 || got.effects != 0 {
		t.Errorf("writes = %+v, want one action and no effects", got)
	}
}

func TestSalesCostTheirGoodsAtTheAverage(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	// 7 bought for 74.00 in all.
	if _, _, err := p.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 3, "10.00")}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 4, "11.00")}}); err != nil {
		t.Fatal(err)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 7, Value: 7400}) {
		t.Fatalf("stock = %+v, want 7 worth 7400", got)
	}

	for _, step := range []struct {
		quantity, cost int64
		after          costing.Stock
	}{
		{2, 2114, costing.Stock{Quantity: 5, Value: 5286}},
		{3, 3172, costing.Stock{Quantity: 2, Value: 2114}},
		{2, 2114, costing.Stock{Quantity: 0, Value: 0}},
	} {
		sale, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, step.quantity, "15.00")}})
		if err != nil {
			t.Fatalf("sell %d: %v", step.quantity, err)
		}
		if got := lineCosts(t, d, sale.ID); !slices.Equal(got, []int64{step.cost}) {
			t.Errorf("sell %d: line cost = %v, want %d", step.quantity, got, step.cost)
		}
		if got := stockOf(t, d, 1); got != step.after {
			t.Errorf("sell %d: stock = %+v, want %+v", step.quantity, got, step.after)
		}
	}

	before := saleWrites(t, d)
	_, _, err := s.Create(t.Context(), actor, "k", NewSale{Lines: []NewSaleLine{sell(1, 1, "15.00")}})
	se, ok := errors.AsType[*StockError](err)
	if !ok || se.ItemID != 1 || se.SKU != "A" || se.Unit != "pcs" || se.OnHand != 0 || se.Line != 0 || !errors.Is(err, ErrNotEnoughStock) {
		t.Fatalf("error = %v, want a StockError for item 1 with none on hand", err)
	}
	if got := saleWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestCreateSaleAndEditStoreANoteWithLineBreaksAndTabsAsLF(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	fits, over := notesAtTheLimit()

	made, _, err := s.Create(t.Context(), actor, "key-1", NewSale{Note: noteSent, Lines: []NewSaleLine{sell(1, 1, "2.50")}})
	if err != nil || made.Note != noteKept {
		t.Fatalf("Create = %q, %v, want the note %q", made.Note, err, noteKept)
	}
	var stored string
	if err := d.QueryRowContext(t.Context(), "SELECT note FROM sales WHERE id = ?", made.ID).Scan(&stored); err != nil || stored != noteKept {
		t.Errorf("stored note = %q, %v, want %q", stored, err, noteKept)
	}
	again, replayed, err := s.Create(t.Context(), actor, "key-1", NewSale{Note: noteKept, Lines: []NewSaleLine{sell(1, 1, "2.50")}})
	if err != nil || !replayed || again.ID != made.ID {
		t.Errorf("Create of the same note with LF = %d, replayed %t, %v, want the first sale replayed", again.ID, replayed, err)
	}
	for _, bad := range []string{"a\x00b", "a\x07b", "a\vb", over} {
		_, _, err := s.Create(t.Context(), actor, "", NewSale{Note: bad, Lines: []NewSaleLine{sell(1, 1, "2.50")}})
		if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
			t.Errorf("Create with note %q = %v, want the note refused", bad, err)
		}
	}

	edited, err := s.Edit(t.Context(), actor, made.ID, SaleEdit{Version: 1, Sale: NewSale{Note: " " + fits + " ", Lines: []NewSaleLine{sell(1, 1, "2.50")}}})
	if err != nil || edited.Note != strings.Replace(fits, "\r\n", "\n", 1) {
		t.Fatalf("Edit = %q, %v, want the note of 500 code points with an LF", edited.Note, err)
	}
	for _, bad := range []string{"a\x00b", "a\x07b", "a\vb", over} {
		_, err := s.Edit(t.Context(), actor, made.ID, SaleEdit{Version: 2, Sale: NewSale{Note: bad, Lines: []NewSaleLine{sell(1, 1, "2.50")}}})
		if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
			t.Errorf("Edit with note %q = %v, want the note refused", bad, err)
		}
	}
}

func TestCreateSaleRefusesBadValuesTogetherAndWritesNothing(t *testing.T) {
	t.Parallel()
	tooLong := func(n int) string { return strings.Repeat("a", n) }
	tests := []struct {
		name string
		in   NewSale
		want []string
	}{
		{"client too long", NewSale{Client: tooLong(201), Lines: []NewSaleLine{sell(1, 1, "1")}}, []string{"client"}},
		{"reference too long", NewSale{Reference: tooLong(101), Lines: []NewSaleLine{sell(1, 1, "1")}}, []string{"reference"}},
		{"note too long", NewSale{Note: tooLong(501), Lines: []NewSaleLine{sell(1, 1, "1")}}, []string{"note"}},
		{"no lines", NewSale{}, []string{"lines"}},
		{"too many lines", NewSale{Lines: slices.Repeat([]NewSaleLine{sell(1, 1, "1")}, 201)}, []string{"lines"}},
		{"unknown item", NewSale{Lines: []NewSaleLine{sell(99, 1, "1")}}, []string{"lines/0/item_id"}},
		{"item twice", NewSale{Lines: []NewSaleLine{sell(1, 1, "1"), sell(2, 1, "1"), sell(1, 2, "1")}}, []string{"lines/2/item_id"}},
		{"quantity zero", NewSale{Lines: []NewSaleLine{sell(1, 0, "1")}}, []string{"lines/0/quantity"}},
		{"quantity over the limit", NewSale{Lines: []NewSaleLine{sell(1, costing.MaxQuantity+1, "1")}}, []string{"lines/0/quantity"}},
		{"price zero", NewSale{Lines: []NewSaleLine{sell(1, 1, "0")}}, []string{"lines/0/unit_price"}},
		{"price not a price", NewSale{Lines: []NewSaleLine{sell(1, 1, "abc")}}, []string{"lines/0/unit_price"}},
		{"price negative", NewSale{Lines: []NewSaleLine{sell(1, 1, "-1")}}, []string{"lines/0/unit_price"}},
		{"unit price over its limit", NewSale{Lines: []NewSaleLine{sell(1, 1, "10000000000.01")}}, []string{"lines/0/unit_price"}},
		{"line over its limit", NewSale{Lines: []NewSaleLine{sell(1, 3, "5000000000.00")}}, []string{"lines/0"}},
		{"every refused field together", NewSale{
			Client: tooLong(201),
			Lines:  []NewSaleLine{sell(1, 0, "0"), sell(99, 1, "1"), sell(1, 1, "1"), sell(2, 3, "5000000000.00")},
		}, []string{"client", "lines/0/quantity", "lines/0/unit_price", "lines/1/item_id", "lines/2/item_id", "lines/3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, s := openStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
			before := saleWrites(t, d)
			_, _, err := s.Create(t.Context(), actor, "a-key", tt.in)
			if err == nil {
				t.Fatal("accepted")
			}
			if got := fieldNames(t, err); !slices.Equal(got, tt.want) {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
			if got := saleWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateSaleWordsItsPriceRefusals(t *testing.T) {
	t.Parallel()
	_, _, s := openStore(t)
	_, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, 1, "0"), sell(2, 3, "5000000000.00")}})
	ve, ok := errors.AsType[*ValidationError](err)
	if !ok || len(ve.Fields) != 2 {
		t.Fatalf("error = %v, want two refused fields", err)
	}
	want := []FieldError{
		{Field: "lines/0/unit_price", Reason: "a unit price is at least 0.01"},
		{Field: "lines/1", Reason: "a line totals at most 10000000000.00"},
	}
	if !slices.Equal(ve.Fields, want) {
		t.Errorf("fields = %+v, want %+v", ve.Fields, want)
	}
}

func TestCreateSaleWithNoCurrencyRefusesTheFirstUnitPrice(t *testing.T) {
	t.Parallel()
	d := openDB(t)
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('A', 'Item A', 0, 0)")
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('B', 'Item B', 0, 0)")
	s := NewSales(d)

	_, _, err := s.Create(t.Context(), actor, "k", NewSale{Lines: []NewSaleLine{sell(1, 1, "1"), sell(2, 1, "1")}})
	if !errors.Is(err, ErrNoCurrency) {
		t.Fatalf("error = %v, want ErrNoCurrency", err)
	}
	ve, _ := errors.AsType[*ValidationError](err)
	want := []FieldError{{Field: "lines/0/unit_price", Reason: "no price can be entered until root sets the currency"}}
	if ve == nil || !slices.Equal(ve.Fields, want) {
		t.Errorf("error = %v, want the first unit price refused for want of a currency", err)
	}
	if got := saleWrites(t, d); got != (saleWritten{}) {
		t.Errorf("writes = %+v, want none", got)
	}
}

// saleRefusals lists the lines a joined refusal of a sale names, in the
// order it names them: the reason, the line, the item's SKU and, for a lack
// of stock, what it holds.
func saleRefusals(err error) []string {
	switch e := err.(type) {
	case *ArchivedError:
		return []string{"archived " + strconv.Itoa(e.Line) + " " + e.SKU}
	case *StockError:
		return []string{"stock " + strconv.Itoa(e.Line) + " " + e.SKU + " " + strconv.FormatInt(e.OnHand, 10)}
	case interface{ Unwrap() []error }:
		var out []string
		for _, inner := range e.Unwrap() {
			out = append(out, saleRefusals(inner)...)
		}
		return out
	case interface{ Unwrap() error }:
		return saleRefusals(e.Unwrap())
	}
	return nil
}

func TestCreateSaleChecksTheSaleWholeBeforeRefusingIt(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	stock(t, d, 2, costing.Stock{Quantity: 2, Value: 200})
	stock(t, d, 3, costing.Stock{Quantity: 1, Value: 100})
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id IN (1, 3)")
	before := saleWrites(t, d)

	_, _, err := s.Create(t.Context(), actor, "k", NewSale{Lines: []NewSaleLine{sell(1, 1, "1"), sell(2, 3, "1"), sell(3, 2, "1")}})
	want := []string{"archived 0 A", "stock 1 B 2", "archived 2 C", "stock 2 C 1"}
	if got := saleRefusals(err); !slices.Equal(got, want) {
		t.Errorf("refusals = %v, want %v", got, want)
	}
	if !errors.Is(err, ErrArchived) || !errors.Is(err, ErrNotEnoughStock) {
		t.Errorf("error = %v, want it to match ErrArchived and ErrNotEnoughStock", err)
	}
	if got := saleWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestCreateSaleWithABadFieldAlsoNamesTheLinesThatCanBeChecked(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		lines  []NewSaleLine
		fields []string
		want   []string
	}{
		{
			"a line over its stock and a line with no price",
			[]NewSaleLine{sell(1, 267, "1"), sell(2, 1, "")},
			[]string{"lines/1/unit_price"},
			[]string{"stock 0 A 5"},
		},
		{
			"a line with a bad quantity is not checked",
			[]NewSaleLine{sell(1, 267, "1"), sell(2, 0, "1")},
			[]string{"lines/1/quantity"},
			[]string{"stock 0 A 5"},
		},
		{
			"a line over its stock with a bad price carries both",
			[]NewSaleLine{sell(1, 267, "x"), sell(2, 1, "1")},
			[]string{"lines/0/unit_price"},
			[]string{"stock 0 A 5"},
		},
		{
			"an unknown item and a repeated item are not checked",
			[]NewSaleLine{sell(1, 267, "1"), sell(99, 1, "1"), sell(1, 1, "1")},
			[]string{"lines/1/item_id", "lines/2/item_id"},
			[]string{"stock 0 A 5"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, s := openStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
			stock(t, d, 2, costing.Stock{Quantity: 5, Value: 500})
			before := saleWrites(t, d)

			_, _, err := s.Create(t.Context(), actor, "k", NewSale{Lines: tt.lines})
			if got := fieldNames(t, err); !slices.Equal(got, tt.fields) {
				t.Errorf("fields = %v, want %v", got, tt.fields)
			}
			if got := saleRefusals(err); !slices.Equal(got, tt.want) {
				t.Errorf("refusals = %v, want %v", got, tt.want)
			}
			if !errors.Is(err, ErrNotEnoughStock) {
				t.Errorf("error = %v, want it to match ErrNotEnoughStock", err)
			}
			if got := saleWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateSaleAnswersARepeatedKeyWithTheFirstSale(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	in := NewSale{Client: "Bob", Lines: []NewSaleLine{sell(1, 3, "10.00")}}
	first, replayed, err := s.Create(t.Context(), actor, "key-1", in)
	if err != nil || replayed {
		t.Fatalf("first Create = %v, replayed %t", err, replayed)
	}
	before := saleWrites(t, d)

	// The same request, spaced differently, after the item was archived.
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
	again := NewSale{Client: " Bob ", Lines: []NewSaleLine{sell(1, 3, "10.00")}}
	second, replayed, err := s.Create(t.Context(), actor, "key-1", again)
	if err != nil || !replayed {
		t.Fatalf("second Create = %v, replayed %t; want a replay", err, replayed)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("replay = %+v, want %+v", second, first)
	}
	if got := saleWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a replay writes nothing and records no action", got, before)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 200}) {
		t.Errorf("stock = %+v, want it taken once", got)
	}
}

func TestCreateSaleRefusesAKeyUsedForAnotherRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   NewSale
	}{
		{"another quantity", NewSale{Lines: []NewSaleLine{sell(1, 2, "10.00")}}},
		{"another client", NewSale{Client: "Other", Lines: []NewSaleLine{sell(1, 1, "10.00")}}},
		{"another price written the same", NewSale{Lines: []NewSaleLine{sell(1, 1, "10")}}},
		{"another item", NewSale{Lines: []NewSaleLine{sell(2, 1, "10.00")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, s := openStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
			stock(t, d, 2, costing.Stock{Quantity: 5, Value: 500})
			if _, _, err := s.Create(t.Context(), actor, "key-1", NewSale{Lines: []NewSaleLine{sell(1, 1, "10.00")}}); err != nil {
				t.Fatal(err)
			}
			before := saleWrites(t, d)
			_, _, err := s.Create(t.Context(), actor, "key-1", tt.in)
			if !errors.Is(err, idempotency.ErrKeyReused) {
				t.Errorf("error = %v, want ErrKeyReused", err)
			}
			if got := saleWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v", got, before)
			}
		})
	}
}

func TestCreateSaleWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	before := saleWrites(t, d)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, _, err := s.Create(t.Context(), actor, "key-1", NewSale{Lines: []NewSaleLine{sell(1, 1, "1")}})
	if err == nil {
		t.Fatal("the sale was stored although its audit row could not be written")
	}
	if got := saleWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, stock and key included", got, before)
	}
}

func TestTwoSalesOfTheLastUnitsAtOnceEndAsOneSaleAndOneRefusal(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 2, Value: 200})
	in := NewSale{Lines: []NewSaleLine{sell(1, 2, "5.00")}}
	start := make(chan struct{})
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			<-start
			_, _, errs[i] = s.Create(context.Background(), actor, "", in)
		})
	}
	close(start)
	wg.Wait()

	sold, refused := 0, 0
	for i, err := range errs {
		se, isShort := errors.AsType[*StockError](err)
		switch {
		case err == nil:
			sold++
		case isShort && se.OnHand == 0:
			refused++
		default:
			t.Errorf("request %d: %v", i, err)
		}
	}
	if sold != 1 || refused != 1 {
		t.Errorf("%d sold and %d refused, want one of each", sold, refused)
	}
	if got := saleWrites(t, d); got.sales != 1 || got.lines != 1 || got.stock[0] != (costing.Stock{}) {
		t.Errorf("writes = %+v, want one sale and none left on hand", got)
	}
}
