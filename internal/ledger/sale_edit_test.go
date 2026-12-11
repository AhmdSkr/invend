package ledger

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// saleEditWritten counts every table a sale's edit writes to, and the stock
// it changes.
type saleEditWritten struct {
	sales, lines, lineHistory, headerHistory, actions, effects int
	stock                                                      [3]costing.Stock
}

func saleEditWrites(t *testing.T, d *db.DB) saleEditWritten {
	t.Helper()
	return saleEditWritten{
		sales: count(t, d, "sales"), lines: count(t, d, "sale_lines"),
		lineHistory: count(t, d, "sale_lines_history"), headerHistory: count(t, d, "sales_history"),
		actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [3]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2), stockOf(t, d, 3)},
	}
}

func mustLoadSale(t *testing.T, d *db.DB, id int64) Sale {
	t.Helper()
	s, err := loadSale(t.Context(), d, id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func editSale(version int64, lines ...NewSaleLine) SaleEdit {
	return SaleEdit{Version: version, Sale: NewSale{Lines: lines}}
}

// recostedSales stores item A with 4 bought at 10.00 at time 10, a sale of 1
// at time 20, 2 more bought at 16.00 at time 30 and a sale of 2 at time 40,
// at the costs the replay gives them, and returns the two sales' IDs.
func recostedSales(t *testing.T, d *db.DB) (int64, int64) {
	t.Helper()
	boughtAt(t, d, 10, 1, 4, 1000)
	a := soldAt(t, d, 20, soldLine{itemID: 1, quantity: 1, cost: 1000})
	boughtAt(t, d, 30, 1, 2, 1600)
	b := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 2, cost: 2480})
	stock(t, d, 1, costing.Stock{Quantity: 3, Value: 3720})
	return a, b
}

func TestSaleEditCostsItsLineAtItsPlaceAndLeavesTheOtherSalesAlone(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)

	got, err := s.Edit(t.Context(), actor, sales[0].ID, editSale(1, sell(1, 1, "15.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Version != 2 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 || !got.CreatedAt.Equal(sales[0].CreatedAt) {
		t.Fatalf("sale = %+v, want version 2 last changed by the actor, one line, and the same date", got)
	}
	if l := got.Lines[0]; l.Quantity != 1 || l.UnitPrice != 1500 || l.Cause != "edit" || l.Version != 2 || !l.RemovedAt.IsZero() {
		t.Errorf("line = %+v, want 1 at 1500 by an edit at version 2", l)
	}
	if got := saleLine(t, d, sales[0].ID, 1); got != (storedLine{cost: 1057, cause: "edit", version: 2}) {
		t.Errorf("edited line = %+v, want 1057 by an edit at version 2", got)
	}
	if got := keptCosts(t, d, sales[0].ID); !slices.Equal(got, []int64{2114}) {
		t.Errorf("kept costs = %v, want the line of version 1 at 2114", got)
	}
	for i, want := range []int64{3172, 2114} {
		if got := saleLine(t, d, sales[i+1].ID, 1); got != (storedLine{cost: want, version: 1}) {
			t.Errorf("sale %d line = %+v, want %d at version 1: not re-costed", sales[i+1].ID, got, want)
		}
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 1, Value: 1057}) {
		t.Errorf("stock = %+v, want 1 worth 1057", got)
	}
	if got := effects(t, d); len(got) != 0 {
		t.Errorf("effects = %+v, want none", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.edit", resource: "sales", resourceID: sales[0].ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	if n := count(t, d, "sales_history"); n != 0 {
		t.Errorf("%d header rows kept, want none: the header did not change", n)
	}
}

func TestSaleEditRefusesWhatRunsALaterSaleShort(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	before, sale := saleEditWrites(t, d), mustLoadSale(t, d, sales[0].ID)
	// 3 taken first leave 4, the second sale leaves 1, and the third would
	// leave -1.
	in := editSale(1, sell(1, 3, "15.00"))

	_, editErr := s.Edit(t.Context(), actor, sales[0].ID, in)
	_, previewErr := s.PreviewEdit(t.Context(), sales[0].ID, in)
	want := ShortfallError{ItemID: 1, At: sales[2].CreatedAt, Stock: -1, DocumentKind: kindSale, DocumentID: sales[2].ID, LineNo: 1}
	for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		if *se != want {
			t.Errorf("%s shortfall = %+v, want %+v", name, *se, want)
		}
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoadSale(t, d, sales[0].ID); !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v, want %+v as it was", got, sale)
	}
}

func TestSaleEditRecostsALaterSaleOfTheItem(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	a, b := recostedSales(t, d)

	got, err := s.Edit(t.Context(), actor, a, editSale(1, sell(1, 2, "15.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Version != 2 || got.Lines[0].Quantity != 2 {
		t.Fatalf("sale = %+v, want version 2 with 2 units", got)
	}
	if got := saleLine(t, d, a, 1); got != (storedLine{cost: 2000, cause: "edit", version: 2}) {
		t.Errorf("edited line = %+v, want 2000 by an edit at version 2", got)
	}
	if got := saleLine(t, d, b, 1); got != (storedLine{cost: 2600, cause: "recost", version: 2}) {
		t.Errorf("later sale's line = %+v, want 2600 by a recost at version 2", got)
	}
	if got := keptCosts(t, d, b); !slices.Equal(got, []int64{2480}) {
		t.Errorf("later sale's kept costs = %v, want 2480 at version 1", got)
	}
	want := []effect{{name: "cost.recosted", resource: "sales", resourceID: b, version: 2}}
	if got := effects(t, d); !slices.Equal(got, want) {
		t.Errorf("effects = %+v, want %+v: one for the later sale and none for the edited one", got, want)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.edit", resource: "sales", resourceID: a, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 2600}) {
		t.Errorf("stock = %+v, want 2 worth 2600", got)
	}
}

func TestSalePreviewEditShowsTheOtherSalesItRecostsAndWritesNothing(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	a, b := recostedSales(t, d)
	before, sale := saleEditWrites(t, d), mustLoadSale(t, d, a)
	in := editSale(1, sell(1, 2, "15.00"))

	got, err := s.PreviewEdit(t.Context(), a, in)
	if err != nil {
		t.Fatalf("PreviewEdit = %v", err)
	}
	want := Preview{
		Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{},
		Sales: []PreviewSale{{SaleID: b, At: time.UnixMilli(40), Old: 2480, New: 2600}},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 3, Value: 3720}, After: costing.Stock{Quantity: 2, Value: 2600},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("preview = %+v, want %+v", got, want)
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoadSale(t, d, a); !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v after a preview, want %+v", got, sale)
	}

	if _, err := s.Edit(t.Context(), actor, a, in); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got := saleLine(t, d, b, 1).cost; got != want.Sales[0].New {
		t.Errorf("later sale's cost = %d, want the preview's %d", got, want.Sales[0].New)
	}
	if got := stockOf(t, d, 1); got != want.Items[0].After {
		t.Errorf("stock = %+v, want the preview's %+v", got, want.Items[0].After)
	}
}

func TestASaleEditOfThePriceAloneRecostsNothing(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 3, "10.00"))
	sale := mustSell(t, s, sell(1, 2, "15.00"))
	before := saleEditWrites(t, d)
	in := editSale(1, sell(1, 2, "16.00"))

	got, err := s.Edit(t.Context(), actor, sale.ID, in)
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if l := got.Lines[0]; got.Version != 2 || l.UnitPrice != 1600 || l.Quantity != 2 || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("sale = %+v, want 2 at 1600 by an edit at version 2", got)
	}
	if got := saleLine(t, d, sale.ID, 1); got != (storedLine{cost: 2000, cause: "edit", version: 2}) {
		t.Errorf("line = %+v, want its cost 2000 kept", got)
	}
	after := saleEditWrites(t, d)
	if after.stock != before.stock || after.effects != before.effects || after.actions != before.actions+1 {
		t.Errorf("writes = %+v, want %+v with one action more, no effect and the stock as it was", after, before)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.edit", resource: "sales", resourceID: sale.ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}

	pv, err := s.PreviewEdit(t.Context(), sale.ID, editSale(2, sell(1, 2, "17.00")))
	if err != nil || pv.Sales == nil || pv.Items == nil || len(pv.Sales)+len(pv.Items) != 0 {
		t.Errorf("PreviewEdit = %+v, %v; want an empty preview", pv, err)
	}
}

func TestASaleEditThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 3, "10.00"))
	sale := mustSell(t, s, sell(1, 2, "15.00"))
	before := saleEditWrites(t, d)
	// The same price, written another way.
	same := editSale(1, sell(1, 2, "15"))

	got, err := s.Edit(t.Context(), actor, sale.ID, same)
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v, want %+v as it was", got, sale)
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: no version and no action", got, before)
	}
	pv, err := s.PreviewEdit(t.Context(), sale.ID, same)
	if err != nil || pv.Sales == nil || pv.Items == nil || len(pv.Sales)+len(pv.Items) != 0 {
		t.Errorf("PreviewEdit = %+v, %v; want an empty preview", pv, err)
	}
}

func TestSaleEditChangesTheHeaderAlone(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 3, "10.00"))
	sale := mustSell(t, s, sell(1, 2, "15.00"))

	in := SaleEdit{Version: 1, Sale: NewSale{Client: "  Mona  ", Lines: []NewSaleLine{sell(1, 2, "15.00")}}}
	got, err := s.Edit(t.Context(), actor, sale.ID, in)
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Client != "Mona" || got.Version != 2 || got.Lines[0].Version != 1 || got.Lines[0].Cause != "" {
		t.Errorf("sale = %+v, want the client Mona at version 2 and the line untouched", got)
	}
	if n := count(t, d, "sales_history"); n != 1 {
		t.Errorf("%d header rows kept, want 1", n)
	}
	if got := effects(t, d); len(got) != 0 {
		t.Errorf("effects = %+v, want none", got)
	}
}

func TestSaleEditRemovesAndAddsLines(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "2.00"), buy(3, 4, "3.00"))
	sale := mustSell(t, s, sell(1, 2, "15.00"), sell(2, 1, "5.00"))

	got, err := s.Edit(t.Context(), actor, sale.ID, editSale(1, sell(1, 2, "15.00"), sell(3, 2, "10.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if len(got.Lines) != 3 || got.Version != 2 || got.Total != 5000 {
		t.Fatalf("sale = %+v, want three lines totalling 5000 at version 2", got)
	}
	if l := got.Lines[0]; l.Cause != "" || l.Version != 1 {
		t.Errorf("kept line = %+v, want it untouched at version 1", l)
	}
	if l := got.Lines[1]; l.ItemID != 2 || l.RemovedAt.IsZero() || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 2 = %+v, want it removed by an edit at version 2", l)
	}
	if l := got.Lines[2]; l.LineNo != 3 || l.ItemID != 3 || l.Quantity != 2 || l.UnitPrice != 1000 || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 3 = %+v, want item 3, 2 at 1000, added by an edit at version 2", l)
	}
	if got, want := lineCosts(t, d, sale.ID), []int64{2000, 200, 600}; !slices.Equal(got, want) {
		t.Errorf("line costs = %v, want %v: the removed line keeps its cost", got, want)
	}
	for itemID, want := range map[int64]costing.Stock{1: {Quantity: 3, Value: 3000}, 2: {Quantity: 5, Value: 1000}, 3: {Quantity: 2, Value: 600}} {
		if got := stockOf(t, d, itemID); got != want {
			t.Errorf("stock of item %d = %+v, want %+v", itemID, got, want)
		}
	}

	// A removed line's number is not reused.
	again, err := s.Edit(t.Context(), actor, sale.ID, editSale(2, sell(1, 2, "15.00"), sell(3, 2, "10.00"), sell(2, 1, "5.00")))
	if err != nil {
		t.Fatalf("second Edit = %v", err)
	}
	if l := again.Lines[len(again.Lines)-1]; l.LineNo != 4 || l.ItemID != 2 || l.Version != 3 {
		t.Errorf("last line = %+v, want item 2 as line 4 at version 3", l)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 4, Value: 800}) {
		t.Errorf("stock of item 2 = %+v, want 4 worth 800", got)
	}
}

func TestSaleEditRefusesAMissingStaleVoidedOrBadSale(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the sale to edit and
		// the version to send.
		setup   func(t *testing.T, d *db.DB, p *Purchases, s *Sales) (int64, int64)
		lines   []NewSaleLine
		wantErr error
		// wantFields are the refused fields of a *ValidationError.
		wantFields []string
	}{
		{
			name:    "not found",
			setup:   func(t *testing.T, d *db.DB, p *Purchases, s *Sales) (int64, int64) { return 99, 1 },
			lines:   []NewSaleLine{sell(1, 1, "1")},
			wantErr: ErrNoSale,
		},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, d *db.DB, p *Purchases, s *Sales) (int64, int64) {
				mustBuy(t, p, buy(1, 9, "1"))
				sale := mustSell(t, s, sell(1, 3, "1"))
				if _, err := s.Edit(t.Context(), actor, sale.ID, editSale(1, sell(1, 4, "1"))); err != nil {
					t.Fatal(err)
				}
				return sale.ID, 1
			},
			lines:   []NewSaleLine{sell(1, 5, "1")},
			wantErr: ErrStale,
		},
		{
			name: "voided",
			setup: func(t *testing.T, d *db.DB, p *Purchases, s *Sales) (int64, int64) {
				mustBuy(t, p, buy(1, 9, "1"))
				sale := mustSell(t, s, sell(1, 3, "1"))
				exec(t, d, "UPDATE sales SET voided_at = 5, version = 2, updated_at = 5 WHERE id = ?", sale.ID)
				return sale.ID, 2
			},
			lines:   []NewSaleLine{sell(1, 4, "1")},
			wantErr: ErrSaleVoided,
		},
		{
			name: "a quantity of zero",
			setup: func(t *testing.T, d *db.DB, p *Purchases, s *Sales) (int64, int64) {
				mustBuy(t, p, buy(1, 9, "1"))
				return mustSell(t, s, sell(1, 3, "1")).ID, 1
			},
			lines:      []NewSaleLine{sell(1, 0, "1")},
			wantFields: []string{"lines/0/quantity"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p, s := openStore(t)
			id, version := tt.setup(t, d, p, s)
			before := saleEditWrites(t, d)
			in := editSale(version, tt.lines...)

			_, editErr := s.Edit(t.Context(), actor, id, in)
			_, previewErr := s.PreviewEdit(t.Context(), id, in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				if tt.wantFields != nil {
					if got := fieldNames(t, err); !slices.Equal(got, tt.wantFields) {
						t.Errorf("%s fields = %v, want %v", name, got, tt.wantFields)
					}
					continue
				}
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("%s = %v, want %v", name, err, tt.wantErr)
				}
			}
			if got := saleEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestSaleEditRefusesALineBelowWhatIsRefunded(t *testing.T) {
	t.Parallel()
	quantityBelow := FieldError{Field: "lines/0/quantity", Reason: "this line has 2 refunded; a quantity is at least 2"}
	removedB := FieldError{Field: "lines", Reason: "item B has 1 refunded; void its refunds before removing it"}
	tests := []struct {
		name       string
		lines      []NewSaleLine
		wantFields []FieldError
	}{
		{
			name:       "a quantity below what is refunded",
			lines:      []NewSaleLine{sell(1, 1, "15.00"), sell(2, 2, "15.00")},
			wantFields: []FieldError{quantityBelow},
		},
		{
			name:       "a line with a live refund removed",
			lines:      []NewSaleLine{sell(1, 3, "15.00")},
			wantFields: []FieldError{removedB},
		},
		{
			name:       "every such line named together",
			lines:      []NewSaleLine{sell(1, 1, "15.00")},
			wantFields: []FieldError{quantityBelow, removedB},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s, r, sale := refundShop(t)
			mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2}, NewRefundLine{SaleLineNo: 2, Quantity: 1})
			before, stored := saleEditWrites(t, d), mustLoadSale(t, d, sale.ID)
			in := editSale(2, tt.lines...)

			_, editErr := s.Edit(t.Context(), actor, sale.ID, in)
			_, previewErr := s.PreviewEdit(t.Context(), sale.ID, in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				ve, ok := errors.AsType[*ValidationError](err)
				if !ok {
					t.Fatalf("%s = %v, want a *ValidationError", name, err)
				}
				if !slices.Equal(ve.Fields, tt.wantFields) {
					t.Errorf("%s fields = %+v, want %+v", name, ve.Fields, tt.wantFields)
				}
			}
			if got := saleEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := mustLoadSale(t, d, sale.ID); !reflect.DeepEqual(got, stored) {
				t.Errorf("sale = %+v, want %+v as it was", got, stored)
			}
		})
	}
}

func TestSaleEditKeepsALineAtWhatIsRefundedAndRemovesOneWhoseRefundsAreVoided(t *testing.T) {
	t.Parallel()
	_, s, r, sale := refundShop(t)
	mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2})
	ofB := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 2, Quantity: 1})
	if _, err := r.Void(t.Context(), actor, ofB.ID, 1); err != nil {
		t.Fatal(err)
	}

	// The sale is at version 4: one for each refund and one for the void.
	got, err := s.Edit(t.Context(), actor, sale.ID, editSale(4, sell(1, 2, "15.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if l := got.Lines[0]; l.Quantity != 2 || l.Refunded != 2 || l.Version != 5 {
		t.Errorf("line 1 = %+v, want 2 units, all refunded, at version 5", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" || l.Refunded != 0 {
		t.Errorf("line 2 = %+v, want it removed by the edit, nothing refunded", l)
	}
}

func TestSaleEditRefusesEveryTouchedLineOfAnArchivedItem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		archived []int64
		lines    []NewSaleLine
		want     []string
	}{
		{"a changed line", []int64{2}, []NewSaleLine{sell(1, 2, "15.00"), sell(2, 3, "15.00")}, []string{"archived 1 B"}},
		{"an added line", []int64{3}, []NewSaleLine{sell(1, 2, "15.00"), sell(2, 2, "15.00"), sell(3, 1, "15.00")}, []string{"archived 2 C"}},
		{"a removed line", []int64{2}, []NewSaleLine{sell(1, 2, "15.00")}, []string{"archived -1 B"}},
		{"an added and a removed line", []int64{2, 3}, []NewSaleLine{sell(1, 2, "15.00"), sell(3, 1, "15.00")}, []string{"archived 1 C", "archived -1 B"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p, s := openStore(t)
			mustBuy(t, p, buy(1, 10, "1"), buy(2, 10, "1"), buy(3, 10, "1"))
			sale := mustSell(t, s, sell(1, 2, "15.00"), sell(2, 2, "15.00"))
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before := saleEditWrites(t, d)

			_, err := s.Edit(t.Context(), actor, sale.ID, editSale(1, tt.lines...))
			if got := refusals(err); !slices.Equal(got, tt.want) {
				t.Errorf("refusals = %v, want %v", got, tt.want)
			}
			if !errors.Is(err, ErrArchived) || len(LineErrors(err)) != len(tt.want) {
				t.Errorf("error = %v, want %d line refusals matching ErrArchived", err, len(tt.want))
			}
			if got := saleEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestSaleEditOfASaleHoldingAnArchivedItemChangesItsOtherLines(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 10, "1"), buy(2, 10, "1"))
	sale := mustSell(t, s, sell(1, 2, "15.00"), sell(2, 2, "15.00"))
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")

	got, err := s.Edit(t.Context(), actor, sale.ID, editSale(1, sell(1, 3, "15.00"), sell(2, 2, "15.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Lines[0].Quantity != 3 || got.Lines[1].Version != 1 {
		t.Errorf("lines = %+v, want the first at 3 and the archived one untouched", got.Lines)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 7, Value: 700}) {
		t.Errorf("stock = %+v, want 7 worth 700", got)
	}
}

func TestSaleEditRefusesALineNumberPastTheLast(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	// Lines 1 to 199 removed by edits and line 200 live, as no route can
	// store them quickly.
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO sales (version, created_at, updated_at) VALUES (1, 0, 0) RETURNING id").Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 199)
		INSERT INTO sale_lines (sale_id, line_no, item_id, quantity, unit_price, line_cost, cause, version, removed_at, created_at, updated_at)
		SELECT ?, i, 2, 1, 100, 0, 'edit', 2, 5, 0, 5 FROM n`, id)
	exec(t, d, "INSERT INTO sale_lines (sale_id, line_no, item_id, quantity, unit_price, line_cost, cause, version, created_at, updated_at) VALUES (?, 200, 1, 1, 100, 0, 'edit', 2, 5, 5)", id)
	before, sale := saleEditWrites(t, d), mustLoadSale(t, d, id)
	added := editSale(2, sell(1, 1, "1.00"), sell(3, 1, "1.00"))

	_, editErr := s.Edit(t.Context(), actor, id, added)
	_, previewErr := s.PreviewEdit(t.Context(), id, added)
	want := []FieldError{{Field: "lines", Reason: "this sale has used all 200 line numbers; enter the rest as a new sale"}}
	for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
		ve, ok := errors.AsType[*ValidationError](err)
		if !ok || !slices.Equal(ve.Fields, want) {
			t.Errorf("%s = %v, want %v", name, err, want)
		}
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoadSale(t, d, id); !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v, want %+v as it was", got, sale)
	}
}

func TestSaleEditWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	a, b := recostedSales(t, d)
	before, sale := saleEditWrites(t, d), mustLoadSale(t, d, a)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := s.Edit(t.Context(), actor, a, editSale(1, sell(1, 2, "15.00")))
	if err == nil {
		t.Fatal("the edit was stored although its audit row could not be written")
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, sales and stock included", got, before)
	}
	if got := mustLoadSale(t, d, a); !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v, want %+v as it was", got, sale)
	}
	for id, want := range map[int64]storedLine{a: {cost: 1000, version: 1}, b: {cost: 2480, version: 1}} {
		if got := saleLine(t, d, id, 1); got != want {
			t.Errorf("sale %d line = %+v, want %+v", id, got, want)
		}
	}
}
