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

// recostExample stores 3 at 10.00, then 4 at 11.00, then a sale of 2, which
// voiding the second purchase leaves in stock but re-costs. It returns the
// second purchase's ID and the sale.
func recostExample(t *testing.T, p *Purchases, s *Sales) (int64, Sale) {
	t.Helper()
	mustBuy(t, p, buy(1, 3, "10.00"))
	p2 := mustBuy(t, p, buy(1, 4, "11.00"))
	return p2, mustSell(t, s, sell(1, 2, "15.00"))
}

// returnedPurchase is the returns' worked example with two returns of its
// first purchase, made now.
type returnedPurchase struct {
	p1, sale int64
	// own is a return of 1 unit, voided on its own; live is a live return of
	// 2 units.
	own, live PurchaseReturn
}

// returnFirstPurchase stores the returns' worked example and the two returns
// of returnedPurchase. The return of 1 leaves 4 at 10 and 5 at 2, Q 9 and V
// 50, and the sale's 5 cost 5 x 50 / 9 = 27.78, so 28; its void makes them
// cost 30 again. The return of 2 leaves 3 at 10 and 5 at 2, Q 8 and V 40,
// and the sale's 5 cost 5 x 40 / 8 = 25 by a recost at version 4, leaving Q
// 3 and V 15. The purchase is at version 4: one for each return and one for
// the void.
func returnFirstPurchase(t *testing.T, d *db.DB) returnedPurchase {
	t.Helper()
	r := NewPurchaseReturns(d)
	p1, _, sale := returnExample(t, d)
	own := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	if _, err := r.Void(t.Context(), actor, own.ID, 1); err != nil {
		t.Fatal(err)
	}
	live := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	if l := saleLine(t, d, sale, 1); l != (storedLine{cost: 25, cause: "recost", version: 4}) {
		t.Fatalf("sale's line = %+v, want 25 by a recost at version 4", l)
	}
	if got := mustLoad(t, d, p1); got.Version != 4 || got.Lines[0].Returned != 2 {
		t.Fatalf("purchase = %+v, want version 4 with 2 returned", got)
	}
	return returnedPurchase{p1: p1, sale: sale, own: mustLoadPurchaseReturn(t, d, own.ID), live: live}
}

func TestVoidRemovesEveryLineAndTakesItsGoodsOutOfStock(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	mustBuy(t, p, buy(1, 2, "4.00"))
	id := mustBuy(t, p, buy(1, 3, "10.00"), buy(2, 2, "5.00"))

	got, err := p.Void(t.Context(), actor, id, 1)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.VoidedAt.IsZero() || got.Version != 2 || got.LastChangedByID != actor.UserID || len(got.Lines) != 2 {
		t.Fatalf("purchase = %+v, want voided at version 2 by the actor, with two lines", got)
	}
	for _, l := range got.Lines {
		if l.RemovedAt.IsZero() || l.Cause != "void" || l.Version != 2 {
			t.Errorf("line %d = %+v, want it removed by a void at version 2", l.LineNo, l)
		}
	}
	if stored := mustLoad(t, d, id); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored purchase = %+v, want %+v as returned", stored, got)
	}
	var keptHeaders, keptLines int
	err = d.QueryRowContext(t.Context(), "SELECT count(*) FROM purchases_history WHERE id = ? AND version = 1 AND voided_at IS NULL", id).Scan(&keptHeaders)
	if err != nil || keptHeaders != 1 {
		t.Errorf("kept headers = %d, %v; want the live one at version 1", keptHeaders, err)
	}
	err = d.QueryRowContext(t.Context(), "SELECT count(*) FROM purchase_lines_history WHERE purchase_id = ? AND version = 1 AND removed_at IS NULL", id).Scan(&keptLines)
	if err != nil || keptLines != 2 {
		t.Errorf("kept lines = %d, %v; want both live ones at version 1", keptLines, err)
	}
	for itemID, want := range map[int64]costing.Stock{1: {Quantity: 2, Value: 800}, 2: {}} {
		if got := stockOf(t, d, itemID); got != want {
			t.Errorf("stock of item %d = %+v, want %+v as before the purchase", itemID, got, want)
		}
	}
	if got, want := lastAction(t, d), (recordedAction{name: "purchase.void", resource: "purchases", resourceID: id, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	var voids int
	err = d.QueryRowContext(t.Context(), "SELECT count(*) FROM action_audit WHERE action = 'purchase.void'").Scan(&voids)
	if err != nil || voids != 1 {
		t.Errorf("purchase.void actions = %d, %v; want 1", voids, err)
	}
	if got := effects(t, d); len(got) != 0 {
		t.Errorf("effects = %+v, want none: no sale was re-costed", got)
	}
}

func TestVoidRefusesWhatRunsALaterSaleShort(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)
	before, purchase := editWrites(t, d), mustLoad(t, d, p2)

	// Without the 4 bought, 3 less the first sale's 2 leaves 1, and the
	// second sale's 3 would leave -2.
	_, voidErr := p.Void(t.Context(), actor, p2, 1)
	_, previewErr := p.PreviewVoid(t.Context(), p2, 1)
	want := ShortfallError{ItemID: 1, At: sales[1].CreatedAt, Stock: -2, DocumentKind: kindSale, DocumentID: sales[1].ID, LineNo: 1}
	for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		if *se != want {
			t.Errorf("%s shortfall = %+v, want %+v", name, *se, want)
		}
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoad(t, d, p2); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
}

func TestVoidRecostsALaterSale(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sale := recostExample(t, p, s)

	// 7 worth 7400 make the sale's 2 cost 2114 and leave 5 worth 5286;
	// without the second purchase, 3 worth 3000 make them cost 2000 and
	// leave 1 worth 1000.
	pv, err := p.PreviewVoid(t.Context(), p2, 1)
	if err != nil {
		t.Fatalf("PreviewVoid = %v", err)
	}
	want := Preview{
		Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{},
		Sales: []PreviewSale{{SaleID: sale.ID, At: sale.CreatedAt, Old: 2114, New: 2000}},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 5, Value: 5286}, After: costing.Stock{Quantity: 1, Value: 1000},
		}},
	}
	if !reflect.DeepEqual(pv, want) {
		t.Errorf("preview = %+v, want %+v", pv, want)
	}

	got, err := p.Void(t.Context(), actor, p2, 1)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.Version != 2 || got.VoidedAt.IsZero() {
		t.Errorf("purchase = %+v, want voided at version 2", got)
	}
	if got := saleLine(t, d, sale.ID, 1); got != (storedLine{cost: 2000, cause: "recost", version: 2}) {
		t.Errorf("sale line = %+v, want 2000 by a recost at version 2", got)
	}
	wantEffects := []effect{{name: "cost.recosted", resource: "sales", resourceID: sale.ID, version: 2}}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 1, Value: 1000}) {
		t.Errorf("stock = %+v, want 1 worth 1000", got)
	}
}

func TestVoidRefusesAMissingStaleOrVoidedPurchase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the purchase to void
		// and the version to send.
		setup   func(t *testing.T, p *Purchases) (int64, int64)
		wantErr error
	}{
		{
			name:    "not found",
			setup:   func(t *testing.T, p *Purchases) (int64, int64) { return 99, 1 },
			wantErr: ErrNoPurchase,
		},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, p *Purchases) (int64, int64) {
				id := mustBuy(t, p, buy(1, 3, "1"))
				if _, err := p.Edit(t.Context(), actor, id, edit(1, buy(1, 4, "1"))); err != nil {
					t.Fatal(err)
				}
				return id, 1
			},
			wantErr: ErrStale,
		},
		{
			name: "voided already",
			setup: func(t *testing.T, p *Purchases) (int64, int64) {
				id := mustBuy(t, p, buy(1, 3, "1"))
				if _, err := p.Void(t.Context(), actor, id, 1); err != nil {
					t.Fatal(err)
				}
				return id, 2
			},
			wantErr: ErrVoided,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p := openShop(t)
			id, version := tt.setup(t, p)
			before := editWrites(t, d)

			_, voidErr := p.Void(t.Context(), actor, id, version)
			_, previewErr := p.PreviewVoid(t.Context(), id, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("%s = %v, want %v", name, err, tt.wantErr)
				}
			}
			if got := editWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestEditOfAVoidedPurchaseIsRefused(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 3, "1"))
	if _, err := p.Void(t.Context(), actor, id, 1); err != nil {
		t.Fatal(err)
	}
	before := editWrites(t, d)

	_, err := p.Edit(t.Context(), actor, id, edit(2, buy(1, 4, "1")))
	if !errors.Is(err, ErrVoided) {
		t.Errorf("Edit = %v, want %v", err, ErrVoided)
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestVoidRefusesEveryLiveLineOfAnArchivedItem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		archived []int64
		// isBRemoved removes item B's line by an edit before the void.
		isBRemoved bool
		want       []string
	}{
		{name: "one archived item", archived: []int64{2}, want: []string{"archived -1 B"}},
		{name: "two archived items", archived: []int64{1, 3}, want: []string{"archived -1 A", "archived -1 C"}},
		{name: "a removed line is not named", archived: []int64{2, 3}, isBRemoved: true, want: []string{"archived -1 C"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p := openShop(t)
			id := mustBuy(t, p, buy(1, 3, "1"), buy(2, 2, "1"), buy(3, 1, "1"))
			version := int64(1)
			if tt.isBRemoved {
				if _, err := p.Edit(t.Context(), actor, id, edit(1, buy(1, 3, "1"), buy(3, 1, "1"))); err != nil {
					t.Fatal(err)
				}
				version = 2
			}
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, purchase := editWrites(t, d), mustLoad(t, d, id)

			_, err := p.Void(t.Context(), actor, id, version)
			if got := refusals(err); !slices.Equal(got, tt.want) {
				t.Errorf("refusals = %v, want %v", got, tt.want)
			}
			if !errors.Is(err, ErrArchived) || len(LineErrors(err)) != len(tt.want) {
				t.Errorf("error = %v, want %d line refusals matching ErrArchived", err, len(tt.want))
			}
			if got := editWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := mustLoad(t, d, id); !reflect.DeepEqual(got, purchase) {
				t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
			}
		})
	}
}

func TestVoidVoidsItsLiveReturnsInTheSameReplay(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)

	got, err := p.Void(t.Context(), actor, rp.p1, 4)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.VoidedAt.IsZero() || got.Version != 5 || len(got.Lines) != 1 {
		t.Fatalf("purchase = %+v, want it voided at version 5 with one line", got)
	}
	if l := got.Lines[0]; l.RemovedAt.IsZero() || l.Cause != "void" || l.Version != 5 || l.Returned != 2 {
		t.Errorf("line = %+v, want it removed by a void at version 5, keeping 2 returned", l)
	}

	ret := mustLoadPurchaseReturn(t, d, rp.live.ID)
	if ret.VoidedAt.IsZero() || ret.Version != 2 || !ret.CreatedAt.Equal(rp.live.CreatedAt) || len(ret.Lines) != 1 || ret.Lines[0].RemovedAt.IsZero() {
		t.Errorf("return = %+v, want it voided at version 2 with its date and its line removed", ret)
	}
	if l := returnLineRow(t, d, rp.live.ID, 1); l != (storedReturnLine{quantity: 2, cause: "void", version: 2, isRemoved: true}) {
		t.Errorf("return line = %+v, want 2 removed by a void at version 2", l)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.own.ID); !reflect.DeepEqual(got, rp.own) {
		t.Errorf("return voided on its own = %+v, want %+v as it was", got, rp.own)
	}

	// Without the 3 of P1 its return left, P2's 5 at 2 are Q 5 and V 10: the
	// sale's 5 cost 10 and leave none.
	if l := saleLine(t, d, rp.sale, 1); l != (storedLine{cost: 10, cause: "recost", version: 5}) {
		t.Errorf("sale's line = %+v, want 10 by a recost at version 5", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "purchase.void", resource: "purchases", resourceID: rp.p1, version: 5}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "return.voided", resource: "returns", resourceID: rp.live.ID, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: rp.sale, version: 5},
	}
	if got := actionEffects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects of the void = %+v, want %+v", got, wantEffects)
	}
}

func TestVoidRefusesWhatRunsALaterSaleShortOnTheNetOfItsReturns(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	// A sale on January 4 takes 2 of the Q 3 and V 15 left, at 10. Without
	// the 3 of P1 its return left, P2's 5 go to the sale of January 3 and the
	// later one leaves -2.
	xAt := jan(4, 0)
	x := soldAt(t, d, xAt, soldLine{itemID: 1, quantity: 2, cost: 10})
	before, purchase, live := returnEditWrites(t, d), mustLoad(t, d, rp.p1), mustLoadPurchaseReturn(t, d, rp.live.ID)

	_, voidErr := p.Void(t.Context(), actor, rp.p1, 4)
	_, previewErr := p.PreviewVoid(t.Context(), rp.p1, 4)
	want := ShortfallError{ItemID: 1, At: time.UnixMilli(xAt), Stock: -2, DocumentKind: kindSale, DocumentID: x, LineNo: 1}
	for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		if *se != want {
			t.Errorf("%s shortfall = %+v, want %+v", name, *se, want)
		}
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoad(t, d, rp.p1); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.live.ID); !reflect.DeepEqual(got, live) {
		t.Errorf("return = %+v, want %+v as it was", got, live)
	}
}

func TestVoidWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sale := recostExample(t, p, s)
	before, purchase := editWrites(t, d), mustLoad(t, d, p2)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := p.Void(t.Context(), actor, p2, 1)
	if err == nil {
		t.Fatal("the void was stored although its audit row could not be written")
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, sales and stock included", got, before)
	}
	if got := mustLoad(t, d, p2); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
	if got := saleLine(t, d, sale.ID, 1); got != (storedLine{cost: 2114, version: 1}) {
		t.Errorf("sale line = %+v, want 2114 at version 1", got)
	}
}

func TestVoidWithAReturnWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	before, purchase := returnEditWrites(t, d), mustLoad(t, d, rp.p1)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	if _, err := p.Void(t.Context(), actor, rp.p1, 4); err == nil {
		t.Fatal("the void was stored although its audit row could not be written")
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, returns, sales and stock included", got, before)
	}
	if got := mustLoad(t, d, rp.p1); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
	for _, want := range []PurchaseReturn{rp.own, rp.live} {
		if got := mustLoadPurchaseReturn(t, d, want.ID); !reflect.DeepEqual(got, want) {
			t.Errorf("return = %+v, want %+v as it was", got, want)
		}
	}
	if l := saleLine(t, d, rp.sale, 1); l != (storedLine{cost: 25, cause: "recost", version: 4}) {
		t.Errorf("sale's line = %+v, want 25 at version 4 as it was", l)
	}
}

func TestPreviewVoidNamesTheReturnsItVoids(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	before := returnEditWrites(t, d)

	// As the void works out, the sale goes from 25 to 10 and nothing is
	// left; the return voided on its own is not named.
	pv, err := p.PreviewVoid(t.Context(), rp.p1, 4)
	if err != nil {
		t.Fatalf("PreviewVoid = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: rp.sale, At: time.UnixMilli(jan(3, 0)), Old: 25, New: 10}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if !slices.Equal(pv.Returns, []int64{rp.live.ID}) {
		t.Errorf("preview returns = %v, want [%d]", pv.Returns, rp.live.ID)
	}
	if len(pv.Items) != 1 || pv.Items[0].After != (costing.Stock{}) {
		t.Errorf("preview items = %+v, want item 1 left with none", pv.Items)
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	if _, err := p.Void(t.Context(), actor, rp.p1, 4); err != nil {
		t.Fatalf("Void = %v", err)
	}
	if l := saleLine(t, d, rp.sale, 1); l.cost != wantSales[0].New {
		t.Errorf("sale's line = %+v, want %d as previewed", l, wantSales[0].New)
	}
	if got := stockOf(t, d, 1); got != pv.Items[0].After {
		t.Errorf("stock = %+v, want %+v as previewed", got, pv.Items[0].After)
	}
}
