package ledger

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// returnEditWritten counts every table a return's edit writes to, and the
// stock it changes.
type returnEditWritten struct {
	returns, lines, history, lineHistory, purchaseHistory, purchaseLineHistory, saleLineHistory, actions, effects int
	stock                                                                                                         [2]costing.Stock
}

func returnEditWrites(t *testing.T, d *db.DB) returnEditWritten {
	t.Helper()
	return returnEditWritten{
		returns: count(t, d, "purchase_returns"), lines: count(t, d, "purchase_return_lines"),
		history: count(t, d, "purchase_returns_history"), lineHistory: count(t, d, "purchase_return_lines_history"),
		purchaseHistory: count(t, d, "purchases_history"), purchaseLineHistory: count(t, d, "purchase_lines_history"),
		saleLineHistory: count(t, d, "sale_lines_history"),
		actions:         count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [2]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2)},
	}
}

// storedReturnLine is a return line as stored now.
type storedReturnLine struct {
	quantity  int64
	cause     string
	version   int64
	isRemoved bool
}

func returnLineRow(t *testing.T, d *db.DB, returnID int64, lineNo int) storedReturnLine {
	t.Helper()
	var l storedReturnLine
	var cause sql.NullString
	err := d.QueryRowContext(t.Context(), "SELECT quantity, cause, version, removed_at IS NOT NULL FROM purchase_return_lines WHERE purchase_return_id = ? AND line_no = ?", returnID, lineNo).
		Scan(&l.quantity, &cause, &l.version, &l.isRemoved)
	if err != nil {
		t.Fatal(err)
	}
	l.cause = cause.String
	return l
}

// mustReturn creates a return of the purchase purchaseID sending back the
// lines and returns it.
func mustReturn(t *testing.T, r *PurchaseReturns, purchaseID int64, lines ...NewPurchaseReturnLine) PurchaseReturn {
	t.Helper()
	got, _, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{PurchaseID: purchaseID, Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestEditPurchaseReturnRaisesAndLowersAQuantity(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, sale := returnExample(t, d)
	// 2 of P1's 5 sent back leave Q 8 and V 40, so the sale costs 5 x 40 / 8
	// = 25.
	created := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})

	// Raised to all 5, P1 counts for nothing: Q 5 and V 5 x 2 = 10 from P2.
	// The sale costs 5 x 10 / 5 = 10 and leaves nothing.
	raised, err := r.Edit(t.Context(), actor, created.ID, 1, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 5}}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	wantLine := PurchaseReturnLine{LineNo: 1, PurchaseLineNo: 1, ItemID: 1, Quantity: 5, UnitCost: 10, LineTotal: 50, Version: 2}
	if raised.Version != 2 || raised.Total != 50 || !slices.Equal(raised.Lines, []PurchaseReturnLine{wantLine}) {
		t.Errorf("return = %+v, want 5 units at version 2", raised)
	}
	if !raised.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("created at %v, want %v as before", raised.CreatedAt, created.CreatedAt)
	}
	if stored := mustLoadPurchaseReturn(t, d, created.ID); !reflect.DeepEqual(stored, raised) {
		t.Errorf("stored return = %+v, want %+v as returned", stored, raised)
	}
	if got := returnLineRow(t, d, created.ID, 1); got != (storedReturnLine{quantity: 5, cause: "edit", version: 2}) {
		t.Errorf("return line = %+v, want 5 by an edit at version 2", got)
	}
	purchase := mustLoad(t, d, p1)
	if l := purchase.Lines[0]; purchase.Version != 3 || l.Returned != 5 || l.Cause != "return" || l.Version != 3 {
		t.Errorf("purchase at version %d, line = %+v; want version 3 and the line returned 5 by a return", purchase.Version, l)
	}
	if l := saleLine(t, d, sale, 1); l != (storedLine{cost: 10, cause: "recost", version: 3}) {
		t.Errorf("sale's line = %+v, want 10 by a recost at version 3", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "return.edit", resource: "returns", resourceID: created.ID, version: 2}); got != want {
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

	// Lowered to 1, 4 of P1 come back at 10 beside P2's 5 at 2: Q 9 and V 40
	// + 10 = 50. The sale costs 5 x 50 / 9 = 27.78, so 28, and leaves Q 4 and
	// V 22.
	lowered, err := r.Edit(t.Context(), actor, created.ID, 2, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}}})
	if err != nil {
		t.Fatalf("second Edit = %v", err)
	}
	if lowered.Version != 3 || lowered.Lines[0].Quantity != 1 || !lowered.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("return = %+v, want 1 unit at version 3, made when it was", lowered)
	}
	purchase = mustLoad(t, d, p1)
	if l := purchase.Lines[0]; purchase.Version != 4 || l.Returned != 1 || l.Version != 4 {
		t.Errorf("purchase at version %d, line = %+v; want version 4 and the line returned 1", purchase.Version, l)
	}
	if l := saleLine(t, d, sale, 1); l != (storedLine{cost: 28, cause: "recost", version: 4}) {
		t.Errorf("sale's line = %+v, want 28 by a recost at version 4", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 4, Value: 22}) {
		t.Errorf("stock = %+v, want 4 worth 22", got)
	}
	wantEffects = append(wantEffects,
		effect{name: "purchase.returned", resource: "purchases", resourceID: p1, version: 4},
		effect{name: "cost.recosted", resource: "sales", resourceID: sale, version: 4},
	)
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
}

func TestEditPurchaseReturnAddsAndRemovesLines(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	created := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})

	// 2 of B are added as line 2; A's returned count stays, so its line is
	// not touched.
	got, err := r.Edit(t.Context(), actor, created.ID, 1, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{
		{PurchaseLineNo: 1, Quantity: 1}, {PurchaseLineNo: 2, Quantity: 2},
	}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Version != 2 || got.Total != 3000 || len(got.Lines) != 2 ||
		got.Lines[1] != (PurchaseReturnLine{LineNo: 2, PurchaseLineNo: 2, ItemID: 2, Quantity: 2, UnitCost: 1000, LineTotal: 2000, Version: 2}) {
		t.Errorf("return = %+v, want line 2 sending back 2 of B", got)
	}
	if l := returnLineRow(t, d, created.ID, 2); l != (storedReturnLine{quantity: 2, cause: "edit", version: 2}) {
		t.Errorf("line 2 = %+v, want 2 added by an edit at version 2", l)
	}
	stored := mustLoad(t, d, purchaseID)
	if stored.Version != 3 || stored.Lines[0].Returned != 1 || stored.Lines[0].Version != 2 ||
		stored.Lines[1].Returned != 2 || stored.Lines[1].Version != 3 {
		t.Errorf("purchase = %+v, want A returned 1 untouched at version 2 and B 2 at version 3", stored)
	}
	if a, b := stockOf(t, d, 1), stockOf(t, d, 2); a != (costing.Stock{Quantity: 4, Value: 4000}) || b != (costing.Stock{Quantity: 3, Value: 3000}) {
		t.Errorf("stock of A = %+v and of B = %+v, want 4 worth 4000 and 3 worth 3000", a, b)
	}

	// Line 1 is left out, so it is removed and A's units come back.
	got, err = r.Edit(t.Context(), actor, created.ID, 2, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 2, Quantity: 2}}})
	if err != nil {
		t.Fatalf("second Edit = %v", err)
	}
	if got.Version != 3 || got.Total != 2000 || got.Lines[0].RemovedAt.IsZero() {
		t.Errorf("return = %+v, want line 1 removed at version 3", got)
	}
	if l := returnLineRow(t, d, created.ID, 1); l != (storedReturnLine{quantity: 1, cause: "edit", version: 3, isRemoved: true}) {
		t.Errorf("line 1 = %+v, want 1 removed by an edit at version 3", l)
	}
	if l := returnLineRow(t, d, created.ID, 2); l.version != 2 {
		t.Errorf("line 2 = %+v, want it untouched at version 2", l)
	}
	stored = mustLoad(t, d, purchaseID)
	if stored.Version != 4 || stored.Lines[0].Returned != 0 || stored.Lines[0].Version != 4 || stored.Lines[0].Cause != "return" ||
		stored.Lines[1].Returned != 2 || stored.Lines[1].Version != 3 {
		t.Errorf("purchase = %+v, want A returned 0 at version 4 and B untouched at version 3", stored)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 5, Value: 5000}) {
		t.Errorf("stock of A = %+v, want 5 worth 5000", got)
	}
}

func TestEditPurchaseReturnOfTheNoteAloneLeavesThePurchaseAlone(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	created := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	purchaseBefore, effectsBefore := mustLoad(t, d, purchaseID), effects(t, d)
	purchaseHistory := count(t, d, "purchases_history")

	got, err := r.Edit(t.Context(), actor, created.ID, 1, EditPurchaseReturn{Note: " damaged ", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Note != "damaged" || got.Version != 2 || !got.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("return = %+v, want the note damaged at version 2, made when it was", got)
	}
	if l := returnLineRow(t, d, created.ID, 1); l != (storedReturnLine{quantity: 1, version: 1}) {
		t.Errorf("line = %+v, want it untouched at version 1", l)
	}
	if got := mustLoad(t, d, purchaseID); !reflect.DeepEqual(got, purchaseBefore) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchaseBefore)
	}
	if n := count(t, d, "purchases_history"); n != purchaseHistory {
		t.Errorf("%d purchase versions kept, want %d: no new one", n, purchaseHistory)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "return.edit", resource: "returns", resourceID: created.ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	if got := effects(t, d); !slices.Equal(got, effectsBefore) {
		t.Errorf("effects = %+v, want %+v: none", got, effectsBefore)
	}
}

func TestEditPurchaseReturnOfAnArchivedItemChangesTheNoteAndOtherLines(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	created := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")

	got, err := r.Edit(t.Context(), actor, created.ID, 1, EditPurchaseReturn{Note: "torn", Lines: []NewPurchaseReturnLine{
		{PurchaseLineNo: 1, Quantity: 1}, {PurchaseLineNo: 2, Quantity: 2},
	}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Note != "torn" || got.Lines[1].Quantity != 2 {
		t.Errorf("return = %+v, want the note torn and B at 2", got)
	}
	if l := returnLineRow(t, d, created.ID, 1); l.version != 1 {
		t.Errorf("line of A = %+v, want it untouched", l)
	}
}

func TestEditPurchaseReturnThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	created, _, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{PurchaseID: purchaseID, Note: "torn", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	before := returnEditWrites(t, d)
	// The same note, written another way.
	same := EditPurchaseReturn{Note: " torn ", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}}

	got, err := r.Edit(t.Context(), actor, created.ID, 1, same)
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if !reflect.DeepEqual(got, created) {
		t.Errorf("return = %+v, want %+v as it was", got, created)
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: no version, no purchase version and no action", got, before)
	}
	pv, err := r.PreviewEdit(t.Context(), created.ID, 1, same)
	if err != nil || pv.Sales == nil || pv.Items == nil || len(pv.Sales)+len(pv.Items) != 0 {
		t.Errorf("PreviewEdit = %+v, %v; want an empty preview", pv, err)
	}
}

func TestEditPurchaseReturnRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare changes the shop before the edit; it returns the version
		// to send.
		prepare      func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64
		id           func(ret PurchaseReturn) int64
		lines        []NewPurchaseReturnLine
		wantErr      error
		wantFields   []string
		wantRefusals []string
	}{
		{
			name:    "an unknown return",
			id:      func(ret PurchaseReturn) int64 { return ret.ID + 100 },
			lines:   []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
			wantErr: ErrNoPurchaseReturn,
		},
		{
			name:    "a version that is no longer current",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 { return 2 },
			lines:   []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
			wantErr: ErrStale,
		},
		{
			name: "a voided return",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				exec(t, d, "UPDATE purchase_returns SET voided_at = 5, version = 2, updated_at = 5 WHERE id = ?", ret.ID)
				exec(t, d, "UPDATE purchase_return_lines SET removed_at = 5, cause = 'void', version = 2, updated_at = 5 WHERE purchase_return_id = ?", ret.ID)
				return 2
			},
			lines:   []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
			wantErr: ErrPurchaseReturnVoided,
		},
		{
			name: "a voided purchase",
			// A purchase's void voids its live returns with it, so the purchase
			// is voided here directly, leaving its return live.
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				exec(t, d, "UPDATE purchases SET voided_at = 5, version = 3, updated_at = 5 WHERE id = ?", ret.PurchaseID)
				return 1
			},
			lines:   []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
			wantErr: ErrVoided,
		},
		{
			name:       "a quantity of 0",
			lines:      []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 0}},
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name: "a quantity over what other returns leave",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				mustReturn(t, r, ret.PurchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 3})
				return 1
			},
			lines:      []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 3}},
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name:       "no lines left",
			wantFields: []string{"lines"},
		},
		{
			name: "a changed line of an archived item",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
				return 1
			},
			lines:        []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived 0 A"},
		},
		{
			name: "an added line of an archived item",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")
				return 1
			},
			lines:        []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}, {PurchaseLineNo: 2, Quantity: 1}},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived 1 B"},
		},
		{
			name: "a removed line of an archived item",
			prepare: func(t *testing.T, d *db.DB, r *PurchaseReturns, ret PurchaseReturn) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
				return 1
			},
			lines:        []NewPurchaseReturnLine{{PurchaseLineNo: 2, Quantity: 1}},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived -1 A"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, r, purchaseID := returnShop(t)
			ret := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
			version := int64(1)
			if tt.prepare != nil {
				version = tt.prepare(t, d, r, ret)
			}
			id := ret.ID
			if tt.id != nil {
				id = tt.id(ret)
			}
			before, purchaseBefore := returnEditWrites(t, d), mustLoad(t, d, purchaseID)
			in := EditPurchaseReturn{Lines: tt.lines}

			_, editErr := r.Edit(t.Context(), actor, id, version, in)
			_, previewErr := r.PreviewEdit(t.Context(), id, version, in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
					t.Errorf("%s = %v, want %v", name, err, tt.wantErr)
				}
				if tt.wantFields != nil {
					if got := fieldNames(t, err); !slices.Equal(got, tt.wantFields) {
						t.Errorf("%s fields = %v, want %v", name, got, tt.wantFields)
					}
				}
				if got := refusals(err); !slices.Equal(got, tt.wantRefusals) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.wantRefusals)
				}
			}
			if got := returnEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := mustLoad(t, d, purchaseID); got.Version != purchaseBefore.Version {
				t.Errorf("purchase at version %d, want %d", got.Version, purchaseBefore.Version)
			}
		})
	}
}

func TestEditPurchaseReturnThatRunsAnEarlierSaleShortIsRefused(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	// 3 of P1's 5 units are sold before P2 comes in. With 1 sent back the
	// sale leaves 1; with 3 it takes 3 of 2, so the stock reaches -1.
	p1 := boughtAt(t, d, jan(1, 0), 1, 5, 10)
	sale := soldAt(t, d, jan(1, 12), soldLine{itemID: 1, quantity: 3, cost: 30})
	boughtAt(t, d, jan(2, 0), 1, 5, 2)
	ret := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	before, purchaseBefore := returnEditWrites(t, d), mustLoad(t, d, p1)
	in := EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 3}}}

	_, editErr := r.Edit(t.Context(), actor, ret.ID, 1, in)
	_, previewErr := r.PreviewEdit(t.Context(), ret.ID, 1, in)
	for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || se.ItemID != 1 || !se.At.Equal(time.UnixMilli(jan(1, 12))) || se.DocumentKind != kindSale || se.DocumentID != sale || se.Stock != -1 {
			t.Errorf("%s = %v, want item 1 run short to -1 at the sale of January 1 12:00", name, err)
		}
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoad(t, d, p1); !reflect.DeepEqual(got, purchaseBefore) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchaseBefore)
	}
}

func TestPreviewPurchaseReturnEditListsTheSalesEditRecosts(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, sale := returnExample(t, d)
	// All 5 of P1 sent back leave the sale costing 10, from P2 alone.
	created := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 5})
	in := EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}}}
	before := returnEditWrites(t, d)

	// As the raise and lower test works out, lowering to 1 puts 4 of P1 back
	// and re-costs the sale from 10 to 28, leaving Q 4 and V 22.
	pv, err := r.PreviewEdit(t.Context(), created.ID, 1, in)
	if err != nil {
		t.Fatalf("PreviewEdit = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: sale, At: time.UnixMilli(jan(3, 0)), Old: 10, New: 28}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if len(pv.Items) != 1 || pv.Items[0].ItemID != 1 || pv.Items[0].After != (costing.Stock{Quantity: 4, Value: 22}) {
		t.Errorf("preview items = %+v, want item 1 left with 4 worth 22", pv.Items)
	}
	if got := returnEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	if _, err := r.Edit(t.Context(), actor, created.ID, 1, in); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	for _, s := range pv.Sales {
		if l := saleLine(t, d, s.SaleID, 1); l.cost != s.New || l.cause != "recost" {
			t.Errorf("sale %d line = %+v, want %d by a recost as previewed", s.SaleID, l, s.New)
		}
	}
	if got := stockOf(t, d, 1); got != pv.Items[0].After {
		t.Errorf("stock = %+v, want %+v as previewed", got, pv.Items[0].After)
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

func TestEditPurchaseReturnWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	ret := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	before, purchaseBefore := returnEditWrites(t, d), mustLoad(t, d, purchaseID)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := r.Edit(t.Context(), actor, ret.ID, 1, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}})
	if err == nil {
		t.Fatal("the edit was stored although its audit row could not be written")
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

func TestEditPurchaseReturnWritesTheHeaderOnlyWhenTheNoteChanges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		note       string
		quantity   int64
		wantHeader bool
		wantLines  int
	}{
		{"a quantity alone leaves the header", "torn", 2, false, 1},
		{"a note alone writes the header", "damaged", 1, true, 0},
		{"both write both", "damaged", 2, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, r, purchaseID := returnShop(t)
			created, _, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{
				PurchaseID: purchaseID, Note: "torn", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var headerVersion, headerUpdated int64
			err = d.QueryRowContext(t.Context(), "SELECT version, updated_at FROM purchase_returns WHERE id = ?", created.ID).
				Scan(&headerVersion, &headerUpdated)
			if err != nil {
				t.Fatal(err)
			}
			history := count(t, d, "purchase_returns_history")

			got, err := r.Edit(t.Context(), actor, created.ID, 1, EditPurchaseReturn{
				Note: tt.note, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: tt.quantity}},
			})
			if err != nil {
				t.Fatalf("Edit = %v", err)
			}

			var gotVersion, gotUpdated int64
			err = d.QueryRowContext(t.Context(), "SELECT version, updated_at FROM purchase_returns WHERE id = ?", created.ID).
				Scan(&gotVersion, &gotUpdated)
			if err != nil {
				t.Fatal(err)
			}
			wantHistory := history
			if tt.wantHeader {
				wantHistory++
			} else if gotVersion != headerVersion || gotUpdated != headerUpdated {
				t.Errorf("header at version %d, updated %d; want %d, %d untouched",
					gotVersion, gotUpdated, headerVersion, headerUpdated)
			}
			if tt.wantHeader && gotVersion != 2 {
				t.Errorf("header version = %d, want 2", gotVersion)
			}
			if n := count(t, d, "purchase_returns_history"); n != wantHistory {
				t.Errorf("%d header versions kept, want %d", n, wantHistory)
			}
			stored, err := r.Get(t.Context(), created.ID)
			if err != nil || got.Version != 2 || stored.Version != 2 || stored.Note != tt.note {
				t.Errorf("edited at version %d, stored %+v, %v; want version 2 and the note %q",
					got.Version, stored, err, tt.note)
			}
			if stored.Lines[0].Quantity != tt.quantity {
				t.Errorf("quantity = %d, want %d", stored.Lines[0].Quantity, tt.quantity)
			}

			versions, total, err := r.Versions(t.Context(), created.ID, 0, 10)
			if err != nil || total != 2 || len(versions) != 2 || versions[0].PurchaseReturn.Version != 2 {
				t.Fatalf("Versions = %+v of %d, %v; want versions 2 and 1", versions, total, err)
			}
			latest := versions[0]
			if (len(latest.Header) > 0) != tt.wantHeader || len(latest.Lines) != tt.wantLines {
				t.Errorf("version 2 changed header %+v and lines %+v; want header %t and %d lines",
					latest.Header, latest.Lines, tt.wantHeader, tt.wantLines)
			}
			if latest.PurchaseReturn.Note != tt.note || latest.PurchaseReturn.Lines[0].Quantity != tt.quantity ||
				latest.Action == nil || latest.Action.Name != "return.edit" {
				t.Errorf("version 2 = %+v, want the note %q, %d units, made by the edit",
					latest, tt.note, tt.quantity)
			}
			if first := versions[1]; first.PurchaseReturn.Note != "torn" || first.PurchaseReturn.Lines[0].Quantity != 1 {
				t.Errorf("version 1 = %+v, want the note torn and 1 unit", first.PurchaseReturn)
			}
		})
	}
}
