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

// stocktakeEditWritten counts every table a stocktake's edit writes to, and
// the stock it changes.
type stocktakeEditWritten struct {
	stocktakes, lines, lineHistory, headerHistory, saleLineHistory, wasteLineHistory, actions, effects int
	stock                                                                                              [3]costing.Stock
}

func stocktakeEditWrites(t *testing.T, d *db.DB) stocktakeEditWritten {
	t.Helper()
	return stocktakeEditWritten{
		stocktakes: count(t, d, "stocktakes"), lines: count(t, d, "stocktake_lines"),
		lineHistory: count(t, d, "stocktake_lines_history"), headerHistory: count(t, d, "stocktakes_history"),
		saleLineHistory: count(t, d, "sale_lines_history"), wasteLineHistory: count(t, d, "waste_lines_history"),
		actions: count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [3]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2), stockOf(t, d, 3)},
	}
}

func editStocktake(version int64, note string, lines ...NewStocktakeLine) StocktakeEdit {
	return StocktakeEdit{Version: version, Note: note, Lines: lines}
}

// stocktakeLineAt is the stored cost, cause and version of a line of a
// stocktake.
func stocktakeLineAt(t *testing.T, d *db.DB, stocktakeID int64, lineNo int) storedLine {
	t.Helper()
	var cause *string
	var l storedLine
	err := d.QueryRowContext(t.Context(),
		"SELECT line_cost, cause, version FROM stocktake_lines WHERE stocktake_id = ? AND line_no = ?",
		stocktakeID, lineNo).Scan(&l.cost, &cause, &l.version)
	if err != nil {
		t.Fatal(err)
	}
	if cause != nil {
		l.cause = *cause
	}
	return l
}

func mustLoadStocktake(t *testing.T, d *db.DB, id int64) Stocktake {
	t.Helper()
	s, err := loadStocktake(t.Context(), d, id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// stocktakeBeforeASale stores 4 of item A bought at 10.00 at time 10, a
// stocktake at time 20 with the note "counted" and one line that expected 4 and
// counted 3, 2 more bought at 16.00 at time 30, and a sale of 2 at time 40, at
// the costs the replay gives them. It returns the stocktake's and the sale's
// IDs.
func stocktakeBeforeASale(t *testing.T, d *db.DB) (int64, int64) {
	t.Helper()
	boughtAt(t, d, 10, 1, 4, 1000)
	st := countedAt(t, d, 20, 1, 4, 3, nil, 1000)
	boughtAt(t, d, 30, 1, 2, 1600)
	s := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 2, cost: 2480})
	stock(t, d, 1, costing.Stock{Quantity: 3, Value: 3720})
	return st, s
}

// addStocktakeLine adds line 2 to the stocktake st: itemID with units bought at
// 5.00 at time 10, of which the stocktake counted counted, at the costs the
// replay gives, which is the average, 5.00 a unit.
func addStocktakeLine(t *testing.T, d *db.DB, st, itemID, units, counted int64) {
	t.Helper()
	boughtAt(t, d, 10, itemID, units, 500)
	cost := max(counted-units, units-counted) * 500
	exec(t, d, "INSERT INTO stocktake_lines (stocktake_id, line_no, item_id, expected, counted, unit_cost, line_cost, version, created_at, updated_at) VALUES (?, 2, ?, ?, ?, NULL, ?, 1, 20, 20)",
		st, itemID, units, counted, cost)
	stock(t, d, itemID, costing.Stock{Quantity: counted, Value: counted * 500})
}

func TestStocktakeEdit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, d *db.DB, st int64)
		in    func(st int64) StocktakeEdit
		check func(t *testing.T, d *db.DB, got Stocktake, st, sale int64)
	}{
		{
			name: "a lower count is costed at the stocktake's place and re-costs the later sale",
			in:   func(st int64) StocktakeEdit { return editStocktake(1, "counted", tally(1, 4, 2, "")) },
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if len(got.Lines) != 1 || got.Lines[0].Counted != 2 || got.Lines[0].Change != -2 || got.Lines[0].Cause != "edit" {
					t.Errorf("stocktake = %+v, want one line counting 2, 2 short, by an edit", got)
				}
				if got := stocktakeLineAt(t, d, st, 1); got != (storedLine{cost: 2000, cause: "edit", version: 2}) {
					t.Errorf("edited line = %+v, want 2000 by an edit at version 2", got)
				}
				if got := saleLine(t, d, sale, 1); got != (storedLine{cost: 2600, cause: "recost", version: 2}) {
					t.Errorf("later sale's line = %+v, want 2600 by a recost at version 2", got)
				}
				if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 2, Value: 2600}) {
					t.Errorf("stock = %+v, want 2 worth 2600", got)
				}
				want := []effect{{name: "cost.recosted", resource: "sales", resourceID: sale, version: 2}}
				if got := effects(t, d); !slices.Equal(got, want) {
					t.Errorf("effects = %+v, want %+v", got, want)
				}
				if n := count(t, d, "stocktakes_history"); n != 0 {
					t.Errorf("%d header rows kept, want none: the note did not change", n)
				}
			},
		},
		{
			name: "a higher count found at the average is costed at the place",
			in:   func(st int64) StocktakeEdit { return editStocktake(1, "counted", tally(1, 4, 6, "")) },
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if got := stocktakeLineAt(t, d, st, 1); got != (storedLine{cost: 2000, cause: "edit", version: 2}) {
					t.Errorf("edited line = %+v, want 2000 by an edit at version 2", got)
				}
				if got := saleLine(t, d, sale, 1); got.cost != 2300 || got.cause != "recost" {
					t.Errorf("later sale's line = %+v, want 2300 by a recost", got)
				}
				if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 6, Value: 6900}) {
					t.Errorf("stock = %+v, want 6 worth 6900", got)
				}
			},
		},
		{
			name: "a higher count with a typed cost takes the units in at it",
			in:   func(st int64) StocktakeEdit { return editStocktake(1, "counted", tally(1, 4, 6, "12.00")) },
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if got.Lines[0].UnitCost != "12.00" || got.Lines[0].Change != 2 {
					t.Errorf("line = %+v, want 2 found at 12.00", got.Lines[0])
				}
				if got := stocktakeLineAt(t, d, st, 1); got != (storedLine{cost: 2400, cause: "edit", version: 2}) {
					t.Errorf("edited line = %+v, want 2400 by an edit at version 2", got)
				}
				if got := saleLine(t, d, sale, 1); got.cost != 2400 {
					t.Errorf("later sale's line = %+v, want 2400", got)
				}
				if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 6, Value: 7200}) {
					t.Errorf("stock = %+v, want 6 worth 7200", got)
				}
			},
		},
		{
			name:  "a line left out is removed and its change goes back into stock",
			setup: func(t *testing.T, d *db.DB, st int64) { addStocktakeLine(t, d, st, 2, 5, 3) },
			in:    func(st int64) StocktakeEdit { return editStocktake(1, "counted", tally(1, 4, 3, "")) },
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if len(got.Lines) != 2 || got.Lines[1].RemovedAt.IsZero() || got.Lines[1].Cause != "edit" || got.Lines[1].Version != 2 {
					t.Fatalf("stocktake = %+v, want line 2 removed by an edit at version 2", got)
				}
				if got := stocktakeLineAt(t, d, st, 1); got != (storedLine{cost: 1000, version: 1}) {
					t.Errorf("unchanged line = %+v, want 1000 at version 1: nothing written", got)
				}
				if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 5, Value: 2500}) {
					t.Errorf("stock of item 2 = %+v, want 5 worth 2500", got)
				}
				if got := effects(t, d); len(got) != 0 {
					t.Errorf("effects = %+v, want none", got)
				}
			},
		},
		{
			name: "an added line carrying what the books held before is costed at the place",
			setup: func(t *testing.T, d *db.DB, st int64) {
				boughtAt(t, d, 10, 2, 5, 500)
				soldAt(t, d, 15, soldLine{itemID: 2, quantity: 1, cost: 500})
				stock(t, d, 2, costing.Stock{Quantity: 4, Value: 2000})
			},
			in: func(st int64) StocktakeEdit {
				return editStocktake(1, "counted", tally(1, 4, 3, ""), tally(2, 4, 6, ""))
			},
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if len(got.Lines) != 2 || got.Lines[1].ItemID != 2 || got.Lines[1].LineNo != 2 ||
					got.Lines[1].Expected != 4 || got.Lines[1].Counted != 6 {
					t.Fatalf("stocktake = %+v, want a second line of item 2 that expected 4 and counted 6", got)
				}
				if got := stocktakeLineAt(t, d, st, 2); got != (storedLine{cost: 1000, cause: "edit", version: 2}) {
					t.Errorf("added line = %+v, want 1000 by an edit at version 2", got)
				}
				if got := stocktakeLineAt(t, d, st, 1); got != (storedLine{cost: 1000, version: 1}) {
					t.Errorf("unchanged line = %+v, want 1000 at version 1: nothing written", got)
				}
				if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 6, Value: 3000}) {
					t.Errorf("stock of item 2 = %+v, want 6 worth 3000", got)
				}
			},
		},
		{
			name:  "a count put back to what was expected leaves no row and no cost",
			setup: func(t *testing.T, d *db.DB, st int64) { addStocktakeLine(t, d, st, 2, 5, 3) },
			in: func(st int64) StocktakeEdit {
				return editStocktake(1, "counted", tally(1, 4, 3, ""), tally(2, 5, 5, ""))
			},
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if got.Lines[1].Change != 0 || got.Lines[1].Cause != "edit" || !got.Lines[1].RemovedAt.IsZero() {
					t.Errorf("line 2 = %+v, want it live with no change, by an edit", got.Lines[1])
				}
				if got := stocktakeLineAt(t, d, st, 2); got != (storedLine{cost: 0, cause: "edit", version: 2}) {
					t.Errorf("line 2 = %+v, want no cost by an edit at version 2", got)
				}
				if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 5, Value: 2500}) {
					t.Errorf("stock of item 2 = %+v, want 5 worth 2500", got)
				}
				rows, err := loadTimeline(t.Context(), d, 2)
				if err != nil || len(rows) != 1 || rows[0].Kind != kindPurchase {
					t.Errorf("timeline = %+v, %v; want the purchase alone", rows, err)
				}
			},
		},
		{
			name:  "a line with no change that finds units is costed at its place",
			setup: func(t *testing.T, d *db.DB, st int64) { addStocktakeLine(t, d, st, 2, 5, 5) },
			in: func(st int64) StocktakeEdit {
				return editStocktake(1, "counted", tally(1, 4, 3, ""), tally(2, 5, 7, "6.00"))
			},
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if got.Lines[1].Change != 2 || got.Lines[1].UnitCost != "6.00" {
					t.Errorf("line 2 = %+v, want 2 found at 6.00", got.Lines[1])
				}
				if got := stocktakeLineAt(t, d, st, 2); got != (storedLine{cost: 1200, cause: "edit", version: 2}) {
					t.Errorf("line 2 = %+v, want 1200 by an edit at version 2", got)
				}
				if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 7, Value: 3700}) {
					t.Errorf("stock of item 2 = %+v, want 7 worth 3700", got)
				}
			},
		},
		{
			name: "a cost of 0 is a cost for units found where there is no stock",
			in: func(st int64) StocktakeEdit {
				return editStocktake(1, "counted", tally(1, 4, 3, ""), tally(3, 0, 2, "0"))
			},
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if got.Lines[1].UnitCost != "0.00" {
					t.Errorf("line 2 = %+v, want a unit cost of 0.00", got.Lines[1])
				}
				if got := stockOf(t, d, 3); got != (costing.Stock{Quantity: 2, Value: 0}) {
					t.Errorf("stock of item 3 = %+v, want 2 worth 0", got)
				}
			},
		},
		{
			name: "a changed note writes the header alone",
			in:   func(st int64) StocktakeEdit { return editStocktake(1, "  recount\r\nof shelf 2 ", tally(1, 4, 3, "")) },
			check: func(t *testing.T, d *db.DB, got Stocktake, st, sale int64) {
				if got.Note != "recount\nof shelf 2" || got.Version != 2 {
					t.Errorf("stocktake = %+v, want the trimmed note at version 2", got)
				}
				if got := stocktakeLineAt(t, d, st, 1); got != (storedLine{cost: 1000, version: 1}) {
					t.Errorf("line = %+v, want it as it was", got)
				}
				if n := count(t, d, "stocktakes_history"); n != 1 {
					t.Errorf("%d header rows kept, want 1", n)
				}
				if got := effects(t, d); len(got) != 0 {
					t.Errorf("effects = %+v, want none", got)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			st, sale := stocktakeBeforeASale(t, d)
			if tt.setup != nil {
				tt.setup(t, d, st)
			}
			before := mustLoadStocktake(t, d, st)

			got, err := s.Edit(t.Context(), actor, st, tt.in(st))
			if err != nil {
				t.Fatalf("Edit = %v", err)
			}
			if got.Version != before.Version+1 || !got.CreatedAt.Equal(before.CreatedAt) || got.LastChangedByID != actor.UserID {
				t.Errorf("stocktake = %+v, want the next version, the same date and the actor as last change", got)
			}
			tt.check(t, d, got, st, sale)
			want := recordedAction{name: "stocktake.edit", resource: "stocktakes", resourceID: st, version: got.Version}
			if got := lastAction(t, d); got != want {
				t.Errorf("action = %+v, want %+v", got, want)
			}
		})
	}
}

func TestStocktakeEditOfATypedCostCostsTheLineAndRecostsTheLaterSale(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	st := countedAt(t, d, 20, 1, 4, 6, 1100, 2200)
	sale := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 3, cost: 3100})
	stock(t, d, 1, costing.Stock{Quantity: 3, Value: 3100})

	got, err := s.Edit(t.Context(), actor, st, editStocktake(1, "counted", tally(1, 4, 6, "14.00")))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got.Lines[0].UnitCost != "14.00" || got.Lines[0].Cause != "edit" {
		t.Errorf("line = %+v, want a unit cost of 14.00 by an edit", got.Lines[0])
	}
	if got := stocktakeLineAt(t, d, st, 1); got != (storedLine{cost: 2800, cause: "edit", version: 2}) {
		t.Errorf("edited line = %+v, want 2800 by an edit at version 2", got)
	}
	if got := saleLine(t, d, sale, 1); got != (storedLine{cost: 3400, cause: "recost", version: 2}) {
		t.Errorf("later sale's line = %+v, want 3400 by a recost at version 2", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 3400}) {
		t.Errorf("stock = %+v, want 3 worth 3400", got)
	}
}

func TestStocktakeEditThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	st, _ := stocktakeBeforeASale(t, d)
	before, stocktake := stocktakeEditWrites(t, d), mustLoadStocktake(t, d, st)
	in := editStocktake(1, "counted", tally(1, 4, 3, ""))

	got, err := s.Edit(t.Context(), actor, st, in)
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if !reflect.DeepEqual(got, stocktake) {
		t.Errorf("stocktake = %+v, want %+v as it was", got, stocktake)
	}
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
	pv, err := s.PreviewEdit(t.Context(), st, in)
	want := Preview{Sales: []PreviewSale{}, Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{}, Items: []PreviewItem{}}
	if err != nil || !reflect.DeepEqual(pv, want) {
		t.Errorf("PreviewEdit = %+v, %v; want an empty preview", pv, err)
	}
}

// validationField reports whether err is a *ValidationError with exactly one
// field, field.
func validationField(err error, field string) bool {
	ve, ok := errors.AsType[*ValidationError](err)
	return ok && len(ve.Fields) == 1 && ve.Fields[0].Field == field
}

func TestStocktakeEditRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, d *db.DB, st int64)
		id    func(st int64) int64
		in    StocktakeEdit
		// is checks the error; what says what it should be, for a failure.
		is   func(err error) bool
		what string
	}{
		{
			name: "an unknown stocktake", id: func(int64) int64 { return 99 },
			in:   editStocktake(1, "counted", tally(1, 4, 2, "")),
			is:   func(err error) bool { return errors.Is(err, ErrNoStocktake) },
			what: "ErrNoStocktake",
		},
		{
			name: "a stale version", in: editStocktake(2, "counted", tally(1, 4, 2, "")),
			is:   func(err error) bool { return errors.Is(err, ErrStale) },
			what: "ErrStale",
		},
		{
			name: "a voided stocktake",
			setup: func(t *testing.T, d *db.DB, st int64) {
				exec(t, d, "UPDATE stocktakes SET voided_at = 50, version = 2 WHERE id = ?", st)
			},
			in:   editStocktake(2, "counted", tally(1, 4, 2, "")),
			is:   func(err error) bool { return errors.Is(err, ErrStocktakeVoided) },
			what: "ErrStocktakeVoided",
		},
		{
			name: "a blank note", in: editStocktake(1, "  ", tally(1, 4, 2, "")),
			is:   func(err error) bool { return validationField(err, "note") },
			what: "a *ValidationError of note",
		},
		{
			name: "no lines", in: editStocktake(1, "counted"),
			is:   func(err error) bool { return validationField(err, "lines") },
			what: "a *ValidationError of lines",
		},
		{
			name: "a saved line with another expected count", in: editStocktake(1, "counted", tally(1, 3, 2, "")),
			is:   func(err error) bool { return validationField(err, "lines/0/expected") },
			what: "a *ValidationError of lines/0/expected",
		},
		{
			name: "a cost on a line that lost units", in: editStocktake(1, "counted", tally(1, 4, 2, "5.00")),
			is:   func(err error) bool { return validationField(err, "lines/0/unit_cost") },
			what: "a *ValidationError of lines/0/unit_cost",
		},
		{
			name: "a cost on a line with no change", in: editStocktake(1, "counted", tally(1, 4, 4, "5.00")),
			is:   func(err error) bool { return validationField(err, "lines/0/unit_cost") },
			what: "a *ValidationError of lines/0/unit_cost",
		},
		{
			name: "units found with no cost where there is no stock before them",
			in:   editStocktake(1, "counted", tally(1, 4, 3, ""), tally(3, 0, 2, "")),
			is:   func(err error) bool { return validationField(err, "lines/1/unit_cost") },
			what: "a *ValidationError of lines/1/unit_cost",
		},
		{
			name: "an added line with an expected count other than what the books held before",
			setup: func(t *testing.T, d *db.DB, st int64) {
				boughtAt(t, d, 10, 2, 5, 500)
				soldAt(t, d, 15, soldLine{itemID: 2, quantity: 1, cost: 500})
				stock(t, d, 2, costing.Stock{Quantity: 4, Value: 2000})
			},
			in: editStocktake(1, "counted", tally(1, 4, 3, ""), tally(2, 5, 6, "")),
			is: func(err error) bool {
				se, ok := errors.AsType[*StaleCountError](err)
				want := []StaleCountLine{{LineNo: 2, ItemID: 2, Expected: 5, Stock: 4}}
				return ok && errors.Is(err, ErrStaleCount) && reflect.DeepEqual(se.Lines, want)
			},
			what: "a *StaleCountError naming line 2, expected 5, stock 4",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			st, _ := stocktakeBeforeASale(t, d)
			if tt.setup != nil {
				tt.setup(t, d, st)
			}
			id := st
			if tt.id != nil {
				id = tt.id(st)
			}
			before := stocktakeEditWrites(t, d)

			_, editErr := s.Edit(t.Context(), actor, id, tt.in)
			_, previewErr := s.PreviewEdit(t.Context(), id, tt.in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				if !tt.is(err) {
					t.Errorf("%s = %v, want %s", name, err, tt.what)
				}
			}
			if after := stocktakeEditWrites(t, d); after != before {
				t.Errorf("writes = %+v, want %+v: nothing", after, before)
			}
		})
	}
}

func TestStocktakeEditRefusesALineOfAnArchivedItemButNotTheRest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		archived int64
		in       StocktakeEdit
		wantLine int
		wantItem int64
	}{
		{"a changed line", 2, editStocktake(1, "counted", tally(1, 4, 3, ""), tally(2, 5, 2, "")), 1, 2},
		{"a removed line", 2, editStocktake(1, "counted", tally(1, 4, 3, "")), -1, 2},
		{"an added line", 3, editStocktake(1, "counted", tally(1, 4, 3, ""), tally(2, 5, 3, ""), tally(3, 5, 6, "")), 2, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, _, s := openStocktakeStore(t)
			st, _ := stocktakeBeforeASale(t, d)
			addStocktakeLine(t, d, st, 2, 5, 3)
			boughtAt(t, d, 10, 3, 5, 500)
			stock(t, d, 3, costing.Stock{Quantity: 5, Value: 2500})
			exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", tt.archived)
			before := stocktakeEditWrites(t, d)

			_, editErr := s.Edit(t.Context(), actor, st, tt.in)
			_, previewErr := s.PreviewEdit(t.Context(), st, tt.in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				ae, ok := errors.AsType[*ArchivedError](err)
				if !ok || !errors.Is(err, ErrArchived) || ae.Line != tt.wantLine || ae.ItemID != tt.wantItem {
					t.Errorf("%s = %v, want an *ArchivedError of line %d, item %d", name, err, tt.wantLine, tt.wantItem)
				}
			}
			if after := stocktakeEditWrites(t, d); after != before {
				t.Errorf("writes = %+v, want %+v: nothing", after, before)
			}
		})
	}

	t.Run("the other lines and the note still edit", func(t *testing.T) {
		d, _, _, s := openStocktakeStore(t)
		st, _ := stocktakeBeforeASale(t, d)
		addStocktakeLine(t, d, st, 2, 5, 3)
		exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")

		got, err := s.Edit(t.Context(), actor, st, editStocktake(1, "recount", tally(1, 4, 2, ""), tally(2, 5, 3, "")))
		if err != nil {
			t.Fatalf("Edit = %v", err)
		}
		if got.Note != "recount" || got.Lines[0].Counted != 2 || got.Lines[1].Version != 1 || !got.Lines[1].RemovedAt.IsZero() {
			t.Errorf("stocktake = %+v, want the note and line 1 changed and the archived line as it was", got)
		}
	})
}

func TestStocktakeEditRefusesWhatRunsALaterSaleShort(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	// 4 are bought, 1 is missing and 3 sold: 2 missing would leave the sale 1
	// short.
	boughtAt(t, d, 10, 1, 4, 1000)
	st := countedAt(t, d, 20, 1, 4, 3, nil, 1000)
	sale := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 3, cost: 3000})
	stock(t, d, 1, costing.Stock{})
	before, stocktake := stocktakeEditWrites(t, d), mustLoadStocktake(t, d, st)
	in := editStocktake(1, "counted", tally(1, 4, 2, ""))

	_, editErr := s.Edit(t.Context(), actor, st, in)
	_, previewErr := s.PreviewEdit(t.Context(), st, in)
	want := ShortfallError{ItemID: 1, At: time.UnixMilli(40), Stock: -1, DocumentKind: kindSale, DocumentID: sale, LineNo: 1}
	for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
		se, ok := errors.AsType[*ShortfallError](err)
		if !ok || !errors.Is(err, ErrNotEnoughStock) {
			t.Fatalf("%s = %v, want a *ShortfallError", name, err)
		}
		if *se != want {
			t.Errorf("%s shortfall = %+v, want %+v", name, *se, want)
		}
	}
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
	if got := mustLoadStocktake(t, d, st); !reflect.DeepEqual(got, stocktake) {
		t.Errorf("stocktake = %+v, want %+v as it was", got, stocktake)
	}
}

func TestStocktakeEditRefusesALaterUncostedLineLeftWithNoStockBeforeIt(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	first := countedAt(t, d, 20, 1, 4, 1, nil, 3000)
	later := countedAt(t, d, 30, 1, 1, 3, nil, 1000)
	stock(t, d, 1, costing.Stock{Quantity: 3, Value: 2000})
	before := stocktakeEditWrites(t, d)
	// Counting none leaves nothing on hand to value the 2 found at 30.
	in := editStocktake(1, "counted", tally(1, 4, 0, ""))

	_, editErr := s.Edit(t.Context(), actor, first, in)
	_, previewErr := s.PreviewEdit(t.Context(), first, in)
	for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
		ne, ok := errors.AsType[*NoAverageError](err)
		if !ok || !errors.Is(err, costing.ErrNoAverage) {
			t.Fatalf("%s = %v, want a *NoAverageError", name, err)
		}
		want := NoAverageError{ItemID: 1, At: time.UnixMilli(30), DocumentID: later, LineNo: 1}
		if *ne != want {
			t.Errorf("%s error = %+v, want %+v", name, *ne, want)
		}
	}
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
}

func TestStocktakeEditRecostsLaterSalesAndWastesButNeverATypedStocktakeLine(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	st := countedAt(t, d, 20, 1, 4, 3, nil, 1000)
	boughtAt(t, d, 25, 1, 2, 1600)
	waste := wastedAt(t, d, 30, 1, 1, 1240)
	typed := countedAt(t, d, 35, 1, 4, 5, 1500, 1500)
	sale := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 1, cost: 1292})
	stock(t, d, 1, costing.Stock{Quantity: 4, Value: 5168})

	if _, err := s.Edit(t.Context(), actor, st, editStocktake(1, "counted", tally(1, 4, 2, ""))); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got := otherLine(t, d, "waste_lines", "waste_id", waste); got != (storedLine{cost: 1300, cause: "recost", version: 2}) {
		t.Errorf("later waste's line = %+v, want 1300 by a recost at version 2", got)
	}
	if got := saleLine(t, d, sale, 1); got != (storedLine{cost: 1350, cause: "recost", version: 2}) {
		t.Errorf("later sale's line = %+v, want 1350 by a recost at version 2", got)
	}
	if got := otherLine(t, d, "stocktake_lines", "stocktake_id", typed); got != (storedLine{cost: 1500, version: 1}) {
		t.Errorf("typed stocktake line = %+v, want 1500 at version 1: never re-costed", got)
	}
	if got := stockOf(t, d, 1); got != (costing.Stock{Quantity: 3, Value: 4050}) {
		t.Errorf("stock = %+v, want 3 worth 4050", got)
	}
	want := []effect{
		{name: "cost.recosted", resource: "sales", resourceID: sale, version: 2},
		{name: "cost.recosted", resource: "waste", resourceID: waste, version: 2},
	}
	if got := effects(t, d); !slices.Equal(got, want) {
		t.Errorf("effects = %+v, want %+v", got, want)
	}
}

func TestStocktakePreviewEditListsTheSalesWastesAndStocktakesItRecosts(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	st := countedAt(t, d, 20, 1, 4, 3, nil, 1000)
	boughtAt(t, d, 25, 1, 2, 1600)
	waste := wastedAt(t, d, 30, 1, 1, 1240)
	later := countedAt(t, d, 35, 1, 4, 5, nil, 1240)
	sale := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 1, cost: 1240})
	stock(t, d, 1, costing.Stock{Quantity: 4, Value: 4960})
	before := stocktakeEditWrites(t, d)
	in := editStocktake(1, "counted", tally(1, 4, 2, ""))

	got, err := s.PreviewEdit(t.Context(), st, in)
	if err != nil {
		t.Fatalf("PreviewEdit = %v", err)
	}
	want := Preview{
		Sales:      []PreviewSale{{SaleID: sale, At: time.UnixMilli(40), Old: 1240, New: 1300}},
		Wastes:     []PreviewWaste{{WasteID: waste, At: time.UnixMilli(30), Old: 1240, New: 1300}},
		Stocktakes: []PreviewStocktake{{StocktakeID: later, At: time.UnixMilli(35)}},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 4, Value: 4960}, After: costing.Stock{Quantity: 3, Value: 3900},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("preview = %+v, want %+v", got, want)
	}
	if after := stocktakeEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}

	if _, err := s.Edit(t.Context(), actor, st, in); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got := otherLine(t, d, "stocktake_lines", "stocktake_id", later); got != (storedLine{cost: 1300, cause: "recost", version: 2}) {
		t.Errorf("later stocktake's line = %+v, want 1300 by a recost at version 2", got)
	}
	if got := saleLine(t, d, sale, 1); got.cost != want.Sales[0].New {
		t.Errorf("sale's line = %+v, want what the preview said, %d", got, want.Sales[0].New)
	}
	if got := otherLine(t, d, "waste_lines", "waste_id", waste); got.cost != want.Wastes[0].New {
		t.Errorf("waste's line = %+v, want what the preview said, %d", got, want.Wastes[0].New)
	}
	if got := stockOf(t, d, 1); got != want.Items[0].After {
		t.Errorf("stock = %+v, want what the preview said, %+v", got, want.Items[0].After)
	}
}
