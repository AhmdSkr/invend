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

// openStocktakeStore is openShop with waste and stocktakes too.
func openStocktakeStore(t *testing.T) (*db.DB, *Purchases, *Wastes, *Stocktakes) {
	t.Helper()
	d, p := openShop(t)
	return d, p, NewWastes(d), NewStocktakes(d)
}

// stocktakeWritten counts every table a stocktake's create writes to, and the
// stock it changes.
type stocktakeWritten struct {
	stocktakes, lines, keys, actions, effects, stockRows int
	stock                                                [3]costing.Stock
}

func stocktakeWrites(t *testing.T, d *db.DB) stocktakeWritten {
	t.Helper()
	return stocktakeWritten{
		stocktakes: count(t, d, "stocktakes"), lines: count(t, d, "stocktake_lines"),
		keys: count(t, d, "idempotency"), actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stockRows: count(t, d, "item_stock"),
		stock:     [3]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2), stockOf(t, d, 3)},
	}
}

// tally is a line that counted counted of an item the books held expected of,
// with the cost of each unit found as typed, or "" for none.
func tally(itemID, expected, counted int64, unitCost string) NewStocktakeLine {
	return NewStocktakeLine{ItemID: itemID, Expected: expected, Counted: counted, UnitCost: unitCost}
}

// storedStocktakeCosts are the stored costs of the stocktake's lines, in line
// order.
func storedStocktakeCosts(t *testing.T, d *db.DB, stocktakeID int64) []int64 {
	t.Helper()
	rows, err := d.QueryContext(t.Context(),
		"SELECT line_cost FROM stocktake_lines WHERE stocktake_id = ? ORDER BY line_no", stocktakeID)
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

func TestCreateStocktakeOfANewItemThenAfterAWasteTakesGoodsInAtTheAverage(t *testing.T) {
	t.Parallel()
	d, _, w, s := openStocktakeStore(t)

	first, replayed, err := s.Create(t.Context(), actor, "", NewStocktake{
		Note: "  opening count  ", Lines: []NewStocktakeLine{tally(1, 0, 10, "5.00")},
	})
	if err != nil || replayed {
		t.Fatalf("Create = %v, replayed %t", err, replayed)
	}
	if first.ID == 0 || first.Version != 1 || first.Note != "opening count" || !first.VoidedAt.IsZero() {
		t.Errorf("stocktake = %+v, want version 1 and the note trimmed", first)
	}
	if !first.CreatedAt.Equal(first.UpdatedAt) || first.CreatedAt.IsZero() {
		t.Errorf("times %v, %v", first.CreatedAt, first.UpdatedAt)
	}
	if len(first.Lines) != 1 {
		t.Fatalf("%d lines, want 1", len(first.Lines))
	}
	l := first.Lines[0]
	if l.LineNo != 1 || l.ItemID != 1 || l.Expected != 0 || l.Counted != 10 || l.Change != 10 || l.UnitCost != "5.00" ||
		l.Cause != "" || l.Version != 1 || !l.RemovedAt.IsZero() || l.SKU != "A" || l.Name != "Item A" || l.Unit != "pcs" {
		t.Errorf("line = %+v, want item 1 expected 0 counted 10 at 5.00, version 1", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 10, Value: 5000}) {
		t.Errorf("stock = %+v, want 10 worth 5000", got)
	}
	if got := storedStocktakeCosts(t, d, first.ID); !reflect.DeepEqual(got, []int64{5000}) {
		t.Errorf("line costs = %v, want [5000]", got)
	}

	if _, _, err := w.Create(t.Context(), actor, "", NewWaste{Note: "spoiled", Lines: []NewWasteLine{discard(1, 2)}}); err != nil {
		t.Fatal(err)
	}
	second, _, err := s.Create(t.Context(), actor, "", NewStocktake{Note: "recount", Lines: []NewStocktakeLine{tally(1, 8, 9, "")}})
	if err != nil {
		t.Fatal(err)
	}
	if got := second.Lines[0]; got.UnitCost != "" || got.Change != 1 {
		t.Errorf("line = %+v, want a change of 1 and no unit cost", got)
	}
	if got := storedStocktakeCosts(t, d, second.ID); !reflect.DeepEqual(got, []int64{500}) {
		t.Errorf("line costs = %v, want [500]: one unit at the average", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 9, Value: 4500}) {
		t.Errorf("stock = %+v, want 9 worth 4500", got)
	}

	var action, res string
	var resID int64
	var version *int64
	err = d.QueryRowContext(t.Context(),
		"SELECT action, resource, resource_id, version FROM action_audit WHERE action LIKE 'stocktake.%' ORDER BY id LIMIT 1").
		Scan(&action, &res, &resID, &version)
	if err != nil {
		t.Fatal(err)
	}
	if action != "stocktake.create" || res != "stocktakes" || resID != first.ID || version == nil || *version != 1 {
		t.Errorf("action %q on %s %d at %v, want stocktake.create on stocktakes %d at 1", action, res, resID, version, first.ID)
	}
	if got := count(t, d, "action_audit"); got != 3 {
		t.Errorf("%d actions, want 3: one for each document", got)
	}
}

func TestCreateStocktakeCostsEachKindOfLine(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		start     costing.Stock
		line      NewStocktakeLine
		wantStock costing.Stock
		wantCost  int64
		wantUnit  string
	}{
		{"found with a cost", costing.Stock{Quantity: 4, Value: 400}, tally(1, 4, 6, "2.50"),
			costing.Stock{Quantity: 6, Value: 900}, 500, "2.50"},
		{"found at the average", costing.Stock{Quantity: 4, Value: 410}, tally(1, 4, 6, ""),
			costing.Stock{Quantity: 6, Value: 615}, 205, ""},
		{"found with a cost of 0 is a cost", costing.Stock{Quantity: 4, Value: 400}, tally(1, 4, 6, "0"),
			costing.Stock{Quantity: 6, Value: 400}, 0, "0.00"},
		{"found with a cost on an item with none", costing.Stock{}, tally(1, 0, 3, "0"),
			costing.Stock{Quantity: 3, Value: 0}, 0, "0.00"},
		{"lost goes out at the average", costing.Stock{Quantity: 10, Value: 1000}, tally(1, 10, 7, ""),
			costing.Stock{Quantity: 7, Value: 700}, 300, ""},
		{"all lost costs the whole value", costing.Stock{Quantity: 3, Value: 101}, tally(1, 3, 0, ""),
			costing.Stock{}, 101, ""},
		{"no change moves nothing", costing.Stock{Quantity: 10, Value: 1000}, tally(1, 10, 10, ""),
			costing.Stock{Quantity: 10, Value: 1000}, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			if tt.start != (costing.Stock{}) {
				stock(t, d, 1, tt.start)
			}
			made, _, err := s.Create(t.Context(), actor, "", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tt.line}})
			if err != nil {
				t.Fatal(err)
			}
			if got := stockOf(t, d, 1); got != tt.wantStock {
				t.Errorf("stock = %+v, want %+v", got, tt.wantStock)
			}
			if got := storedStocktakeCosts(t, d, made.ID); !reflect.DeepEqual(got, []int64{tt.wantCost}) {
				t.Errorf("line costs = %v, want [%d]", got, tt.wantCost)
			}
			if got := made.Lines[0].UnitCost; got != tt.wantUnit {
				t.Errorf("unit cost = %q, want %q", got, tt.wantUnit)
			}
		})
	}
}

func TestCreateStocktakeWithNoChangeWritesALineAndLeavesStockAlone(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	before := stocktakeWrites(t, d)

	made, _, err := s.Create(t.Context(), actor, "", NewStocktake{
		Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 10, ""), tally(2, 0, 0, "")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(made.Lines) != 2 || made.Lines[0].Change != 0 || made.Lines[1].Change != 0 {
		t.Errorf("lines = %+v, want two with no change", made.Lines)
	}
	got := stocktakeWrites(t, d)
	if got.stock != before.stock || got.stockRows != before.stockRows {
		t.Errorf("stock %+v with %d rows, want %+v with %d: unchanged", got.stock, got.stockRows, before.stock, before.stockRows)
	}
	if got.stocktakes != 1 || got.lines != 2 || got.actions != before.actions+1 {
		t.Errorf("writes = %+v, want 1 stocktake, 2 lines and one more action", got)
	}
}

func TestCreateStocktakeRefusesBadValuesTogetherAndWritesNothing(t *testing.T) {
	t.Parallel()
	manyLines := func(n int) []NewStocktakeLine {
		lines := make([]NewStocktakeLine, n)
		for i := range lines {
			lines[i] = tally(1, 10, 10, "")
		}
		return lines
	}
	ok := []NewStocktakeLine{tally(1, 10, 10, "")}
	tests := []struct {
		name string
		in   NewStocktake
		want []string
	}{
		{"empty note", NewStocktake{Lines: ok}, []string{"note"}},
		{"blank note", NewStocktake{Note: " \t\n ", Lines: ok}, []string{"note"}},
		{"note of 501 characters", NewStocktake{Note: strings.Repeat("é", 501), Lines: ok}, []string{"note"}},
		{"control character in the note", NewStocktake{Note: "a\x07b", Lines: ok}, []string{"note"}},
		{"no lines", NewStocktake{Note: "x"}, []string{"lines"}},
		{"201 lines", NewStocktake{Note: "x", Lines: manyLines(201)}, []string{"lines"}},
		{"duplicate item", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 10, ""), tally(1, 10, 10, "")}},
			[]string{"lines/1/item_id"}},
		{"counted negative", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, -1, "")}}, []string{"lines/0/counted"}},
		{"expected negative", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, -1, 10, "")}}, []string{"lines/0/expected"}},
		{"counted over the limit", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, costing.MaxQuantity+1, "")}},
			[]string{"lines/0/counted"}},
		{"expected over the limit", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, costing.MaxQuantity+1, 10, "")}},
			[]string{"lines/0/expected"}},
		{"unknown item", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(99, 0, 1, "1.00")}}, []string{"lines/0/item_id"}},
		{"unit cost that is not a price", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 12, "-1")}},
			[]string{"lines/0/unit_cost"}},
		{"unit cost with too many decimals", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 12, "1.001")}},
			[]string{"lines/0/unit_cost"}},
		{"unit cost over its limit", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 12, "10000000000.01")}},
			[]string{"lines/0/unit_cost"}},
		{"line over its limit", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 1010, "10000000.01")}},
			[]string{"lines/0"}},
		{"everything at once", NewStocktake{Lines: []NewStocktakeLine{tally(99, -1, -1, "")}},
			[]string{"note", "lines/0/item_id", "lines/0/expected", "lines/0/counted"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
			before := stocktakeWrites(t, d)
			_, _, err := s.Create(t.Context(), actor, "k", tt.in)
			if got := fieldNames(t, err); !slices.Equal(got, tt.want) {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
			if got := stocktakeWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateStocktakeRefusesTheCostRulesTogetherAndWritesNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		lines []NewStocktakeLine
		want  []string
	}{
		{"a cost on a line with no change", []NewStocktakeLine{tally(1, 10, 10, "1.00")}, []string{"lines/0/unit_cost"}},
		{"a cost of 0 on a line with no change", []NewStocktakeLine{tally(1, 10, 10, "0")}, []string{"lines/0/unit_cost"}},
		{"a cost on a negative change", []NewStocktakeLine{tally(1, 10, 8, "1.00")}, []string{"lines/0/unit_cost"}},
		{"found with no cost on an item with no stock", []NewStocktakeLine{tally(2, 0, 3, "")}, []string{"lines/0/unit_cost"}},
		{"every line that breaks a rule", []NewStocktakeLine{
			tally(1, 10, 10, "1.00"), tally(2, 0, 3, ""), tally(3, 5, 7, "1.00"),
		}, []string{"lines/0/unit_cost", "lines/1/unit_cost"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
			stock(t, d, 3, costing.Stock{Quantity: 5, Value: 500})
			before := stocktakeWrites(t, d)
			_, _, err := s.Create(t.Context(), actor, "k", NewStocktake{Note: "x", Lines: tt.lines})
			if got := fieldNames(t, err); !slices.Equal(got, tt.want) {
				t.Errorf("fields = %v, want %v", got, tt.want)
			}
			if got := stocktakeWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateStocktakeNamesEveryStaleCountAndWritesNothing(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	stock(t, d, 2, costing.Stock{Quantity: 2, Value: 200})
	before := stocktakeWrites(t, d)

	// Item 3 has no stock row, so it holds 0.
	_, _, err := s.Create(t.Context(), actor, "k", NewStocktake{Note: "x", Lines: []NewStocktakeLine{
		tally(1, 6, 7, ""), tally(2, 2, 3, ""), tally(3, 4, 4, ""),
	}})
	if !errors.Is(err, ErrStaleCount) {
		t.Fatalf("error = %v, want ErrStaleCount", err)
	}
	stale, ok := errors.AsType[*StaleCountError](err)
	if !ok {
		t.Fatalf("error %v is not a *StaleCountError", err)
	}
	want := []StaleCountLine{
		{LineNo: 1, ItemID: 1, Expected: 6, Stock: 5},
		{LineNo: 3, ItemID: 3, Expected: 4, Stock: 0},
	}
	if !reflect.DeepEqual(stale.Lines, want) {
		t.Errorf("stale lines = %+v, want %+v", stale.Lines, want)
	}
	if got := stocktakeWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestCreateStocktakeRefusesArchivedItemsBeforeStaleCountsAndCostRules(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	stock(t, d, 2, costing.Stock{Quantity: 2, Value: 200})
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")
	before := stocktakeWrites(t, d)

	tests := []struct {
		name      string
		in        NewStocktake
		wantArch  []string
		wantStale bool
	}{
		{"an archived item alone", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 5, 5, ""), tally(2, 2, 3, "")}},
			[]string{"archived 1 B"}, false},
		{"an archived item and a stale count", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 9, 5, ""), tally(2, 2, 3, "")}},
			[]string{"archived 1 B"}, true},
		{"a bad note does not hide them", NewStocktake{Lines: []NewStocktakeLine{tally(1, 9, 5, ""), tally(2, 2, 3, "")}},
			[]string{"archived 1 B"}, true},
		{"an archived item with a cost rule broken", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(2, 2, 2, "1.00")}},
			[]string{"archived 0 B"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := s.Create(t.Context(), actor, "k", tt.in)
			if !errors.Is(err, ErrArchived) {
				t.Fatalf("error = %v, want ErrArchived", err)
			}
			if got := saleRefusals(err); !slices.Equal(got, tt.wantArch) {
				t.Errorf("archived refusals = %v, want %v", got, tt.wantArch)
			}
			if got := errors.Is(err, ErrStaleCount); got != tt.wantStale {
				t.Errorf("stale = %t, want %t", got, tt.wantStale)
			}
			if got := stocktakeWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestCreateStocktakeRefusesAStockLimitNamingTheItem(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: costing.MaxValue})
	before := stocktakeWrites(t, d)

	_, _, err := s.Create(t.Context(), actor, "k", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 5, 6, "1.00")}})
	if !errors.Is(err, ErrStockLimit) || !errors.Is(err, costing.ErrValueLimit) {
		t.Fatalf("error = %v, want ErrStockLimit and a value limit", err)
	}
	lineErrs := LineErrors(err)
	if len(lineErrs) != 1 {
		t.Fatalf("%d line errors in %v, want 1", len(lineErrs), err)
	}
	got, ok := lineErrs[0].(*LimitError)
	if !ok || got.Line != 0 || got.ItemID != 1 || got.SKU != "A" || got.Limit != LimitValue {
		t.Errorf("line error = %#v, want the value limit of item 1 on line 0", lineErrs[0])
	}
	if got := stocktakeWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestCreateStocktakeRefusesAnAtAverageGainWhoseCostDoesNotFitANumber(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	// 99,999,000 more units at 1e15 / 1000 each would cost about 1e20.
	stock(t, d, 1, costing.Stock{Quantity: 1000, Value: 1_000_000_000_000_000})
	before := stocktakeWrites(t, d)

	_, _, err := s.Create(t.Context(), actor, "k", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 1000, 100_000_000, "")}})
	if !errors.Is(err, ErrStockLimit) || !errors.Is(err, costing.ErrValueLimit) {
		t.Fatalf("error = %v, want ErrStockLimit and a value limit", err)
	}
	lineErrs := LineErrors(err)
	if len(lineErrs) != 1 {
		t.Fatalf("%d line errors in %v, want 1", len(lineErrs), err)
	}
	got, ok := lineErrs[0].(*LimitError)
	if !ok || got.Line != 0 || got.ItemID != 1 || got.SKU != "A" || got.Limit != LimitValue {
		t.Errorf("line error = %#v, want the value limit of item 1 on line 0", lineErrs[0])
	}
	if got := stocktakeWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestCreateStocktakeWithNoCurrencyIsRefusedWithAPlainReason(t *testing.T) {
	t.Parallel()
	d := openDB(t)
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('A', 'Item A', 0, 0)")
	s := NewStocktakes(d)

	_, _, err := s.Create(t.Context(), actor, "k", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 0, 0, "")}})
	if !errors.Is(err, ErrNoCurrency) {
		t.Fatalf("error = %v, want ErrNoCurrency", err)
	}
	ve, _ := errors.AsType[*ValidationError](err)
	want := "no stocktake can be entered until root sets the currency"
	if ve == nil || len(ve.Fields) != 1 || ve.Fields[0].Reason != want {
		t.Errorf("error = %v, want the one reason %q", err, want)
	}
	if got := count(t, d, "stocktakes") + count(t, d, "stocktake_lines") + count(t, d, "idempotency") + count(t, d, "action_audit"); got != 0 {
		t.Errorf("%d rows written, want none", got)
	}
}

func TestCreateStocktakeAnswersARepeatedKeyWithTheFirstStocktake(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	in := NewStocktake{Note: "recount", Lines: []NewStocktakeLine{tally(1, 5, 3, "")}}
	first, replayed, err := s.Create(t.Context(), actor, "key-1", in)
	if err != nil || replayed {
		t.Fatalf("first Create = %v, replayed %t", err, replayed)
	}
	before := stocktakeWrites(t, d)

	// The same request, spaced differently, after the item was archived and
	// its stock changed.
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
	again := NewStocktake{Note: " recount ", Lines: []NewStocktakeLine{tally(1, 5, 3, "")}}
	second, replayed, err := s.Create(t.Context(), actor, "key-1", again)
	if err != nil || !replayed {
		t.Fatalf("second Create = %v, replayed %t; want a replay", err, replayed)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("replay = %+v, want %+v", second, first)
	}
	if got := stocktakeWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a replay writes nothing", got, before)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 300}) {
		t.Errorf("stock = %+v, want it moved once", got)
	}
}

func TestCreateStocktakeRefusesAKeyUsedForAnotherRequestAndABadKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		key  string
		in   NewStocktake
		want error
	}{
		{"another counted number", "key-1", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 5, 3, "")}}, idempotency.ErrKeyReused},
		{"another expected number", "key-1", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 4, 4, "")}}, idempotency.ErrKeyReused},
		{"another note", "key-1", NewStocktake{Note: "y", Lines: []NewStocktakeLine{tally(1, 5, 4, "")}}, idempotency.ErrKeyReused},
		{"another item", "key-1", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(2, 5, 4, "")}}, idempotency.ErrKeyReused},
		{"a unit cost", "key-1", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 5, 6, "1.00")}}, idempotency.ErrKeyReused},
		{"a key of the wrong shape", "bad key\n", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 5, 4, "")}}, idempotency.ErrBadKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
			stock(t, d, 2, costing.Stock{Quantity: 5, Value: 500})
			first := NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 5, 4, "")}}
			if _, _, err := s.Create(t.Context(), actor, "key-1", first); err != nil {
				t.Fatal(err)
			}
			before := stocktakeWrites(t, d)
			_, _, err := s.Create(t.Context(), actor, tt.key, tt.in)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if got := stocktakeWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v", got, before)
			}
		})
	}
}

func TestStocktakeAppearsInTheItemsLedgerWithItsSignedChangeAndNoRowForNoChange(t *testing.T) {
	t.Parallel()
	d, p, _, s := openStocktakeStore(t)
	stock(t, d, 2, costing.Stock{Quantity: 4, Value: 400})
	first, _, err := s.Create(t.Context(), actor, "", NewStocktake{
		Note: "x", Lines: []NewStocktakeLine{tally(1, 0, 10, "5.00"), tally(2, 4, 4, "")},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.Create(t.Context(), actor, "", NewStocktake{Note: "y", Lines: []NewStocktakeLine{tally(1, 10, 7, "")}})
	if err != nil {
		t.Fatal(err)
	}

	for _, view := range []View{Recorded, Corrected} {
		t.Run(string(view), func(t *testing.T) {
			rows, _, err := p.LedgerRows(t.Context(), 1, view, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			type found struct{ document, quantity, balance int64 }
			got := []found{}
			for _, r := range rows {
				if r.Kind == "stocktake" {
					got = append(got, found{document: r.DocumentID, quantity: r.Quantity, balance: r.Balance})
				}
			}
			want := []found{{document: second.ID, quantity: -3, balance: 7}, {document: first.ID, quantity: 10, balance: 10}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("stocktake rows = %+v, want %+v", got, want)
			}

			other, _, err := p.LedgerRows(t.Context(), 2, view, 0, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(other) != 0 {
				t.Errorf("rows of an item with no change = %+v, want none", other)
			}
		})
	}
}
