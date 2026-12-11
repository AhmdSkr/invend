package ledger

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// editWritten counts every table an edit writes to, and the stock it
// changes.
type editWritten struct {
	purchases, lines, lineHistory, headerHistory, saleLineHistory, actions, effects int
	stock                                                                           [3]costing.Stock
}

func editWrites(t *testing.T, d *db.DB) editWritten {
	t.Helper()
	return editWritten{
		purchases: count(t, d, "purchases"), lines: count(t, d, "purchase_lines"),
		lineHistory: count(t, d, "purchase_lines_history"), headerHistory: count(t, d, "purchases_history"),
		saleLineHistory: count(t, d, "sale_lines_history"),
		actions:         count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [3]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2), stockOf(t, d, 3)},
	}
}

// recordedAction is an action as recorded.
type recordedAction struct {
	name, resource      string
	resourceID, version int64
}

func lastAction(t *testing.T, d *db.DB) recordedAction {
	t.Helper()
	var a recordedAction
	err := d.QueryRowContext(t.Context(), "SELECT action, resource, resource_id, version FROM action_audit ORDER BY id DESC LIMIT 1").
		Scan(&a.name, &a.resource, &a.resourceID, &a.version)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func mustLoad(t *testing.T, d *db.DB, id int64) Purchase {
	t.Helper()
	p, err := load(t.Context(), d, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// workedExample stores the worked example: 3 at 10.00, then 4 at 11.00, then
// sales of 2, 3 and 2. It returns the second purchase's ID and the sales.
func workedExample(t *testing.T, p *Purchases, s *Sales) (int64, []Sale) {
	t.Helper()
	mustBuy(t, p, buy(1, 3, "10.00"))
	p2 := mustBuy(t, p, buy(1, 4, "11.00"))
	sales := []Sale{mustSell(t, s, sell(1, 2, "15.00")), mustSell(t, s, sell(1, 3, "15.00")), mustSell(t, s, sell(1, 2, "15.00"))}
	return p2, sales
}

func edit(version int64, lines ...NewLine) PurchaseEdit {
	return PurchaseEdit{Version: version, Purchase: NewPurchase{Lines: lines}}
}

func TestEditRecostsTheLaterSalesOfTheWorkedExample(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)

	got, err := p.Edit(t.Context(), actor, p2, edit(1, buy(1, 4, "12.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Version != 2 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
		t.Fatalf("purchase = %+v, want version 2 last changed by the actor, with one line", got)
	}
	if l := got.Lines[0]; l.UnitCost != 1200 || l.Quantity != 4 || l.Cause != "edit" || l.Version != 2 || !l.RemovedAt.IsZero() {
		t.Errorf("line = %+v, want 4 at 1200 by an edit at version 2", l)
	}
	var keptCost, keptVersion int64
	err = d.QueryRowContext(t.Context(), "SELECT unit_cost, version FROM purchase_lines_history WHERE purchase_id = ?", p2).Scan(&keptCost, &keptVersion)
	if err != nil || keptCost != 1100 || keptVersion != 1 {
		t.Errorf("kept line = %d at version %d, %v; want 1100 at version 1", keptCost, keptVersion, err)
	}
	if n := count(t, d, "purchases_history"); n != 0 {
		t.Errorf("%d header rows kept, want none: the header did not change", n)
	}

	wantCosts := []int64{2229, 3343, 2228}
	wantEffects := []effect{}
	for i, sale := range sales {
		if got := saleLine(t, d, sale.ID, 1); got != (storedLine{cost: wantCosts[i], cause: "recost", version: 2}) {
			t.Errorf("sale %d line = %+v, want %d by a recost at version 2", sale.ID, got, wantCosts[i])
		}
		wantEffects = append(wantEffects, effect{name: "cost.recosted", resource: "sales", resourceID: sale.ID, version: 2})
	}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "purchase.edit", resource: "purchases", resourceID: p2, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{}) {
		t.Errorf("stock = %+v, want none", got)
	}
}

func TestPreviewEditShowsTheSalesItRecostsAndWritesNothing(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)
	before, purchase := editWrites(t, d), mustLoad(t, d, p2)

	got, err := p.PreviewEdit(t.Context(), p2, edit(1, buy(1, 4, "12.00")))
	if err != nil {
		t.Fatalf("PreviewEdit = %v", err)
	}
	want := Preview{
		Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{},
		Sales: []PreviewSale{
			{SaleID: sales[0].ID, At: sales[0].CreatedAt, Old: 2114, New: 2229},
			{SaleID: sales[1].ID, At: sales[1].CreatedAt, Old: 3172, New: 3343},
			{SaleID: sales[2].ID, At: sales[2].CreatedAt, Old: 2114, New: 2228},
		},
		Items: []PreviewItem{{ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs", Now: costing.Stock{}, After: costing.Stock{}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("preview = %+v, want %+v", got, want)
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoad(t, d, p2); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v after a preview, want %+v", got, purchase)
	}
}

func TestAnEditThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 4, "11.00"))
	before, purchase := editWrites(t, d), mustLoad(t, d, id)
	// The same cost, written another way.
	same := edit(1, buy(1, 4, "11"))

	got, err := p.Edit(t.Context(), actor, id, same)
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: no version and no action", got, before)
	}
	pv, err := p.PreviewEdit(t.Context(), id, same)
	if err != nil || pv.Sales == nil || pv.Items == nil || len(pv.Sales)+len(pv.Items) != 0 {
		t.Errorf("PreviewEdit = %+v, %v; want an empty preview", pv, err)
	}
}

func TestEditRefusesAMissingStaleVoidedOrBadPurchase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the purchase to edit
		// and the version to send.
		setup   func(t *testing.T, d *db.DB, p *Purchases) (int64, int64)
		lines   []NewLine
		wantErr error
		// wantFields are the refused fields of a *ValidationError.
		wantFields []string
	}{
		{
			name:    "not found",
			setup:   func(t *testing.T, d *db.DB, p *Purchases) (int64, int64) { return 99, 1 },
			lines:   []NewLine{buy(1, 1, "1")},
			wantErr: ErrNoPurchase,
		},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, d *db.DB, p *Purchases) (int64, int64) {
				id := mustBuy(t, p, buy(1, 3, "1"))
				if _, err := p.Edit(t.Context(), actor, id, edit(1, buy(1, 4, "1"))); err != nil {
					t.Fatal(err)
				}
				return id, 1
			},
			lines:   []NewLine{buy(1, 5, "1")},
			wantErr: ErrStale,
		},
		{
			name: "voided",
			setup: func(t *testing.T, d *db.DB, p *Purchases) (int64, int64) {
				id := mustBuy(t, p, buy(1, 3, "1"))
				exec(t, d, "UPDATE purchases SET voided_at = 5, version = 2, updated_at = 5 WHERE id = ?", id)
				return id, 2
			},
			lines:   []NewLine{buy(1, 4, "1")},
			wantErr: ErrVoided,
		},
		{
			name: "a quantity of zero",
			setup: func(t *testing.T, d *db.DB, p *Purchases) (int64, int64) {
				return mustBuy(t, p, buy(1, 3, "1")), 1
			},
			lines:      []NewLine{buy(1, 0, "1")},
			wantFields: []string{"lines/0/quantity"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p := openShop(t)
			id, version := tt.setup(t, d, p)
			before := editWrites(t, d)
			in := edit(version, tt.lines...)

			_, editErr := p.Edit(t.Context(), actor, id, in)
			_, previewErr := p.PreviewEdit(t.Context(), id, in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				if tt.wantFields != nil {
					if got := fieldNames(t, err); !slices.Equal(got, tt.wantFields) {
						t.Errorf("%s fields = %v, want %v", name, got, tt.wantFields)
					}
					continue
				}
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

func TestEditRefusesALineBelowWhatIsReturned(t *testing.T) {
	t.Parallel()
	quantityBelow := FieldError{Field: "lines/0/quantity", Reason: "this line has 2 returned; a quantity is at least 2"}
	removedB := FieldError{Field: "lines", Reason: "item B has 1 returned; void its returns before removing it"}
	tests := []struct {
		name       string
		lines      []NewLine
		wantFields []FieldError
	}{
		{
			name:       "a quantity below what is returned",
			lines:      []NewLine{buy(1, 1, "10.00"), buy(2, 5, "10.00")},
			wantFields: []FieldError{quantityBelow},
		},
		{
			name:       "a line with a live return removed",
			lines:      []NewLine{buy(1, 5, "10.00")},
			wantFields: []FieldError{removedB},
		},
		{
			name:       "every such line named together",
			lines:      []NewLine{buy(1, 1, "10.00")},
			wantFields: []FieldError{quantityBelow, removedB},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, r, id := returnShop(t)
			p := NewPurchases(d)
			mustReturn(t, r, id, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
			before, stored := editWrites(t, d), mustLoad(t, d, id)
			// The purchase is at version 2: one for the return.
			in := edit(2, tt.lines...)

			_, editErr := p.Edit(t.Context(), actor, id, in)
			_, previewErr := p.PreviewEdit(t.Context(), id, in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				ve, ok := errors.AsType[*ValidationError](err)
				if !ok {
					t.Fatalf("%s = %v, want a *ValidationError", name, err)
				}
				if !slices.Equal(ve.Fields, tt.wantFields) {
					t.Errorf("%s fields = %+v, want %+v", name, ve.Fields, tt.wantFields)
				}
			}
			if got := editWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
			if got := mustLoad(t, d, id); !reflect.DeepEqual(got, stored) {
				t.Errorf("purchase = %+v, want %+v as it was", got, stored)
			}
		})
	}
}

func TestEditKeepsALineAtWhatIsReturnedAndRemovesOneWhoseReturnsAreVoided(t *testing.T) {
	t.Parallel()
	d, r, id := returnShop(t)
	p := NewPurchases(d)
	mustReturn(t, r, id, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	ofB := mustReturn(t, r, id, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	if _, err := r.Void(t.Context(), actor, ofB.ID, 1); err != nil {
		t.Fatal(err)
	}

	// The purchase is at version 4: one for each return and one for the void.
	got, err := p.Edit(t.Context(), actor, id, edit(4, buy(1, 2, "10.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if l := got.Lines[0]; l.Quantity != 2 || l.Returned != 2 || l.Version != 5 {
		t.Errorf("line 1 = %+v, want 2 units, all returned, at version 5", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" || l.Returned != 0 {
		t.Errorf("line 2 = %+v, want it removed by the edit, nothing returned", l)
	}
}

func TestEditRefusesEveryTouchedLineOfAnArchivedItem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		archived []int64
		lines    []NewLine
		want     []string
	}{
		{"a changed line", []int64{2}, []NewLine{buy(1, 3, "1"), buy(2, 5, "1")}, []string{"archived 1 B"}},
		{"an added line", []int64{3}, []NewLine{buy(1, 3, "1"), buy(2, 2, "1"), buy(3, 1, "1")}, []string{"archived 2 C"}},
		{"a removed line", []int64{2}, []NewLine{buy(1, 3, "1")}, []string{"archived -1 B"}},
		{"an added and a removed line", []int64{2, 3}, []NewLine{buy(1, 3, "1"), buy(3, 1, "1")}, []string{"archived 1 C", "archived -1 B"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p := openShop(t)
			id := mustBuy(t, p, buy(1, 3, "1"), buy(2, 2, "1"))
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before := editWrites(t, d)

			_, err := p.Edit(t.Context(), actor, id, edit(1, tt.lines...))
			if got := refusals(err); !slices.Equal(got, tt.want) {
				t.Errorf("refusals = %v, want %v", got, tt.want)
			}
			if !errors.Is(err, ErrArchived) || len(LineErrors(err)) != len(tt.want) {
				t.Errorf("error = %v, want %d line refusals matching ErrArchived", err, len(tt.want))
			}
			if got := editWrites(t, d); got != before {
				t.Errorf("writes = %+v, want %+v: nothing", got, before)
			}
		})
	}
}

func TestEditOfAPurchaseHoldingAnArchivedItemChangesItsOtherLines(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 3, "1"), buy(2, 2, "1"))
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")

	got, err := p.Edit(t.Context(), actor, id, edit(1, buy(1, 5, "1"), buy(2, 2, "1")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Lines[0].Quantity != 5 || got.Lines[1].Version != 1 {
		t.Errorf("lines = %+v, want the first at 5 and the archived one untouched", got.Lines)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 5, Value: 500}) {
		t.Errorf("stock = %+v, want 5 worth 500", got)
	}
}

func TestEditRemovesAndAddsLines(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	id := mustBuy(t, p, buy(1, 3, "10.00"), buy(2, 2, "5.00"))

	got, err := p.Edit(t.Context(), actor, id, edit(1, buy(1, 3, "10.00"), buy(3, 4, "2.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if len(got.Lines) != 3 || got.Total != 3800 {
		t.Fatalf("purchase = %+v, want three lines totalling 3800", got)
	}
	if l := got.Lines[0]; l.Cause != "" || l.Version != 1 {
		t.Errorf("kept line = %+v, want it untouched at version 1", l)
	}
	if l := got.Lines[1]; l.ItemID != 2 || l.RemovedAt.IsZero() || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 2 = %+v, want it removed by an edit at version 2", l)
	}
	if l := got.Lines[2]; l.LineNo != 3 || l.ItemID != 3 || l.Quantity != 4 || l.UnitCost != 200 || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 3 = %+v, want item 3, 4 at 200, added by an edit at version 2", l)
	}
	for itemID, want := range map[int64]costing.Stock{1: {Quantity: 3, Value: 3000}, 2: {}, 3: {Quantity: 4, Value: 800}} {
		if got := stockOf(t, d, itemID); got != want {
			t.Errorf("stock of item %d = %+v, want %+v", itemID, got, want)
		}
	}

	// A removed line's number is not reused.
	again, err := p.Edit(t.Context(), actor, id, edit(2, buy(1, 3, "10.00"), buy(3, 4, "2.00"), buy(2, 1, "5.00")))
	if err != nil {
		t.Fatalf("second Edit = %v", err)
	}
	if l := again.Lines[len(again.Lines)-1]; l.LineNo != 4 || l.ItemID != 2 || l.Version != 3 {
		t.Errorf("last line = %+v, want item 2 as line 4 at version 3", l)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 1, Value: 500}) {
		t.Errorf("stock of item 2 = %+v, want 1 worth 500", got)
	}
}

func TestEditRefusesALineNumberPastTheLast(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	// Lines 1 to 199 removed by edits and line 200 live, as no route can
	// store them quickly.
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO purchases (version, created_at, updated_at) VALUES (1, 0, 0) RETURNING id").Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 199)
		INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, unit_cost, cause, version, removed_at, created_at, updated_at)
		SELECT ?, i, 2, 1, 100, 'edit', 2, 5, 0, 5 FROM n`, id)
	exec(t, d, "INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, unit_cost, cause, version, created_at, updated_at) VALUES (?, 200, 1, 1, 100, 'edit', 2, 5, 5)", id)
	stock(t, d, 1, costing.Stock{Quantity: 1, Value: 100})
	before, purchase := editWrites(t, d), mustLoad(t, d, id)
	added := edit(2, buy(1, 1, "1.00"), buy(3, 1, "1.00"))

	_, editErr := p.Edit(t.Context(), actor, id, added)
	_, previewErr := p.PreviewEdit(t.Context(), id, added)
	want := []FieldError{{Field: "lines", Reason: "this purchase has used all 200 line numbers; enter the rest as a new purchase"}}
	for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
		ve, ok := errors.AsType[*ValidationError](err)
		if !ok || !slices.Equal(ve.Fields, want) {
			t.Errorf("%s = %v, want %v", name, err, want)
		}
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing", got, before)
	}
	if got := mustLoad(t, d, id); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}

	// A change to the live line needs no new number.
	got, err := p.Edit(t.Context(), actor, id, edit(2, buy(1, 2, "1.00")))
	if err != nil {
		t.Fatalf("Edit of the live line = %v", err)
	}
	if l := got.Lines[len(got.Lines)-1]; l.LineNo != 200 || l.Quantity != 2 || l.Version != 3 {
		t.Errorf("line = %+v, want line 200 at 2 and version 3", l)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 200}) {
		t.Errorf("stock = %+v, want 2 worth 200", got)
	}
}

func TestEditRefusesWhatRunsALaterSaleShort(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)
	before, purchase := editWrites(t, d), mustLoad(t, d, p2)
	// 3 and 1 bought make 4; the first sale leaves 2 and the second would
	// leave -1.
	in := edit(1, buy(1, 1, "11.00"))

	_, editErr := p.Edit(t.Context(), actor, p2, in)
	_, previewErr := p.PreviewEdit(t.Context(), p2, in)
	want := ShortfallError{ItemID: 1, At: sales[1].CreatedAt, Stock: -1, DocumentKind: kindSale, DocumentID: sales[1].ID, LineNo: 1}
	for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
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

func TestEditWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)
	before, purchase := editWrites(t, d), mustLoad(t, d, p2)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	_, err := p.Edit(t.Context(), actor, p2, edit(1, buy(1, 4, "12.00")))
	if err == nil {
		t.Fatal("the edit was stored although its audit row could not be written")
	}
	if got := editWrites(t, d); got != before {
		t.Errorf("writes = %+v, want %+v: nothing, sales and stock included", got, before)
	}
	if got := mustLoad(t, d, p2); !reflect.DeepEqual(got, purchase) {
		t.Errorf("purchase = %+v, want %+v as it was", got, purchase)
	}
	if got := saleLine(t, d, sales[0].ID, 1); got != (storedLine{cost: 2114, version: 1}) {
		t.Errorf("first sale's line = %+v, want 2114 at version 1", got)
	}
}
