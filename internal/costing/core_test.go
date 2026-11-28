package costing

import (
	"errors"
	"go/parser"
	"go/token"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLineCost(t *testing.T) {
	tests := []struct {
		name     string
		quantity int64
		unitCost int64
		want     int64
		wantErr  error
	}{
		{name: "plain product", quantity: 3, unitCost: 1000, want: 3000},
		{name: "a cost of 0 is free", quantity: 5, unitCost: 0, want: 0},
		{name: "line value exactly at the limit", quantity: 1_000_000, unitCost: 1_000_000, want: MaxLineValue},
		{name: "one unit at the unit cost limit", quantity: 1, unitCost: MaxUnitCost, want: MaxLineValue},
		{name: "line value one past the limit", quantity: 73, unitCost: 13_698_630_137, wantErr: ErrLineValueLimit},
		{name: "unit cost one past the limit", quantity: 1, unitCost: MaxUnitCost + 1, wantErr: ErrUnitCostLimit},
		{name: "unit cost far past the limit", quantity: 1, unitCost: math.MaxInt64, wantErr: ErrUnitCostLimit},
		{name: "largest quantity at the largest cost overflows int64", quantity: MaxQuantity, unitCost: MaxUnitCost, wantErr: ErrLineValueLimit},
		{name: "a product of exactly 2^64 does not wrap to 0", quantity: 1 << 32, unitCost: 1 << 32, wantErr: ErrLineValueLimit},
		{name: "a product just past int64 is refused", quantity: 1 << 32, unitCost: 1 << 31, wantErr: ErrLineValueLimit},
		{name: "a quantity of 0", quantity: 0, unitCost: 100, wantErr: ErrInvalidQuantity},
		{name: "a negative quantity", quantity: -1, unitCost: 100, wantErr: ErrInvalidQuantity},
		{name: "a negative cost", quantity: 1, unitCost: -1, wantErr: ErrInvalidUnitCost},
		{name: "bad input is named before a limit", quantity: 0, unitCost: MaxUnitCost + 1, wantErr: ErrInvalidQuantity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LineCost(tt.quantity, tt.unitCost)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("LineCost(%d, %d) error = %v; want %v", tt.quantity, tt.unitCost, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("LineCost(%d, %d) = %d; want %d", tt.quantity, tt.unitCost, got, tt.want)
			}
		})
	}
}

func TestLineCostNamesOneLimitOnly(t *testing.T) {
	errs := []error{ErrInvalidQuantity, ErrInvalidUnitCost, ErrUnitCostLimit, ErrLineValueLimit, ErrQuantityLimit, ErrValueLimit}
	_, err := LineCost(MaxQuantity, MaxUnitCost)
	for _, e := range errs {
		if got, want := errors.Is(err, e), e == ErrLineValueLimit; got != want {
			t.Errorf("errors.Is(err, %q) = %t; want %t", e, got, want)
		}
	}
}

func TestAddIncoming(t *testing.T) {
	tests := []struct {
		name     string
		stock    Stock
		quantity int64
		unitCost int64
		want     Stock
		wantErr  error
	}{
		{name: "first purchase", stock: Stock{}, quantity: 3, unitCost: 1000, want: Stock{Quantity: 3, Value: 3000}},
		{name: "second purchase", stock: Stock{Quantity: 3, Value: 3000}, quantity: 4, unitCost: 1100, want: Stock{Quantity: 7, Value: 7400}},
		{name: "a cost of 0 adds nothing to the value", stock: Stock{Quantity: 3, Value: 3000}, quantity: 3, unitCost: 0, want: Stock{Quantity: 6, Value: 3000}},
		{name: "a first purchase at a cost of 0", stock: Stock{}, quantity: 2, unitCost: 0, want: Stock{Quantity: 2, Value: 0}},
		{name: "quantity exactly at the limit", stock: Stock{}, quantity: MaxQuantity, unitCost: 0, want: Stock{Quantity: MaxQuantity}},
		{name: "quantity reaches the limit from below", stock: Stock{Quantity: MaxQuantity - 1, Value: 5}, quantity: 1, unitCost: 0, want: Stock{Quantity: MaxQuantity, Value: 5}},
		{name: "quantity one past the limit", stock: Stock{Quantity: MaxQuantity, Value: 5}, quantity: 1, unitCost: 0, want: Stock{Quantity: MaxQuantity, Value: 5}, wantErr: ErrQuantityLimit},
		{name: "one line one past the quantity limit", stock: Stock{}, quantity: MaxQuantity + 1, unitCost: 0, wantErr: ErrQuantityLimit},
		{name: "a quantity too big to add", stock: Stock{Quantity: 1}, quantity: math.MaxInt64, unitCost: 0, want: Stock{Quantity: 1}, wantErr: ErrQuantityLimit},
		{name: "value exactly at the limit", stock: Stock{Quantity: 9, Value: MaxValue - MaxLineValue}, quantity: 1, unitCost: MaxUnitCost, want: Stock{Quantity: 10, Value: MaxValue}},
		{name: "value one past the limit", stock: Stock{Quantity: 9, Value: MaxValue - MaxLineValue + 1}, quantity: 1, unitCost: MaxUnitCost, want: Stock{Quantity: 9, Value: MaxValue - MaxLineValue + 1}, wantErr: ErrValueLimit},
		{name: "value at the limit takes a free line", stock: Stock{Quantity: 9, Value: MaxValue}, quantity: 1, unitCost: 0, want: Stock{Quantity: 10, Value: MaxValue}},
		{name: "value at the limit takes one more minor unit", stock: Stock{Quantity: 9, Value: MaxValue}, quantity: 1, unitCost: 1, want: Stock{Quantity: 9, Value: MaxValue}, wantErr: ErrValueLimit},
		{name: "line value one past the limit", stock: Stock{}, quantity: 73, unitCost: 13_698_630_137, wantErr: ErrLineValueLimit},
		{name: "a product that overflows int64", stock: Stock{}, quantity: MaxQuantity, unitCost: MaxUnitCost, wantErr: ErrLineValueLimit},
		{name: "unit cost one past the limit", stock: Stock{}, quantity: 1, unitCost: MaxUnitCost + 1, wantErr: ErrUnitCostLimit},
		{name: "a quantity of 0", stock: Stock{Quantity: 1, Value: 1}, quantity: 0, unitCost: 5, want: Stock{Quantity: 1, Value: 1}, wantErr: ErrInvalidQuantity},
		{name: "a negative cost", stock: Stock{}, quantity: 1, unitCost: -5, wantErr: ErrInvalidUnitCost},
		{name: "the line value is named before the quantity", stock: Stock{Quantity: MaxQuantity}, quantity: 73, unitCost: 13_698_630_137, want: Stock{Quantity: MaxQuantity}, wantErr: ErrLineValueLimit},
		{name: "the quantity is named before the value", stock: Stock{Quantity: MaxQuantity, Value: MaxValue}, quantity: 1, unitCost: 1, want: Stock{Quantity: MaxQuantity, Value: MaxValue}, wantErr: ErrQuantityLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AddIncoming(tt.stock, tt.quantity, tt.unitCost)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("AddIncoming(%+v, %d, %d) error = %v; want %v", tt.stock, tt.quantity, tt.unitCost, err, tt.wantErr)
			}
			if tt.wantErr != nil {
				// A refusal hands the stock back as it was.
				tt.want = tt.stock
			}
			if got != tt.want {
				t.Errorf("AddIncoming(%+v, %d, %d) = %+v; want %+v", tt.stock, tt.quantity, tt.unitCost, got, tt.want)
			}
		})
	}
}

func TestWorkedExample(t *testing.T) {
	s, err := AddIncoming(Stock{}, 3, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Stock{Quantity: 3, Value: 3000}); s != want {
		t.Fatalf("after 3 at 1000: %+v; want %+v", s, want)
	}
	if avg, ok := Average(s); !ok || avg != 1000 {
		t.Errorf("average after 3 at 1000 = %d, %t; want 1000, true", avg, ok)
	}

	s, err = AddIncoming(s, 4, 1100)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Stock{Quantity: 7, Value: 7400}); s != want {
		t.Fatalf("after 4 more at 1100: %+v; want %+v", s, want)
	}
	if avg, ok := Average(s); !ok || avg != 1057 {
		t.Errorf("average after 4 more at 1100 = %d, %t; want 1057, true", avg, ok)
	}
}

func TestAverage(t *testing.T) {
	tests := []struct {
		name   string
		stock  Stock
		want   int64
		wantOK bool
	}{
		{name: "no stock", stock: Stock{}, want: 0, wantOK: false},
		{name: "no stock with a stray value", stock: Stock{Value: 10}, want: 0, wantOK: false},
		{name: "stock worth nothing", stock: Stock{Quantity: 4}, want: 0, wantOK: true},
		{name: "exact division", stock: Stock{Quantity: 3, Value: 3000}, want: 1000, wantOK: true},
		{name: "rounds down below a half", stock: Stock{Quantity: 7, Value: 7400}, want: 1057, wantOK: true},
		{name: "rounds up above a half", stock: Stock{Quantity: 3, Value: 2}, want: 1, wantOK: true},
		{name: "exactly a half rounds up", stock: Stock{Quantity: 2, Value: 1}, want: 1, wantOK: true},
		{name: "one and a half rounds up", stock: Stock{Quantity: 2, Value: 3}, want: 2, wantOK: true},
		{name: "two and a half rounds up", stock: Stock{Quantity: 2, Value: 5}, want: 3, wantOK: true},
		{name: "a quarter rounds down", stock: Stock{Quantity: 4, Value: 1}, want: 0, wantOK: true},
		{name: "three quarters rounds up", stock: Stock{Quantity: 4, Value: 7}, want: 2, wantOK: true},
		{name: "just under a half rounds down", stock: Stock{Quantity: 1_000_000_000, Value: 499_999_999}, want: 0, wantOK: true},
		{name: "half of the largest quantity rounds up", stock: Stock{Quantity: 1_000_000_000, Value: 500_000_000}, want: 1, wantOK: true},
		{name: "largest value over one unit", stock: Stock{Quantity: 1, Value: MaxValue}, want: MaxValue, wantOK: true},
		{name: "largest value over the largest quantity", stock: Stock{Quantity: MaxQuantity, Value: MaxValue}, want: 9_007_199, wantOK: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := Average(tt.stock)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("Average(%+v) = %d, %t; want %d, %t", tt.stock, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestMulChecked(t *testing.T) {
	tests := []struct {
		name   string
		a, b   int64
		want   int64
		wantOK bool
	}{
		{name: "small", a: 6, b: 7, want: 42, wantOK: true},
		{name: "zero", a: math.MaxInt64, b: 0, want: 0, wantOK: true},
		{name: "largest that fits", a: math.MaxInt64, b: 1, want: math.MaxInt64, wantOK: true},
		{name: "one past int64", a: 1 << 62, b: 2, wantOK: false},
		{name: "past 64 bits", a: 1 << 32, b: 1 << 32, wantOK: false},
		{name: "far past 64 bits", a: math.MaxInt64, b: math.MaxInt64, wantOK: false},
		{name: "negative operand", a: -1, b: 5, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := mulChecked(tt.a, tt.b)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("mulChecked(%d, %d) = %d, %t; want %d, %t", tt.a, tt.b, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestAddChecked(t *testing.T) {
	tests := []struct {
		name   string
		a, b   int64
		want   int64
		wantOK bool
	}{
		{name: "small", a: 2, b: 3, want: 5, wantOK: true},
		{name: "largest that fits", a: math.MaxInt64 - 1, b: 1, want: math.MaxInt64, wantOK: true},
		{name: "one past int64", a: math.MaxInt64, b: 1, wantOK: false},
		{name: "negative operand", a: 5, b: -1, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := addChecked(tt.a, tt.b)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("addChecked(%d, %d) = %d, %t; want %d, %t", tt.a, tt.b, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// TestNoDatabaseImport keeps the costing arithmetic free of the database: no
// file of the package, except apply.go, may import database/sql.
func TestNoDatabaseImport(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "apply.go" {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		checked++
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("%s: bad import %s: %v", name, imp.Path.Value, err)
			}
			if path == "database/sql" {
				t.Errorf("%s imports database/sql", name)
			}
		}
	}
	if checked == 0 {
		t.Error("no source files were checked")
	}
}
