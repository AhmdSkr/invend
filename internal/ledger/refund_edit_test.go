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

// refundEditWritten counts every table a refund's edit writes to, and the
// stock it changes.
type refundEditWritten struct {
	refunds, lines, history, lineHistory, saleHistory, saleLineHistory, actions, effects int
	stock                                                                                [2]costing.Stock
}

func refundEditWrites(t *testing.T, d *db.DB) refundEditWritten {
	t.Helper()
	return refundEditWritten{
		refunds: count(t, d, "refunds"), lines: count(t, d, "refund_lines"),
		history: count(t, d, "refunds_history"), lineHistory: count(t, d, "refund_lines_history"),
		saleHistory: count(t, d, "sales_history"), saleLineHistory: count(t, d, "sale_lines_history"),
		actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [2]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2)},
	}
}

// storedRefundLine is a refund line as stored now.
type storedRefundLine struct {
	quantity  int64
	cause     string
	version   int64
	isRemoved bool
}

func refundLineRow(t *testing.T, d *db.DB, refundID int64, lineNo int) storedRefundLine {
	t.Helper()
	var l storedRefundLine
	var cause sql.NullString
	err := d.QueryRowContext(t.Context(), "SELECT quantity, cause, version, removed_at IS NOT NULL FROM refund_lines WHERE refund_id = ? AND line_no = ?", refundID, lineNo).
		Scan(&l.quantity, &cause, &l.version, &l.isRemoved)
	if err != nil {
		t.Fatal(err)
	}
	l.cause = cause.String
	return l
}

// mustRefund creates a refund of the sale saleID bringing back the lines
// and returns it.
func mustRefund(t *testing.T, r *Refunds, saleID int64, lines ...NewRefundLine) Refund {
	t.Helper()
	got, _, err := r.Create(t.Context(), actor, "", NewRefund{SaleID: saleID, Lines: lines})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// refundWorkedExample stores 3 bought at 10.00 and 4 at 11.00, Q 7 and V
// 7400, then sales of 2, 3 and 2 costing 2114, 3172 and 2114, the third dated
// an hour from now, after the refunds to come. It returns the second and
// third sales and the third's date.
func refundWorkedExample(t *testing.T, d *db.DB) (int64, int64, int64) {
	t.Helper()
	boughtAt(t, d, 1000, 1, 3, 1000)
	boughtAt(t, d, 2000, 1, 4, 1100)
	soldAt(t, d, 3000, soldLine{itemID: 1, quantity: 2, cost: 2114})
	second := soldAt(t, d, 4000, soldLine{itemID: 1, quantity: 3, cost: 3172})
	at := later()
	third := soldAt(t, d, at, soldLine{itemID: 1, quantity: 2, cost: 2114})
	return second, third, at
}

func TestEditRefundRaisesAndLowersAQuantity(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	second, third, _ := refundWorkedExample(t, d)
	created := mustRefundNow(t, d, second, NewRefundLine{SaleLineNo: 1, Quantity: 1})

	// Before the refund Q is 2 and V 2114. Raised to all 3 units, the refund
	// brings them back at 3172: Q 5, V 5286. The third sale costs 2 x 5286 /
	// 5 = 2114.4, so 2114 as stored, and leaves Q 3 and V 3172.
	raised, err := r.Edit(t.Context(), actor, created.ID, 1, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 3}}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	wantLine := RefundLine{LineNo: 1, SaleLineNo: 1, ItemID: 1, Quantity: 3, UnitPrice: 1500, LineTotal: 4500, Version: 2}
	if raised.Version != 2 || raised.Total != 4500 || !slices.Equal(raised.Lines, []RefundLine{wantLine}) {
		t.Errorf("refund = %+v, want 3 units at version 2", raised)
	}
	if !raised.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("created at %v, want %v as before", raised.CreatedAt, created.CreatedAt)
	}
	if stored := mustLoadRefund(t, d, created.ID); !reflect.DeepEqual(stored, raised) {
		t.Errorf("stored refund = %+v, want %+v as returned", stored, raised)
	}
	if got := refundLineRow(t, d, created.ID, 1); got != (storedRefundLine{quantity: 3, cause: "edit", version: 2}) {
		t.Errorf("refund line = %+v, want 3 by an edit at version 2", got)
	}
	sale := mustLoadSale(t, d, second)
	if l := sale.Lines[0]; sale.Version != 3 || l.Refunded != 3 || l.Cause != "refund" || l.Version != 3 {
		t.Errorf("sale at version %d, line = %+v; want version 3 and the line refunded 3 by a refund", sale.Version, l)
	}
	if l := saleLine(t, d, third, 1); l != (storedLine{cost: 2114, version: 1}) {
		t.Errorf("third sale's line = %+v, want 2114 at version 1, untouched", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3172}) {
		t.Errorf("stock = %+v, want 3 worth 3172", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "refund.edit", resource: "refunds", resourceID: created.ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "sale.refunded", resource: "sales", resourceID: second, version: 2},
		{name: "sale.refunded", resource: "sales", resourceID: second, version: 3},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}

	// Lowered to 2, the refund brings back 3172 x 2 / 3 = 2114.67, so 2115:
	// Q 4, V 4229. The third sale costs 2 x 4229 / 4 = 2114.5, so 2115, and
	// leaves Q 2 and V 2114.
	lowered, err := r.Edit(t.Context(), actor, created.ID, 2, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatalf("second Edit = %v", err)
	}
	if lowered.Version != 3 || lowered.Lines[0].Quantity != 2 || !lowered.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("refund = %+v, want 2 units at version 3, made when it was", lowered)
	}
	sale = mustLoadSale(t, d, second)
	if l := sale.Lines[0]; sale.Version != 4 || l.Refunded != 2 || l.Version != 4 {
		t.Errorf("sale at version %d, line = %+v; want version 4 and the line refunded 2", sale.Version, l)
	}
	if l := saleLine(t, d, third, 1); l != (storedLine{cost: 2115, cause: "recost", version: 2}) {
		t.Errorf("third sale's line = %+v, want 2115 by a recost at version 2", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 2114}) {
		t.Errorf("stock = %+v, want 2 worth 2114", got)
	}
	wantEffects = append(wantEffects,
		effect{name: "sale.refunded", resource: "sales", resourceID: second, version: 4},
		effect{name: "cost.recosted", resource: "sales", resourceID: third, version: 2},
	)
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
}

func TestEditRefundRemovesAndAddsLines(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	created := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 3})

	// Line 1, all 3 of A, is removed and 2 of B are added as line 2.
	got, err := r.Edit(t.Context(), actor, created.ID, 1, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 2, Quantity: 2}}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Version != 2 || got.Total != 3000 || len(got.Lines) != 2 || got.Lines[0].RemovedAt.IsZero() ||
		got.Lines[1] != (RefundLine{LineNo: 2, SaleLineNo: 2, ItemID: 2, Quantity: 2, UnitPrice: 1500, LineTotal: 3000, Version: 2}) {
		t.Errorf("refund = %+v, want line 1 removed and line 2 bringing back 2 of B", got)
	}
	if l := refundLineRow(t, d, created.ID, 1); l != (storedRefundLine{quantity: 3, cause: "edit", version: 2, isRemoved: true}) {
		t.Errorf("line 1 = %+v, want 3 removed by an edit at version 2", l)
	}
	if l := refundLineRow(t, d, created.ID, 2); l != (storedRefundLine{quantity: 2, cause: "edit", version: 2}) {
		t.Errorf("line 2 = %+v, want 2 added by an edit at version 2", l)
	}
	stored := mustLoadSale(t, d, sale.ID)
	if stored.Version != 3 || stored.Lines[0].Refunded != 0 || stored.Lines[1].Refunded != 2 ||
		stored.Lines[0].Version != 3 || stored.Lines[1].Version != 3 {
		t.Errorf("sale = %+v, want A refunded 0 and B 2, both at version 3", stored)
	}
	if a, b := stockOf(t, d, 1), stockOf(t, d, 2); a != (costing.Stock{Quantity: 2, Value: 2000}) || b != (costing.Stock{Quantity: 5, Value: 5000}) {
		t.Errorf("stock of A = %+v and of B = %+v, want 2 worth 2000 and 5 worth 5000", a, b)
	}

	// A is added again as line 3, as line 1 keeps its number; B's refunded
	// count stays, so its line is not touched.
	got, err = r.Edit(t.Context(), actor, created.ID, 2, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 2, Quantity: 2}, {SaleLineNo: 1, Quantity: 1}}})
	if err != nil {
		t.Fatalf("second Edit = %v", err)
	}
	if len(got.Lines) != 3 || got.Lines[2] != (RefundLine{LineNo: 3, SaleLineNo: 1, ItemID: 1, Quantity: 1, UnitPrice: 1500, LineTotal: 1500, Version: 3}) {
		t.Errorf("lines = %+v, want A added as line 3", got.Lines)
	}
	if l := refundLineRow(t, d, created.ID, 2); l.version != 2 {
		t.Errorf("line 2 = %+v, want it untouched at version 2", l)
	}
	stored = mustLoadSale(t, d, sale.ID)
	if stored.Version != 4 || stored.Lines[0].Refunded != 1 || stored.Lines[0].Version != 4 ||
		stored.Lines[1].Refunded != 2 || stored.Lines[1].Version != 3 {
		t.Errorf("sale = %+v, want A refunded 1 at version 4 and B untouched at version 3", stored)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3000}) {
		t.Errorf("stock of A = %+v, want 3 worth 3000", got)
	}
}

func TestEditRefundOfTheNoteAloneLeavesTheSaleAlone(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	// All 3 of A, so the line is kept although nothing of it is left to
	// refund.
	created := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 3})
	saleBefore, effectsBefore := mustLoadSale(t, d, sale.ID), effects(t, d)
	saleHistory := count(t, d, "sales_history")

	got, err := r.Edit(t.Context(), actor, created.ID, 1, EditRefund{Note: " damaged ", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 3}}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Note != "damaged" || got.Version != 2 || !got.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("refund = %+v, want the note damaged at version 2, made when it was", got)
	}
	if l := refundLineRow(t, d, created.ID, 1); l != (storedRefundLine{quantity: 3, version: 1}) {
		t.Errorf("line = %+v, want it untouched at version 1", l)
	}
	if got := mustLoadSale(t, d, sale.ID); !reflect.DeepEqual(got, saleBefore) {
		t.Errorf("sale = %+v, want %+v as it was", got, saleBefore)
	}
	if n := count(t, d, "sales_history"); n != saleHistory {
		t.Errorf("%d sale versions kept, want %d: no new one", n, saleHistory)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "refund.edit", resource: "refunds", resourceID: created.ID, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	if got := effects(t, d); !slices.Equal(got, effectsBefore) {
		t.Errorf("effects = %+v, want %+v: none", got, effectsBefore)
	}
}

func TestEditRefundOfAnArchivedItemChangesTheNoteAndOtherLines(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	created := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1}, NewRefundLine{SaleLineNo: 2, Quantity: 1})
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")

	got, err := r.Edit(t.Context(), actor, created.ID, 1, EditRefund{Note: "torn", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}, {SaleLineNo: 2, Quantity: 2}}})
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Note != "torn" || got.Lines[1].Quantity != 2 {
		t.Errorf("refund = %+v, want the note torn and B at 2", got)
	}
	if l := refundLineRow(t, d, created.ID, 1); l.version != 1 {
		t.Errorf("line of A = %+v, want it untouched", l)
	}
}

func TestEditRefundThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	created, _, err := r.Create(t.Context(), actor, "", NewRefund{SaleID: sale.ID, Note: "torn", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	before := refundEditWrites(t, d)
	// The same note, written another way.
	same := EditRefund{Note: " torn ", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}}

	got, err := r.Edit(t.Context(), actor, created.ID, 1, same)
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if !reflect.DeepEqual(got, created) {
		t.Errorf("refund = %+v, want %+v as it was", got, created)
	}
	if got := refundEditWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: no version, no sale version and no action", got, before)
	}
	pv, err := r.PreviewEdit(t.Context(), created.ID, 1, same)
	if err != nil || pv.Sales == nil || pv.Items == nil || len(pv.Sales)+len(pv.Items) != 0 {
		t.Errorf("PreviewEdit = %+v, %v; want an empty preview", pv, err)
	}
}

func TestEditRefundRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare changes the shop before the edit; it returns the version
		// to send.
		prepare      func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64
		id           func(refund Refund) int64
		lines        []NewRefundLine
		wantErr      error
		wantFields   []string
		wantRefusals []string
	}{
		{
			name:    "an unknown refund",
			id:      func(refund Refund) int64 { return refund.ID + 100 },
			lines:   []NewRefundLine{{SaleLineNo: 1, Quantity: 1}},
			wantErr: ErrNoRefund,
		},
		{
			name:    "a version that is no longer current",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 { return 2 },
			lines:   []NewRefundLine{{SaleLineNo: 1, Quantity: 1}},
			wantErr: ErrStale,
		},
		{
			name: "a voided refund",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 {
				exec(t, d, "UPDATE refunds SET voided_at = 5, version = 2, updated_at = 5 WHERE id = ?", refund.ID)
				exec(t, d, "UPDATE refund_lines SET removed_at = 5, cause = 'void', version = 2, updated_at = 5 WHERE refund_id = ?", refund.ID)
				return 2
			},
			lines:   []NewRefundLine{{SaleLineNo: 1, Quantity: 1}},
			wantErr: ErrRefundVoided,
		},
		{
			name:       "a quantity of 0",
			lines:      []NewRefundLine{{SaleLineNo: 1, Quantity: 0}},
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name: "a quantity over what other refunds leave",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 {
				mustRefund(t, r, refund.SaleID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
				return 1
			},
			lines:      []NewRefundLine{{SaleLineNo: 1, Quantity: 3}},
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name:       "no lines left",
			wantFields: []string{"lines"},
		},
		{
			name: "a changed line of an archived item",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
				return 1
			},
			lines:        []NewRefundLine{{SaleLineNo: 1, Quantity: 1}},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived 0 A"},
		},
		{
			name: "an added line of an archived item",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")
				return 1
			},
			lines:        []NewRefundLine{{SaleLineNo: 1, Quantity: 2}, {SaleLineNo: 2, Quantity: 1}},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived 1 B"},
		},
		{
			name: "a removed line of an archived item",
			prepare: func(t *testing.T, d *db.DB, r *Refunds, refund Refund) int64 {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 1")
				return 1
			},
			lines:        []NewRefundLine{{SaleLineNo: 2, Quantity: 1}},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived -1 A"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, r, sale := refundShop(t)
			refund := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2})
			version := int64(1)
			if tt.prepare != nil {
				version = tt.prepare(t, d, r, refund)
			}
			id := refund.ID
			if tt.id != nil {
				id = tt.id(refund)
			}
			before, saleBefore := refundEditWrites(t, d), mustLoadSale(t, d, sale.ID)
			in := EditRefund{Lines: tt.lines}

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
				if got := saleRefusals(err); !slices.Equal(got, tt.wantRefusals) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.wantRefusals)
				}
			}
			if got := refundEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := mustLoadSale(t, d, sale.ID); got.Version != saleBefore.Version {
				t.Errorf("sale at version %d, want %d", got.Version, saleBefore.Version)
			}
		})
	}
}

func TestEditRefundRefusesWhatRunsALaterSaleShort(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		lines []NewRefundLine
	}{
		{name: "a lowered quantity", lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}}},
		{name: "a removed line", lines: []NewRefundLine{{SaleLineNo: 2, Quantity: 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 5 of A bought and 3 sold leave 2; the refund brings 2 back and a
			// sale an hour from now takes all 4.
			d, _, r, sale := refundShop(t)
			refund := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2})
			at := later()
			resold := soldAt(t, d, at, soldLine{itemID: 1, quantity: 4, cost: 4000})
			before := refundEditWrites(t, d)
			in := EditRefund{Lines: tt.lines}

			_, editErr := r.Edit(t.Context(), actor, refund.ID, 1, in)
			_, previewErr := r.PreviewEdit(t.Context(), refund.ID, 1, in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				se, ok := errors.AsType[*ShortfallError](err)
				if !ok || se.ItemID != 1 || se.DocumentKind != kindSale || se.DocumentID != resold || !se.At.Equal(time.UnixMilli(at)) {
					t.Errorf("%s = %v, want item 1 run short at the sale %d dated %v", name, err, resold, time.UnixMilli(at))
				}
			}
			if got := refundEditWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestPreviewRefundEditListsTheSalesEditRecosts(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	second, third, at := refundWorkedExample(t, d)
	created := mustRefundNow(t, d, second, NewRefundLine{SaleLineNo: 1, Quantity: 3})
	in := EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}}
	before := refundEditWrites(t, d)

	// As the raise and lower test works out, lowering all 3 to 2 re-costs
	// the third sale from 2114 to 2115 and leaves Q 2 and V 2114.
	pv, err := r.PreviewEdit(t.Context(), created.ID, 1, in)
	if err != nil {
		t.Fatalf("PreviewEdit = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: third, At: time.UnixMilli(at), Old: 2114, New: 2115}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if len(pv.Items) != 1 || pv.Items[0].ItemID != 1 || pv.Items[0].After != (costing.Stock{Quantity: 2, Value: 2114}) {
		t.Errorf("preview items = %+v, want item 1 left with 2 worth 2114", pv.Items)
	}
	if got := refundEditWrites(t, d); got != before {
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
		{name: "sale.refunded", resource: "sales", resourceID: second, version: 2},
		{name: "sale.refunded", resource: "sales", resourceID: second, version: 3},
		{name: "cost.recosted", resource: "sales", resourceID: third, version: 2},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
}

func TestEditRefundWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	refund := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	before, saleBefore := refundEditWrites(t, d), mustLoadSale(t, d, sale.ID)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := r.Edit(t.Context(), actor, refund.ID, 1, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}})
	if err == nil {
		t.Fatal("the edit was stored although its audit row could not be written")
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

func TestEditRefundWritesTheHeaderOnlyWhenTheNoteChanges(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		note       string
		quantity   int64
		wantHeader bool
		wantLines  int
	}{
		{"a quantity alone leaves the header", "torn", 3, false, 1},
		{"a note alone writes the header", "damaged", 2, true, 0},
		{"both write both", "damaged", 3, true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, _, r, sale := refundShop(t)
			created, _, err := r.Create(t.Context(), actor, "", NewRefund{
				SaleID: sale.ID, Note: "torn", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var headerVersion, headerUpdated int64
			err = d.QueryRowContext(t.Context(), "SELECT version, updated_at FROM refunds WHERE id = ?", created.ID).
				Scan(&headerVersion, &headerUpdated)
			if err != nil {
				t.Fatal(err)
			}
			history := count(t, d, "refunds_history")

			got, err := r.Edit(t.Context(), actor, created.ID, 1, EditRefund{
				Note: tt.note, Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: tt.quantity}},
			})
			if err != nil {
				t.Fatalf("Edit = %v", err)
			}

			var gotVersion, gotUpdated int64
			err = d.QueryRowContext(t.Context(), "SELECT version, updated_at FROM refunds WHERE id = ?", created.ID).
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
			if n := count(t, d, "refunds_history"); n != wantHistory {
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
			if err != nil || total != 2 || len(versions) != 2 || versions[0].Refund.Version != 2 {
				t.Fatalf("Versions = %+v of %d, %v; want versions 2 and 1", versions, total, err)
			}
			latest := versions[0]
			if (len(latest.Header) > 0) != tt.wantHeader || len(latest.Lines) != tt.wantLines {
				t.Errorf("version 2 changed header %+v and lines %+v; want header %t and %d lines",
					latest.Header, latest.Lines, tt.wantHeader, tt.wantLines)
			}
			if latest.Refund.Note != tt.note || latest.Refund.Lines[0].Quantity != tt.quantity ||
				latest.Action == nil || latest.Action.Name != "refund.edit" {
				t.Errorf("version 2 = %+v, want the note %q, %d units, made by the edit", latest, tt.note, tt.quantity)
			}
			if first := versions[1]; first.Refund.Note != "torn" || first.Refund.Lines[0].Quantity != 2 {
				t.Errorf("version 1 = %+v, want the note torn and 2 units", first.Refund)
			}
		})
	}
}
