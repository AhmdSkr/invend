package ledger

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

// refundWritten counts every table a refund's create writes to, and the
// stock it changes.
type refundWritten struct {
	refunds, lines, saleHistory, saleLineHistory, keys, actions, effects int
	stock                                                                [2]costing.Stock
}

func refundWrites(t *testing.T, d *db.DB) refundWritten {
	t.Helper()
	return refundWritten{
		refunds: count(t, d, "refunds"), lines: count(t, d, "refund_lines"),
		saleHistory: count(t, d, "sales_history"), saleLineHistory: count(t, d, "sale_lines_history"),
		keys: count(t, d, "idempotency"), actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [2]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2)},
	}
}

func mustLoadRefund(t *testing.T, d *db.DB, id int64) Refund {
	t.Helper()
	r, err := loadRefund(t.Context(), d, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// refundOf is a new refund of the sale saleID bringing back quantity units of
// its line lineNo.
func refundOf(saleID, lineNo, quantity int64) NewRefund {
	return NewRefund{SaleID: saleID, Lines: []NewRefundLine{{SaleLineNo: lineNo, Quantity: quantity}}}
}

// later is a date an hour from now, in Unix milliseconds, so a sale dated
// then comes after a refund made now.
func later() int64 { return time.Now().Add(time.Hour).UnixMilli() }

// mustRefundNow stores a refund of the sale saleID dated by the clock, even
// when a test has dated a sale later(). Create never does that, as it dates a
// new document after every other.
func mustRefundNow(t *testing.T, d *db.DB, saleID int64, lines ...NewRefundLine) Refund {
	t.Helper()
	var id int64
	err := db.InTx(t.Context(), d, func(tx *sql.Tx) error {
		c, err := checkRefund(t.Context(), tx, NewRefund{SaleID: saleID, Lines: lines})
		if err != nil {
			return err
		}
		id, err = storeRefund(t.Context(), tx, actor, c, time.Now().UnixMilli())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return mustLoadRefund(t, d, id)
}

// refundShop is a store with one sale of 3 units of item A and 2 of item B,
// both at 15.00, bought at 10.00. It returns the sale.
func refundShop(t *testing.T) (*db.DB, *Sales, *Refunds, Sale) {
	t.Helper()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "10.00"))
	return d, s, NewRefunds(d), mustSell(t, s, sell(1, 3, "15.00"), sell(2, 2, "15.00"))
}

func TestRefundStoresANoteWithLineBreaksAndTabsAsLF(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	boughtAt(t, d, 1000, 1, 3, 1000)
	boughtAt(t, d, 2000, 1, 4, 1100)
	soldAt(t, d, 3000, soldLine{itemID: 1, quantity: 2, cost: 2114})
	saleID := soldAt(t, d, 4000, soldLine{itemID: 1, quantity: 3, cost: 3172})
	fits, over := notesAtTheLimit()
	lines := []NewRefundLine{{SaleLineNo: 1, Quantity: 1}}

	made, _, err := r.Create(t.Context(), actor, "key-1", NewRefund{SaleID: saleID, Note: noteSent, Lines: lines})
	if err != nil || made.Note != noteKept {
		t.Fatalf("Create = %q, %v, want the note %q", made.Note, err, noteKept)
	}
	again, replayed, err := r.Create(t.Context(), actor, "key-1", NewRefund{SaleID: saleID, Note: noteKept, Lines: lines})
	if err != nil || !replayed || again.ID != made.ID {
		t.Errorf("Create of the same note with LF = %d, replayed %t, %v, want the first refund replayed", again.ID, replayed, err)
	}
	for _, bad := range []string{"a\x00b", "a\x07b", "a\vb", over} {
		_, _, err := r.Create(t.Context(), actor, "", NewRefund{SaleID: saleID, Note: bad, Lines: lines})
		if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
			t.Errorf("Create with note %q = %v, want the note refused", bad, err)
		}
	}

	edited, err := r.Edit(t.Context(), actor, made.ID, 1, EditRefund{Note: " " + fits + " ", Lines: lines})
	if err != nil || edited.Note != strings.Replace(fits, "\r\n", "\n", 1) {
		t.Fatalf("Edit = %q, %v, want the note of 500 code points with an LF", edited.Note, err)
	}
	for _, bad := range []string{"a\x00b", "a\x07b", "a\vb", over} {
		_, err := r.Edit(t.Context(), actor, made.ID, 2, EditRefund{Note: bad, Lines: lines})
		if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
			t.Errorf("Edit with note %q = %v, want the note refused", bad, err)
		}
	}
}

func TestCreateRefundOfTheWorkedExample(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	// 3 at 10.00 and 4 at 11.00 make Q 7 and V 7400. The sales of 2, 3 and 2
	// cost 2114, 3172 and 2114, the third dated after the refunds to come.
	boughtAt(t, d, 1000, 1, 3, 1000)
	boughtAt(t, d, 2000, 1, 4, 1100)
	soldAt(t, d, 3000, soldLine{itemID: 1, quantity: 2, cost: 2114})
	second := soldAt(t, d, 4000, soldLine{itemID: 1, quantity: 3, cost: 3172})
	third := soldAt(t, d, later(), soldLine{itemID: 1, quantity: 2, cost: 2114})

	refund, replayed, err := r.Create(t.Context(), actor, "", NewRefund{
		SaleID: second, Note: "  damaged  ", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}},
	})
	if err != nil || replayed {
		t.Fatalf("Create = %v, replayed %t", err, replayed)
	}
	wantLine := RefundLine{LineNo: 1, SaleLineNo: 1, ItemID: 1, Quantity: 1, UnitPrice: 1500, LineTotal: 1500, Version: 1}
	if refund.SaleID != second || refund.Note != "damaged" || refund.Version != 1 || refund.Total != 1500 ||
		!refund.VoidedAt.IsZero() || refund.MadeByID != actor.UserID || !slices.Equal(refund.Lines, []RefundLine{wantLine}) {
		t.Fatalf("refund = %+v, want 1 unit of sale %d at 15.00, version 1, by the actor", refund, second)
	}
	if stored := mustLoadRefund(t, d, refund.ID); !reflect.DeepEqual(stored, refund) {
		t.Errorf("stored refund = %+v, want %+v as returned", stored, refund)
	}

	sale := mustLoadSale(t, d, second)
	if l := sale.Lines[0]; sale.Version != 2 || l.Refunded != 1 || l.Cause != "refund" || l.Version != 2 || l.Quantity != 3 {
		t.Errorf("sale at version %d, line = %+v; want version 2 and the line refunded 1 of 3 by a refund at version 2", sale.Version, l)
	}
	if l := saleLine(t, d, second, 1); l.cost != 3172 {
		t.Errorf("refunded line costs %d, want 3172 as before", l.cost)
	}
	// Before the refund Q is 7 - 2 - 3 = 2 and V is 7400 - 2114 - 3172 =
	// 2114. The refund brings back 1 of 3 units at 3172 x 1 / 3 = 1057.33,
	// so 1057: Q 3, V 3171. The third sale costs 2 x 3171 / 3 = 2114, as
	// stored, so it is not re-costed, and leaves Q 1 and V 1057.
	if l := saleLine(t, d, third, 1); l != (storedLine{cost: 2114, version: 1}) {
		t.Errorf("third sale's line = %+v, want 2114 at version 1, untouched", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 1, Value: 1057}) {
		t.Errorf("stock = %+v, want 1 worth 1057", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "refund.create", resource: "refunds", resourceID: refund.ID, version: 1}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{{name: "sale.refunded", resource: "sales", resourceID: second, version: 2}}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}

	// The second refund brings back 2 more at 3172 x 3 / 3 - 1057 = 2115:
	// Q 5, V 5286. The third sale costs 2 x 5286 / 5 = 2114.4, so 2114
	// again, and leaves Q 3 and V 3172.
	if _, _, err := r.Create(t.Context(), actor, "", refundOf(second, 1, 2)); err != nil {
		t.Fatalf("second Create = %v", err)
	}
	sale = mustLoadSale(t, d, second)
	if l := sale.Lines[0]; sale.Version != 3 || l.Refunded != 3 || l.Cause != "refund" || l.Version != 3 {
		t.Errorf("sale at version %d, line = %+v; want version 3 and the line refunded 3 by a refund", sale.Version, l)
	}
	if l := saleLine(t, d, third, 1); l != (storedLine{cost: 2114, version: 1}) {
		t.Errorf("third sale's line = %+v, want 2114 at version 1, untouched", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3172}) {
		t.Errorf("stock = %+v, want 3 worth 3172", got)
	}
	wantEffects = append(wantEffects, effect{name: "sale.refunded", resource: "sales", resourceID: second, version: 3})
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}

	before := refundWrites(t, d)
	_, _, err = r.Create(t.Context(), actor, "", refundOf(second, 1, 1))
	if got := fieldNames(t, err); !slices.Equal(got, []string{"lines/0/quantity"}) {
		t.Errorf("refused fields = %v, want the quantity of line 0, as all 3 are refunded", got)
	}
	if got := refundWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v", got, before)
	}
	if n := count(t, d, "refunds"); n != 2 {
		t.Errorf("%d refunds, want 2", n)
	}
}

func TestARefundDatedBeforeALaterSaleRecostsIt(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	// 3 at 10.00, a sale of 2 at 2000, 4 at 11.00 (Q 5, V 5400), a sale of 2
	// at 2160 (Q 3, V 3240) and one dated after the refund at 2160.
	boughtAt(t, d, 1000, 1, 3, 1000)
	first := soldAt(t, d, 2000, soldLine{itemID: 1, quantity: 2, cost: 2000})
	boughtAt(t, d, 3000, 1, 4, 1100)
	soldAt(t, d, 4000, soldLine{itemID: 1, quantity: 2, cost: 2160})
	at := later()
	last := soldAt(t, d, at, soldLine{itemID: 1, quantity: 2, cost: 2160})

	// The refund brings back 1 of the first sale's 2 units at 1000: Q 4, V
	// 4240. The last sale then costs 2 x 4240 / 4 = 2120 and leaves Q 2 and
	// V 2120.
	timeline, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}

	got := mustRefundNow(t, d, first, NewRefundLine{SaleLineNo: 1, Quantity: 1})

	if l := saleLine(t, d, last, 1); l != (storedLine{cost: 2120, cause: "recost", version: 2}) {
		t.Errorf("last sale's line = %+v, want 2120 by a recost at version 2", l)
	}
	wantEffects := []effect{
		{name: "sale.refunded", resource: "sales", resourceID: first, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: last, version: 2},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 2120}) {
		t.Errorf("stock = %+v, want 2 worth 2120", got)
	}

	// The refund added in memory, at its stored date, is the row Create
	// stored, and plans the re-costs that were written.
	patched, err := patchTimeline(timeline, saleChange{Op: addRefund, DocumentID: first, LineNo: 1, At: got.CreatedAt.UnixMilli(), Quantity: 1})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planCascade(1, patched)
	if err != nil {
		t.Fatal(err)
	}
	if want := []recost{{Kind: kindSale, DocumentID: last, LineNo: 1, Old: 2160, New: 2120}}; !slices.Equal(plan.Recosts, want) {
		t.Errorf("re-costs = %+v, want %+v", plan.Recosts, want)
	}
	for i, row := range patched {
		switch {
		case row.DocumentID == pendingRefundID:
			patched[i].DocumentID, patched[i].LineNo = got.ID, 1
		case row.Kind == kindSale && row.DocumentID == last:
			patched[i].LineCost = 2120
		}
	}
	stored, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stored, patched) {
		t.Errorf("stored timeline = %+v, want %+v", stored, patched)
	}
}

func TestPreviewRefundCreateDatesTheRefundAfterEverySale(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	// 3 at 10.00 and a sale of 2 at 2000 leave 1 worth 1000, and a sale dated
	// an hour from now takes it.
	boughtAt(t, d, 1000, 1, 3, 1000)
	first := soldAt(t, d, 2000, soldLine{itemID: 1, quantity: 2, cost: 2000})
	soldAt(t, d, later(), soldLine{itemID: 1, quantity: 1, cost: 1000})
	before := refundWrites(t, d)

	// The refund goes after that sale, so it re-costs nothing and leaves the
	// 1 unit it brings back, at 1000.
	pv, err := r.PreviewCreate(t.Context(), actor, "", refundOf(first, 1, 1))
	if err != nil {
		t.Fatalf("PreviewCreate = %v", err)
	}
	if len(pv.Sales) != 0 {
		t.Errorf("preview sales = %+v, want none", pv.Sales)
	}
	if len(pv.Items) != 1 || pv.Items[0].ItemID != 1 || pv.Items[0].After != (costing.Stock{Quantity: 1, Value: 1000}) {
		t.Errorf("preview items = %+v, want item 1 left with 1 worth 1000", pv.Items)
	}
	if got := refundWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}
}

func TestCreateRefundRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare changes the shop before the refund of in(saleID).
		prepare      func(t *testing.T, d *db.DB, s *Sales, saleID int64)
		in           func(saleID int64) NewRefund
		wantErr      error
		wantFields   []string
		wantRefusals []string
	}{
		{
			name:    "an unknown sale",
			in:      func(saleID int64) NewRefund { return refundOf(saleID+100, 1, 1) },
			wantErr: ErrNoSale,
		},
		{
			name: "a voided sale",
			prepare: func(t *testing.T, d *db.DB, s *Sales, saleID int64) {
				if _, err := s.Void(t.Context(), actor, saleID, 1); err != nil {
					t.Fatal(err)
				}
			},
			in:      func(saleID int64) NewRefund { return refundOf(saleID, 1, 1) },
			wantErr: ErrSaleVoided,
		},
		{
			name: "a voided sale with a bad value",
			prepare: func(t *testing.T, d *db.DB, s *Sales, saleID int64) {
				if _, err := s.Void(t.Context(), actor, saleID, 1); err != nil {
					t.Fatal(err)
				}
			},
			in:         func(saleID int64) NewRefund { return refundOf(saleID, 1, 0) },
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name:       "an unknown line number",
			in:         func(saleID int64) NewRefund { return refundOf(saleID, 3, 1) },
			wantFields: []string{"lines/0/sale_line_no"},
		},
		{
			name: "a line an edit removed",
			prepare: func(t *testing.T, d *db.DB, s *Sales, saleID int64) {
				if _, err := s.Edit(t.Context(), actor, saleID, editSale(1, sell(1, 3, "15.00"))); err != nil {
					t.Fatal(err)
				}
			},
			in:         func(saleID int64) NewRefund { return refundOf(saleID, 2, 1) },
			wantFields: []string{"lines/0/sale_line_no"},
		},
		{
			name: "the same line twice",
			in: func(saleID int64) NewRefund {
				return NewRefund{SaleID: saleID, Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}, {SaleLineNo: 1, Quantity: 1}}}
			},
			wantFields: []string{"lines/1/sale_line_no"},
		},
		{
			name:       "a quantity of 0",
			in:         func(saleID int64) NewRefund { return refundOf(saleID, 1, 0) },
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name:       "a quantity over the line's",
			in:         func(saleID int64) NewRefund { return refundOf(saleID, 1, 4) },
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name: "every bad value named",
			in: func(saleID int64) NewRefund {
				return NewRefund{SaleID: saleID, Note: strings.Repeat("n", 501), Lines: []NewRefundLine{
					{SaleLineNo: 9, Quantity: 0}, {SaleLineNo: 2, Quantity: 3}, {SaleLineNo: 1, Quantity: 1},
				}}
			},
			wantFields: []string{"note", "lines/0/sale_line_no", "lines/0/quantity", "lines/1/quantity"},
		},
		{
			name:       "no lines",
			in:         func(saleID int64) NewRefund { return NewRefund{SaleID: saleID} },
			wantFields: []string{"lines"},
		},
		{
			name: "more lines than 200",
			in: func(saleID int64) NewRefund {
				in := NewRefund{SaleID: saleID}
				for range 201 {
					in.Lines = append(in.Lines, NewRefundLine{SaleLineNo: 1, Quantity: 1})
				}
				return in
			},
			wantFields: []string{"lines"},
		},
		{
			name: "a note too long",
			in: func(saleID int64) NewRefund {
				in := refundOf(saleID, 1, 1)
				in.Note = strings.Repeat("n", 501)
				return in
			},
			wantFields: []string{"note"},
		},
		{
			name: "a note with a control character",
			in: func(saleID int64) NewRefund {
				in := refundOf(saleID, 1, 1)
				in.Note = "torn\x07box"
				return in
			},
			wantFields: []string{"note"},
		},
		{
			name: "lines of archived items",
			prepare: func(t *testing.T, d *db.DB, s *Sales, saleID int64) {
				exec(t, d, "UPDATE items SET archived_at = 5")
			},
			in: func(saleID int64) NewRefund {
				return NewRefund{SaleID: saleID, Lines: []NewRefundLine{{SaleLineNo: 2, Quantity: 1}, {SaleLineNo: 1, Quantity: 1}}}
			},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived 0 B", "archived 1 A"},
		},
		{
			name: "an archived item with a bad value",
			prepare: func(t *testing.T, d *db.DB, s *Sales, saleID int64) {
				exec(t, d, "UPDATE items SET archived_at = 5")
			},
			in:         func(saleID int64) NewRefund { return refundOf(saleID, 1, 0) },
			wantFields: []string{"lines/0/quantity"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s, r, sale := refundShop(t)
			if tt.prepare != nil {
				tt.prepare(t, d, s, sale.ID)
			}
			before := refundWrites(t, d)
			_, _, err := r.Create(t.Context(), actor, "key-1", tt.in(sale.ID))
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantFields != nil {
				if got := fieldNames(t, err); !slices.Equal(got, tt.wantFields) {
					t.Errorf("refused fields = %v, want %v", got, tt.wantFields)
				}
			}
			if got := saleRefusals(err); !slices.Equal(got, tt.wantRefusals) {
				t.Errorf("refusals = %v, want %v", got, tt.wantRefusals)
			}
			if got := refundWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing, key included", got, before)
			}
			if _, err := r.PreviewCreate(t.Context(), actor, "", tt.in(sale.ID)); err == nil {
				t.Error("PreviewCreate accepted what Create refused")
			}
		})
	}
}

func TestCreateRefundOverAStockLimitIsRefused(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	boughtAt(t, d, 1000, 1, costing.MaxQuantity, 1)
	saleID := soldAt(t, d, 2000, soldLine{itemID: 1, quantity: 1, cost: 1})
	boughtAt(t, d, 3000, 1, 1, 1)
	before := refundWrites(t, d)

	_, _, err := r.Create(t.Context(), actor, "", refundOf(saleID, 1, 1))
	le, ok := errors.AsType[*TimelineLimitError](err)
	if !ok || le.Limit != LimitQuantity || le.DocumentKind != kindRefund || le.ItemID != 1 {
		t.Fatalf("error = %v, want the quantity limit of item 1 passed at the refund", err)
	}
	if got := refundWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v", got, before)
	}
	_, err = r.PreviewCreate(t.Context(), actor, "", refundOf(saleID, 1, 1))
	if le, ok := errors.AsType[*TimelineLimitError](err); !ok || le.Limit != LimitQuantity || le.DocumentID != pendingRefundID {
		t.Errorf("preview error = %v, want the quantity limit passed at the refund to be", err)
	}
}

func TestCreateRefundReplaysAKeyUsedForTheSameRequest(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	first, replayed, err := r.Create(t.Context(), actor, "key-1", NewRefund{SaleID: sale.ID, Note: "torn", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}}})
	if err != nil || replayed {
		t.Fatalf("first Create = %v, replayed %t", err, replayed)
	}
	before := refundWrites(t, d)

	second, replayed, err := r.Create(t.Context(), actor, "key-1", NewRefund{SaleID: sale.ID, Note: " torn ", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}}})
	if err != nil || !replayed {
		t.Fatalf("second Create = %v, replayed %t; want a replay", err, replayed)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("replay = %+v, want %+v", second, first)
	}
	if got := refundWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a replay writes nothing and records no action", got, before)
	}
}

func TestPreviewCreateRefundOfAKeyUsedForTheSameRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		key        string
		in         func(saleID int64) NewRefund
		wantErr    error
		wantFields []string
	}{
		{"the same request is empty", "key-1", func(saleID int64) NewRefund { return refundOf(saleID, 1, 3) }, nil, nil},
		{"another request is refused", "key-1", func(saleID int64) NewRefund { return refundOf(saleID, 1, 2) }, idempotency.ErrKeyReused, nil},
		{"a new key is refused as the units are gone", "key-2", func(saleID int64) NewRefund { return refundOf(saleID, 1, 3) }, nil, []string{"lines/0/quantity"}},
		{"no key is refused as the units are gone", "", func(saleID int64) NewRefund { return refundOf(saleID, 1, 3) }, nil, []string{"lines/0/quantity"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, r, sale := refundShop(t)
			// The first refund takes the last units of the sale's first line.
			if _, _, err := r.Create(t.Context(), actor, "key-1", refundOf(sale.ID, 1, 3)); err != nil {
				t.Fatal(err)
			}
			before := refundWrites(t, d)
			pv, err := r.PreviewCreate(t.Context(), actor, tt.key, tt.in(sale.ID))
			switch {
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("PreviewCreate = %v, want %v", err, tt.wantErr)
				}
			case tt.wantFields != nil:
				if got := fieldNames(t, err); !slices.Equal(got, tt.wantFields) {
					t.Errorf("refused fields = %v, want %v", got, tt.wantFields)
				}
			case err != nil || !reflect.DeepEqual(pv, Preview{}):
				t.Errorf("PreviewCreate = %+v, %v; want an empty preview and no error", pv, err)
			}
			if got := refundWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
			}
		})
	}
}

func TestCreateRefundRefusesAKeyUsedForAnotherRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   func(saleID int64) NewRefund
	}{
		{"another quantity", func(saleID int64) NewRefund { return refundOf(saleID, 1, 2) }},
		{"another line", func(saleID int64) NewRefund { return refundOf(saleID, 2, 1) }},
		{"another note", func(saleID int64) NewRefund {
			in := refundOf(saleID, 1, 1)
			in.Note = "other"
			return in
		}},
		{"another sale", func(saleID int64) NewRefund { return refundOf(saleID+100, 1, 1) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, r, sale := refundShop(t)
			if _, _, err := r.Create(t.Context(), actor, "key-1", refundOf(sale.ID, 1, 1)); err != nil {
				t.Fatal(err)
			}
			before := refundWrites(t, d)
			_, _, err := r.Create(t.Context(), actor, "key-1", tt.in(sale.ID))
			if !errors.Is(err, idempotency.ErrKeyReused) {
				t.Errorf("error = %v, want ErrKeyReused", err)
			}
			if got := refundWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v", got, before)
			}
		})
	}
}

func TestCreateRefundRecordsOneActionWithTheSaleItRefunds(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	effectsBefore := effects(t, d)
	refund, _, err := r.Create(t.Context(), actor, "", NewRefund{SaleID: sale.ID, Lines: []NewRefundLine{{SaleLineNo: 2, Quantity: 1}, {SaleLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "refund.create", resource: "refunds", resourceID: refund.ID, version: 1}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	// Both lines take the sale's one new version.
	want := append(effectsBefore, effect{name: "sale.refunded", resource: "sales", resourceID: sale.ID, version: 2})
	if got := effects(t, d); !slices.Equal(got, want) {
		t.Errorf("effects = %+v, want %+v", got, want)
	}
	stored := mustLoadSale(t, d, sale.ID)
	if stored.Version != 2 || stored.Lines[0].Refunded != 2 || stored.Lines[1].Refunded != 1 ||
		stored.Lines[0].Version != 2 || stored.Lines[1].Version != 2 {
		t.Errorf("sale = %+v, want both lines refunded at version 2", stored)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 4, Value: 4000}) {
		t.Errorf("stock of A = %+v, want 4 worth 4000", got)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 4, Value: 4000}) {
		t.Errorf("stock of B = %+v, want 4 worth 4000", got)
	}
}

func TestCreateRefundWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, r, sale := refundShop(t)
	before := refundWrites(t, d)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, _, err := r.Create(t.Context(), actor, "key-1", refundOf(sale.ID, 1, 1))
	if err == nil {
		t.Fatal("the refund was stored although its audit row could not be written")
	}
	if got := refundWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, stock and key included", got, before)
	}
	if got := mustLoadSale(t, d, sale.ID); got.Version != 1 || got.Lines[0].Refunded != 0 {
		t.Errorf("sale = %+v, want it at version 1 with nothing refunded", got)
	}
}
