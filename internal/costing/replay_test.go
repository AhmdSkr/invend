package costing

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestReplay(t *testing.T) {
	p1 := Row{Incoming: true, Quantity: 3, UnitCost: 1000}
	p2 := Row{Incoming: true, Quantity: 4, UnitCost: 1100}
	p2Dearer := Row{Incoming: true, Quantity: 4, UnitCost: 1200}
	p2Larger := Row{Incoming: true, Quantity: 6, UnitCost: 1100}
	sale := func(quantity int64) Row { return Row{Quantity: quantity} }

	tests := []struct {
		name      string
		rows      []Row
		wantCosts []int64
		wantStock Stock
		wantShort *ShortError
	}{
		{
			name:      "the base timeline",
			rows:      []Row{p1, p2, sale(2), sale(3), sale(2)},
			wantCosts: []int64{3000, 4400, 2114, 3172, 2114},
			wantStock: Stock{},
		},
		{
			name:      "a dearer second purchase with no sales",
			rows:      []Row{p1, p2Dearer},
			wantCosts: []int64{3000, 4800},
			wantStock: Stock{Quantity: 7, Value: 7800},
		},
		{
			name:      "a dearer second purchase and one sale",
			rows:      []Row{p1, p2Dearer, sale(2)},
			wantCosts: []int64{3000, 4800, 2229},
			wantStock: Stock{Quantity: 5, Value: 5571},
		},
		{
			name:      "a dearer second purchase, all sold, then bought again",
			rows:      []Row{p1, p2Dearer, sale(2), sale(3), sale(2), {Incoming: true, Quantity: 5, UnitCost: 1300}},
			wantCosts: []int64{3000, 4800, 2229, 3343, 2228, 6500},
			wantStock: Stock{Quantity: 5, Value: 6500},
		},
		{
			name:      "a larger second purchase and one sale",
			rows:      []Row{p1, p2Larger, sale(2)},
			wantCosts: []int64{3000, 6600, 2133},
			wantStock: Stock{Quantity: 7, Value: 7467},
		},
		{
			name:      "the second purchase voided runs short at the second sale",
			rows:      []Row{p1, sale(2), sale(3), sale(2)},
			wantCosts: []int64{},
			wantShort: &ShortError{Row: 2, Stock: -2},
		},
		{
			name:      "no rows",
			rows:      []Row{},
			wantCosts: []int64{},
			wantStock: Stock{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Replay(tt.rows)
			if tt.wantShort != nil {
				short, ok := errors.AsType[*ShortError](err)
				if !ok || *short != *tt.wantShort {
					t.Fatalf("Replay error = %v; want %v", err, tt.wantShort)
				}
				if !errors.Is(err, ErrNotEnoughStock) {
					t.Errorf("errors.Is(%v, ErrNotEnoughStock) = false; want true", err)
				}
			}
			if tt.wantShort == nil && err != nil {
				t.Fatalf("Replay error = %v; want none", err)
			}
			if got.Costs == nil {
				t.Errorf("Replay costs are nil; want an empty slice")
			}
			if !slices.Equal(got.Costs, tt.wantCosts) || got.Stock != tt.wantStock {
				t.Errorf("Replay = %v, %+v; want %v, %+v", got.Costs, got.Stock, tt.wantCosts, tt.wantStock)
			}
		})
	}
}

func TestReplayLeftIsTheUnitsOnHandAfterEachRow(t *testing.T) {
	p1 := Row{Incoming: true, Quantity: 3, UnitCost: 1000}
	p2 := Row{Incoming: true, Quantity: 4, UnitCost: 1100}
	sale := func(quantity int64) Row { return Row{Quantity: quantity} }

	tests := []struct {
		name     string
		rows     []Row
		wantLeft []int64
	}{
		{
			name:     "the base timeline",
			rows:     []Row{p1, p2, sale(2), sale(3), sale(2)},
			wantLeft: []int64{3, 7, 5, 2, 0},
		},
		{
			name:     "the first sale edited to one unit",
			rows:     []Row{p1, p2, sale(1), sale(3), sale(2)},
			wantLeft: []int64{3, 7, 6, 3, 1},
		},
		{
			name:     "no rows",
			rows:     []Row{},
			wantLeft: []int64{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Replay(tt.rows)
			if err != nil {
				t.Fatalf("Replay error = %v; want none", err)
			}
			if got.Left == nil || !slices.Equal(got.Left, tt.wantLeft) {
				t.Errorf("Replay left = %v; want %v", got.Left, tt.wantLeft)
			}
		})
	}
}

func TestReplaySaleCostsSumToValue(t *testing.T) {
	got, err := Replay([]Row{
		{Incoming: true, Quantity: 3, UnitCost: 1000},
		{Incoming: true, Quantity: 4, UnitCost: 1200},
		{Quantity: 2}, {Quantity: 3}, {Quantity: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, cost := range got.Costs[2:] {
		total += cost
	}
	if total != 7800 {
		t.Errorf("the sale costs sum to %d; want 7800", total)
	}
}

func TestReplayLimitNamesTheRow(t *testing.T) {
	tests := []struct {
		name    string
		rows    []Row
		wantErr error
		wantRow int
	}{
		{
			name:    "the quantity limit passed at a later purchase",
			rows:    []Row{{Incoming: true, Quantity: MaxQuantity}, {Quantity: 1}, {Incoming: true, Quantity: 2}},
			wantErr: ErrQuantityLimit,
			wantRow: 2,
		},
		{
			name:    "a bad quantity at a later sale",
			rows:    []Row{{Incoming: true, Quantity: 3, UnitCost: 1000}, {Quantity: 0}},
			wantErr: ErrInvalidQuantity,
			wantRow: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Replay(tt.rows)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Replay error = %v; want %v", err, tt.wantErr)
			}
			if errors.Is(err, ErrNotEnoughStock) {
				t.Errorf("Replay error = %v; want no shortage", err)
			}
			re, ok := errors.AsType[*RowError](err)
			if !ok || re.Row != tt.wantRow {
				t.Fatalf("Replay error = %v; want a *RowError at row %d", err, tt.wantRow)
			}
			if prefix := "row " + strconv.Itoa(tt.wantRow) + ": "; !strings.HasPrefix(err.Error(), prefix) {
				t.Errorf("Replay error = %q; want it to start with %q", err, prefix)
			}
		})
	}
}

func TestReplayLeavesRowsUnchanged(t *testing.T) {
	rows := []Row{
		{Incoming: true, Quantity: 3, UnitCost: 1000},
		{Incoming: true, Quantity: 4, UnitCost: 1100},
		{Quantity: 2},
	}
	before := slices.Clone(rows)
	if _, err := Replay(rows); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rows, before) {
		t.Errorf("rows after Replay = %+v; want %+v", rows, before)
	}
}
