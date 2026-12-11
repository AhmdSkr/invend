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

// wasteEditWritten counts every table a waste's edit writes to, and the stock
// it changes.
type wasteEditWritten struct {
	wastes, lines, lineHistory, headerHistory, saleLineHistory, actions, effects int
	stock                                                                        [3]costing.Stock
}

func wasteEditWrites(t *testing.T, d *db.DB) wasteEditWritten {
	t.Helper()
	return wasteEditWritten{
		wastes: count(t, d, "wastes"), lines: count(t, d, "waste_lines"),
		lineHistory: count(t, d, "waste_lines_history"), headerHistory: count(t, d, "wastes_history"),
		saleLineHistory: count(t, d, "sale_lines_history"),
		actions:         count(t, d, "action_audit"), effects: count(t, d, "system_audit"),
		stock: [3]costing.Stock{stockOf(t, d, 1), stockOf(t, d, 2), stockOf(t, d, 3)},
	}
}

func editWaste(version int64, note string, lines ...NewWasteLine) WasteEdit {
	return WasteEdit{Version: version, Note: note, Lines: lines}
}

// wasteLineOf is the stored cost, cause and version of a line of a waste.
func wasteLineOf(t *testing.T, d *db.DB, wasteID int64, lineNo int) storedLine {
	t.Helper()
	var cause *string
	var l storedLine
	err := d.QueryRowContext(t.Context(), "SELECT line_cost, cause, version FROM waste_lines WHERE waste_id = ? AND line_no = ?",
		wasteID, lineNo).Scan(&l.cost, &cause, &l.version)
	if err != nil {
		t.Fatal(err)
	}
	if cause != nil {
		l.cause = *cause
	}
	return l
}

// wastedBeforeASale stores 4 of item A bought at 10.00 at time 10, a waste of
// 1 at time 20 and its note "spoiled", 2 more bought at 16.00 at time 30, and
// a sale of 2 at time 40, at the costs the replay gives them. It returns the
// waste's and the sale's IDs.
func wastedBeforeASale(t *testing.T, d *db.DB) (int64, int64) {
	t.Helper()
	boughtAt(t, d, 10, 1, 4, 1000)
	w := wastedAt(t, d, 20, 1, 1, 1000)
	boughtAt(t, d, 30, 1, 2, 1600)
	s := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 2, cost: 2480})
	stock(t, d, 1, costing.Stock{Quantity: 3, Value: 3720})
	return w, s
}

// addWasteLine adds line 2 to the waste w: itemID with units bought at 5.00 at
// time 10, of which quantity is wasted at a cost of quantity x 500.
func addWasteLine(t *testing.T, d *db.DB, w, itemID, units, quantity int64) {
	t.Helper()
	boughtAt(t, d, 10, itemID, units, 500)
	exec(t, d, "INSERT INTO waste_lines (waste_id, line_no, item_id, quantity, line_cost, version, created_at, updated_at) VALUES (?, 2, ?, ?, ?, 1, 20, 20)",
		w, itemID, quantity, quantity*500)
	stock(t, d, itemID, costing.Stock{Quantity: units - quantity, Value: (units - quantity) * 500})
}

func TestWasteEdit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, d *db.DB, w int64)
		in    func(w int64) WasteEdit
		check func(t *testing.T, d *db.DB, got Waste, w, sale int64)
	}{
		{
			name: "a changed quantity is costed at the waste's place and re-costs the later sale",
			in:   func(w int64) WasteEdit { return editWaste(1, "spoiled", discard(1, 2)) },
			check: func(t *testing.T, d *db.DB, got Waste, w, sale int64) {
				if len(got.Lines) != 1 || got.Lines[0].Quantity != 2 || got.Lines[0].Cause != "edit" || got.TotalCost != 2000 {
					t.Errorf("waste = %+v, want one line of 2 by an edit, costing 2000", got)
				}
				if got := wasteLineOf(t, d, w, 1); got != (storedLine{cost: 2000, cause: "edit", version: 2}) {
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
				if n := count(t, d, "wastes_history"); n != 0 {
					t.Errorf("%d header rows kept, want none: the note did not change", n)
				}
			},
		},
		{
			name: "an added line is costed at the waste's place",
			setup: func(t *testing.T, d *db.DB, w int64) {
				boughtAt(t, d, 10, 2, 5, 500)
				stock(t, d, 2, costing.Stock{Quantity: 5, Value: 2500})
			},
			in: func(w int64) WasteEdit { return editWaste(1, "spoiled", discard(1, 1), discard(2, 2)) },
			check: func(t *testing.T, d *db.DB, got Waste, w, sale int64) {
				if len(got.Lines) != 2 || got.Lines[1].ItemID != 2 || got.Lines[1].LineNo != 2 || got.Lines[1].Quantity != 2 {
					t.Fatalf("waste = %+v, want a second line of 2 of item 2", got)
				}
				if got := wasteLineOf(t, d, w, 2); got != (storedLine{cost: 1000, cause: "edit", version: 2}) {
					t.Errorf("added line = %+v, want 1000 by an edit at version 2", got)
				}
				if got := wasteLineOf(t, d, w, 1); got != (storedLine{cost: 1000, version: 1}) {
					t.Errorf("unchanged line = %+v, want 1000 at version 1: nothing written", got)
				}
				if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 3, Value: 1500}) {
					t.Errorf("stock of item 2 = %+v, want 3 worth 1500", got)
				}
			},
		},
		{
			name:  "a line left out is removed and its goods go back into stock",
			setup: func(t *testing.T, d *db.DB, w int64) { addWasteLine(t, d, w, 2, 5, 2) },
			in:    func(w int64) WasteEdit { return editWaste(1, "spoiled", discard(1, 1)) },
			check: func(t *testing.T, d *db.DB, got Waste, w, sale int64) {
				if len(got.Lines) != 2 || got.Lines[1].RemovedAt.IsZero() || got.Lines[1].Cause != "edit" || got.Lines[1].Version != 2 {
					t.Fatalf("waste = %+v, want line 2 removed by an edit at version 2", got)
				}
				if got.TotalCost != 1000 {
					t.Errorf("total cost = %d, want 1000: the live line only", got.TotalCost)
				}
				if got := stockOf(t, d, 2); got != (costing.Stock{Quantity: 5, Value: 2500}) {
					t.Errorf("stock of item 2 = %+v, want 5 worth 2500", got)
				}
			},
		},
		{
			name: "a changed note writes the header alone",
			in:   func(w int64) WasteEdit { return editWaste(1, "  lost\r\nin transit ", discard(1, 1)) },
			check: func(t *testing.T, d *db.DB, got Waste, w, sale int64) {
				if got.Note != "lost\nin transit" || got.Version != 2 {
					t.Errorf("waste = %+v, want the trimmed note at version 2", got)
				}
				if got := wasteLineOf(t, d, w, 1); got != (storedLine{cost: 1000, version: 1}) {
					t.Errorf("line = %+v, want it as it was", got)
				}
				if n := count(t, d, "wastes_history"); n != 1 {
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
			d, _, ws := openWasteStore(t)
			w, sale := wastedBeforeASale(t, d)
			if tt.setup != nil {
				tt.setup(t, d, w)
			}
			before := mustLoadWaste(t, d, w)

			got, err := ws.Edit(t.Context(), actor, w, tt.in(w))
			if err != nil {
				t.Fatalf("Edit = %v", err)
			}
			if got.Version != before.Version+1 || !got.CreatedAt.Equal(before.CreatedAt) || got.LastChangedByID != actor.UserID {
				t.Errorf("waste = %+v, want the next version, the same date and the actor as last change", got)
			}
			tt.check(t, d, got, w, sale)
			want := recordedAction{name: "waste.edit", resource: "waste", resourceID: w, version: got.Version}
			if got := lastAction(t, d); got != want {
				t.Errorf("action = %+v, want %+v", got, want)
			}
		})
	}
}

func mustLoadWaste(t *testing.T, d *db.DB, id int64) Waste {
	t.Helper()
	w, err := loadWaste(t.Context(), d, id)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWasteEditThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	before, waste := wasteEditWrites(t, d), mustLoadWaste(t, d, w)

	got, err := ws.Edit(t.Context(), actor, w, editWaste(1, "spoiled", discard(1, 1)))
	if err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if !reflect.DeepEqual(got, waste) {
		t.Errorf("waste = %+v, want %+v as it was", got, waste)
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
	pv, err := ws.PreviewEdit(t.Context(), w, editWaste(1, "spoiled", discard(1, 1)))
	want := Preview{Sales: []PreviewSale{}, Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{}, Items: []PreviewItem{}}
	if err != nil || !reflect.DeepEqual(pv, want) {
		t.Errorf("PreviewEdit = %+v, %v; want an empty preview", pv, err)
	}
}

func TestWasteEditRefusals(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, d *db.DB, w int64)
		id      func(w int64) int64
		in      WasteEdit
		wantErr error
		field   string
	}{
		{name: "an unknown waste", id: func(int64) int64 { return 99 }, in: editWaste(1, "spoiled", discard(1, 1)), wantErr: ErrNoWaste},
		{name: "a stale version", in: editWaste(2, "spoiled", discard(1, 2)), wantErr: ErrStale},
		{
			name: "a voided waste",
			setup: func(t *testing.T, d *db.DB, w int64) {
				exec(t, d, "UPDATE wastes SET voided_at = 50, version = 2 WHERE id = ?", w)
			},
			in:      editWaste(2, "spoiled", discard(1, 2)),
			wantErr: ErrWasteVoided,
		},
		{name: "a blank note", in: editWaste(1, "  ", discard(1, 2)), wantErr: &ValidationError{}, field: "note"},
		{name: "no lines", in: editWaste(1, "spoiled"), wantErr: &ValidationError{}, field: "lines"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, ws := openWasteStore(t)
			w, _ := wastedBeforeASale(t, d)
			if tt.setup != nil {
				tt.setup(t, d, w)
			}
			id := w
			if tt.id != nil {
				id = tt.id(w)
			}
			before := wasteEditWrites(t, d)

			_, editErr := ws.Edit(t.Context(), actor, id, tt.in)
			_, previewErr := ws.PreviewEdit(t.Context(), id, tt.in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				if tt.field != "" {
					ve, ok := errors.AsType[*ValidationError](err)
					if !ok || len(ve.Fields) != 1 || ve.Fields[0].Field != tt.field {
						t.Errorf("%s = %v, want a *ValidationError of %q", name, err, tt.field)
					}
					continue
				}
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

func TestWasteEditRefusesALineOfAnArchivedItemButNotTheRest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		archived int64
		in       WasteEdit
		wantLine int
		wantItem int64
	}{
		{"a changed line", 2, editWaste(1, "spoiled", discard(1, 1), discard(2, 1)), 1, 2},
		{"a removed line", 2, editWaste(1, "spoiled", discard(1, 1)), -1, 2},
		{"an added line", 3, editWaste(1, "spoiled", discard(1, 1), discard(2, 2), discard(3, 1)), 2, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, ws := openWasteStore(t)
			w, _ := wastedBeforeASale(t, d)
			addWasteLine(t, d, w, 2, 5, 2)
			boughtAt(t, d, 10, 3, 5, 500)
			stock(t, d, 3, costing.Stock{Quantity: 5, Value: 2500})
			exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = ?", tt.archived)
			before := wasteEditWrites(t, d)

			_, editErr := ws.Edit(t.Context(), actor, w, tt.in)
			_, previewErr := ws.PreviewEdit(t.Context(), w, tt.in)
			for name, err := range map[string]error{"Edit": editErr, "PreviewEdit": previewErr} {
				ae, ok := errors.AsType[*ArchivedError](err)
				if !ok || !errors.Is(err, ErrArchived) || ae.Line != tt.wantLine || ae.ItemID != tt.wantItem {
					t.Errorf("%s = %v, want an *ArchivedError of line %d, item %d", name, err, tt.wantLine, tt.wantItem)
				}
			}
			if after := wasteEditWrites(t, d); after != before {
				t.Errorf("writes = %+v, want %+v: nothing", after, before)
			}
		})
	}

	t.Run("the other lines and the note still edit", func(t *testing.T) {
		d, _, ws := openWasteStore(t)
		w, _ := wastedBeforeASale(t, d)
		addWasteLine(t, d, w, 2, 5, 2)
		exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")

		got, err := ws.Edit(t.Context(), actor, w, editWaste(1, "lost", discard(1, 2), discard(2, 2)))
		if err != nil {
			t.Fatalf("Edit = %v", err)
		}
		if got.Note != "lost" || got.Lines[0].Quantity != 2 || got.Lines[1].Version != 1 || !got.Lines[1].RemovedAt.IsZero() {
			t.Errorf("waste = %+v, want the note and line 1 changed and the archived line as it was", got)
		}
	})
}

func TestWasteEditRefusesWhatRunsALaterSaleShort(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	// 4 are bought, 1 wasted and 3 sold: 2 wasted would leave the sale 1 short.
	boughtAt(t, d, 10, 1, 4, 1000)
	w := wastedAt(t, d, 20, 1, 1, 1000)
	sale := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 3, cost: 3000})
	stock(t, d, 1, costing.Stock{})
	before, waste := wasteEditWrites(t, d), mustLoadWaste(t, d, w)
	in := editWaste(1, "spoiled", discard(1, 2))

	_, editErr := ws.Edit(t.Context(), actor, w, in)
	_, previewErr := ws.PreviewEdit(t.Context(), w, in)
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
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}
	if got := mustLoadWaste(t, d, w); !reflect.DeepEqual(got, waste) {
		t.Errorf("waste = %+v, want %+v as it was", got, waste)
	}
}

func TestWastePreviewEditListsTheSalesWastesAndStocktakesItRecosts(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	boughtAt(t, d, 10, 1, 4, 1000)
	w := wastedAt(t, d, 20, 1, 1, 1000)
	boughtAt(t, d, 25, 1, 2, 1600)
	later := wastedAt(t, d, 30, 1, 1, 1240)
	counted := countedAt(t, d, 35, 1, 4, 5, nil, 1240)
	sale := soldAt(t, d, 40, soldLine{itemID: 1, quantity: 1, cost: 1240})
	stock(t, d, 1, costing.Stock{Quantity: 4, Value: 4960})
	before := wasteEditWrites(t, d)
	in := editWaste(1, "spoiled", discard(1, 2))

	got, err := ws.PreviewEdit(t.Context(), w, in)
	if err != nil {
		t.Fatalf("PreviewEdit = %v", err)
	}
	want := Preview{
		Sales:      []PreviewSale{{SaleID: sale, At: time.UnixMilli(40), Old: 1240, New: 1300}},
		Wastes:     []PreviewWaste{{WasteID: later, At: time.UnixMilli(30), Old: 1240, New: 1300}},
		Stocktakes: []PreviewStocktake{{StocktakeID: counted, At: time.UnixMilli(35)}},
		Items: []PreviewItem{{
			ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs",
			Now: costing.Stock{Quantity: 4, Value: 4960}, After: costing.Stock{Quantity: 3, Value: 3900},
		}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("preview = %+v, want %+v", got, want)
	}
	if after := wasteEditWrites(t, d); after != before {
		t.Errorf("writes = %+v, want %+v: nothing", after, before)
	}

	if _, err := ws.Edit(t.Context(), actor, w, in); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	if got := otherLine(t, d, "waste_lines", "waste_id", later); got != (storedLine{cost: 1300, cause: "recost", version: 2}) {
		t.Errorf("later waste's line = %+v, want 1300 by a recost at version 2", got)
	}
	if got := otherLine(t, d, "stocktake_lines", "stocktake_id", counted); got != (storedLine{cost: 1300, cause: "recost", version: 2}) {
		t.Errorf("stocktake line = %+v, want 1300 by a recost at version 2", got)
	}
	if got := saleLine(t, d, sale, 1); got.cost != want.Sales[0].New {
		t.Errorf("later sale's cost = %d, want the preview's %d", got.cost, want.Sales[0].New)
	}
	if got := stockOf(t, d, 1); got != want.Items[0].After {
		t.Errorf("stock = %+v, want the preview's %+v", got, want.Items[0].After)
	}
}
