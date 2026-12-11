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

func TestStocktakeRestoreUndoesAVoidAtTheOriginalDateAndRecostsTheLaterSale(t *testing.T) {
	t.Parallel()
	d, p, _, s := openStocktakeStore(t)
	st, sale := stocktakeBeforeASale(t, d)
	original := mustLoadStocktake(t, d, st)
	if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
		t.Fatal(err)
	}
	before := stocktakeEditWrites(t, d)

	pv, err := s.PreviewRestore(t.Context(), st, 2)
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
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", after, before)
	}

	got, err := s.Restore(t.Context(), actor, st, 2)
	if err != nil {
		t.Fatalf("Restore = %v", err)
	}
	if !got.VoidedAt.IsZero() || got.Version != 3 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
		t.Fatalf("stocktake = %+v, want it live at version 3 by the actor, with one line", got)
	}
	l, o := got.Lines[0], original.Lines[0]
	if !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Version != 3 {
		t.Errorf("line = %+v, want it live again by a restore at version 3", l)
	}
	if l.Expected != o.Expected || l.Counted != o.Counted || l.UnitCost != o.UnitCost {
		t.Errorf("line = %+v, want expected %d, counted %d and unit cost %q as held", l, o.Expected, o.Counted, o.UnitCost)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) {
		t.Errorf("created at = %v, want %v as before", got.CreatedAt, original.CreatedAt)
	}
	if stored := mustLoadStocktake(t, d, st); !reflect.DeepEqual(stored, got) {
		t.Errorf("stored stocktake = %+v, want %+v as returned", stored, got)
	}
	if got := stocktakeLineAt(t, d, st, 1); got.cost != 1000 {
		t.Errorf("line cost = %d, want 1000", got.cost)
	}
	if got := saleLine(t, d, sale, 1); got != (storedLine{cost: 2480, cause: "recost", version: 3}) {
		t.Errorf("later sale's line = %+v, want 2480 by a recost at version 3", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3720}) {
		t.Errorf("stock = %+v, want 3 worth 3720", got)
	}
	if n := stocktakeLedgerRows(t, p); n != 1 {
		t.Errorf("%d stocktake rows in the ledger, want 1", n)
	}
	wantEffects := []effect{{name: "cost.recosted", resource: "sales", resourceID: sale, version: 3}}
	if got := effects(t, d); !slices.Equal(got[len(got)-1:], wantEffects) {
		t.Errorf("effects = %+v, want it to end with %+v", got, wantEffects)
	}
	wantAction := recordedAction{name: "stocktake.restore", resource: "stocktakes", resourceID: st, version: 3}
	if got := lastAction(t, d); got != wantAction {
		t.Errorf("action = %+v, want %+v", got, wantAction)
	}
}

func TestStocktakeRestoreCostsTheLineAtItsPlaceNotByItsStoredCost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, d *db.DB) int64
		// wantCost is the cost the restored line gets.
		wantCost  int64
		wantUnit  string
		wantStock costing.Stock
	}{
		{
			name: "a line that found fewer is costed at the average",
			setup: func(t *testing.T, d *db.DB) int64 {
				boughtAt(t, d, 10, 1, 4, 1000)
				st := countedAt(t, d, 20, 1, 4, 3, nil, 1000)
				stock(t, d, 1, costing.Stock{Quantity: 3, Value: 3000})
				return st
			},
			wantCost:  1200,
			wantStock: costing.Stock{Quantity: 3, Value: 3600},
		},
		{
			name: "a line that found more and has no unit cost is costed at the average",
			setup: func(t *testing.T, d *db.DB) int64 {
				boughtAt(t, d, 10, 1, 4, 1000)
				st := countedAt(t, d, 20, 1, 4, 6, nil, 2000)
				stock(t, d, 1, costing.Stock{Quantity: 6, Value: 6000})
				return st
			},
			wantCost:  2400,
			wantStock: costing.Stock{Quantity: 6, Value: 7200},
		},
		{
			name: "a line with a typed unit cost costs its units at it",
			setup: func(t *testing.T, d *db.DB) int64 {
				boughtAt(t, d, 10, 1, 4, 1000)
				st := countedAt(t, d, 20, 1, 4, 6, 2000, 4000)
				stock(t, d, 1, costing.Stock{Quantity: 6, Value: 8000})
				return st
			},
			wantCost:  4000,
			wantUnit:  "20.00",
			wantStock: costing.Stock{Quantity: 6, Value: 8800},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p, _, s := openStocktakeStore(t)
			st := tt.setup(t, d)
			if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
				t.Fatal(err)
			}
			// The first purchase now costs 12.00, so the stocktake's units
			// cost more than the line stores.
			if _, err := p.Edit(t.Context(), actor, 1, edit(1, buy(1, 4, "12.00"))); err != nil {
				t.Fatal(err)
			}

			got, err := s.Restore(t.Context(), actor, st, 2)
			if err != nil {
				t.Fatalf("Restore = %v", err)
			}
			if l := got.Lines[0]; l.Cause != "restore" || l.UnitCost != tt.wantUnit {
				t.Errorf("line = %+v, want it restored with unit cost %q", l, tt.wantUnit)
			}
			if got := stocktakeLineAt(t, d, st, 1); got.cost != tt.wantCost {
				t.Errorf("line cost = %d, want %d, not the stored one", got.cost, tt.wantCost)
			}
			if got := stockOf(t, d, 1); got != tt.wantStock {
				t.Errorf("stock = %+v, want %+v", got, tt.wantStock)
			}
		})
	}
}

func TestStocktakeRestoreRefusesWhatLeavesALaterSaleShortAndNamesItsDate(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	st := countedAt(t, d, 20, 1, 4, 2, nil, 2000)
	stock(t, d, 1, costing.Stock{Quantity: 2, Value: 2000})
	if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
		t.Fatal(err)
	}
	// The 4 now held are sold, so the 2 the stocktake took out cannot be.
	later := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 4, cost: 4000})
	exec(t, d, "UPDATE item_stock SET quantity = 0, value = 0 WHERE item_id = 1")
	before, stored := stocktakeEditWrites(t, d), mustLoadStocktake(t, d, st)

	_, restoreErr := s.Restore(t.Context(), actor, st, 2)
	_, previewErr := s.PreviewRestore(t.Context(), st, 2)
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		want := ShortfallError{ItemID: 1, At: time.UnixMilli(50), Stock: -2, DocumentKind: kindSale, DocumentID: later, LineNo: 1}
		if *se != want {
			t.Errorf("%s shortfall = %+v, want %+v", name, *se, want)
		}
	}
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
	if got := mustLoadStocktake(t, d, st); !reflect.DeepEqual(got, stored) {
		t.Errorf("stocktake = %+v, want %+v as it was", got, stored)
	}
}

// Restoring an earlier stocktake that took units out leaves a later uncosted
// line that found units with no stock before them.
func TestStocktakeRestoreRefusesALaterUncostedLineThatWouldHaveNoAverage(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 5, 1, 4, 1000)
	first := countedAt(t, d, 10, 1, 4, 0, nil, 4000)
	stock(t, d, 1, costing.Stock{Quantity: 0, Value: 0})
	if _, err := s.Void(t.Context(), actor, first, 1); err != nil {
		t.Fatal(err)
	}
	later := countedAt(t, d, 20, 1, 4, 6, nil, 2000)
	exec(t, d, "UPDATE item_stock SET quantity = 6, value = 6000 WHERE item_id = 1")
	before := stocktakeEditWrites(t, d)

	_, restoreErr := s.Restore(t.Context(), actor, first, 2)
	_, previewErr := s.PreviewRestore(t.Context(), first, 2)
	for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
		ne, ok := errors.AsType[*NoAverageError](err)
		if !ok || !errors.Is(err, costing.ErrNoAverage) {
			t.Fatalf("%s = %v, want a *NoAverageError", name, err)
		}
		want := NoAverageError{ItemID: 1, At: time.UnixMilli(20), DocumentID: later, LineNo: 1}
		if *ne != want {
			t.Errorf("%s error = %+v, want %+v", name, *ne, want)
		}
	}
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
}

func TestStocktakeRestoreRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the stocktake to
		// restore and the version to send.
		setup   func(t *testing.T, d *db.DB, s *Stocktakes, st int64) (int64, int64)
		wantErr error
	}{
		{
			name:    "not found",
			setup:   func(t *testing.T, d *db.DB, s *Stocktakes, st int64) (int64, int64) { return 99, 1 },
			wantErr: ErrNoStocktake,
		},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, d *db.DB, s *Stocktakes, st int64) (int64, int64) {
				if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
					t.Fatal(err)
				}
				return st, 1
			},
			wantErr: ErrStale,
		},
		{
			name:    "not voided",
			setup:   func(t *testing.T, d *db.DB, s *Stocktakes, st int64) (int64, int64) { return st, 1 },
			wantErr: ErrStocktakeNotVoided,
		},
		{
			name: "restored already",
			setup: func(t *testing.T, d *db.DB, s *Stocktakes, st int64) (int64, int64) {
				if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Restore(t.Context(), actor, st, 2); err != nil {
					t.Fatal(err)
				}
				return st, 3
			},
			wantErr: ErrStocktakeNotVoided,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			st, _ := stocktakeBeforeASale(t, d)
			id, version := tt.setup(t, d, s, st)
			before := stocktakeEditWrites(t, d)

			_, restoreErr := s.Restore(t.Context(), actor, id, version)
			_, previewErr := s.PreviewRestore(t.Context(), id, version)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("%s = %v, want %v", name, err, tt.wantErr)
				}
			}
			if after := stocktakeEditWrites(t, d); after != before {
				t.Errorf("writes = %+v, want %+v: nothing", after, before)
			}
		})
	}
}

func TestStocktakeRestoreRefusesEveryLineToRestoreOfAnArchivedItem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		archived []int64
		// isBRemoved removes item B's line by an edit before the void, so it
		// is not restored.
		isBRemoved bool
		want       []string
	}{
		{name: "one archived item", archived: []int64{2}, want: []string{"archived -1 B"}},
		{name: "two archived items", archived: []int64{1, 2}, want: []string{"archived -1 A", "archived -1 B"}},
		{name: "a line an edit removed is not named", archived: []int64{1, 2}, isBRemoved: true, want: []string{"archived -1 A"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			st, _ := stocktakeBeforeASale(t, d)
			addStocktakeLine(t, d, st, 2, 5, 2)
			version := int64(1)
			if tt.isBRemoved {
				if _, err := s.Edit(t.Context(), actor, st, editStocktake(1, "counted", tally(1, 4, 3, ""))); err != nil {
					t.Fatal(err)
				}
				version = 2
			}
			if _, err := s.Void(t.Context(), actor, st, version); err != nil {
				t.Fatal(err)
			}
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, stored := stocktakeEditWrites(t, d), mustLoadStocktake(t, d, st)

			_, restoreErr := s.Restore(t.Context(), actor, st, version+1)
			_, previewErr := s.PreviewRestore(t.Context(), st, version+1)
			for name, err := range map[string]error{"Restore": restoreErr, "PreviewRestore": previewErr} {
				if got := refusals(err); !slices.Equal(got, tt.want) {
					t.Errorf("%s refusals = %v, want %v", name, got, tt.want)
				}
				if !errors.Is(err, ErrArchived) || len(LineErrors(err)) != len(tt.want) {
					t.Errorf("%s = %v, want %d line refusals matching ErrArchived", name, err, len(tt.want))
				}
			}
			if after := stocktakeEditWrites(t, d); after != before {
				t.Errorf("writes = %+v, want %+v: nothing", after, before)
			}
			if got := mustLoadStocktake(t, d, st); !reflect.DeepEqual(got, stored) {
				t.Errorf("stocktake = %+v, want %+v as it was", got, stored)
			}
		})
	}
}

func TestStocktakeRestoreLeavesALineAnEarlierEditRemovedRemoved(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 10, 100)
	boughtAt(t, d, 10, 2, 10, 200)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 10, Value: 2000})
	made, _, err := s.Create(t.Context(), actor, "", NewStocktake{
		Note: "counted", Lines: []NewStocktakeLine{tally(1, 10, 8, ""), tally(2, 10, 9, "")},
	})
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		name string
		do   func() error
	}{
		{"edit", func() error {
			_, err := s.Edit(t.Context(), actor, made.ID, editStocktake(1, "counted", tally(1, 10, 8, "")))
			return err
		}},
		{"void", func() error { _, err := s.Void(t.Context(), actor, made.ID, 2); return err }},
		{"restore", func() error { _, err := s.Restore(t.Context(), actor, made.ID, 3); return err }},
		{"void again", func() error { _, err := s.Void(t.Context(), actor, made.ID, 4); return err }},
		{"restore again", func() error { _, err := s.Restore(t.Context(), actor, made.ID, 5); return err }},
	}
	for _, step := range steps {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}

	got := mustLoadStocktake(t, d, made.ID)
	if !got.VoidedAt.IsZero() || got.Version != 6 || len(got.Lines) != 2 {
		t.Fatalf("stocktake = %+v, want it live at version 6 with two lines", got)
	}
	if l := got.Lines[0]; !l.RemovedAt.IsZero() || l.Cause != "restore" || l.Counted != 8 {
		t.Errorf("line 1 = %+v, want it live again by a restore, counting 8", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" || l.Version != 2 {
		t.Errorf("line 2 = %+v, want it still removed by the edit at version 2", l)
	}
	if got, want := stockOf(t, d, 1), (costing.Stock{Quantity: 8, Value: 800}); got != want {
		t.Errorf("stock of item 1 = %+v, want %+v", got, want)
	}
	if got, want := stockOf(t, d, 2), (costing.Stock{Quantity: 10, Value: 2000}); got != want {
		t.Errorf("stock of item 2 = %+v, want %+v", got, want)
	}
}
