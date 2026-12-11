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

// voidedSaleRows are the sale's rows as stored now: whether the header is
// voided, and for each line its cost, cause and version, and whether it is
// removed.
func voidedSaleRows(t *testing.T, d *db.DB, saleID int64) (bool, []storedLine, []bool) {
	t.Helper()
	var isVoided bool
	err := d.QueryRowContext(t.Context(), "SELECT voided_at IS NOT NULL FROM sales WHERE id = ?", saleID).Scan(&isVoided)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.QueryContext(t.Context(), "SELECT line_cost, coalesce(cause, ''), version, removed_at IS NOT NULL FROM sale_lines WHERE sale_id = ? ORDER BY line_no", saleID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	lines, removed := []storedLine{}, []bool{}
	for rows.Next() {
		var l storedLine
		var isRemoved bool
		if err := rows.Scan(&l.cost, &l.cause, &l.version, &isRemoved); err != nil {
			t.Fatal(err)
		}
		lines, removed = append(lines, l), append(removed, isRemoved)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return isVoided, lines, removed
}

// refundedSale is the refunds' worked example with two refunds of its second
// sale, made now, after it and before the third sale.
type refundedSale struct {
	second, third, at int64
	// own is a refund of 1 unit, voided on its own; live is a live refund of
	// 2 units.
	own, live Refund
}

// refundSecondSale stores the refunds' worked example and the two refunds of
// refundedSale. The refund of 1 brings it back at 3172 / 3 = 1057.33, so
// 1057, and the third sale's 2 of Q 3 and V 3171 cost 2114 as stored; its
// void leaves them so. The refund of 2 brings them back at 3172 x 2 / 3 =
// 2114.67, so 2115: Q 4 and V 4229, and the third sale costs 2 x 4229 / 4 =
// 2114.5, so 2115, by a recost at version 2, leaving Q 2 and V 2114. The
// second sale is at version 4: one for each refund and one for the void.
func refundSecondSale(t *testing.T, d *db.DB) refundedSale {
	t.Helper()
	r := NewRefunds(d)
	second, third, at := refundWorkedExample(t, d)
	own := mustRefundNow(t, d, second, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if _, err := r.Void(t.Context(), actor, own.ID, 1); err != nil {
		t.Fatal(err)
	}
	live := mustRefundNow(t, d, second, NewRefundLine{SaleLineNo: 1, Quantity: 2})
	if l := saleLine(t, d, third, 1); l != (storedLine{cost: 2115, cause: "recost", version: 2}) {
		t.Fatalf("third sale's line = %+v, want 2115 by a recost at version 2", l)
	}
	return refundedSale{second: second, third: third, at: at, own: mustLoadRefund(t, d, own.ID), live: live}
}

// actionEffects are the effects of the latest action, in the order recorded.
func actionEffects(t *testing.T, d *db.DB) []effect {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT effect, resource, resource_id, version FROM system_audit WHERE action_id = (SELECT max(id) FROM action_audit) ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []effect{}
	for rows.Next() {
		var e effect
		if err := rows.Scan(&e.name, &e.resource, &e.resourceID, &e.version); err != nil {
			t.Fatal(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSaleVoidPutsTheGoodsBackAtTheSalesDateAndRecostsTheLaterSales(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)

	got, err := s.Void(t.Context(), actor, sales[0].ID, 1)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.VoidedAt.IsZero() || got.Version != 2 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
		t.Fatalf("sale = %+v, want voided at version 2 by the actor, with one line", got)
	}
	if l := got.Lines[0]; l.RemovedAt.IsZero() || l.Cause != "void" || l.Version != 2 {
		t.Errorf("line = %+v, want it removed by a void at version 2", l)
	}
	if stored := mustLoadSale(t, d, sales[0].ID); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored sale = %+v, want %+v as returned", stored, got)
	}
	isVoided, lines, removed := voidedSaleRows(t, d, sales[0].ID)
	if !isVoided || !slices.Equal(lines, []storedLine{{cost: 2114, cause: "void", version: 2}}) || !slices.Equal(removed, []bool{true}) {
		t.Errorf("voided = %t, lines = %+v, removed = %v; want a voided header and its line removed by a void at version 2 with its cost 2114", isVoided, lines, removed)
	}
	if got := keptCosts(t, d, sales[0].ID); !slices.Equal(got, []int64{2114}) {
		t.Errorf("kept costs = %v, want the line of version 1 at 2114", got)
	}

	// The goods of the first sale go back, so the 7 worth 7400 make the
	// second sale's 3 cost 3171 and leave 4 worth 4229, which make the
	// third's 2 cost 2115 and leave 2 worth 2114.
	for i, want := range []int64{3171, 2115} {
		id := sales[i+1].ID
		if got := saleLine(t, d, id, 1); got != (storedLine{cost: want, cause: "recost", version: 2}) {
			t.Errorf("sale %d line = %+v, want %d by a recost at version 2", id, got, want)
		}
	}
	for i, want := range []int64{3172, 2114} {
		if got := keptCosts(t, d, sales[i+1].ID); !slices.Equal(got, []int64{want}) {
			t.Errorf("sale %d kept costs = %v, want %d at version 1", sales[i+1].ID, got, want)
		}
	}
	wantEffects := []effect{
		{name: "cost.recosted", resource: "sales", resourceID: sales[1].ID, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: sales[2].ID, version: 2},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v: none for the voided sale", got, wantEffects)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 2114}) {
		t.Errorf("stock = %+v, want 2 worth 2114", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.void", resource: "sales", resourceID: sales[0].ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	var voids int
	err = d.QueryRowContext(t.Context(), "SELECT count(*) FROM action_audit WHERE action = 'sale.void'").Scan(&voids)
	if err != nil || voids != 1 {
		t.Errorf("sale.void actions = %d, %v; want 1", voids, err)
	}
}

func TestSaleVoidOfTheLastSaleRecostsNothing(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)

	if _, err := s.Void(t.Context(), actor, sales[2].ID, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}
	// The first two sales leave 2 worth 2114, which is what the third took.
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 2114}) {
		t.Errorf("stock = %+v, want 2 worth 2114", got)
	}
	for i, want := range []int64{2114, 3172} {
		if got := saleLine(t, d, sales[i].ID, 1); got != (storedLine{cost: want, version: 1}) {
			t.Errorf("sale %d line = %+v, want %d at version 1: not re-costed", sales[i].ID, got, want)
		}
	}
	if got := effects(t, d); len(got) != 0 {
		t.Errorf("effects = %+v, want none", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.void", resource: "sales", resourceID: sales[2].ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
}

func TestSaleVoidOfASaleOfTwoItemsRecostsALaterSaleOfBothOnce(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 3, "10.00"), buy(2, 3, "10.00"))
	mustBuy(t, p, buy(1, 4, "11.00"), buy(2, 4, "11.00"))
	first := mustSell(t, s, sell(1, 2, "15.00"), sell(2, 2, "15.00"))
	second := mustSell(t, s, sell(1, 3, "15.00"), sell(2, 3, "15.00"))

	if _, err := s.Void(t.Context(), actor, first.ID, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}
	// Each item goes as in the worked example: the second sale's 3 cost 3172
	// before and 3171 now.
	for lineNo := 1; lineNo <= 2; lineNo++ {
		if got := saleLine(t, d, second.ID, lineNo); got != (storedLine{cost: 3171, cause: "recost", version: 2}) {
			t.Errorf("line %d = %+v, want 3171 by a recost at version 2", lineNo, got)
		}
	}
	if n := count(t, d, "sale_lines_history"); n != 4 {
		t.Errorf("%d line rows kept, want 4: the voided sale's two and the later sale's two, once each", n)
	}
	wantEffects := []effect{{name: "cost.recosted", resource: "sales", resourceID: second.ID, version: 2}}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
	for itemID := int64(1); itemID <= 2; itemID++ {
		if got := stockOf(t, d, itemID); got != (costing.Stock{Quantity: 4, Value: 4229}) {
			t.Errorf("stock of item %d = %+v, want 4 worth 4229", itemID, got)
		}
	}
}

func TestSaleVoidRefusesWhatPutsAnItemOverALimit(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	// The sale takes 1 of the most an item may hold, and a later purchase
	// of 1 brings it back to the most; the sale's goods back as well would
	// pass it.
	boughtAt(t, d, 1, 1, costing.MaxQuantity, 1)
	sale := soldAt(t, d, 2, soldLine{itemID: 1, quantity: 1, cost: 1})
	later := boughtAt(t, d, 3, 1, 1, 1)
	stock(t, d, 1, costing.Stock{Quantity: costing.MaxQuantity, Value: costing.MaxQuantity})
	before, stored := saleEditWrites(t, d), mustLoadSale(t, d, sale)

	_, voidErr := s.Void(t.Context(), actor, sale, 1)
	_, previewErr := s.PreviewVoid(t.Context(), sale, 1)
	for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
		le, ok := errors.AsType[*TimelineLimitError](err)
		if !ok || !errors.Is(err, ErrStockLimit) {
			t.Fatalf("%s = %v, want a *TimelineLimitError", name, err)
		}
		if le.ItemID != 1 || le.Limit != LimitQuantity || le.DocumentKind != kindPurchase || le.DocumentID != later || le.LineNo != 1 {
			t.Errorf("%s limit error = %+v, want item 1, %s, at the later purchase", name, le, LimitQuantity)
		}
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoadSale(t, d, sale); !reflect.DeepEqual(got, stored) {
		t.Errorf("sale = %+v, want %+v as it was", got, stored)
	}
}

func TestSaleVoidRefusesAMissingStaleOrVoidedSale(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the sale to void and
		// the version to send.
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
				if _, err := s.Edit(t.Context(), actor, sale.ID, editSale(1, sell(1, 4, "1"))); err != nil {
					t.Fatal(err)
				}
				return sale.ID, 1
			},
			wantErr: ErrStale,
		},
		{
			name: "voided already",
			setup: func(t *testing.T, p *Purchases, s *Sales) (int64, int64) {
				mustBuy(t, p, buy(1, 9, "1"))
				sale := mustSell(t, s, sell(1, 3, "1"))
				if _, err := s.Void(t.Context(), actor, sale.ID, 1); err != nil {
					t.Fatal(err)
				}
				return sale.ID, 2
			},
			wantErr: ErrSaleVoided,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p, s := openStore(t)
			id, version := tt.setup(t, p, s)
			before := saleEditWrites(t, d)

			_, voidErr := s.Void(t.Context(), actor, id, version)
			_, previewErr := s.PreviewVoid(t.Context(), id, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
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

func TestSaleVoidRefusesEveryLiveLineOfAnArchivedItem(t *testing.T) {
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
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, stored := saleEditWrites(t, d), mustLoadSale(t, d, sale.ID)

			_, voidErr := s.Void(t.Context(), actor, sale.ID, version)
			_, previewErr := s.PreviewVoid(t.Context(), sale.ID, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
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

func TestSaleVoidVoidsItsLiveRefundsInTheSameReplay(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	r := NewRefunds(d)

	got, err := s.Void(t.Context(), actor, rs.second, 4)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.VoidedAt.IsZero() || got.Version != 5 || len(got.Lines) != 1 {
		t.Fatalf("sale = %+v, want it voided at version 5 with one line", got)
	}
	if l := got.Lines[0]; l.RemovedAt.IsZero() || l.Cause != "void" || l.Version != 5 || l.Refunded != 2 {
		t.Errorf("line = %+v, want it removed by a void at version 5, keeping 2 refunded", l)
	}
	if l := saleLine(t, d, rs.second, 1); l != (storedLine{cost: 3172, cause: "void", version: 5}) {
		t.Errorf("sale line = %+v, want its cost 3172 kept, removed by a void at version 5", l)
	}

	refund, err := r.Get(t.Context(), rs.live.ID)
	if err != nil {
		t.Fatalf("Get = %v", err)
	}
	if refund.VoidedAt.IsZero() || refund.Version != 2 || !refund.CreatedAt.Equal(rs.live.CreatedAt) || len(refund.Lines) != 1 {
		t.Fatalf("refund = %+v, want it voided at version 2 with its date and its line", refund)
	}
	l := refund.Lines[0]
	if l.RemovedAt.IsZero() {
		t.Errorf("refund line is live, want it removed")
	}
	l.RemovedAt = time.Time{}
	if want := (RefundLine{LineNo: 1, SaleLineNo: 1, ItemID: 1, Quantity: 2, UnitPrice: 1500, LineTotal: 3000, Version: 2}); l != want {
		t.Errorf("refund line = %+v, want %+v as held", l, want)
	}
	if l := refundLineRow(t, d, rs.live.ID, 1); l != (storedRefundLine{quantity: 2, cause: "void", version: 2, isRemoved: true}) {
		t.Errorf("refund line row = %+v, want 2 removed by a void at version 2", l)
	}
	if got := mustLoadRefund(t, d, rs.own.ID); !reflect.DeepEqual(got, rs.own) {
		t.Errorf("refund voided on its own = %+v, want %+v as it was", got, rs.own)
	}

	// Without the second sale and the live refund, the first sale leaves Q 5
	// and V 5286, and the third sale's 2 cost 2 x 5286 / 5 = 2114.4, so 2114,
	// leaving Q 3 and V 3172.
	if l := saleLine(t, d, rs.third, 1); l != (storedLine{cost: 2114, cause: "recost", version: 3}) {
		t.Errorf("third sale's line = %+v, want 2114 by a recost at version 3", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3172}) {
		t.Errorf("stock = %+v, want 3 worth 3172", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "sale.void", resource: "sales", resourceID: rs.second, version: 5}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "refund.voided", resource: "refunds", resourceID: rs.live.ID, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: rs.third, version: 3},
	}
	if got := actionEffects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects of the void = %+v, want %+v", got, wantEffects)
	}
}

func TestSaleVoidChecksStockOnTheNetOfItsRefunds(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	r := NewRefunds(d)
	// A sale after the third takes the last 2, Q 2 and V 2114, at 2114. The
	// live refund's void alone would leave the third sale's 2 and this sale's
	// 2 to come from Q 2.
	xAt := rs.at + 1000
	x := soldAt(t, d, xAt, soldLine{itemID: 1, quantity: 2, cost: 2114})
	_, err := r.PreviewVoid(t.Context(), rs.live.ID, 1)
	if se, ok := errors.AsType[*ShortfallError](err); !ok || se.DocumentID != x || !se.At.Equal(time.UnixMilli(xAt)) || se.Stock != -2 {
		t.Fatalf("refund PreviewVoid = %v, want sale %d run short to -2", err, x)
	}

	// The sale's void takes out its 3 and the refund's 2 together: the first
	// sale leaves Q 5 and V 5286, the third sale's 2 cost 2114 and leave Q 3
	// and V 3172, and this sale's 2 cost 3172 x 2 / 3 = 2114.67, so 2115,
	// leaving Q 1 and V 1057.
	if _, err := s.Void(t.Context(), actor, rs.second, 4); err != nil {
		t.Fatalf("Void = %v", err)
	}
	if l := saleLine(t, d, x, 1); l != (storedLine{cost: 2115, cause: "recost", version: 2}) {
		t.Errorf("later sale's line = %+v, want 2115 by a recost at version 2", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 1, Value: 1057}) {
		t.Errorf("stock = %+v, want 1 worth 1057", got)
	}
}

func TestSaleVoidWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	before, sale := saleEditWrites(t, d), mustLoadSale(t, d, sales[0].ID)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := s.Void(t.Context(), actor, sales[0].ID, 1)
	if err == nil {
		t.Fatal("the void was stored although its audit row could not be written")
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, sales and stock included", got, before)
	}
	if got := mustLoadSale(t, d, sales[0].ID); !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v, want %+v as it was", got, sale)
	}
	for i, want := range []int64{2114, 3172, 2114} {
		if got := saleLine(t, d, sales[i].ID, 1); got != (storedLine{cost: want, version: 1}) {
			t.Errorf("sale %d line = %+v, want %d at version 1", sales[i].ID, got, want)
		}
	}
}

func TestSaleVoidWithARefundWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	before, saleBefore := refundEditWrites(t, d), mustLoadSale(t, d, rs.second)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	if _, err := s.Void(t.Context(), actor, rs.second, 4); err == nil {
		t.Fatal("the void was stored although its audit row could not be written")
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, refunds, sales and stock included", got, before)
	}
	if got := mustLoadSale(t, d, rs.second); !reflect.DeepEqual(got, saleBefore) {
		t.Errorf("sale = %+v, want %+v as it was", got, saleBefore)
	}
	for _, want := range []Refund{rs.own, rs.live} {
		if got := mustLoadRefund(t, d, want.ID); !reflect.DeepEqual(got, want) {
			t.Errorf("refund = %+v, want %+v as it was", got, want)
		}
	}
	if l := saleLine(t, d, rs.third, 1); l != (storedLine{cost: 2115, cause: "recost", version: 2}) {
		t.Errorf("third sale's line = %+v, want 2115 at version 2 as it was", l)
	}
}

func TestSalePreviewVoidShowsWhatVoidRecostsAndWritesNothing(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	before, sale := saleEditWrites(t, d), mustLoadSale(t, d, sales[0].ID)

	got, err := s.PreviewVoid(t.Context(), sales[0].ID, 1)
	if err != nil {
		t.Fatalf("PreviewVoid = %v", err)
	}
	// All 7 are sold now; with the first sale's 2 back, the later sales take
	// 5 of the 7, and 2 worth 2114 are left.
	want := Preview{
		Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{},
		Sales: []PreviewSale{
			{SaleID: sales[1].ID, At: sales[1].CreatedAt, Old: 3172, New: 3171},
			{SaleID: sales[2].ID, At: sales[2].CreatedAt, Old: 2114, New: 2115},
		},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{}, After: costing.Stock{Quantity: 2, Value: 2114},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("preview = %+v, want %+v", got, want)
	}
	if got := saleEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoadSale(t, d, sales[0].ID); !reflect.DeepEqual(got, sale) {
		t.Errorf("sale = %+v after a preview, want %+v", got, sale)
	}

	if _, err := s.Void(t.Context(), actor, sales[0].ID, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}
	for _, ps := range want.Sales {
		if got := saleLine(t, d, ps.SaleID, 1).cost; got != ps.New {
			t.Errorf("sale %d cost = %d, want the preview's %d", ps.SaleID, got, ps.New)
		}
	}
	if got := stockOf(t, d, 1); got != want.Items[0].After {
		t.Errorf("stock = %+v, want the preview's %+v", got, want.Items[0].After)
	}
}

func TestSalePreviewVoidNamesTheRefundsItVoids(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	before := refundEditWrites(t, d)

	// As the void works out, the third sale goes from 2115 to 2114 and Q 3
	// and V 3172 are left; the refund voided on its own is not named.
	pv, err := s.PreviewVoid(t.Context(), rs.second, 4)
	if err != nil {
		t.Fatalf("PreviewVoid = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: rs.third, At: time.UnixMilli(rs.at), Old: 2115, New: 2114}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if !slices.Equal(pv.Refunds, []int64{rs.live.ID}) {
		t.Errorf("preview refunds = %v, want [%d]", pv.Refunds, rs.live.ID)
	}
	if len(pv.Items) != 1 || pv.Items[0].After != (costing.Stock{Quantity: 3, Value: 3172}) {
		t.Errorf("preview items = %+v, want item 1 left with 3 worth 3172", pv.Items)
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	if _, err := s.Void(t.Context(), actor, rs.second, 4); err != nil {
		t.Fatalf("Void = %v", err)
	}
	if l := saleLine(t, d, rs.third, 1); l.cost != wantSales[0].New {
		t.Errorf("third sale's line = %+v, want %d as previewed", l, wantSales[0].New)
	}
	if got := stockOf(t, d, 1); got != pv.Items[0].After {
		t.Errorf("stock = %+v, want %+v as previewed", got, pv.Items[0].After)
	}
}
