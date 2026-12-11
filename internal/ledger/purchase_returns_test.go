package ledger

import (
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

// returnWritten counts every table a return's create writes to, and the
// stock it changes.
type returnWritten struct {
	returns, lines, purchaseHistory, purchaseLineHistory, saleLineHistory, keys, actions, effects int
	stock                                                                                         [2]costing.Stock
}

func returnWrites(t *testing.T, d *db.DB) returnWritten {
	t.Helper()
	return returnWritten{
		returns: count(t, d, "purchase_returns"), lines: count(t, d, "purchase_return_lines"),
		purchaseHistory: count(t, d, "purchases_history"), purchaseLineHistory: count(t, d, "purchase_lines_history"),
		saleLineHistory: count(t, d, "sale_lines_history"),
		keys:            count(t, d, "idempotency"), actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [2]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2)},
	}
}

func mustLoadPurchaseReturn(t *testing.T, d *db.DB, id int64) PurchaseReturn {
	t.Helper()
	r, err := loadPurchaseReturn(t.Context(), d, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// returnOf is a new return of the purchase purchaseID sending back quantity
// units of its line lineNo.
func returnOf(purchaseID, lineNo, quantity int64) NewPurchaseReturn {
	return NewPurchaseReturn{PurchaseID: purchaseID, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: lineNo, Quantity: quantity}}}
}

// jan is hour o'clock on the day of January 2026, in Unix milliseconds.
func jan(day, hour int) int64 {
	return time.Date(2026, time.January, day, hour, 0, 0, 0, time.UTC).UnixMilli()
}

// returnExample stores the worked example of a return: 5 units at 10 on
// January 1 and 5 at 2 on January 2, Q 10 and V 60, then a sale of 5 on
// January 3 costing 5 x 60 / 10 = 30. It returns the purchases and the sale.
func returnExample(t *testing.T, d *db.DB) (int64, int64, int64) {
	t.Helper()
	p1 := boughtAt(t, d, jan(1, 0), 1, 5, 10)
	p2 := boughtAt(t, d, jan(2, 0), 1, 5, 2)
	sale := soldAt(t, d, jan(3, 0), soldLine{itemID: 1, quantity: 5, cost: 30})
	return p1, p2, sale
}

// returnShop is a store with one purchase of 5 units of item A and 5 of item
// B, both at 10.00. It returns the purchase's ID.
func returnShop(t *testing.T) (*db.DB, *PurchaseReturns, int64) {
	t.Helper()
	d, p := openShop(t)
	return d, NewPurchaseReturns(d), mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "10.00"))
}

func TestPurchaseReturnStoresANoteWithLineBreaksAndTabsAsLF(t *testing.T) {
	t.Parallel()
	_, r, purchaseID := returnShop(t)
	fits, over := notesAtTheLimit()
	lines := []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}}

	made, _, err := r.Create(t.Context(), actor, "key-1", NewPurchaseReturn{PurchaseID: purchaseID, Note: noteSent, Lines: lines})
	if err != nil || made.Note != noteKept {
		t.Fatalf("Create = %q, %v, want the note %q", made.Note, err, noteKept)
	}
	again, replayed, err := r.Create(t.Context(), actor, "key-1", NewPurchaseReturn{PurchaseID: purchaseID, Note: noteKept, Lines: lines})
	if err != nil || !replayed || again.ID != made.ID {
		t.Errorf("Create of the same note with LF = %d, replayed %t, %v, want the first return replayed", again.ID, replayed, err)
	}
	for _, bad := range []string{"a\x00b", "a\x07b", "a\vb", over} {
		_, _, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{PurchaseID: purchaseID, Note: bad, Lines: lines})
		if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
			t.Errorf("Create with note %q = %v, want the note refused", bad, err)
		}
	}

	edited, err := r.Edit(t.Context(), actor, made.ID, 1, EditPurchaseReturn{Note: " " + fits + " ", Lines: lines})
	if err != nil || edited.Note != strings.Replace(fits, "\r\n", "\n", 1) {
		t.Fatalf("Edit = %q, %v, want the note of 500 code points with an LF", edited.Note, err)
	}
	for _, bad := range []string{"a\x00b", "a\x07b", "a\vb", over} {
		_, err := r.Edit(t.Context(), actor, made.ID, 2, EditPurchaseReturn{Note: bad, Lines: lines})
		if err == nil || !slices.Equal(fieldNames(t, err), []string{"note"}) {
			t.Errorf("Edit with note %q = %v, want the note refused", bad, err)
		}
	}
}

func TestCreatePurchaseReturnOfTheWorkedExample(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, sale := returnExample(t, d)

	ret, replayed, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{
		PurchaseID: p1, Note: "  faulty  ", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 5}},
	})
	if err != nil || replayed {
		t.Fatalf("Create = %v, replayed %t", err, replayed)
	}
	wantLine := PurchaseReturnLine{LineNo: 1, PurchaseLineNo: 1, ItemID: 1, Quantity: 5, UnitCost: 10, LineTotal: 50, Version: 1}
	if ret.PurchaseID != p1 || ret.Note != "faulty" || ret.Version != 1 || ret.Total != 50 ||
		!ret.VoidedAt.IsZero() || ret.MadeByID != actor.UserID || !slices.Equal(ret.Lines, []PurchaseReturnLine{wantLine}) {
		t.Fatalf("return = %+v, want 5 units of purchase %d at 10, version 1, by the actor", ret, p1)
	}
	if stored := mustLoadPurchaseReturn(t, d, ret.ID); !reflect.DeepEqual(stored, ret) {
		t.Errorf("stored return = %+v, want %+v as returned", stored, ret)
	}

	purchase := mustLoad(t, d, p1)
	l := purchase.Lines[0]
	if purchase.Version != 2 || l.Returned != 5 || l.Cause != "return" || l.Version != 2 || l.Quantity != 5 || l.UnitCost != 10 {
		t.Errorf("purchase at version %d, line = %+v; want version 2 and the line's 5 at 10 all returned by a return at version 2", purchase.Version, l)
	}
	// With P1 gone the sale takes all of P2: 5 x 10 / 5 = 10, and leaves
	// nothing.
	if l := saleLine(t, d, sale, 1); l != (storedLine{cost: 10, cause: "recost", version: 2}) {
		t.Errorf("sale's line = %+v, want 10 by a recost at version 2", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none", got)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "return.create", resource: "returns", resourceID: ret.ID, version: 1}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	wantEffects := []effect{
		{name: "purchase.returned", resource: "purchases", resourceID: p1, version: 2},
		{name: "cost.recosted", resource: "sales", resourceID: sale, version: 2},
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}

	before := returnWrites(t, d)
	_, _, err = r.Create(t.Context(), actor, "", returnOf(p1, 1, 1))
	if got := fieldNames(t, err); !slices.Equal(got, []string{"lines/0/quantity"}) {
		t.Errorf("refused fields = %v, want the quantity of line 0, as all 5 are returned", got)
	}
	if got := returnWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v", got, before)
	}
}

func TestCreatePurchaseReturnRecostsTheLaterSales(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, sale := returnExample(t, d)
	in := returnOf(p1, 1, 2)

	// 2 of P1's 5 sent back leave 3 at 10 and 5 at 2: Q 8, V 40. The sale
	// then costs 5 x 40 / 8 = 25 and leaves Q 3 and V 15.
	timeline, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	before := returnWrites(t, d)
	pv, err := r.PreviewCreate(t.Context(), actor, "", in)
	if err != nil {
		t.Fatalf("PreviewCreate = %v", err)
	}
	wantSales := []PreviewSale{{SaleID: sale, At: time.UnixMilli(jan(3, 0)), Old: 30, New: 25}}
	if !reflect.DeepEqual(pv.Sales, wantSales) {
		t.Errorf("preview sales = %+v, want %+v", pv.Sales, wantSales)
	}
	if len(pv.Items) != 1 || pv.Items[0].ItemID != 1 || pv.Items[0].After != (costing.Stock{Quantity: 3, Value: 15}) {
		t.Errorf("preview items = %+v, want item 1 left with 3 worth 15", pv.Items)
	}
	if got := returnWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
	}

	if _, _, err := r.Create(t.Context(), actor, "", in); err != nil {
		t.Fatalf("Create = %v", err)
	}
	if l := saleLine(t, d, sale, 1); l != (storedLine{cost: 25, cause: "recost", version: 2}) {
		t.Errorf("sale's line = %+v, want 25 by a recost at version 2", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 15}) {
		t.Errorf("stock = %+v, want 3 worth 15", got)
	}

	// The return taken off in memory is what Create stored, and plans the
	// re-costs Create wrote.
	patched, err := patchTimeline(timeline, saleChange{Op: addReturn, DocumentID: p1, LineNo: 1, Quantity: 2})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planCascade(1, patched)
	if err != nil {
		t.Fatal(err)
	}
	if want := []recost{{Kind: kindSale, DocumentID: sale, LineNo: 1, Old: 30, New: 25}}; !slices.Equal(plan.Recosts, want) {
		t.Errorf("re-costs = %+v, want %+v", plan.Recosts, want)
	}
	for i, row := range patched {
		if row.Kind == kindSale && row.DocumentID == sale {
			patched[i].LineCost = 25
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

func TestCreatePurchaseReturnThatRunsAnEarlierSaleShortIsRefused(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	// P1's 5 units are sold before P2 comes in, so without them the sale
	// takes 5 from nothing.
	p1 := boughtAt(t, d, jan(1, 0), 1, 5, 10)
	sale := soldAt(t, d, jan(1, 12), soldLine{itemID: 1, quantity: 5, cost: 50})
	boughtAt(t, d, jan(2, 0), 1, 5, 2)
	before := returnWrites(t, d)

	_, _, err := r.Create(t.Context(), actor, "key-1", returnOf(p1, 1, 5))
	se, ok := errors.AsType[*ShortfallError](err)
	if !ok || se.ItemID != 1 || !se.At.Equal(time.UnixMilli(jan(1, 12))) || se.DocumentKind != kindSale || se.DocumentID != sale || se.Stock != -5 {
		t.Fatalf("error = %v, want item 1 run short to -5 at the sale of January 1 12:00", err)
	}
	if !errors.Is(err, ErrNotEnoughStock) {
		t.Errorf("error = %v, want it to match ErrNotEnoughStock", err)
	}
	if got := returnWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, key included", got, before)
	}
	if l := mustLoad(t, d, p1).Lines[0]; l.Returned != 0 || l.Version != 1 {
		t.Errorf("purchase line = %+v, want nothing returned at version 1", l)
	}
	_, err = r.PreviewCreate(t.Context(), actor, "", returnOf(p1, 1, 5))
	if se, ok := errors.AsType[*ShortfallError](err); !ok || se.DocumentID != sale {
		t.Errorf("preview error = %v, want the sale %d run short", err, sale)
	}
}

func TestCreatePurchaseReturnRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prepare changes the shop before the return of in(purchaseID).
		prepare      func(t *testing.T, d *db.DB, purchaseID int64)
		in           func(purchaseID int64) NewPurchaseReturn
		wantErr      error
		wantFields   []string
		wantRefusals []string
	}{
		{
			name:    "an unknown purchase",
			in:      func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID+100, 1, 1) },
			wantErr: ErrNoPurchase,
		},
		{
			name: "a voided purchase",
			prepare: func(t *testing.T, d *db.DB, purchaseID int64) {
				if _, err := NewPurchases(d).Void(t.Context(), actor, purchaseID, 1); err != nil {
					t.Fatal(err)
				}
			},
			in:      func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 1) },
			wantErr: ErrVoided,
		},
		{
			name: "a voided purchase with a bad value",
			prepare: func(t *testing.T, d *db.DB, purchaseID int64) {
				if _, err := NewPurchases(d).Void(t.Context(), actor, purchaseID, 1); err != nil {
					t.Fatal(err)
				}
			},
			in:         func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 0) },
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name:       "an unknown line number",
			in:         func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 3, 1) },
			wantFields: []string{"lines/0/purchase_line_no"},
		},
		{
			name: "a line an edit removed",
			prepare: func(t *testing.T, d *db.DB, purchaseID int64) {
				if _, err := NewPurchases(d).Edit(t.Context(), actor, purchaseID, edit(1, buy(1, 5, "10.00"))); err != nil {
					t.Fatal(err)
				}
			},
			in:         func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 2, 1) },
			wantFields: []string{"lines/0/purchase_line_no"},
		},
		{
			name: "the same line twice",
			in: func(purchaseID int64) NewPurchaseReturn {
				return NewPurchaseReturn{PurchaseID: purchaseID, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}, {PurchaseLineNo: 1, Quantity: 1}}}
			},
			wantFields: []string{"lines/1/purchase_line_no"},
		},
		{
			name:       "a quantity of 0",
			in:         func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 0) },
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name:       "a quantity over the line's",
			in:         func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 6) },
			wantFields: []string{"lines/0/quantity"},
		},
		{
			name: "a quantity over what is left of the line",
			prepare: func(t *testing.T, d *db.DB, purchaseID int64) {
				if _, _, err := NewPurchaseReturns(d).Create(t.Context(), actor, "", returnOf(purchaseID, 2, 3)); err != nil {
					t.Fatal(err)
				}
			},
			in: func(purchaseID int64) NewPurchaseReturn {
				return NewPurchaseReturn{PurchaseID: purchaseID, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 5}, {PurchaseLineNo: 2, Quantity: 3}}}
			},
			wantFields: []string{"lines/1/quantity"},
		},
		{
			name: "every bad value named",
			in: func(purchaseID int64) NewPurchaseReturn {
				return NewPurchaseReturn{PurchaseID: purchaseID, Note: strings.Repeat("n", 501), Lines: []NewPurchaseReturnLine{
					{PurchaseLineNo: 9, Quantity: 0}, {PurchaseLineNo: 2, Quantity: 6}, {PurchaseLineNo: 1, Quantity: 1},
				}}
			},
			wantFields: []string{"note", "lines/0/purchase_line_no", "lines/0/quantity", "lines/1/quantity"},
		},
		{
			name:       "no lines",
			in:         func(purchaseID int64) NewPurchaseReturn { return NewPurchaseReturn{PurchaseID: purchaseID} },
			wantFields: []string{"lines"},
		},
		{
			name: "more lines than 200",
			in: func(purchaseID int64) NewPurchaseReturn {
				in := NewPurchaseReturn{PurchaseID: purchaseID}
				for range 201 {
					in.Lines = append(in.Lines, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
				}
				return in
			},
			wantFields: []string{"lines"},
		},
		{
			name: "a note too long",
			in: func(purchaseID int64) NewPurchaseReturn {
				in := returnOf(purchaseID, 1, 1)
				in.Note = strings.Repeat("n", 501)
				return in
			},
			wantFields: []string{"note"},
		},
		{
			name: "a note with a control character",
			in: func(purchaseID int64) NewPurchaseReturn {
				in := returnOf(purchaseID, 1, 1)
				in.Note = "torn\x07box"
				return in
			},
			wantFields: []string{"note"},
		},
		{
			name: "lines of archived items",
			prepare: func(t *testing.T, d *db.DB, purchaseID int64) {
				exec(t, d, "UPDATE items SET archived_at = 5")
			},
			in: func(purchaseID int64) NewPurchaseReturn {
				return NewPurchaseReturn{PurchaseID: purchaseID, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 2, Quantity: 1}, {PurchaseLineNo: 1, Quantity: 1}}}
			},
			wantErr:      ErrArchived,
			wantRefusals: []string{"archived 0 B", "archived 1 A"},
		},
		{
			name: "an archived item with a bad value",
			prepare: func(t *testing.T, d *db.DB, purchaseID int64) {
				exec(t, d, "UPDATE items SET archived_at = 5")
			},
			in:         func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 0) },
			wantFields: []string{"lines/0/quantity"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, r, purchaseID := returnShop(t)
			if tt.prepare != nil {
				tt.prepare(t, d, purchaseID)
			}
			before := returnWrites(t, d)
			_, _, err := r.Create(t.Context(), actor, "key-1", tt.in(purchaseID))
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantFields != nil {
				if got := fieldNames(t, err); !slices.Equal(got, tt.wantFields) {
					t.Errorf("refused fields = %v, want %v", got, tt.wantFields)
				}
			}
			if got := refusals(err); !slices.Equal(got, tt.wantRefusals) {
				t.Errorf("refusals = %v, want %v", got, tt.wantRefusals)
			}
			if got := returnWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing, key included", got, before)
			}
			if _, err := r.PreviewCreate(t.Context(), actor, "", tt.in(purchaseID)); err == nil {
				t.Error("PreviewCreate accepted what Create refused")
			}
		})
	}
}

func TestCreatePurchaseReturnReplaysAKeyUsedForTheSameRequest(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	first, replayed, err := r.Create(t.Context(), actor, "key-1", NewPurchaseReturn{PurchaseID: purchaseID, Note: "torn", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}}})
	if err != nil || replayed {
		t.Fatalf("first Create = %v, replayed %t", err, replayed)
	}
	before := returnWrites(t, d)

	second, replayed, err := r.Create(t.Context(), actor, "key-1", NewPurchaseReturn{PurchaseID: purchaseID, Note: "torn", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}}})
	if err != nil || !replayed {
		t.Fatalf("second Create = %v, replayed %t; want a replay", err, replayed)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("replay = %+v, want %+v", second, first)
	}
	if got := returnWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: a replay writes nothing and records no action", got, before)
	}
}

func TestPreviewCreatePurchaseReturnOfAKeyUsedForTheSameRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		key        string
		in         func(purchaseID int64) NewPurchaseReturn
		wantErr    error
		wantFields []string
	}{
		{"the same request is empty", "key-1", func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 5) }, nil, nil},
		{"another request is refused", "key-1", func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 4) }, idempotency.ErrKeyReused, nil},
		{"a new key is refused as the units are gone", "key-2", func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 5) }, nil, []string{"lines/0/quantity"}},
		{"no key is refused as the units are gone", "", func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 5) }, nil, []string{"lines/0/quantity"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, r, purchaseID := returnShop(t)
			// The first return takes the last units of the purchase's first line.
			if _, _, err := r.Create(t.Context(), actor, "key-1", returnOf(purchaseID, 1, 5)); err != nil {
				t.Fatal(err)
			}
			before := returnWrites(t, d)
			pv, err := r.PreviewCreate(t.Context(), actor, tt.key, tt.in(purchaseID))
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
			if got := returnWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: a preview writes nothing", got, before)
			}
		})
	}
}

func TestCreatePurchaseReturnRefusesAKeyUsedForAnotherRequest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   func(purchaseID int64) NewPurchaseReturn
	}{
		{"another quantity", func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 1, 2) }},
		{"another line", func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID, 2, 1) }},
		{"another note", func(purchaseID int64) NewPurchaseReturn {
			in := returnOf(purchaseID, 1, 1)
			in.Note = "other"
			return in
		}},
		{"another purchase", func(purchaseID int64) NewPurchaseReturn { return returnOf(purchaseID+100, 1, 1) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, r, purchaseID := returnShop(t)
			if _, _, err := r.Create(t.Context(), actor, "key-1", returnOf(purchaseID, 1, 1)); err != nil {
				t.Fatal(err)
			}
			before := returnWrites(t, d)
			_, _, err := r.Create(t.Context(), actor, "key-1", tt.in(purchaseID))
			if !errors.Is(err, idempotency.ErrKeyReused) {
				t.Errorf("error = %v, want ErrKeyReused", err)
			}
			if got := returnWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v", got, before)
			}
		})
	}
}

func TestCreatePurchaseReturnRecordsOneActionWithThePurchaseItReturns(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	effectsBefore := effects(t, d)
	ret, _, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{PurchaseID: purchaseID, Lines: []NewPurchaseReturnLine{
		{PurchaseLineNo: 2, Quantity: 1}, {PurchaseLineNo: 1, Quantity: 2},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "return.create", resource: "returns", resourceID: ret.ID, version: 1}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	// Both lines take the purchase's one new version.
	want := append(effectsBefore, effect{name: "purchase.returned", resource: "purchases", resourceID: purchaseID, version: 2})
	if got := effects(t, d); !slices.Equal(got, want) {
		t.Errorf("effects = %+v, want %+v", got, want)
	}
	stored := mustLoad(t, d, purchaseID)
	if stored.Version != 2 || stored.Lines[0].Returned != 2 || stored.Lines[1].Returned != 1 ||
		stored.Lines[0].Version != 2 || stored.Lines[1].Version != 2 {
		t.Errorf("purchase = %+v, want both lines returned at version 2", stored)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3000}) {
		t.Errorf("stock of A = %+v, want 3 worth 3000", got)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 4, Value: 4000}) {
		t.Errorf("stock of B = %+v, want 4 worth 4000", got)
	}
}

func TestCreatePurchaseReturnWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	before := returnWrites(t, d)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, _, err := r.Create(t.Context(), actor, "key-1", returnOf(purchaseID, 1, 1))
	if err == nil {
		t.Fatal("the return was stored although its audit row could not be written")
	}
	if got := returnWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, stock and key included", got, before)
	}
	if got := mustLoad(t, d, purchaseID); got.Version != 1 || got.Lines[0].Returned != 0 {
		t.Errorf("purchase = %+v, want it at version 1 with nothing returned", got)
	}
}
