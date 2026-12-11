package ledger

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestSaleRestoreUndoesAVoidAndRecostsTheLaterSales(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	original := mustLoadSale(t, d, sales[0].ID)
	if _, err := s.Void(t.Context(), actor, sales[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	before := saleEditWrites(t, d)

	pv, err := s.PreviewRestore(t.Context(), sales[0].ID, 2)
	if err != nil {
		t.Fatalf("PreviewRestore = %v", err)
	}
	want := Preview{
		Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{},
		Sales: []PreviewSale{
			{SaleID: sales[1].ID, At: sales[1].CreatedAt, Old: 3171, New: 3172},
			{SaleID: sales[2].ID, At: sales[2].CreatedAt, Old: 2115, New: 2114},
		},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 2, Value: 2114}, After: costing.Stock{},
		}},
	}
	if !reflect.DeepEqual(pv, want) {
		t.Errorf("preview = %+v, want %+v", pv, want)
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	got, err := s.Restore(t.Context(), actor, sales[0].ID, 2)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if !got.VoidedAt.IsZero() || got.Version != 3 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
		t.Fatalf("sale = %+v, want it live at version 3 by the actor, with one line", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 3 || l.Quantity != 2 {
		t.Errorf("line = %+v, want 2 live again by a restore at version 3", l)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) {
		t.Errorf("created at = %v, want %v as before", got.CreatedAt, original.CreatedAt)
	}
	if stored := mustLoadSale(t, d, sales[0].ID); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored sale = %+v, want %+v as returned", stored, got)
	}
	if got := saleLine(t, d, sales[0].ID, 1); got != (storedLine{cost: 2114, cause: "restore", version: 3}) {
		t.Errorf("restored line = %+v, want 2114 by a restore at version 3", got)
	}
	for i, cost := range []int64{3172, 2114} {
		id := sales[i+1].ID
		if got := saleLine(t, d, id, 1); got != (storedLine{cost: cost, cause: "recost", version: 3}) {
			t.Errorf("sale %d line = %+v, want %d by a recost at version 3", id, got, cost)
		}
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none: all 7 are sold again", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.restore", resource: "sales", resourceID: sales[0].ID, version: 3}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "cost.recosted", resource: "sales", resourceID: sales[1].ID, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: sales[2].ID, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: sales[1].ID, version: 3},
		{name: "cost.recosted", resource: "sales", resourceID: sales[2].ID, version: 3},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v: none for the restored sale", got, wantEffects)
	}
}

func TestSaleRestoreCostsTheLineAtItsPlaceNotByItsStoredCost(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)
	if _, err := s.Void(t.Context(), actor, sales[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	// With the second purchase at 12.00 and the first sale out, the other
	// two cost 3343 and 2229 of the 7800 in stock.
	if _, err := p.Edit(t.Context(), actor, p2, edit(1, buy(1, 4, "12.00"))); err != nil {
		t.Fatal(err)
	}
	if got := saleLine(t, d, sales[2].ID, 1); got != (storedLine{cost: 2229, cause: "recost", version: 3}) {
		t.Fatalf("last sale line = %+v, want 2229 by a recost at version 3", got)
	}

	if _, err := s.Restore(t.Context(), actor, sales[0].ID, 2); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	// The restored 2 of 7 worth 7800 cost 2229, not the stored 2114.
	wants := []storedLine{
		{cost: 2229, cause: "restore", version: 3},
		{cost: 3343, cause: "recost", version: 3},
		{cost: 2228, cause: "recost", version: 4},
	}
	var total int64
	for i, want := range wants {
		got := saleLine(t, d, sales[i].ID, 1)
		if got != want {
			t.Errorf("sale %d line = %+v, want %+v", sales[i].ID, got, want)
		}
		total += got.cost
	}
	if total != 7800 {
		t.Errorf("costs total %d, want 7800", total)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none", got)
	}
}

func TestSaleRestoreRefusesWhatLeavesALaterSaleShortAndNamesItsDate(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	if _, err := s.Void(t.Context(), actor, sales[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	// The 2 left are sold, so the first sale cannot come back.
	later := mustSell(t, s, sell(1, 2, "15.00"))
	before, stored := saleEditWrites(t, d), mustLoadSale(t, d, sales[0].ID)

	_, restoreErr := s.Restore(t.Context(), actor, sales[0].ID, 2)
	_, previewErr := s.PreviewRestore(t.Context(), sales[0].ID, 2)
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		if se.ItemID != 1 || !se.At.Equal(later.CreatedAt) || se.Stock != -2 ||
			se.DocumentKind != kindSale || se.DocumentID != later.ID || se.LineNo != 1 {
			t.Errorf("%s shortfall = %+v, want item 1 at %v by sale %d line 1, stock -2", name, *se, later.CreatedAt, later.ID)
		}
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoadSale(t, d, sales[0].ID); !reflect.DeepEqual(got, stored) {
		t.Errorf("sale = %+v, want %+v as it was", got, stored)
	}
}

func TestSaleRestoreRefusesAMissingStaleOrLiveSale(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the sale to restore
		// and the version to send.
		setup   func(t *testing.T, p *Purchases, s *Sales) (int64, int64)
		wantErr error
	}{
		{
			name:    "not found",
			setup:   func(t *testing.T, p *Purchases, s *Sales) (int64, int64) { return 99, 1 },
			wantErr: ErrNoSale,
		},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, p *Purchases, s *Sales) (int64, int64) {
				mustBuy(t, p, buy(1, 9, "1"))
				sale := mustSell(t, s, sell(1, 3, "1"))
				if _, err := s.Void(t.Context(), actor, sale.ID, 1); err != nil {
					t.Fatal(err)
				}
				return sale.ID, 1
			},
			wantErr: ErrStale,
		},
		{
			name: "not voided",
			setup: func(t *testing.T, p *Purchases, s *Sales) (int64, int64) {
				mustBuy(t, p, buy(1, 9, "1"))
				return mustSell(t, s, sell(1, 3, "1")).ID, 1
			},
			wantErr: ErrSaleNotVoided,
		},
		{
			name: "restored already",
			setup: func(t *testing.T, p *Purchases, s *Sales) (int64, int64) {
				mustBuy(t, p, buy(1, 9, "1"))
				sale := mustSell(t, s, sell(1, 3, "1"))
				if _, err := s.Void(t.Context(), actor, sale.ID, 1); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Restore(t.Context(), actor, sale.ID, 2); err != nil {
					t.Fatal(err)
				}
				return sale.ID, 3
			},
			wantErr: ErrSaleNotVoided,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p, s := openStore(t)
			id, version := tt.setup(t, p, s)
			before := saleEditWrites(t, d)

			_, restoreErr := s.Restore(t.Context(), actor, id, version)
			_, previewErr := s.PreviewRestore(t.Context(), id, version)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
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

func TestSaleRestoreRefusesEveryLineToRestoreOfAnArchivedItem(t *testing.T) {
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
			d, p, s := openStore(t)
			mustBuy(t, p, buy(1, 10, "1"), buy(2, 10, "1"), buy(3, 10, "1"))
			sale := mustSell(t, s, sell(1, 3, "1"), sell(2, 2, "1"), sell(3, 1, "1"))
			version := int64(1)
			if tt.isBRemoved {
				if _, err := s.Edit(t.Context(), actor, sale.ID, editSale(1, sell(1, 3, "1"), sell(3, 1, "1"))); err != nil {
					t.Fatal(err)
				}
				version = 2
			}
			if _, err := s.Void(t.Context(), actor, sale.ID, version); err != nil {
				t.Fatal(err)
			}
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, stored := saleEditWrites(t, d), mustLoadSale(t, d, sale.ID)

			_, restoreErr := s.Restore(t.Context(), actor, sale.ID, version+1)
			_, previewErr := s.PreviewRestore(t.Context(), sale.ID, version+1)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
				if got := refusals(err); !slices.Equal(got, tt.want) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.want)
				}
				if !errors.Is(err, ErrArchived) || len(LineErrors(err)) != len(tt.want) {
					t.Errorf("%s = %v, want %d line refusals matching ErrArchived", name, err, len(tt.want))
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

func TestSaleRestoreLeavesALineAnEditRemovedRemoved(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 10, "1"), buy(2, 10, "1"))
	sale := mustSell(t, s, sell(1, 3, "1"), sell(2, 2, "1"))
	if _, err := s.Edit(t.Context(), actor, sale.ID, editSale(1, sell(1, 3, "1"))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Void(t.Context(), actor, sale.ID, 2); err != nil {
		t.Fatal(err)
	}

	got, err := s.Restore(t.Context(), actor, sale.ID, 3)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if got.Version != 4 || len(got.Lines) != 2 {
		t.Fatalf("sale = %+v, want version 4 with two lines", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 4 {
		t.Errorf("line 1 = %+v, want live again by a restore at version 4", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 2 = %+v, want still removed by the edit at version 2", l)
	}
	for itemID, want := range map[int64]costing.Stock{1: {Quantity: 7, Value: 700}, 2: {Quantity: 10, Value: 1000}} {
		if got := stockOf(t, d, itemID); got != want {
			t.Errorf("stock of item %d = %+v, want %+v", itemID, got, want)
		}
	}
}

func TestSaleVoidAfterARestoreWorks(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 9, "1"))
	sale := mustSell(t, s, sell(1, 3, "1"))
	if _, err := s.Void(t.Context(), actor, sale.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(t.Context(), actor, sale.ID, 2); err != nil {
		t.Fatal(err)
	}

	got, err := s.Void(t.Context(), actor, sale.ID, 3)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.VoidedAt.IsZero() || got.Version != 4 || got.Lines[0].Cause != "void" || got.Lines[0].RemovedAt.IsZero() {
		t.Errorf("sale = %+v, want voided again at version 4", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 9, Value: 900}) {
		t.Errorf("stock = %+v, want 9 worth 900", got)
	}
}

func TestSaleRestoreWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	if _, err := s.Void(t.Context(), actor, sales[0].ID, 1); err != nil {
		t.Fatal(err)
	}
	before, sale := saleEditWrites(t, d), mustLoadSale(t, d, sales[0].ID)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := s.Restore(t.Context(), actor, sales[0].ID, 2)
	if err == nil {
		t.Fatal("the restore was stored although its audit row could not be written")
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, sales and stock included", got, before)
	}
	if got := mustLoadSale(t, d, sales[0].ID); !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v, want %+v as it was", got, sale)
	}
	for i, want := range []int64{2114, 3171, 2115} {
		if got := saleLine(t, d, sales[i].ID, 1).cost; got != want {
			t.Errorf("sale %d cost = %d, want %d as before", sales[i].ID, got, want)
		}
	}
}

func TestSaleRestoreRestoresTheRefundsItsVoidVoided(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	if _, err := s.Void(t.Context(), actor, rs.second, 4); err != nil {
		t.Fatal(err)
	}
	before := refundEditWrites(t, d)

	// The second sale's 3 of Q 5 and V 5286 cost 3172 again and leave Q 2
	// and V 2114; the refund's 2 come back at 3172 x 2 / 3 = 2114.67, so
	// 2115: Q 4 and V 4229; the third sale's 2 cost 2115 again and leave Q 2
	// and V 2114, as before the void.
	pv, err := s.PreviewRestore(t.Context(), rs.second, 5)
	if err != nil {
		t.Fatalf("PreviewRestore = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: rs.third, At: time.UnixMilli(rs.at), Old: 2114, New: 2115}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if !slices.Equal(pv.Refunds, []int64{rs.live.ID}) {
		t.Errorf("preview refunds = %v, want [%d]: not the one voided on its own", pv.Refunds, rs.live.ID)
	}
	if len(pv.Items) != 1 || pv.Items[0].After != (costing.Stock{Quantity: 2, Value: 2114}) {
		t.Errorf("preview items = %+v, want item 1 left with 2 worth 2114", pv.Items)
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	got, err := s.Restore(t.Context(), actor, rs.second, 5)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if !got.VoidedAt.IsZero() || got.Version != 6 || len(got.Lines) != 1 {
		t.Fatalf("sale = %+v, want it live at version 6 with one line", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 6 || l.Refunded != 2 {
		t.Errorf("line = %+v, want it live by a restore at version 6, still 2 refunded", l)
	}
	if l := saleLine(t, d, rs.second, 1); l != (storedLine{cost: 3172, cause: "restore", version: 6}) {
		t.Errorf("sale line = %+v, want 3172 by a restore at version 6", l)
	}
	refund := mustLoadRefund(t, d, rs.live.ID)
	if !refund.VoidedAt.IsZero() || refund.Version != 3 || !refund.CreatedAt.Equal(rs.live.CreatedAt) || refund.Total != 3000 {
		t.Errorf("refund = %+v, want it live at version 3 with its date and its 2 units", refund)
	}
	if l := refundLineRow(t, d, rs.live.ID, 1); l != (storedRefundLine{quantity: 2, cause: "restore", version: 3}) {
		t.Errorf("refund line = %+v, want 2 live by a restore at version 3", l)
	}
	if got := mustLoadRefund(t, d, rs.own.ID); !reflect.DeepEqual(got, rs.own) {
		t.Errorf("refund voided on its own = %+v, want %+v, still voided", got, rs.own)
	}
	if l := saleLine(t, d, rs.third, 1); l != (storedLine{cost: 2115, cause: "recost", version: 4}) {
		t.Errorf("third sale's line = %+v, want 2115 by a recost at version 4", l)
	}
	if got := stockOf(t, d, 1); got != pv.Items[0].After {
		t.Errorf("stock = %+v, want %+v as previewed", got, pv.Items[0].After)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.restore", resource: "sales", resourceID: rs.second, version: 6}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "refund.restored", resource: "refunds", resourceID: rs.live.ID, version: 3},
		{name: "cost.recosted", resource: "sales", resourceID: rs.third, version: 4},
	}
	if got := actionEffects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects of the restore = %+v, want %+v", got, wantEffects)
	}
}

func TestSaleRestoreRefusesWhatRunsShortOnTheNetOfItsRefunds(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	if _, err := s.Void(t.Context(), actor, rs.second, 4); err != nil {
		t.Fatal(err)
	}
	// After the void Q is 3 when a later sale takes all 3. The restore takes
	// the second sale's 3 and brings back the refund's 2: Q 5, 2, 4, then 2
	// after the third sale and -1 after the later one.
	xAt := rs.at + 1000
	x := soldAt(t, d, xAt, soldLine{itemID: 1, quantity: 3, cost: 3172})
	before, saleBefore, refundBefore := refundEditWrites(t, d), mustLoadSale(t, d, rs.second), mustLoadRefund(t, d, rs.live.ID)

	_, restoreErr := s.Restore(t.Context(), actor, rs.second, 5)
	_, previewErr := s.PreviewRestore(t.Context(), rs.second, 5)
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		if se.ItemID != 1 || !se.At.Equal(time.UnixMilli(xAt)) || se.Stock != -1 ||
			se.DocumentKind != kindSale || se.DocumentID != x || se.LineNo != 1 {
			t.Errorf("%s shortfall = %+v, want item 1 at %v by sale %d line 1, stock -1", name, *se, time.UnixMilli(xAt), x)
		}
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoadSale(t, d, rs.second); !reflect.DeepEqual(got, saleBefore) {
		t.Errorf("sale = %+v, want %+v as it was", got, saleBefore)
	}
	if got := mustLoadRefund(t, d, rs.live.ID); !reflect.DeepEqual(got, refundBefore) {
		t.Errorf("refund = %+v, want %+v as it was", got, refundBefore)
	}
}

func TestSaleVoidAndRestoreAgainTakeTheRefundAlong(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	if _, err := s.Void(t.Context(), actor, rs.second, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(t.Context(), actor, rs.second, 5); err != nil {
		t.Fatal(err)
	}

	// Each void and restore moves the third sale between 2114 and 2115, as
	// the first ones did, and records its own effect on the refund.
	steps := []struct {
		name       string
		do         func(id, version int64) (Sale, error)
		version    int64
		wantLine   storedRefundLine
		wantCost   int64
		wantEffect string
	}{
		{
			name:       "void",
			do:         func(id, version int64) (Sale, error) { return s.Void(t.Context(), actor, id, version) },
			version:    6,
			wantLine:   storedRefundLine{quantity: 2, cause: "void", version: 4, isRemoved: true},
			wantCost:   2114,
			wantEffect: "refund.voided",
		},
		{
			name:       "restore",
			do:         func(id, version int64) (Sale, error) { return s.Restore(t.Context(), actor, id, version) },
			version:    7,
			wantLine:   storedRefundLine{quantity: 2, cause: "restore", version: 5},
			wantCost:   2115,
			wantEffect: "refund.restored",
		},
	}
	for i, step := range steps {
		if _, err := step.do(rs.second, step.version); err != nil {
			t.Fatalf("%s = %v", step.name, err)
		}
		if l := refundLineRow(t, d, rs.live.ID, 1); l != step.wantLine {
			t.Errorf("after the %s, refund line = %+v, want %+v", step.name, l, step.wantLine)
		}
		recost := int64(5 + i)
		if l := saleLine(t, d, rs.third, 1); l != (storedLine{cost: step.wantCost, cause: "recost", version: recost}) {
			t.Errorf("after the %s, third sale's line = %+v, want %d at version %d", step.name, l, step.wantCost, recost)
		}
		wantEffects := []effect{
			{name: step.wantEffect, resource: "refunds", resourceID: rs.live.ID, version: step.wantLine.version},
			{name: "cost.recosted", resource: "sales", resourceID: rs.third, version: recost},
		}
		if got := actionEffects(t, d); !slices.Equal(got, wantEffects) {
			t.Errorf("effects of the %s = %+v, want %+v", step.name, got, wantEffects)
		}
	}
	if got := mustLoadRefund(t, d, rs.own.ID); !reflect.DeepEqual(got, rs.own) {
		t.Errorf("refund voided on its own = %+v, want %+v, still voided", got, rs.own)
	}
}

func TestSaleRefundsVoidedWithSaleNamesOnlyWhatItsVoidVoided(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	r := NewRefunds(d)

	got, err := s.RefundsVoidedWithSale(t.Context(), rs.second)
	if err != nil || len(got) != 0 {
		t.Fatalf("RefundsVoidedWithSale of a live sale = %v, %v, want none", got, err)
	}

	if _, err := s.Void(t.Context(), actor, rs.second, 4); err != nil {
		t.Fatal(err)
	}
	// Both voids carry the same time, as two voids inside one millisecond do.
	if _, err := d.ExecContext(t.Context(), "UPDATE refunds SET version = version + 1, voided_at = (SELECT voided_at FROM refunds WHERE id = ?) WHERE id = ?", rs.live.ID, rs.own.ID); err != nil {
		t.Fatal(err)
	}
	if a, b := mustLoadRefund(t, d, rs.own.ID), mustLoadRefund(t, d, rs.live.ID); !a.VoidedAt.Equal(b.VoidedAt) {
		t.Fatalf("voided at %v and %v, want them equal", a.VoidedAt, b.VoidedAt)
	}
	got, err = s.RefundsVoidedWithSale(t.Context(), rs.second)
	if err != nil || !slices.Equal(got, []int64{rs.live.ID}) {
		t.Errorf("RefundsVoidedWithSale = %v, %v, want [%d]: not the one voided on its own", got, err, rs.live.ID)
	}

	// After a restore the sale is live, and the second void, which finds the
	// refund already voided on its own, voided no refund.
	if _, err := s.Restore(t.Context(), actor, rs.second, 5); err != nil {
		t.Fatal(err)
	}
	got, err = s.RefundsVoidedWithSale(t.Context(), rs.second)
	if err != nil || len(got) != 0 {
		t.Errorf("RefundsVoidedWithSale after a restore = %v, %v, want none", got, err)
	}
	if _, err := r.Void(t.Context(), actor, rs.live.ID, mustLoadRefund(t, d, rs.live.ID).Version); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Void(t.Context(), actor, rs.second, mustLoadSale(t, d, rs.second).Version); err != nil {
		t.Fatal(err)
	}
	got, err = s.RefundsVoidedWithSale(t.Context(), rs.second)
	if err != nil || len(got) != 0 {
		t.Errorf("RefundsVoidedWithSale after a second void = %v, %v, want none: the first void's refund is not the second's", got, err)
	}
}

func TestSaleRefundsVoidedWithSaleLeavesOutARefundVoidedOnItsOwnAfterARestore(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	r := NewRefunds(d)

	if _, err := s.Void(t.Context(), actor, rs.second, 4); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RefundsVoidedWithSale(t.Context(), rs.second); err != nil || !slices.Equal(got, []int64{rs.live.ID}) {
		t.Fatalf("RefundsVoidedWithSale after the void = %v, %v, want [%d]", got, err, rs.live.ID)
	}
	if _, err := s.Restore(t.Context(), actor, rs.second, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Void(t.Context(), actor, rs.live.ID, mustLoadRefund(t, d, rs.live.ID).Version); err != nil {
		t.Fatal(err)
	}
	got, err := s.RefundsVoidedWithSale(t.Context(), rs.second)
	if err != nil || len(got) != 0 {
		t.Errorf("RefundsVoidedWithSale of a live sale whose refund was voided on its own = %v, %v, want none", got, err)
	}

	// The sale's second void takes only the refund made since; the one voided
	// on its own stays its own.
	fresh := mustRefund(t, r, rs.second, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if _, err := s.Void(t.Context(), actor, rs.second, mustLoadSale(t, d, rs.second).Version); err != nil {
		t.Fatal(err)
	}
	got, err = s.RefundsVoidedWithSale(t.Context(), rs.second)
	if err != nil || !slices.Equal(got, []int64{fresh.ID}) {
		t.Errorf("RefundsVoidedWithSale after the second void = %v, %v, want [%d]", got, err, fresh.ID)
	}
}
