package ledger

import (
	"errors"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// noAverageShop stores 10 of item A bought at 10.00 at time 10 and, at time
// 100, a stocktake of A that expected want and counted two more, with no unit
// cost, so the 2 found are valued at the average. It returns the stocktake's
// ID.
func noAverageShop(t *testing.T, d *db.DB, expected int64) int64 {
	t.Helper()
	later := countedAt(t, d, 100, 1, expected, expected+2, nil, 2000)
	stock(t, d, 1, costing.Stock{Quantity: expected + 2, Value: (expected + 2) * 1000})
	return later
}

// Every document that can leave a later uncosted stocktake line that found
// units with no stock before it is refused with a *NoAverageError, not
// returned raw, and nothing is written.
func TestChangesLeavingALaterUncostedStocktakeLineWithNoAverageAreRefused(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// run sets up the books and returns the stocktake's ID and a function
		// that makes the change twice, to commit and to preview.
		run func(t *testing.T, d *db.DB) (stocktake int64, act func() map[string]error)
	}{
		{name: "a purchase edited to drop its line", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			p := NewPurchases(d)
			id := mustBuy(t, p, buy(1, 10, "10.00"), buy(2, 5, "10.00"))
			later := countedAt(t, d, time.Now().Add(time.Hour).UnixMilli(), 1, 10, 12, nil, 2000)
			in := PurchaseEdit{Version: 1, Purchase: NewPurchase{Lines: []NewLine{buy(2, 5, "10.00")}}}
			return later, func() map[string]error {
				_, editErr := p.Edit(t.Context(), actor, id, in)
				_, previewErr := p.PreviewEdit(t.Context(), id, in)
				return map[string]error{"Edit": editErr, "PreviewEdit": previewErr}
			}
		}},
		{name: "a purchase voided", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			p := NewPurchases(d)
			id := mustBuy(t, p, buy(1, 10, "10.00"))
			later := countedAt(t, d, time.Now().Add(time.Hour).UnixMilli(), 1, 10, 12, nil, 2000)
			return later, func() map[string]error {
				_, voidErr := p.Void(t.Context(), actor, id, 1)
				_, previewErr := p.PreviewVoid(t.Context(), id, 1)
				return map[string]error{"Void": voidErr, "PreviewVoid": previewErr}
			}
		}},
		{name: "a sale edited to take more", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			boughtAt(t, d, 10, 1, 10, 1000)
			sale := soldAt(t, d, 20, soldLine{itemID: 1, quantity: 3, cost: 3000})
			later := noAverageShop(t, d, 7)
			s := NewSales(d)
			in := editSale(1, sell(1, 10, "15.00"))
			return later, func() map[string]error {
				_, editErr := s.Edit(t.Context(), actor, sale, in)
				_, previewErr := s.PreviewEdit(t.Context(), sale, in)
				return map[string]error{"Edit": editErr, "PreviewEdit": previewErr}
			}
		}},
		{name: "a sale restored", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			boughtAt(t, d, 10, 1, 10, 1000)
			sale := soldAt(t, d, 20, soldLine{itemID: 1, quantity: 10, cost: 10000})
			later := noAverageShop(t, d, 10)
			s := NewSales(d)
			if _, err := s.Void(t.Context(), actor, sale, 1); err != nil {
				t.Fatal(err)
			}
			return later, func() map[string]error {
				_, restoreErr := s.Restore(t.Context(), actor, sale, 2)
				_, previewErr := s.PreviewRestore(t.Context(), sale, 2)
				return map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr}
			}
		}},
		{name: "a refund voided", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			boughtAt(t, d, 10, 1, 10, 1000)
			sale := soldAt(t, d, 20, soldLine{itemID: 1, quantity: 10, cost: 10000})
			refund := refundedAt(t, d, 30, sale, 1, 2)
			later := noAverageShop(t, d, 2)
			r := NewRefunds(d)
			return later, func() map[string]error {
				_, voidErr := r.Void(t.Context(), actor, refund, 1)
				_, previewErr := r.PreviewVoid(t.Context(), refund, 1)
				return map[string]error{"Void": voidErr, "PreviewVoid": previewErr}
			}
		}},
		{name: "a purchase return edited to send back more", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			purchase := boughtAt(t, d, 10, 1, 10, 1000)
			ret := returnedAt(t, d, 20, purchase, 3)
			later := noAverageShop(t, d, 7)
			r := NewPurchaseReturns(d)
			in := EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 10}}}
			return later, func() map[string]error {
				_, editErr := r.Edit(t.Context(), actor, ret, 1, in)
				_, previewErr := r.PreviewEdit(t.Context(), ret, 1, in)
				return map[string]error{"Edit": editErr, "PreviewEdit": previewErr}
			}
		}},
		{name: "a waste edited to take more", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			boughtAt(t, d, 10, 1, 10, 1000)
			waste := wastedAt(t, d, 20, 1, 3, 3000)
			later := noAverageShop(t, d, 7)
			w := NewWastes(d)
			in := editWaste(1, "lost", discard(1, 10))
			return later, func() map[string]error {
				_, editErr := w.Edit(t.Context(), actor, waste, in)
				_, previewErr := w.PreviewEdit(t.Context(), waste, in)
				return map[string]error{"Edit": editErr, "PreviewEdit": previewErr}
			}
		}},
		{name: "a waste restored", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			boughtAt(t, d, 10, 1, 10, 1000)
			waste := wastedAt(t, d, 20, 1, 10, 10000)
			later := noAverageShop(t, d, 10)
			w := NewWastes(d)
			if _, err := w.Void(t.Context(), actor, waste, 1); err != nil {
				t.Fatal(err)
			}
			return later, func() map[string]error {
				_, restoreErr := w.Restore(t.Context(), actor, waste, 2)
				_, previewErr := w.PreviewRestore(t.Context(), waste, 2)
				return map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr}
			}
		}},
		{name: "a stocktake edited to count none", run: func(t *testing.T, d *db.DB) (int64, func() map[string]error) {
			boughtAt(t, d, 10, 1, 4, 1000)
			first := countedAt(t, d, 20, 1, 4, 1, nil, 3000)
			later := countedAt(t, d, 30, 1, 1, 3, nil, 1000)
			stock(t, d, 1, costing.Stock{Quantity: 3, Value: 2000})
			s := NewStocktakes(d)
			in := editStocktake(1, "counted", tally(1, 4, 0, ""))
			return later, func() map[string]error {
				_, editErr := s.Edit(t.Context(), actor, first, in)
				_, previewErr := s.PreviewEdit(t.Context(), first, in)
				return map[string]error{"Edit": editErr, "PreviewEdit": previewErr}
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, _ := openShop(t)
			later, act := tt.run(t, d)
			before := stocktakeEditWrites(t, d)
			for name, err := range act() {
				ne, ok := errors.AsType[*NoAverageError](err)
				if !ok || !errors.Is(err, costing.ErrNoAverage) {
					t.Fatalf("%s = %v, want a *NoAverageError", name, err)
				}
				if ne.ItemID != 1 || ne.DocumentID != later || ne.LineNo != 1 {
					t.Errorf("%s error = %+v, want item 1, line 1 of the stocktake %d", name, *ne, later)
				}
			}
			if got := stocktakeEditWrites(t, d); got.actions != before.actions || got.effects != before.effects {
				t.Errorf("audit rows = %+v, want %+v: nothing written", got, before)
			}
		})
	}
}

// A refusal for one item does not hide the refusals of the others: the waste
// edit runs item B short and leaves item A's later stocktake line no average.
func TestWasteEditJoinsANoAverageRefusalWithAnotherItemsShortfall(t *testing.T) {
	t.Parallel()
	d, _ := openShop(t)
	boughtAt(t, d, 10, 1, 10, 1000)
	boughtAt(t, d, 11, 2, 5, 1000)
	waste := wastedAt(t, d, 20, 1, 3, 3000)
	exec(t, d, "INSERT INTO waste_lines (waste_id, line_no, item_id, quantity, line_cost, version, created_at, updated_at) VALUES (?, 2, 2, 1, 1000, 1, 20, 20)", waste)
	later := noAverageShop(t, d, 7)
	in := editWaste(1, "lost", discard(1, 10), discard(2, 9))

	_, err := NewWastes(d).Edit(t.Context(), actor, waste, in)
	ne, isNoAverage := errors.AsType[*NoAverageError](err)
	se, isShort := errors.AsType[*ShortfallError](err)
	if !isNoAverage || ne.DocumentID != later || !isShort || se.ItemID != 2 {
		t.Fatalf("Edit = %v, want both a *NoAverageError of the stocktake %d and a *ShortfallError of item 2", err, later)
	}
}

// The same holds for a purchase edit: item B's later sale runs short while
// item A's later stocktake line is left no average.
func TestPurchaseEditJoinsANoAverageRefusalWithAnotherItemsShortfall(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 10, "10.00"), buy(2, 5, "10.00"), buy(3, 1, "10.00"))
	later := countedAt(t, d, time.Now().Add(time.Hour).UnixMilli(), 1, 10, 12, nil, 2000)
	soldAt(t, d, time.Now().Add(time.Minute).UnixMilli(), soldLine{itemID: 2, quantity: 5, cost: 5000})
	in := PurchaseEdit{Version: 1, Purchase: NewPurchase{Lines: []NewLine{buy(3, 1, "10.00")}}}

	_, err := p.Edit(t.Context(), actor, id, in)
	ne, isNoAverage := errors.AsType[*NoAverageError](err)
	se, isShort := errors.AsType[*ShortfallError](err)
	if !isNoAverage || ne.DocumentID != later || !isShort || se.ItemID != 2 {
		t.Fatalf("Edit = %v, want both a *NoAverageError of the stocktake %d and a *ShortfallError of item 2", err, later)
	}
}
