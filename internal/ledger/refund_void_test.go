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

func TestVoidRefundOfTheWorkedExample(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	second, third, _ := refundWorkedExample(t, d)
	stockBefore := stockOf(t, d, 1)

	// Before the refund the third sale takes the last 2 units, Q 0 and V 0.
	// Refunding 2 of the second sale brings them back at 3172 x 2 / 3 =
	// 2114.67, so 2115: Q 4, V 4229. The third sale costs 2 x 4229 / 4 =
	// 2114.5, so 2115, and leaves Q 2 and V 2114.
	created := mustRefundNow(t, d, second, NewRefundLine{SaleLineNo: 1, Quantity: 2})
	if l := saleLine(t, d, third, 1); l != (storedLine{cost: 2115, cause: "recost", version: 2}) {
		t.Fatalf("third sale's line = %+v, want 2115 by a recost at version 2", l)
	}

	// The void takes the 2 units back out: Q 2 and V 2114 before the third
	// sale, which costs 2 x 2114 / 2 = 2114 again and leaves Q 0 and V 0.
	got, err := r.Void(t.Context(), actor, created.ID, 1)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.Version != 2 || got.VoidedAt.IsZero() || len(got.Lines) != 1 || got.Lines[0].RemovedAt.IsZero() {
		t.Errorf("refund = %+v, want it voided at version 2 with its line removed", got)
	}
	if stored := mustLoadRefund(t, d, created.ID); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored refund = %+v, want %+v as returned", stored, got)
	}
	if l := refundLineRow(t, d, created.ID, 1); l != (storedRefundLine{quantity: 2, cause: "void", version: 2, isRemoved: true}) {
		t.Errorf("refund line = %+v, want 2 removed by a void at version 2", l)
	}
	sale := mustLoadSale(t, d, second)
	if l := sale.Lines[0]; sale.Version != 3 || l.Refunded != 0 || l.Cause != "refund" || l.Version != 3 {
		t.Errorf("sale at version %d, line = %+v; want version 3 and the line refunded 0 by a refund", sale.Version, l)
	}
	if l := saleLine(t, d, second, 1); l.cost != 3172 {
		t.Errorf("second sale's line = %+v, want its cost 3172 kept", l)
	}
	if l := saleLine(t, d, third, 1); l != (storedLine{cost: 2114, cause: "recost", version: 3}) {
		t.Errorf("third sale's line = %+v, want 2114 by a recost at version 3", l)
	}
	if got := stockOf(t, d, 1); got != stockBefore {
		t.Errorf("stock = %+v, want %+v as before the refund", got, stockBefore)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "refund.void", resource: "refunds", resourceID: created.ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "sale.refunded", resource: "sales", resourceID: second, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: third, version: 2},
		{name: "sale.refunded", resource: "sales", resourceID: second, version: 3},
		{name: "cost.recosted", resource: "sales", resourceID: third, version: 3},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
}

func TestVoidRefundKeepsItsLines(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	created := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2}, NewRefundLine{SaleLineNo: 2, Quantity: 1})
	if _, err := r.Void(t.Context(), actor, created.ID, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}

	got, err := r.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("Get = %v", err)
	}
	if len(got.Lines) != 2 || got.VoidedAt.IsZero() {
		t.Fatalf("refund = %+v, want it voided with its 2 lines", got)
	}
	want := []RefundLine{
		{LineNo: 1, SaleLineNo: 1, ItemID: 1, Quantity: 2, UnitPrice: 1500, LineTotal: 3000, Version: 2},
		{LineNo: 2, SaleLineNo: 2, ItemID: 2, Quantity: 1, UnitPrice: 1500, LineTotal: 1500, Version: 2},
	}
	for i, l := range got.Lines {
		if l.RemovedAt.IsZero() {
			t.Errorf("line %d is live, want it removed", l.LineNo)
		}
		l.RemovedAt = time.Time{}
		if l != want[i] {
			t.Errorf("line = %+v, want %+v as held", l, want[i])
		}
	}
	if stored := mustLoadSale(t, d, sale.ID); stored.Lines[0].Refunded != 0 || stored.Lines[1].Refunded != 0 {
		t.Errorf("sale = %+v, want nothing refunded", stored)
	}
}

func TestVoidRefundTellsTheLinesItsVoidRemovedByVersion(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	created := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2}, NewRefundLine{SaleLineNo: 2, Quantity: 1})
	// The edit removes line 2, then the void removes line 1.
	if _, err := r.Edit(t.Context(), actor, created.ID, 1, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}}); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if _, err := r.Void(t.Context(), actor, created.ID, 2); err != nil {
		t.Fatalf("Void = %v", err)
	}
	// Both removals land in the same millisecond.
	if _, err := d.ExecContext(t.Context(), "DROP TRIGGER refund_lines_version_must_rise"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(t.Context(), "UPDATE refund_lines SET removed_at = (SELECT voided_at FROM refunds WHERE id = ?) WHERE refund_id = ?", created.ID, created.ID); err != nil {
		t.Fatal(err)
	}

	got, err := r.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("Get = %v", err)
	}
	if len(got.Lines) != 2 || !got.Lines[0].RemovedAt.Equal(got.Lines[1].RemovedAt) {
		t.Fatalf("lines = %+v, want 2 removed at the same time", got.Lines)
	}
	if got.Version != 3 || got.Lines[0].Version != 3 || got.Lines[1].Version != 2 {
		t.Errorf("refund at version %d, lines at %d and %d, want the void at 3 and line 1 removed by it, line 2 by the edit at 2",
			got.Version, got.Lines[0].Version, got.Lines[1].Version)
	}
}

func TestVoidRefundRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare changes the shop before the void; it returns the version
		// to send.
		prepare      func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64
		id           func(refund Refund) int64
		wantErr      error
		wantRefusals []string
	}{
		{
			name:    "an unknown refund",
			id:      func(refund Refund) int64 { return refund.ID + 100 },
			wantErr: ErrNoRefund,
		},
		{
			name:    "a version that is no longer current",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 { return 2 },
			wantErr: ErrStale,
		},
		{
			name: "a refund voided already",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 {
				if _, err := r.Void(t.Context(), actor, refund.ID, 1); err != nil {
					t.Fatal(err)
				}
				return 2
			},
			wantErr: ErrRefundVoided,
		},
		{
			name: "lines of archived items",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id IN (1, 2)")
				return 1
			},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived -1 A", "archived -1 B"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, r, sale := refundShop(t)
			refund := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2}, NewRefundLine{SaleLineNo: 2, Quantity: 1})
			version := int64(1)
			if tt.prepare != nil {
				version = tt.prepare(t, d, r, refund)
			}
			id := refund.ID
			if tt.id != nil {
				id = tt.id(refund)
			}
			before, saleBefore := refundEditWrites(t, d), mustLoadSale(t, d, sale.ID)

			_, voidErr := r.Void(t.Context(), actor, id, version)
			_, previewErr := r.PreviewVoid(t.Context(), id, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("%s = %v, want %v", name, err, tt.wantErr)
				}
				if got := saleRefusals(err); !slices.Equal(got, tt.wantRefusals) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.wantRefusals)
				}
			}
			if got := refundEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := mustLoadSale(t, d, sale.ID); !reflect.DeepEqual(got, saleBefore) {
				t.Errorf("sale = %+v, want %+v as it was", got, saleBefore)
			}
		})
	}
}

func TestVoidRefundRefusesWhatRunsALaterSaleShort(t *testing.T) {
	t.Parallel()
	// 5 of A bought and 3 sold leave 2; the refund brings 2 back and a sale
	// an hour from now takes all 4, so without the refund it would take 2
	// that are not there.
	d, _, r, sale := refundShop(t)
	refund := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2})
	at := later()
	resold := soldAt(t, d, at, soldLine{itemID: 1, quantity: 4, cost: 4000})
	before := refundEditWrites(t, d)

	_, voidErr := r.Void(t.Context(), actor, refund.ID, 1)
	_, previewErr := r.PreviewVoid(t.Context(), refund.ID, 1)
	for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || se.ItemID != 1 || se.DocumentKind != kindSale || se.DocumentID != resold || !se.At.Equal(time.UnixMilli(at)) {
			t.Errorf("%s = %v, want item 1 run short at the sale %d dated %v", name, err, resold, time.UnixMilli(at))
		}
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
}

func TestVoidRefundWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	refund := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	before, saleBefore := refundEditWrites(t, d), mustLoadSale(t, d, sale.ID)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	if _, err := r.Void(t.Context(), actor, refund.ID, 1); err == nil {
		t.Fatal("the void was stored although its audit row could not be written")
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, sale and stock included", got, before)
	}
	if got := mustLoadRefund(t, d, refund.ID); !reflect.DeepEqual(got, refund) {
		t.Errorf("refund = %+v, want %+v as it was", got, refund)
	}
	if got := mustLoadSale(t, d, sale.ID); !reflect.DeepEqual(got, saleBefore) {
		t.Errorf("sale = %+v, want %+v as it was", got, saleBefore)
	}
}

func TestPreviewRefundVoidListsTheSalesVoidRecosts(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	second, third, at := refundWorkedExample(t, d)
	created := mustRefundNow(t, d, second, NewRefundLine{SaleLineNo: 1, Quantity: 2})
	before := refundEditWrites(t, d)

	// As the worked example's void works out, voiding the refund of 2
	// re-costs the third sale from 2115 to 2114 and leaves Q 0 and V 0.
	pv, err := r.PreviewVoid(t.Context(), created.ID, 1)
	if err != nil {
		t.Fatalf("PreviewVoid = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: third, At: time.UnixMilli(at), Old: 2115, New: 2114}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if len(pv.Items) != 1 || pv.Items[0].ItemID != 1 || pv.Items[0].After != (costing.Stock{}) {
		t.Errorf("preview items = %+v, want item 1 left with none", pv.Items)
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	if _, err := r.Void(t.Context(), actor, created.ID, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}
	for _, s := range pv.Sales {
		if l := saleLine(t, d, s.SaleID, 1); l.cost != s.New || l.cause != "recost" {
			t.Errorf("sale %d line = %+v, want %d by a recost as previewed", s.SaleID, l, s.New)
		}
	}
	if got := stockOf(t, d, 1); got != pv.Items[0].After {
		t.Errorf("stock = %+v, want %+v as previewed", got, pv.Items[0].After)
	}
}
