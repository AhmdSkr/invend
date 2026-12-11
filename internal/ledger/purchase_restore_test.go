package ledger

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestRestoreUndoesAVoidAndRecostsTheLaterSale(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sale := recostExample(t, p, s)
	original := mustLoad(t, d, p2)
	if _, err := p.Void(t.Context(), actor, p2, 1); err != nil {
		t.Fatal(err)
	}

	// Without the second purchase the sale's 2 cost 2000 and leave 1 worth
	// 1000; with it back they cost 2114 and leave 5 worth 5286.
	pv, err := p.PreviewRestore(t.Context(), p2, 2)
	if err != nil {
		t.Fatalf("PreviewRestore = %v", err)
	}
	want := Preview{
		Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{},
		Sales: []PreviewSale{{SaleID: sale.ID, At: sale.CreatedAt, Old: 2000, New: 2114}},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 1, Value: 1000}, After: costing.Stock{Quantity: 5, Value: 5286},
		}},
	}
	if !reflect.DeepEqual(pv, want) {
		t.Errorf("preview = %+v, want %+v", pv, want)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 1, Value: 1000}) {
		t.Errorf("stock after preview = %+v, want 1 worth 1000: the preview writes nothing", got)
	}

	got, err := p.Restore(t.Context(), actor, p2, 2)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if !got.VoidedAt.IsZero() || got.Version != 3 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
		t.Fatalf("purchase = %+v, want it live at version 3 by the actor, with one line", got)
	}
	l := got.Lines[0]
	if !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 3 || l.Quantity != 4 || l.UnitCost != 1100 {
		t.Errorf("line = %+v, want 4 at 11.00 live again by a restore at version 3", l)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) {
		t.Errorf("created at = %v, want %v as before", got.CreatedAt, original.CreatedAt)
	}
	if stored := mustLoad(t, d, p2); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored purchase = %+v, want %+v as returned", stored, got)
	}
	if got := saleLine(t, d, sale.ID, 1); got != (storedLine{cost: 2114, cause: "recost", version: 3}) {
		t.Errorf("sale line = %+v, want 2114 by a recost at version 3", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 5, Value: 5286}) {
		t.Errorf("stock = %+v, want 5 worth 5286 as before the void", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "purchase.restore", resource: "purchases", resourceID: p2, version: 3}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "cost.recosted", resource: "sales", resourceID: sale.ID, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: sale.ID, version: 3},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
}

func TestRestoreLeavesALineAnEditRemovedRemoved(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 3, "1.00"), buy(2, 2, "1.00"))
	if _, err := p.Edit(t.Context(), actor, id, edit(1, buy(1, 3, "1.00"))); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Void(t.Context(), actor, id, 2); err != nil {
		t.Fatal(err)
	}

	got, err := p.Restore(t.Context(), actor, id, 3)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if got.Version != 4 || len(got.Lines) != 2 {
		t.Fatalf("purchase = %+v, want version 4 with two lines", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 4 {
		t.Errorf("line 1 = %+v, want live again by a restore at version 4", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 2 = %+v, want still removed by the edit at version 2", l)
	}
	for itemID, want := range map[int64]costing.Stock{1: {Quantity: 3, Value: 300}, 2: {}} {
		if got := stockOf(t, d, itemID); got != want {
			t.Errorf("stock of item %d = %+v, want %+v", itemID, got, want)
		}
	}
}

func TestVoidAfterARestoreWorks(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 3, "1.00"))
	if _, err := p.Void(t.Context(), actor, id, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Restore(t.Context(), actor, id, 2); err != nil {
		t.Fatal(err)
	}

	got, err := p.Void(t.Context(), actor, id, 3)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.VoidedAt.IsZero() || got.Version != 4 || got.Lines[0].Cause != "void" || got.Lines[0].RemovedAt.IsZero() {
		t.Errorf("purchase = %+v, want voided again at version 4", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none", got)
	}
}

func TestRestoreRefusesAMissingStaleOrLivePurchase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the purchase to
		// restore and the version to send.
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
				if _, err := p.Void(t.Context(), actor, id, 1); err != nil {
					t.Fatal(err)
				}
				return id, 1
			},
			wantErr: ErrStale,
		},
		{
			name:    "not voided",
			setup:   func(t *testing.T, p *Purchases) (int64, int64) { return mustBuy(t, p, buy(1, 3, "1")), 1 },
			wantErr: ErrPurchaseNotVoided,
		},
		{
			name: "restored already",
			setup: func(t *testing.T, p *Purchases) (int64, int64) {
				id := mustBuy(t, p, buy(1, 3, "1"))
				if _, err := p.Void(t.Context(), actor, id, 1); err != nil {
					t.Fatal(err)
				}
				if _, err := p.Restore(t.Context(), actor, id, 2); err != nil {
					t.Fatal(err)
				}
				return id, 3
			},
			wantErr: ErrPurchaseNotVoided,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p := openShop(t)
			id, version := tt.setup(t, p)
			before := editWrites(t, d)

			_, restoreErr := p.Restore(t.Context(), actor, id, version)
			_, previewErr := p.PreviewRestore(t.Context(), id, version)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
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

func TestRestoreRefusesEveryLineToRestoreOfAnArchivedItem(t *testing.T) {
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
		{name: "a line an edit removed is not named", archived: []int64{2, 3}, isBRemoved: true, want: []string{"archived -1 C"}},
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
			if _, err := p.Void(t.Context(), actor, id, version); err != nil {
				t.Fatal(err)
			}
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, purchase := editWrites(t, d), mustLoad(t, d, id)

			_, restoreErr := p.Restore(t.Context(), actor, id, version+1)
			_, previewErr := p.PreviewRestore(t.Context(), id, version+1)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
				if got := refusals(err); !slices.Equal(got, tt.want) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.want)
				}
				if !errors.Is(err, ErrArchived) || len(LineErrors(err)) != len(tt.want) {
					t.Errorf("%s = %v, want %d line refusals matching ErrArchived", name, err, len(tt.want))
				}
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

func TestRestoreRefusesWhatPutsAnItemOverALimit(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	// A purchase of 1 is voided, and a later one then brings the item to the
	// most it may hold; the first one back would pass it.
	first := boughtAt(t, d, 1, 1, 1, 1)
	stock(t, d, 1, costing.Stock{Quantity: 1, Value: 1})
	if _, err := p.Void(t.Context(), actor, first, 1); err != nil {
		t.Fatal(err)
	}
	later := boughtAt(t, d, 2, 1, costing.MaxQuantity, 1)
	exec(t, d, "UPDATE item_stock SET quantity = ?, value = ? WHERE item_id = 1", costing.MaxQuantity, costing.MaxQuantity)
	before, purchase := editWrites(t, d), mustLoad(t, d, first)

	_, restoreErr := p.Restore(t.Context(), actor, first, 2)
	_, previewErr := p.PreviewRestore(t.Context(), first, 2)
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
		le, ok := errors.AsType[*TimelineLimitError](err)
		if !ok || !errors.Is(err, ErrStockLimit) {
			t.Fatalf("%s = %v, want a *TimelineLimitError", name, err)
		}
		if le.ItemID != 1 || le.Limit != LimitQuantity || le.DocumentKind != kindPurchase || le.DocumentID != later || le.LineNo != 1 {
			t.Errorf("%s limit error = %+v, want item 1, %s, at the later purchase", name, le, LimitQuantity)
		}
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoad(t, d, first); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
}

func TestRestoreRefusesWhatLeavesALaterSaleShortAndNamesTheDate(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	// Stock never falls short by a purchase coming back, so the shortfall is
	// one already in the timeline: a sale stored for more than was ever
	// bought, which the restored 1 does not cover.
	first := boughtAt(t, d, 1, 1, 1, 1)
	stock(t, d, 1, costing.Stock{Quantity: 1, Value: 1})
	if _, err := p.Void(t.Context(), actor, first, 1); err != nil {
		t.Fatal(err)
	}
	sale := soldAt(t, d, 3, soldLine{itemID: 1, quantity: 5, cost: 1})
	before, purchase := editWrites(t, d), mustLoad(t, d, first)

	_, restoreErr := p.Restore(t.Context(), actor, first, 2)
	_, previewErr := p.PreviewRestore(t.Context(), first, 2)
	want := ShortfallError{ItemID: 1, At: time.UnixMilli(3), Stock: -4, DocumentKind: kindSale, DocumentID: sale, LineNo: 1}
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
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
	if got := mustLoad(t, d, first); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
}

func TestRestoreWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sale := recostExample(t, p, s)
	if _, err := p.Void(t.Context(), actor, p2, 1); err != nil {
		t.Fatal(err)
	}
	before, purchase := editWrites(t, d), mustLoad(t, d, p2)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := p.Restore(t.Context(), actor, p2, 2)
	if err == nil {
		t.Fatal("the restore was stored although its audit row could not be written")
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, sales and stock included", got, before)
	}
	if got := mustLoad(t, d, p2); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
	if got := saleLine(t, d, sale.ID, 1); got != (storedLine{cost: 2000, cause: "recost", version: 2}) {
		t.Errorf("sale line = %+v, want 2000 by a recost at version 2", got)
	}
}

func TestRestoreRestoresTheReturnsItsVoidVoided(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	if _, err := p.Void(t.Context(), actor, rp.p1, 4); err != nil {
		t.Fatal(err)
	}
	before := returnEditWrites(t, d)

	// P1 comes back at its 5 less the 2 its return sends back: 3 at 10 and
	// P2's 5 at 2 are Q 8 and V 40 again, and the sale's 5 cost 25 again,
	// leaving Q 3 and V 15, as before the void.
	pv, err := p.PreviewRestore(t.Context(), rp.p1, 5)
	if err != nil {
		t.Fatalf("PreviewRestore = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: rp.sale, At: time.UnixMilli(jan(3, 0)), Old: 10, New: 25}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if !slices.Equal(pv.Returns, []int64{rp.live.ID}) {
		t.Errorf("preview returns = %v, want [%d]: not the one voided on its own", pv.Returns, rp.live.ID)
	}
	if len(pv.Items) != 1 || pv.Items[0].After != (costing.Stock{Quantity: 3, Value: 15}) {
		t.Errorf("preview items = %+v, want item 1 left with 3 worth 15", pv.Items)
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	got, err := p.Restore(t.Context(), actor, rp.p1, 5)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if !got.VoidedAt.IsZero() || got.Version != 6 || len(got.Lines) != 1 {
		t.Fatalf("purchase = %+v, want it live at version 6 with one line", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 6 || l.Returned != 2 {
		t.Errorf("line = %+v, want it live by a restore at version 6, still 2 returned", l)
	}
	ret := mustLoadPurchaseReturn(t, d, rp.live.ID)
	if !ret.VoidedAt.IsZero() || ret.Version != 3 || !ret.CreatedAt.Equal(rp.live.CreatedAt) || ret.Total != 20 {
		t.Errorf("return = %+v, want it live at version 3 with its date and its 2 units at 10", ret)
	}
	if l := returnLineRow(t, d, rp.live.ID, 1); l != (storedReturnLine{quantity: 2, cause: "restore", version: 3}) {
		t.Errorf("return line = %+v, want 2 live by a restore at version 3", l)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.own.ID); !reflect.DeepEqual(got, rp.own) {
		t.Errorf("return voided on its own = %+v, want %+v, still voided", got, rp.own)
	}
	if l := saleLine(t, d, rp.sale, 1); l != (storedLine{cost: 25, cause: "recost", version: 6}) {
		t.Errorf("sale's line = %+v, want 25 by a recost at version 6", l)
	}
	if got := stockOf(t, d, 1); got != pv.Items[0].After {
		t.Errorf("stock = %+v, want %+v as previewed", got, pv.Items[0].After)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "purchase.restore", resource: "purchases", resourceID: rp.p1, version: 6}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "return.restored", resource: "returns", resourceID: rp.live.ID, version: 3},
		{name: "cost.recosted", resource: "sales", resourceID: rp.sale, version: 6},
	}
	if got := actionEffects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects of the restore = %+v, want %+v", got, wantEffects)
	}
}

func TestRestoreRefusesWhatRunsShortOnTheNetOfItsReturns(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	if _, err := p.Void(t.Context(), actor, rp.p1, 4); err != nil {
		t.Fatal(err)
	}
	// After the void P2's 5 all go to the sale of January 3, and a sale on
	// January 4 takes 4, stored past what is held. The restore brings P1
	// back at its net 3, not its 5: Q 8, 3 after the first sale and -1 after
	// the later one.
	xAt := jan(4, 0)
	x := soldAt(t, d, xAt, soldLine{itemID: 1, quantity: 4, cost: 0})
	before, purchase, live := returnEditWrites(t, d), mustLoad(t, d, rp.p1), mustLoadPurchaseReturn(t, d, rp.live.ID)

	_, restoreErr := p.Restore(t.Context(), actor, rp.p1, 5)
	_, previewErr := p.PreviewRestore(t.Context(), rp.p1, 5)
	want := ShortfallError{ItemID: 1, At: time.UnixMilli(xAt), Stock: -1, DocumentKind: kindSale, DocumentID: x, LineNo: 1}
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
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

func TestVoidAndRestoreAgainTakeTheReturnAlong(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	if _, err := p.Void(t.Context(), actor, rp.p1, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Restore(t.Context(), actor, rp.p1, 5); err != nil {
		t.Fatal(err)
	}

	// Each void and restore moves the sale between 10 and 25, as the first
	// ones did, and records its own effect on the return.
	steps := []struct {
		name       string
		do         func(id, version int64) (Purchase, error)
		version    int64
		wantLine   storedReturnLine
		wantCost   int64
		wantEffect string
	}{
		{
			name:       "void",
			do:         func(id, version int64) (Purchase, error) { return p.Void(t.Context(), actor, id, version) },
			version:    6,
			wantLine:   storedReturnLine{quantity: 2, cause: "void", version: 4, isRemoved: true},
			wantCost:   10,
			wantEffect: "return.voided",
		},
		{
			name:       "restore",
			do:         func(id, version int64) (Purchase, error) { return p.Restore(t.Context(), actor, id, version) },
			version:    7,
			wantLine:   storedReturnLine{quantity: 2, cause: "restore", version: 5},
			wantCost:   25,
			wantEffect: "return.restored",
		},
	}
	for _, step := range steps {
		got, err := step.do(rp.p1, step.version)
		if err != nil {
			t.Fatalf("%s = %v", step.name, err)
		}
		if l := got.Lines[0]; l.Returned != 2 {
			t.Errorf("after the %s, line = %+v, want 2 returned", step.name, l)
		}
		if l := returnLineRow(t, d, rp.live.ID, 1); l != step.wantLine {
			t.Errorf("after the %s, return line = %+v, want %+v", step.name, l, step.wantLine)
		}
		recost := step.version + 1
		if l := saleLine(t, d, rp.sale, 1); l != (storedLine{cost: step.wantCost, cause: "recost", version: recost}) {
			t.Errorf("after the %s, sale's line = %+v, want %d at version %d", step.name, l, step.wantCost, recost)
		}
		wantEffects := []effect{
			{name: step.wantEffect, resource: "returns", resourceID: rp.live.ID, version: step.wantLine.version},
			{name: "cost.recosted", resource: "sales", resourceID: rp.sale, version: recost},
		}
		if got := actionEffects(t, d); !slices.Equal(got, wantEffects) {
			t.Errorf("effects of the %s = %+v, want %+v", step.name, got, wantEffects)
		}
	}
	if got := mustLoadPurchaseReturn(t, d, rp.own.ID); !reflect.DeepEqual(got, rp.own) {
		t.Errorf("return voided on its own = %+v, want %+v, still voided", got, rp.own)
	}
}

func TestReturnsVoidedWithPurchaseNamesOnlyWhatItsVoidVoided(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	r := NewPurchaseReturns(d)

	got, err := p.ReturnsVoidedWithPurchase(t.Context(), rp.p1)
	if err != nil || len(got) != 0 {
		t.Fatalf("ReturnsVoidedWithPurchase of a live purchase = %v, %v, want none", got, err)
	}

	if _, err := p.Void(t.Context(), actor, rp.p1, 4); err != nil {
		t.Fatal(err)
	}
	// Both voids carry the same time, as two voids inside one millisecond do.
	if _, err := d.ExecContext(t.Context(), "UPDATE purchase_returns SET version = version + 1, voided_at = (SELECT voided_at FROM purchase_returns WHERE id = ?) WHERE id = ?", rp.live.ID, rp.own.ID); err != nil {
		t.Fatal(err)
	}
	if a, b := mustLoadPurchaseReturn(t, d, rp.own.ID), mustLoadPurchaseReturn(t, d, rp.live.ID); !a.VoidedAt.Equal(b.VoidedAt) {
		t.Fatalf("voided at %v and %v, want them equal", a.VoidedAt, b.VoidedAt)
	}
	got, err = p.ReturnsVoidedWithPurchase(t.Context(), rp.p1)
	if err != nil || !slices.Equal(got, []int64{rp.live.ID}) {
		t.Errorf("ReturnsVoidedWithPurchase = %v, %v, want [%d]: not the one voided on its own", got, err, rp.live.ID)
	}

	// After a restore the purchase is live, and the second void, which finds
	// the return already voided on its own, voided no return.
	if _, err := p.Restore(t.Context(), actor, rp.p1, 5); err != nil {
		t.Fatal(err)
	}
	got, err = p.ReturnsVoidedWithPurchase(t.Context(), rp.p1)
	if err != nil || len(got) != 0 {
		t.Errorf("ReturnsVoidedWithPurchase after a restore = %v, %v, want none", got, err)
	}
	if _, err := r.Void(t.Context(), actor, rp.live.ID, mustLoadPurchaseReturn(t, d, rp.live.ID).Version); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Void(t.Context(), actor, rp.p1, mustLoad(t, d, rp.p1).Version); err != nil {
		t.Fatal(err)
	}
	got, err = p.ReturnsVoidedWithPurchase(t.Context(), rp.p1)
	if err != nil || len(got) != 0 {
		t.Errorf("ReturnsVoidedWithPurchase after a second void = %v, %v, want none: the first void's return is not the second's", got, err)
	}
}

func TestReturnsVoidedWithPurchaseLeavesOutAReturnVoidedOnItsOwnAfterARestore(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	r := NewPurchaseReturns(d)

	if _, err := p.Void(t.Context(), actor, rp.p1, 4); err != nil {
		t.Fatal(err)
	}
	if got, err := p.ReturnsVoidedWithPurchase(t.Context(), rp.p1); err != nil || !slices.Equal(got, []int64{rp.live.ID}) {
		t.Fatalf("ReturnsVoidedWithPurchase after the void = %v, %v, want [%d]", got, err, rp.live.ID)
	}
	if _, err := p.Restore(t.Context(), actor, rp.p1, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Void(t.Context(), actor, rp.live.ID, mustLoadPurchaseReturn(t, d, rp.live.ID).Version); err != nil {
		t.Fatal(err)
	}
	got, err := p.ReturnsVoidedWithPurchase(t.Context(), rp.p1)
	if err != nil || len(got) != 0 {
		t.Errorf("ReturnsVoidedWithPurchase of a live purchase whose return was voided on its own = %v, %v, want none", got, err)
	}

	// The purchase's second void takes only the return made since; the one
	// voided on its own stays its own.
	fresh := mustReturn(t, r, rp.p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	if _, err := p.Void(t.Context(), actor, rp.p1, mustLoad(t, d, rp.p1).Version); err != nil {
		t.Fatal(err)
	}
	got, err = p.ReturnsVoidedWithPurchase(t.Context(), rp.p1)
	if err != nil || !slices.Equal(got, []int64{fresh.ID}) {
		t.Errorf("ReturnsVoidedWithPurchase after the second void = %v, %v, want [%d]", got, err, fresh.ID)
	}
}
