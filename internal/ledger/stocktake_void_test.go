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

// stocktakeRows are the stocktake's rows as stored now: whether the header is
// voided, and for each line its cost, cause and version, and whether it is
// removed.
func stocktakeRows(t *testing.T, d *db.DB, id int64) (bool, []storedLine, []bool) {
	t.Helper()
	var isVoided bool
	err := d.QueryRowContext(t.Context(), "SELECT voided_at IS NOT NULL FROM stocktakes WHERE id = ?", id).Scan(&isVoided)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := d.QueryContext(t.Context(),
		"SELECT line_cost, coalesce(cause, ''), version, removed_at IS NOT NULL FROM stocktake_lines WHERE stocktake_id = ? ORDER BY line_no", id)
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

// stocktakeLedgerRows is how many rows of stocktakes the corrected ledger of
// item 1 holds.
func stocktakeLedgerRows(t *testing.T, p *Purchases) int {
	t.Helper()
	rows, _, err := p.LedgerRows(t.Context(), 1, Corrected, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range rows {
		if r.Kind == kindStocktake {
			n++
		}
	}
	return n
}

func TestStocktakeVoidTakesTheEffectOfItsLinesOut(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, d *db.DB) int64
		// lineCost is the cost the voided line keeps.
		lineCost int64
		stock    costing.Stock
	}{
		{
			name: "a down-stocktake puts the goods back",
			setup: func(t *testing.T, d *db.DB) int64 {
				boughtAt(t, d, 10, 1, 4, 1000)
				st := countedAt(t, d, 20, 1, 4, 3, nil, 1000)
				stock(t, d, 1, costing.Stock{Quantity: 3, Value: 3000})
				return st
			},
			lineCost: 1000,
			stock:    costing.Stock{Quantity: 4, Value: 4000},
		},
		{
			name: "an up-stocktake leaves less stock",
			setup: func(t *testing.T, d *db.DB) int64 {
				boughtAt(t, d, 10, 1, 4, 1000)
				st := countedAt(t, d, 20, 1, 4, 6, nil, 2000)
				stock(t, d, 1, costing.Stock{Quantity: 6, Value: 6000})
				return st
			},
			lineCost: 2000,
			stock:    costing.Stock{Quantity: 4, Value: 4000},
		},
		{
			name: "an up-stocktake with a typed unit cost",
			setup: func(t *testing.T, d *db.DB) int64 {
				boughtAt(t, d, 10, 1, 4, 1000)
				st := countedAt(t, d, 20, 1, 4, 6, 2000, 4000)
				stock(t, d, 1, costing.Stock{Quantity: 6, Value: 8000})
				return st
			},
			lineCost: 4000,
			stock:    costing.Stock{Quantity: 4, Value: 4000},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p, _, s := openStocktakeStore(t)
			st := tt.setup(t, d)
			original := mustLoadStocktake(t, d, st)
			if n := stocktakeLedgerRows(t, p); n != 1 {
				t.Fatalf("%d stocktake rows in the ledger, want 1", n)
			}

			got, err := s.Void(t.Context(), actor, st, 1)
			if err != nil {
				t.Fatalf("Void = %v", err)
			}
			if got.VoidedAt.IsZero() || got.Version != 2 || got.LastChangedByID != actor.UserID || len(got.Lines) != 1 {
				t.Fatalf("stocktake = %+v, want it voided at version 2 by the actor, with one line", got)
			}
			l := got.Lines[0]
			if l.RemovedAt.IsZero() || l.Cause != "void" || l.Version != 2 || l.Counted != original.Lines[0].Counted {
				t.Errorf("line = %+v, want it removed by a void at version 2, still counting %d", l, original.Lines[0].Counted)
			}
			if !got.CreatedAt.Equal(original.CreatedAt) {
				t.Errorf("date = %v, want %v", got.CreatedAt, original.CreatedAt)
			}
			isVoided, lines, removed := stocktakeRows(t, d, st)
			wantLines := []storedLine{{cost: tt.lineCost, cause: "void", version: 2}}
			if !isVoided || !slices.Equal(lines, wantLines) || !slices.Equal(removed, []bool{true}) {
				t.Errorf("voided = %t, lines = %+v, removed = %v; want a voided header and its line removed by a void at version 2",
					isVoided, lines, removed)
			}
			if got := stockOf(t, d, 1); got != tt.stock {
				t.Errorf("stock = %+v, want %+v", got, tt.stock)
			}
			if n := stocktakeLedgerRows(t, p); n != 0 {
				t.Errorf("%d stocktake rows in the ledger, want none", n)
			}
			want := recordedAction{name: "stocktake.void", resource: "stocktakes", resourceID: st, version: 2}
			if got := lastAction(t, d); got != want {
				t.Errorf("action = %+v, want %+v", got, want)
			}
		})
	}
}

func TestStocktakeVoidPreviewWritesNothingAndListsTheRecostSale(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	st, sale := stocktakeBeforeASale(t, d)
	before := stocktakeEditWrites(t, d)

	pv, err := s.PreviewVoid(t.Context(), st, 1)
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
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: a preview writes nothing", after, before)
	}

	if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got := saleLine(t, d, sale, 1); got != (storedLine{cost: 2400, cause: "recost", version: 2}) {
		t.Errorf("later sale's line = %+v, want 2400 by a recost at version 2", got)
	}
	wantEffects := []effect{{name: "cost.recosted", resource: "sales", resourceID: sale, version: 2}}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v: none for the voided stocktake", got, wantEffects)
	}
}

func TestStocktakeVoidRecostsLaterDocumentsAndNeverATypedLine(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	first := countedAt(t, d, 20, 1, 4, 8, 2000, 8000)
	typed := countedAt(t, d, 30, 1, 8, 10, 1000, 2000)
	waste := wastedAt(t, d, 40, 1, 2, 2800)
	// 4 at 10.00, 4 at 20.00 and 2 at 10.00 cost 14000 for 10 units, 14.00 a
	// unit; 2 are written off at that.
	stock(t, d, 1, costing.Stock{Quantity: 8, Value: 11200})

	if _, err := s.Void(t.Context(), actor, first, 1); err != nil {
		t.Fatalf("Void = %v", err)
	}
	if got := otherLine(t, d, "waste_lines", "waste_id", waste); got != (storedLine{cost: 2000, cause: "recost", version: 2}) {
		t.Errorf("later waste's line = %+v, want 2000 by a recost at version 2", got)
	}
	if got := otherLine(t, d, "stocktake_lines", "stocktake_id", typed); got != (storedLine{cost: 2000, version: 1}) {
		t.Errorf("later typed line = %+v, want it as it was", got)
	}
	wantEffects := []effect{{name: "cost.recosted", resource: "waste", resourceID: waste, version: 2}}
	if got := effects(t, d); !slices.Equal(got, wantEffects) {
		t.Errorf("effects = %+v, want %+v", got, wantEffects)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 4, Value: 4000}) {
		t.Errorf("stock = %+v, want 4 worth 4000", got)
	}
}

func TestStocktakeVoidRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// setup stores what the case needs and returns the stocktake to
		// void and the version to send.
		setup   func(t *testing.T, d *db.DB, s *Stocktakes) (int64, int64)
		wantErr error
	}{
		{
			name:    "not found",
			setup:   func(t *testing.T, d *db.DB, s *Stocktakes) (int64, int64) { return 99, 1 },
			wantErr: ErrNoStocktake,
		},
		{
			name: "a stale version",
			setup: func(t *testing.T, d *db.DB, s *Stocktakes) (int64, int64) {
				st, _ := stocktakeBeforeASale(t, d)
				return st, 7
			},
			wantErr: ErrStale,
		},
		{
			name: "voided already",
			setup: func(t *testing.T, d *db.DB, s *Stocktakes) (int64, int64) {
				st, _ := stocktakeBeforeASale(t, d)
				if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
					t.Fatal(err)
				}
				return st, 2
			},
			wantErr: ErrStocktakeVoided,
		},
		{
			name: "a version that is no longer current",
			setup: func(t *testing.T, d *db.DB, s *Stocktakes) (int64, int64) {
				st, _ := stocktakeBeforeASale(t, d)
				if _, err := s.Void(t.Context(), actor, st, 1); err != nil {
					t.Fatal(err)
				}
				return st, 1
			},
			wantErr: ErrStale,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			id, version := tt.setup(t, d, s)
			before := stocktakeEditWrites(t, d)

			_, voidErr := s.Void(t.Context(), actor, id, version)
			_, previewErr := s.PreviewVoid(t.Context(), id, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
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

func TestStocktakeVoidRefusesWhatLeavesALaterSaleShortAndNamesItemAndDate(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	st := countedAt(t, d, 20, 1, 4, 6, nil, 2000)
	later := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 5, cost: 5000})
	stock(t, d, 1, costing.Stock{Quantity: 1, Value: 1000})
	before, stored := stocktakeEditWrites(t, d), mustLoadStocktake(t, d, st)

	_, voidErr := s.Void(t.Context(), actor, st, 1)
	_, previewErr := s.PreviewVoid(t.Context(), st, 1)
	for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		want := ShortfallError{ItemID: 1, At: time.UnixMilli(50), Stock: -1, DocumentKind: kindSale, DocumentID: later, LineNo: 1}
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

func TestStocktakeVoidRefusesEveryLineOfAnArchivedItem(t *testing.T) {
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
			for _, itemID := range tt.archived {
				exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", itemID)
			}
			before, stored := stocktakeEditWrites(t, d), mustLoadStocktake(t, d, st)

			_, voidErr := s.Void(t.Context(), actor, st, version)
			_, previewErr := s.PreviewVoid(t.Context(), st, version)
			for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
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

// Taking an earlier stocktake's units out leaves a later uncosted line that
// found units with no stock before them and nothing to value them at.
func TestStocktakeVoidRefusesALaterUncostedLineThatWouldHaveNoAverage(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	first := countedAt(t, d, 10, 1, 0, 5, 1000, 5000)
	later := countedAt(t, d, 20, 1, 5, 7, nil, 2000)
	stock(t, d, 1, costing.Stock{Quantity: 7, Value: 7000})
	before := stocktakeEditWrites(t, d)

	_, voidErr := s.Void(t.Context(), actor, first, 1)
	_, previewErr := s.PreviewVoid(t.Context(), first, 1)
	for name, err := range map[string]error{"Void": voidErr, "PreviewVoid": previewErr} {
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
