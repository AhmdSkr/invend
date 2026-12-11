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

func TestWasteRestoreUndoesAVoidAtTheOriginalDateAndRecostsTheLaterSale(t *testing.T) {
	t.Parallel()
	d, p, ws := openWasteStore(t)
	w, sale := wastedBeforeASale(t, d)
	original := mustLoadWaste(t, d, w)
	if _, err := ws.Void(t.Context(), actor, w, 1); err != nil {
		t.Fatal(err)
	}
	before := wasteEditWrites(t, d)

	pv, err := ws.PreviewRestore(t.Context(), w, 2)
	if err != nil {
		t.Fatalf("PreviewRestore = %v", err)
	}
	want := Preview{
		Sales: []PreviewSale{{SaleID: sale, At: time.UnixMilli(40), Old: 2400, New: 2480}}, Wastes: []PreviewWaste{},
		Stocktakes: []PreviewStocktake{},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 4, Value: 4800}, After: costing.Stock{Quantity: 3, Value: 3720},
		}},
	}
	if !reflect.DeepEqual(pv, want) {
		t.Errorf("preview = %+v, want %+v", pv, want)
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", after, before)
	}

	got, err := ws.Restore(t.Context(), actor, w, 2)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if !got.VoidedAt.IsZero() || got.Version != 3 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
		t.Fatalf("waste = %+v, want it live at version 3 by the actor, with one line", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 3 || l.Quantity != 1 || l.LineCost != 1000 {
		t.Errorf("line = %+v, want 1 live again by a restore at version 3, costing 1000", l)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) {
		t.Errorf("created at = %v, want %v as before", got.CreatedAt, original.CreatedAt)
	}
	if stored := mustLoadWaste(t, d, w); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored waste = %+v, want %+v as returned", stored, got)
	}
	if got := saleLine(t, d, sale, 1); got != (storedLine{cost: 2480, cause: "recost", version: 3}) {
		t.Errorf("later sale's line = %+v, want 2480 by a recost at version 3", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3720}) {
		t.Errorf("stock = %+v, want 3 worth 3720", got)
	}
	if n := wasteLedgerRows(t, p); n != 1 {
		t.Errorf("%d waste rows in the ledger, want 1", n)
	}
	wantEffects := []effect{{name: "cost.recosted", resource: "sales", resourceID: sale, version: 3}}
	if got := effects(t, d); !slices.Equal(got[len(got)-1:], wantEffects) {
		t.Errorf("effects = %+v, want it to end with %+v", got, wantEffects)
	}
	if got, want := lastAction(t, d), (recordedAction{name: "waste.restore", resource: "waste", resourceID: w, version: 3}); got != want {
		t.Errorf("action = %+v, want %+v", got, want)
	}
}

func TestWasteRestoreCostsTheLineAtItsPlaceNotByItsStoredCost(t *testing.T) {
	t.Parallel()
	d, p, ws := openWasteStore(t)
	first := boughtAt(t, d, 10, 1, 4, 1000)
	w := wastedAt(t, d, 20, 1, 1, 1000)
	boughtAt(t, d, 30, 1, 2, 1600)
	sale := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 2, cost: 2480})
	stock(t, d, 1, costing.Stock{Quantity: 3, Value: 3720})
	if _, err := ws.Void(t.Context(), actor, w, 1); err != nil {
		t.Fatal(err)
	}
	// The first purchase now costs 12.00, so the waste's unit costs more than
	// the 1000 its line stores.
	if _, err := p.Edit(t.Context(), actor, first, edit(1, buy(1, 4, "12.00"))); err != nil {
		t.Fatal(err)
	}

	got, err := ws.Restore(t.Context(), actor, w, 2)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if l := got.Lines[0]; l.LineCost != 1200 || l.Cause != "restore" || got.TotalCost != 1200 {
		t.Errorf("line = %+v, total %d; want 1200, not the stored 1000, by a restore", l, got.TotalCost)
	}
	// 3 worth 3600 plus 2 worth 3200 cost 2 x 6800 / 5 = 2720.
	if got := saleLine(t, d, sale, 1); got.cost != 2720 {
		t.Errorf("later sale's cost = %d, want 2720", got.cost)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 4080}) {
		t.Errorf("stock = %+v, want 3 worth 4080", got)
	}
}

func TestWasteRestoreRefusesWhatLeavesALaterSaleShortAndNamesItsDate(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	if _, err := ws.Void(t.Context(), actor, w, 1); err != nil {
		t.Fatal(err)
	}
	// The 4 left are sold, so the waste cannot come back.
	later := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 4, cost: 4800})
	before, stored := wasteEditWrites(t, d), mustLoadWaste(t, d, w)

	_, restoreErr := ws.Restore(t.Context(), actor, w, 2)
	_, previewErr := ws.PreviewRestore(t.Context(), w, 2)
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		want := ShortfallError{ItemID: 1, At: time.UnixMilli(50), Stock: -1, DocumentKind: kindSale, DocumentID: later, LineNo: 1}
		if *se != want {
			t.Errorf("%s shortfall = %+v, want %+v", name, *se, want)
		}
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
	if got := mustLoadWaste(t, d, w); !reflect.DeepEqual(got, stored) {
		t.Errorf("waste = %+v, want %+v as it was", got, stored)
	}
}

func TestWasteRestoreRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the waste to restore
		// and the version to send.
		setup   func(t *testing.T, d *db.DB, ws *Wastes, w int64) (int64, int64)
		wantErr error
	}{
		{
			name:    "not found",
			setup:   func(t *testing.T, d *db.DB, ws *Wastes, w int64) (int64, int64) { return 99, 1 },
			wantErr: ErrNoWaste,
		},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, d *db.DB, ws *Wastes, w int64) (int64, int64) {
				if _, err := ws.Void(t.Context(), actor, w, 1); err != nil {
					t.Fatal(err)
				}
				return w, 1
			},
			wantErr: ErrStale,
		},
		{
			name:    "not voided",
			setup:   func(t *testing.T, d *db.DB, ws *Wastes, w int64) (int64, int64) { return w, 1 },
			wantErr: ErrWasteNotVoided,
		},
		{
			name: "restored already",
			setup: func(t *testing.T, d *db.DB, ws *Wastes, w int64) (int64, int64) {
				if _, err := ws.Void(t.Context(), actor, w, 1); err != nil {
					t.Fatal(err)
				}
				if _, err := ws.Restore(t.Context(), actor, w, 2); err != nil {
					t.Fatal(err)
				}
				return w, 3
			},
			wantErr: ErrWasteNotVoided,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, ws := openWasteStore(t)
			w, _ := wastedBeforeASale(t, d)
			id, version := tt.setup(t, d, ws, w)
			before := wasteEditWrites(t, d)

			_, restoreErr := ws.Restore(t.Context(), actor, id, version)
			_, previewErr := ws.PreviewRestore(t.Context(), id, version)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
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

func TestWasteRestoreRefusesEveryLineToRestoreOfAnArchivedItem(t *testing.T) {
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
			if _, err := ws.Void(t.Context(), actor, w, version); err != nil {
				t.Fatal(err)
			}
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, stored := wasteEditWrites(t, d), mustLoadWaste(t, d, w)

			_, restoreErr := ws.Restore(t.Context(), actor, w, version+1)
			_, previewErr := ws.PreviewRestore(t.Context(), w, version+1)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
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

func TestWasteRestoreLeavesALineAnEditRemovedRemoved(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	addWasteLine(t, d, w, 2, 5, 2)
	if _, err := ws.Edit(t.Context(), actor, w, editWaste(1, "spoiled", discard(1, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.Void(t.Context(), actor, w, 2); err != nil {
		t.Fatal(err)
	}

	got, err := ws.Restore(t.Context(), actor, w, 3)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if got.Version != 4 || len(got.Lines) != 2 {
		t.Fatalf("waste = %+v, want version 4 with two lines", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 4 {
		t.Errorf("line 1 = %+v, want live again by a restore at version 4", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 2 = %+v, want still removed by the edit at version 2", l)
	}
	if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 5, Value: 2500}) {
		t.Errorf("stock of item 2 = %+v, want 5 worth 2500: its goods stay in stock", got)
	}
}

func TestWasteCanBeVoidedAndRestoredAnyNumberOfTimes(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, sale := wastedBeforeASale(t, d)

	version := int64(1)
	for round := range 3 {
		voided, err := ws.Void(t.Context(), actor, w, version)
		if err != nil || voided.VoidedAt.IsZero() || voided.Version != version+1 || voided.Lines[0].Cause != "void" {
			t.Fatalf("round %d: Void = %+v, %v; want it voided at version %d", round, voided, err, version+1)
		}
		restored, err := ws.Restore(t.Context(), actor, w, version+1)
		if err != nil || !restored.VoidedAt.IsZero() || restored.Version != version+2 || restored.Lines[0].Cause != "restore" {
			t.Fatalf("round %d: Restore = %+v, %v; want it live at version %d", round, restored, err, version+2)
		}
		version += 2
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3720}) {
		t.Errorf("stock = %+v, want 3 worth 3720 as at first", got)
	}
	if got := saleLine(t, d, sale, 1).cost; got != 2480 {
		t.Errorf("later sale's cost = %d, want 2480 as at first", got)
	}
}

func TestWasteRestoreWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	if _, err := ws.Void(t.Context(), actor, w, 1); err != nil {
		t.Fatal(err)
	}
	before, stored := wasteEditWrites(t, d), mustLoadWaste(t, d, w)
	exec(t, d, `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)

	if _, err := ws.Restore(t.Context(), actor, w, 2); err == nil {
		t.Fatal("the restore was stored although its audit row could not be written")
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing, wastes and stock included", after, before)
	}
	if got := mustLoadWaste(t, d, w); !reflect.DeepEqual(got, stored) {
		t.Errorf("waste = %+v, want %+v as it was", got, stored)
	}
}
