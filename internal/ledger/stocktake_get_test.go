package ledger

import (
	"errors"
	"reflect"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestGetOfAnUnknownStocktakeIsErrNoStocktake(t *testing.T) {
	t.Parallel()
	_, _, _, s := openStocktakeStore(t)
	if _, err := s.Get(t.Context(), 42); !errors.Is(err, ErrNoStocktake) {
		t.Errorf("Get = %v, want ErrNoStocktake", err)
	}
}

func TestGetReturnsTheStocktakeItsLinesAndWhoMadeItWithNoCost(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 4, Value: 1000})
	alice := addUser(t, d, 2, "alice")
	made, _, err := s.Create(t.Context(), alice, "", NewStocktake{
		Note: "monthly", Lines: []NewStocktakeLine{tally(1, 10, 13, "1.50"), tally(2, 4, 2, "")},
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != made.ID || got.Note != "monthly" || len(got.Lines) != 2 || got.Version != 1 {
		t.Errorf("stocktake = %+v, want stocktake %d, note monthly, 2 lines at version 1", got, made.ID)
	}
	if got.MadeByID != 2 || got.MadeByName != "alice" || got.LastChangedByID != 2 || got.VoidedByID != 0 {
		t.Errorf("made by %d %q, last changed by %d, voided by %d; want 2 alice, 2, none",
			got.MadeByID, got.MadeByName, got.LastChangedByID, got.VoidedByID)
	}
	tests := []struct {
		name string
		line int
		want StocktakeLine
	}{
		{"a line that found goods with a cost", 0, StocktakeLine{
			LineNo: 1, ItemID: 1, SKU: "A", Name: "Item A", Unit: "pcs", Expected: 10, Counted: 13, Change: 3, UnitCost: "1.50", Version: 1,
		}},
		{"a line that lost goods has no cost", 1, StocktakeLine{
			LineNo: 2, ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Expected: 4, Counted: 2, Change: -2, Version: 1,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := got.Lines[tt.line]
			l.ID, l.CreatedAt, l.UpdatedAt = 0, tt.want.CreatedAt, tt.want.UpdatedAt
			if !reflect.DeepEqual(l, tt.want) {
				t.Errorf("line = %+v, want %+v", l, tt.want)
			}
		})
	}
}

func TestGetReportsTheStocktakesNewestUpdateAcrossHeaderAndLines(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	made, _, err := s.Create(t.Context(), actor, "", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 9, "")}})
	if err != nil {
		t.Fatal(err)
	}
	later := made.UpdatedAt.UnixMilli() + 5000
	exec(t, d, "UPDATE stocktake_lines SET updated_at = ?, cause = 'recost', version = 2 WHERE stocktake_id = ?", later, made.ID)

	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdatedAt.UnixMilli() != later || got.Version != 2 {
		t.Errorf("updated at %d, version %d; want %d and 2", got.UpdatedAt.UnixMilli(), got.Version, later)
	}
}
