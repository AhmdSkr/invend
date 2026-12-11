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

// wasteRows are the waste's rows as stored now: whether the header is voided,
// and for each line its cost, cause and version, and whether it is removed.
func wasteRows(t *testing.T, d *db.DB, wasteID int64) (bool, []storedLine, []bool) {
	t.Helper()
	var isVoided bool
	err := d.QueryRowContext(t.Context(), "SELECT voided_at IS NOT NULL FROM wastes WHERE id = ?", wasteID).Scan(&isVoided)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.QueryContext(t.Context(),
		"SELECT line_cost, coalesce(cause, ''), version, removed_at IS NOT NULL FROM waste_lines WHERE waste_id = ? ORDER BY line_no", wasteID)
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

// wasteLedgerRows is how many rows of wastes the corrected ledger of item 1
// holds.
func wasteLedgerRows(t *testing.T, p *Purchases) int {
	t.Helper()
	rows, _, err := p.LedgerRows(t.Context(), 1, Corrected, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range rows {
		if r.Kind == kindWaste {
			n++
		}
	}
	return n
}

func TestWasteVoidPutsTheGoodsBackAndRecostsTheLaterSale(t *testing.T) {
	t.Parallel()
	d, p, ws := openWasteStore(t)
	w, sale := wastedBeforeASale(t, d)
	original := mustLoadWaste(t, d, w)
	if n := wasteLedgerRows(t, p); n != 1 {
		t.Fatalf("%d waste rows in the ledger, want 1", n)
	}
	before := wasteEditWrites(t, d)

	pv, err := ws.PreviewVoid(t.Context(), w, 1)
	if err != nil {
		t.Fatalf("PreviewVoid = %v", err)
	}
	want := Preview{
		Sales: []PreviewSale{{SaleID: sale, At: time.UnixMilli(40), Old: 2480, New: 2400}}, Wastes: []PreviewWaste{},
		Stocktakes: []PreviewStocktake{},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 3, Value: 3720}, After: costing.Stock{Quantity: 4, Value: 4800},
		}},
	}
	if !reflect.DeepEqual(pv, want) {
		t.Errorf("preview = %+v, want %+v", pv, want)
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", after, before)
	}

	got, err := ws.Void(t.Context(), actor, w, 1)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got.VoidedAt.IsZero() || got.Version != 2 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
		t.Fatalf("waste = %+v, want it voided at version 2 by the actor, with one line", got)
	}
	if l := got.Lines[0]; l.RemovedAt.IsZero() || l.Cause != "void" || l.Version != 2 || l.LineCost != 1000 {
		t.Errorf("line = %+v, want it removed by a void at version 2, with its cost 1000", l)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) || got.TotalCost != 1000 {
		t.Errorf("waste = %+v, want the same date and the cost its void removed, 1000", got)
	}
	if stored := mustLoadWaste(t, d, w); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored waste = %+v, want %+v as returned", stored, got)
	}
	isVoided, lines, removed := wasteRows(t, d, w)
	if !isVoided || !slices.Equal(lines, []storedLine{{cost: 1000, cause: "void", version: 2}}) || !slices.Equal(removed, []bool{true}) {
		t.Errorf("voided = %t, lines = %+v, removed = %v; want a voided header and its line removed by a void at version 2", isVoided, lines, removed)
	}
	if got := saleLine(t, d, sale, 1); got != (storedLine{cost: 2400, cause: "recost", version: 2}) {
		t.Errorf("later sale's line = %+v, want 2400 by a recost at version 2", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 4, Value: 4800}) {
		t.Errorf("stock = %+v, want 4 worth 4800", got)
	}
	wantEffects := []effect{{name: "cost.recosted", resource: "sales", resourceID: sale, version: 2}}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v: none for the voided waste", got, wantEffects)
	}
	if n := wasteLedgerRows(t, p); n != 0 {
		t.Errorf("%d waste rows in the ledger, want none", n)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "waste.void", resource: "waste", resourceID: w, version: 2}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
}

func TestWasteVoidRecostsALaterWasteAndTakesTheWholeWasteOut(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	w := wastedAt(t, d, 20, 1, 1, 1000)
	addWasteLine(t, d, w, 2, 5, 2)
	later := wastedAt(t, d, 30, 1, 1, 1000)
	stock(t, d, 1, costing.Stock{Quantity: 2, Value: 2000})

	got, err := ws.Void(t.Context(), actor, w, 1)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if len(got.Lines) != 2 || got.TotalCost != 2000 {
		t.Fatalf("waste = %+v, want both lines removed, 2000 of cost", got)
	}
	for _, l := range got.Lines {
		if l.RemovedAt.IsZero() || l.Cause != "void" || l.Version != 2 {
			t.Errorf("line %d = %+v, want it removed by a void at version 2", l.LineNo, l)
		}
	}
	for itemID, want := range map[int64]costing.Stock{1: {Quantity: 3, Value: 3000}, 2: {Quantity: 5, Value: 2500}} {
		if got := stockOf(t, d, itemID); got != want {
			t.Errorf("stock of item %d = %+v, want %+v", itemID, got, want)
		}
	}
	if got := otherLine(t, d, "waste_lines", "waste_id", later); got != (storedLine{cost: 1000, version: 1}) {
		t.Errorf("later waste's line = %+v, want 1000 as it was: its cost does not change", got)
	}
}

func TestWasteVoidRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, d *db.DB, ws *Wastes, w int64)
		id    func(w int64) int64
		// version is the version sent.
		version int64
		wantErr error
	}{
		{name: "an unknown waste", id: func(int64) int64 { return 99 }, version: 1, wantErr: ErrNoWaste},
		{name: "a stale version", version: 2, wantErr: ErrStale},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, d *db.DB, ws *Wastes, w int64) {
				if _, err := ws.Edit(t.Context(), actor, w, editWaste(1, "lost", discard(1, 1))); err != nil {
					t.Fatal(err)
				}
			},
			version: 1, wantErr: ErrStale,
		},
		{
			name: "a waste voided already",
			setup: func(t *testing.T, d *db.DB, ws *Wastes, w int64) {
				if _, err := ws.Void(t.Context(), actor, w, 1); err != nil {
					t.Fatal(err)
				}
			},
			version: 2, wantErr: ErrWasteVoided,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, ws := openWasteStore(t)
			w, _ := wastedBeforeASale(t, d)
			if tt.setup != nil {
				tt.setup(t, d, ws, w)
			}
			id := w
			if tt.id != nil {
				id = tt.id(w)
			}
			before := wasteEditWrites(t, d)

			_, voidErr := ws.Void(t.Context(), actor, id, tt.version)
			_, previewErr := ws.PreviewVoid(t.Context(), id, tt.version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("%s = %v, want %v", name, err, tt.wantErr)
				}
			}
			if after := wasteEditWrites(t, d); after != before {
				t.Errorf("writes = %+v, want %+v: nothing", after, before)
			}
		})
	}
}

func TestWasteVoidRefusesEveryLineOfAnArchivedItem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		archived []int64
		// isBRemoved removes item B's line by an edit before the void.
		isBRemoved bool
		want       []string
	}{
		{name: "one archived item", archived: []int64{2}, want: []string{"archived -1 B"}},
		{name: "two archived items", archived: []int64{1, 2}, want: []string{"archived -1 A", "archived -1 B"}},
		{name: "a line an edit removed is not named", archived: []int64{1, 2}, isBRemoved: true, want: []string{"archived -1 A"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, ws := openWasteStore(t)
			w, _ := wastedBeforeASale(t, d)
			addWasteLine(t, d, w, 2, 5, 2)
			version := int64(1)
			if tt.isBRemoved {
				if _, err := ws.Edit(t.Context(), actor, w, editWaste(1, "spoiled", discard(1, 1))); err != nil {
					t.Fatal(err)
				}
				version = 2
			}
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, stored := wasteEditWrites(t, d), mustLoadWaste(t, d, w)

			_, voidErr := ws.Void(t.Context(), actor, w, version)
			_, previewErr := ws.PreviewVoid(t.Context(), w, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
				if got := refusals(err); !slices.Equal(got, tt.want) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.want)
				}
				if !errors.Is(err, ErrArchived) || len(LineErrors(err)) != len(tt.want) {
					t.Errorf("%s = %v, want %d line refusals matching ErrArchived", name, err, len(tt.want))
				}
			}
			if after := wasteEditWrites(t, d); after != before {
				t.Errorf("writes = %+v, want %+v: nothing", after, before)
			}
			if got := mustLoadWaste(t, d, w); !reflect.DeepEqual(got, stored) {
				t.Errorf("waste = %+v, want %+v as it was", got, stored)
			}
		})
	}
}

// A void only adds stock back, so the one thing that refuses it is a later row
// that would go over the quantity limit.
func TestWasteVoidRefusesWhatPutsAStockOverALimitAndNamesTheRow(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	boughtAt(t, d, 10, 1, costing.MaxQuantity, 1)
	w := wastedAt(t, d, 20, 1, 1, 1)
	later := boughtAt(t, d, 30, 1, 1, 1)
	stock(t, d, 1, costing.Stock{Quantity: costing.MaxQuantity, Value: costing.MaxQuantity})
	before, stored := wasteEditWrites(t, d), mustLoadWaste(t, d, w)

	_, voidErr := ws.Void(t.Context(), actor, w, 1)
	_, previewErr := ws.PreviewVoid(t.Context(), w, 1)
	for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
		le, ok := errors.AsType[*TimelineLimitError](err)
		if !ok || !errors.Is(err, ErrStockLimit) {
			t.Fatalf("%s = %v, want a *TimelineLimitError", name, err)
		}
		want := TimelineLimitError{
			ItemID: 1, Limit: LimitQuantity, At: time.UnixMilli(30), DocumentKind: kindPurchase, DocumentID: later, LineNo: 1,
		}
		if le.ItemID != want.ItemID || le.Limit != want.Limit || !le.At.Equal(want.At) ||
			le.DocumentKind != want.DocumentKind || le.DocumentID != want.DocumentID || le.LineNo != want.LineNo {
			t.Errorf("%s limit error = %+v, want %+v", name, *le, want)
		}
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
	if got := mustLoadWaste(t, d, w); !reflect.DeepEqual(got, stored) {
		t.Errorf("waste = %+v, want %+v as it was", got, stored)
	}
}

func TestWasteVoidWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	before := wasteEditWrites(t, d)
	exec(t, d, "CREATE TRIGGER no_audit BEFORE INSERT ON action_audit BEGIN SELECT RAISE(ABORT, 'no audit'); END")

	if _, err := ws.Void(t.Context(), actor, w, 1); err == nil {
		t.Fatal("Void = nil, want the audit failure")
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
}
