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

func TestVoidPurchaseReturnOfTheWorkedExample(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, sale := returnExample(t, d)

	// All 5 of P1 sent back leave P2's 5 at 2: Q 5 and V 10. The sale costs
	// 5 x 10 / 5 = 10 and leaves Q 0 and V 0.
	created := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 5})
	if l := saleLine(t, d, sale, 1); l != (storedLine{cost: 10, cause: "recost", version: 2}) {
		t.Fatalf("sale's line = %+v, want 10 by a recost at version 2", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Fatalf("stock = %+v, want none", got)
	}

	// The void puts the 5 back at 10 beside P2's 5 at 2: Q 10 and V 50 + 10
	// = 60. The sale costs 5 x 60 / 10 = 30 again and leaves Q 5 and V 30.
	got, err := r.Void(t.Context(), actor, created.ID, 1)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.Version != 2 || got.VoidedAt.IsZero() || len(got.Lines) != 1 || got.Lines[0].RemovedAt.IsZero() {
		t.Errorf("return = %+v, want it voided at version 2 with its line removed", got)
	}
	if stored := mustLoadPurchaseReturn(t, d, created.ID); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored return = %+v, want %+v as returned", stored, got)
	}
	if l := returnLineRow(t, d, created.ID, 1); l != (storedReturnLine{quantity: 5, cause: "void", version: 2, isRemoved: true}) {
		t.Errorf("return line = %+v, want 5 removed by a void at version 2", l)
	}
	purchase := mustLoad(t, d, p1)
	if l := purchase.Lines[0]; purchase.Version != 3 || l.Returned != 0 || l.Cause != "return" || l.Version != 3 {
		t.Errorf("purchase at version %d, line = %+v; want version 3 and the line returned 0 by a return", purchase.Version, l)
	}
	if l := saleLine(t, d, sale, 1); l != (storedLine{cost: 30, cause: "recost", version: 3}) {
		t.Errorf("sale's line = %+v, want 30 by a recost at version 3", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 5, Value: 30}) {
		t.Errorf("stock = %+v, want 5 worth 30", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "return.void", resource: "returns", resourceID: created.ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "purchase.returned", resource: "purchases", resourceID: p1, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: sale, version: 2},
		{name: "purchase.returned", resource: "purchases", resourceID: p1, version: 3},
		{name: "cost.recosted", resource: "sales", resourceID: sale, version: 3},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
}

func TestVoidPurchaseReturnKeepsItsLines(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	created := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	if _, err := r.Void(t.Context(), actor, created.ID, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}

	got, err := r.Get(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("Get = %v", err)
	}
	if len(got.Lines) != 2 || got.VoidedAt.IsZero() {
		t.Fatalf("return = %+v, want it voided with its 2 lines", got)
	}
	want := []PurchaseReturnLine{
		{LineNo: 1, PurchaseLineNo: 1, ItemID: 1, Quantity: 2, UnitCost: 1000, LineTotal: 2000, Version: 2},
		{LineNo: 2, PurchaseLineNo: 2, ItemID: 2, Quantity: 1, UnitCost: 1000, LineTotal: 1000, Version: 2},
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
	if stored := mustLoad(t, d, purchaseID); stored.Lines[0].Returned != 0 || stored.Lines[1].Returned != 0 {
		t.Errorf("purchase = %+v, want nothing returned", stored)
	}
}

func TestVoidPurchaseReturnTellsTheLinesItsVoidRemovedByVersion(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	created := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	// The edit removes line 2, then the void removes line 1.
	if _, err := r.Edit(t.Context(), actor, created.ID, 1, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}}); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if _, err := r.Void(t.Context(), actor, created.ID, 2); err != nil {
		t.Fatalf("Void = %v", err)
	}
	// Both removals land in the same millisecond.
	if _, err := d.ExecContext(t.Context(), "DROP TRIGGER purchase_return_lines_version_must_rise"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(t.Context(), "UPDATE purchase_return_lines SET removed_at = (SELECT voided_at FROM purchase_returns WHERE id = ?) WHERE purchase_return_id = ?", created.ID, created.ID); err != nil {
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
		t.Errorf("return at version %d, lines at %d and %d, want the void at 3 and line 1 removed by it, line 2 by the edit at 2",
			got.Version, got.Lines[0].Version, got.Lines[1].Version)
	}
}

func TestVoidPurchaseReturnRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare changes the shop before the void; it returns the version
		// to send.
		prepare      func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64
		id           func(ret PurchaseReturn) int64
		wantErr      error
		wantRefusals []string
	}{
		{
			name:    "an unknown return",
			id:      func(ret PurchaseReturn) int64 { return ret.ID + 100 },
			wantErr: ErrNoPurchaseReturn,
		},
		{
			name:    "a version that is no longer current",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 { return 2 },
			wantErr: ErrStale,
		},
		{
			name: "a return voided already",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				if _, err := r.Void(t.Context(), actor, ret.ID, 1); err != nil {
					t.Fatal(err)
				}
				return 2
			},
			wantErr: ErrPurchaseReturnVoided,
		},
		{
			name: "lines of archived items",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id IN (1, 2)")
				return 1
			},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived -1 A", "archived -1 B"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, r, purchaseID := returnShop(t)
			ret := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
			version := int64(1)
			if tt.prepare != nil {
				version = tt.prepare(t, d, r, ret)
			}
			id := ret.ID
			if tt.id != nil {
				id = tt.id(ret)
			}
			before, purchaseBefore := returnEditWrites(t, d), mustLoad(t, d, purchaseID)

			_, voidErr := r.Void(t.Context(), actor, id, version)
			_, previewErr := r.PreviewVoid(t.Context(), id, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("%s = %v, want %v", name, err, tt.wantErr)
				}
				if got := refusals(err); !slices.Equal(got, tt.wantRefusals) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.wantRefusals)
				}
			}
			if got := returnEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := mustLoad(t, d, purchaseID); !reflect.DeepEqual(got, purchaseBefore) {
				t.Errorf("purchase = %+v, want %+v as it was", got, purchaseBefore)
			}
		})
	}
}

func TestVoidPurchaseReturnWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	ret := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	before, purchaseBefore := returnEditWrites(t, d), mustLoad(t, d, purchaseID)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	if _, err := r.Void(t.Context(), actor, ret.ID, 1); err == nil {
		t.Fatal("the void was stored although its audit row could not be written")
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, purchase and stock included", got, before)
	}
	if got := mustLoadPurchaseReturn(t, d, ret.ID); !reflect.DeepEqual(got, ret) {
		t.Errorf("return = %+v, want %+v as it was", got, ret)
	}
	if got := mustLoad(t, d, purchaseID); !reflect.DeepEqual(got, purchaseBefore) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchaseBefore)
	}
}

func TestPreviewPurchaseReturnVoidListsTheSalesVoidRecosts(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, sale := returnExample(t, d)
	created := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 5})
	before := returnEditWrites(t, d)

	// As the worked example's void works out, voiding the return of all 5
	// re-costs the sale from 10 to 30 and leaves Q 5 and V 30.
	pv, err := r.PreviewVoid(t.Context(), created.ID, 1)
	if err != nil {
		t.Fatalf("PreviewVoid = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: sale, At: time.UnixMilli(jan(3, 0)), Old: 10, New: 30}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if len(pv.Items) != 1 || pv.Items[0].ItemID != 1 || pv.Items[0].After != (costing.Stock{Quantity: 5, Value: 30}) {
		t.Errorf("preview items = %+v, want item 1 left with 5 worth 30", pv.Items)
	}
	if got := returnEditWrites(t, d); got != before {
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
