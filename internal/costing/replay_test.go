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

func TestReplayRefunds(t *testing.T) {
	refund := func(of int, quantity int64) Row { return Row{Refund: true, Of: of, Quantity: quantity} }

	tests := []struct {
		name      string
		rows      []Row
		wantCosts []int64
		wantLeft  []int64
		wantStock Stock
	}{
		{
			// 7 at 1000 is V 7000. The sale of 3 costs 3 x 7000 / 7 = 3000,
			// leaving Q 4, V 4000. Refunding 1 costs 1 x 3000 / 3 = 1000 (Q 5,
			// V 5000); refunding the other 2 costs 3000 - 1000 = 2000 (Q 7,
			// V 7000).
			name:      "a sale refunded in two parts",
			rows:      []Row{{Incoming: true, Quantity: 7, UnitCost: 1000}, {Quantity: 3}, refund(1, 1), refund(1, 2)},
			wantCosts: []int64{7000, 3000, 1000, 2000},
			wantLeft:  []int64{7, 4, 5, 7},
			wantStock: Stock{Quantity: 7, Value: 7000},
		},
		{
			// The base timeline to its second sale: 3 at 1000 and 4 at 1100
			// is Q 7, V 7400; the sale of 2 costs 2114 (Q 5, V 5286) and the
			// sale of 3 costs 3 x 5286 / 5 = 3171.6, so 3172 (Q 2, V 2114).
			// Refunding 1 of it costs 1 x 3172 / 3 = 1057.33, so 1057 (Q 3,
			// V 3171); refunding the other 2 costs 3172 - 1057 = 2115 (Q 5,
			// V 5286).
			name:      "a refund share that needs rounding",
			rows:      []Row{{Incoming: true, Quantity: 3, UnitCost: 1000}, {Incoming: true, Quantity: 4, UnitCost: 1100}, {Quantity: 2}, {Quantity: 3}, refund(3, 1), refund(3, 2)},
			wantCosts: []int64{3000, 4400, 2114, 3172, 1057, 2115},
			wantLeft:  []int64{3, 7, 5, 2, 3, 5},
			wantStock: Stock{Quantity: 5, Value: 5286},
		},
		{
			// 7 at 1000; sales of 2 (2000) and 3 (3000) leave Q 2, V 2000.
			// Refunding 2 of the first costs 2000 (Q 4, V 4000) and all 3 of
			// the second 3000 (Q 7, V 7000): each sale counts its own refunds.
			name:      "refunds of two sales counted apart",
			rows:      []Row{{Incoming: true, Quantity: 7, UnitCost: 1000}, {Quantity: 2}, {Quantity: 3}, refund(1, 2), refund(2, 3)},
			wantCosts: []int64{7000, 2000, 3000, 2000, 3000},
			wantLeft:  []int64{7, 5, 2, 4, 7},
			wantStock: Stock{Quantity: 7, Value: 7000},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := slices.Clone(tt.rows)
			got, err := Replay(tt.rows)
			if err != nil {
				t.Fatalf("Replay error = %v; want none", err)
			}
			if !slices.Equal(got.Costs, tt.wantCosts) || got.Stock != tt.wantStock {
				t.Errorf("Replay = %v, %+v; want %v, %+v", got.Costs, got.Stock, tt.wantCosts, tt.wantStock)
			}
			if !slices.Equal(got.Left, tt.wantLeft) {
				t.Errorf("Replay left = %v; want %v", got.Left, tt.wantLeft)
			}
			if !slices.Equal(tt.rows, before) {
				t.Errorf("rows after Replay = %+v; want %+v", tt.rows, before)
			}
		})
	}
}

func TestReplayRefusedRefundNamesTheRow(t *testing.T) {
	purchase := Row{Incoming: true, Quantity: 7, UnitCost: 1000}
	sale := Row{Quantity: 3}
	refund := func(of int, quantity int64) Row { return Row{Refund: true, Of: of, Quantity: quantity} }

	tests := []struct {
		name    string
		rows    []Row
		wantErr error
		wantRow int
	}{
		{
			name:    "more than were sold at once",
			rows:    []Row{purchase, sale, refund(1, 4)},
			wantErr: ErrRefundTooMany,
			wantRow: 2,
		},
		{
			name:    "more than were sold in total",
			rows:    []Row{purchase, sale, refund(1, 2), refund(1, 2)},
			wantErr: ErrRefundTooMany,
			wantRow: 3,
		},
		{
			name:    "a refund of an incoming row",
			rows:    []Row{purchase, sale, refund(0, 1)},
			wantErr: ErrRefundTarget,
			wantRow: 2,
		},
		{
			name:    "a refund of a refund row",
			rows:    []Row{purchase, sale, refund(1, 1), refund(2, 1)},
			wantErr: ErrRefundTarget,
			wantRow: 3,
		},
		{
			name:    "a refund of itself",
			rows:    []Row{purchase, sale, refund(2, 1)},
			wantErr: ErrRefundTarget,
			wantRow: 2,
		},
		{
			name:    "a refund of a later sale",
			rows:    []Row{purchase, refund(2, 1), sale},
			wantErr: ErrRefundTarget,
			wantRow: 1,
		},
		{
			name:    "a refund of a negative row",
			rows:    []Row{purchase, sale, refund(-1, 1)},
			wantErr: ErrRefundTarget,
			wantRow: 2,
		},
		{
			name:    "a refund of a row past the end",
			rows:    []Row{purchase, sale, refund(5, 1)},
			wantErr: ErrRefundTarget,
			wantRow: 2,
		},
		{
			name:    "a refund quantity of 0",
			rows:    []Row{purchase, sale, refund(1, 0)},
			wantErr: ErrInvalidQuantity,
			wantRow: 2,
		},
		{
			// The stock is back at the limit before the refund of 1.
			name:    "the quantity limit passed at a refund",
			rows:    []Row{{Incoming: true, Quantity: MaxQuantity}, {Quantity: 2}, {Incoming: true, Quantity: 2}, refund(1, 1)},
			wantErr: ErrQuantityLimit,
			wantRow: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Replay(tt.rows)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Replay error = %v; want %v", err, tt.wantErr)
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

func TestReplayAtAverage(t *testing.T) {
	buy := func(quantity, unitCost int64) Row { return Row{Incoming: true, Quantity: quantity, UnitCost: unitCost} }
	out := func(quantity int64) Row { return Row{Quantity: quantity} }
	atAverage := func(quantity int64) Row { return Row{AtAverage: true, Quantity: quantity} }

	tests := []struct {
		name      string
		rows      []Row
		wantCosts []int64
		wantLeft  []int64
		wantStock Stock
	}{
		{
			name:      "buy, sell, then count one above expected",
			rows:      []Row{buy(10, 5), out(2), atAverage(1)},
			wantCosts: []int64{50, 10, 5},
			wantLeft:  []int64{10, 8, 9},
			wantStock: Stock{Quantity: 9, Value: 45},
		},
		{
			name:      "an outgoing row after an at-average row costs from the new stock",
			rows:      []Row{buy(3, 3), atAverage(2), out(4)},
			wantCosts: []int64{9, 6, 12},
			wantLeft:  []int64{3, 5, 1},
			wantStock: Stock{Quantity: 1, Value: 3},
		},
		{
			name:      "rounding up at the average",
			rows:      []Row{buy(1, 4), buy(2, 3), atAverage(2)},
			wantCosts: []int64{4, 6, 7},
			wantLeft:  []int64{1, 3, 5},
			wantStock: Stock{Quantity: 5, Value: 17},
		},
		{
			name:      "an at-average row ignores the other fields",
			rows:      []Row{buy(4, 5), {AtAverage: true, Incoming: true, UnitCost: 999, Refund: true, Of: 7, Quantity: 2}},
			wantCosts: []int64{20, 10},
			wantLeft:  []int64{4, 6},
			wantStock: Stock{Quantity: 6, Value: 30},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Replay(tt.rows)
			if err != nil {
				t.Fatalf("Replay error = %v; want none", err)
			}
			if !slices.Equal(got.Costs, tt.wantCosts) || !slices.Equal(got.Left, tt.wantLeft) || got.Stock != tt.wantStock {
				t.Errorf("Replay = %v, %v, %+v; want %v, %v, %+v", got.Costs, got.Left, got.Stock, tt.wantCosts, tt.wantLeft, tt.wantStock)
			}
		})
	}
}

func TestReplayAtAverageRefusalNamesTheRow(t *testing.T) {
	tests := []struct {
		name    string
		rows    []Row
		wantRow int
		wantErr error
	}{
		{
			name:    "an at-average row first has no stock to value at",
			rows:    []Row{{AtAverage: true, Quantity: 1}},
			wantRow: 0,
			wantErr: ErrNoAverage,
		},
		{
			name: "an at-average row after everything was sold",
			rows: []Row{
				{Incoming: true, Quantity: 2, UnitCost: 5},
				{Quantity: 2},
				{AtAverage: true, Quantity: 1},
			},
			wantRow: 2,
			wantErr: ErrNoAverage,
		},
		{
			name: "an at-average row over the quantity limit",
			rows: []Row{
				{Incoming: true, Quantity: MaxQuantity, UnitCost: 0},
				{AtAverage: true, Quantity: 1},
			},
			wantRow: 1,
			wantErr: ErrQuantityLimit,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Replay(tt.rows)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Replay error = %v; want %v", err, tt.wantErr)
			}
			re, ok := errors.AsType[*RowError](err)
			if !ok || re.Row != tt.wantRow {
				t.Fatalf("Replay error = %v; want a *RowError at row %d", err, tt.wantRow)
			}
		})
	}
}

func TestReplayLeavesRowsUnchanged(t *testing.T) {
	rows := []Row{
		{Incoming: true, Quantity: 3, UnitCost: 1000},
		{Incoming: true, Quantity: 4, UnitCost: 1100},
		{Quantity: 2},
		{AtAverage: true, Quantity: 1},
	}
	before := slices.Clone(rows)
	if _, err := Replay(rows); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rows, before) {
		t.Errorf("rows after Replay = %+v; want %+v", rows, before)
	}
}
