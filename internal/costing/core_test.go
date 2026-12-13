package costing

import (
	"errors"
	"go/parser"
	"go/token"
	"math"
	"math/big"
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
	errs := []error{ErrInvalidQuantity, ErrInvalidUnitCost, ErrUnitCostLimit, ErrLineValueLimit, ErrQuantityLimit, ErrValueLimit, ErrInvalidValue, ErrNotEnoughStock}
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

func TestTakeOutgoing(t *testing.T) {
	// Taking all but one of the largest quantity at the largest value: the
	// product passes 64 bits, and the answer is checked with math/big.
	bigCost := roundHalfUpBig(MaxQuantity-1, MaxValue, MaxQuantity)
	tests := []struct {
		name     string
		stock    Stock
		quantity int64
		want     Stock
		wantCost int64
		wantErr  error
	}{
		{name: "taking all of the stock costs exactly its value", stock: Stock{Quantity: 7, Value: 7400}, quantity: 7, want: Stock{}, wantCost: 7400},
		{name: "taking all of a stock that does not divide evenly", stock: Stock{Quantity: 3, Value: 1000}, quantity: 3, want: Stock{}, wantCost: 1000},
		{name: "one unit", stock: Stock{Quantity: 7, Value: 7400}, quantity: 1, want: Stock{Quantity: 6, Value: 6343}, wantCost: 1057},
		{name: "exactly a half rounds up", stock: Stock{Quantity: 2, Value: 3}, quantity: 1, want: Stock{Quantity: 1, Value: 1}, wantCost: 2},
		{name: "just under a half rounds down", stock: Stock{Quantity: 1_000_000_000, Value: 499_999_999}, quantity: 1, want: Stock{Quantity: 999_999_999, Value: 499_999_999}, wantCost: 0},
		{name: "stock worth nothing costs nothing", stock: Stock{Quantity: 5}, quantity: 2, want: Stock{Quantity: 3}, wantCost: 0},
		{name: "a product past 64 bits is exact", stock: Stock{Quantity: MaxQuantity, Value: MaxValue}, quantity: MaxQuantity - 1, want: Stock{Quantity: 1, Value: MaxValue - bigCost}, wantCost: bigCost},
		{name: "more than is on hand", stock: Stock{Quantity: 2, Value: 300}, quantity: 3, wantErr: ErrNotEnoughStock},
		{name: "nothing on hand", stock: Stock{}, quantity: 1, wantErr: ErrNotEnoughStock},
		{name: "a negative quantity on hand", stock: Stock{Quantity: -1, Value: 5}, quantity: 1, wantErr: ErrNotEnoughStock},
		{name: "a negative value on hand", stock: Stock{Quantity: 2, Value: -1}, quantity: 1, wantErr: ErrInvalidValue},
		{name: "a quantity of 0", stock: Stock{Quantity: 2, Value: 300}, quantity: 0, wantErr: ErrInvalidQuantity},
		{name: "a negative quantity", stock: Stock{Quantity: 2, Value: 300}, quantity: -1, wantErr: ErrInvalidQuantity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, cost, err := TakeOutgoing(tt.stock, tt.quantity)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("TakeOutgoing(%+v, %d) error = %v; want %v", tt.stock, tt.quantity, err, tt.wantErr)
			}
			if tt.wantErr != nil {
				// A refusal hands the stock back as it was.
				tt.want = tt.stock
			}
			if got != tt.want || cost != tt.wantCost {
				t.Errorf("TakeOutgoing(%+v, %d) = %+v, %d; want %+v, %d", tt.stock, tt.quantity, got, cost, tt.want, tt.wantCost)
			}
		})
	}
}

func TestWorkedExampleOutgoing(t *testing.T) {
	steps := []struct {
		name     string
		quantity int64
		wantCost int64
		want     Stock
	}{
		{name: "take 2", quantity: 2, wantCost: 2114, want: Stock{Quantity: 5, Value: 5286}},
		{name: "take 3", quantity: 3, wantCost: 3172, want: Stock{Quantity: 2, Value: 2114}},
		{name: "take the last 2", quantity: 2, wantCost: 2114, want: Stock{}},
	}
	s := Stock{Quantity: 7, Value: 7400}
	var total int64
	for _, step := range steps {
		got, cost, err := TakeOutgoing(s, step.quantity)
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got != step.want || cost != step.wantCost {
			t.Fatalf("%s: %+v, %d; want %+v, %d", step.name, got, cost, step.want, step.wantCost)
		}
		s = got
		total += cost
	}
	if total != 7400 {
		t.Errorf("the costs sum to %d; want 7400", total)
	}
}

// roundHalfUpBig works out q x v / n rounded half up with math/big, to check
// the 128-bit arithmetic against.
func roundHalfUpBig(q, v, n int64) int64 {
	num := new(big.Int).Mul(big.NewInt(q), big.NewInt(v))
	quo, rem := new(big.Int).QuoRem(num, big.NewInt(n), new(big.Int))
	if rem.Mul(rem, big.NewInt(2)).Cmp(big.NewInt(n)) >= 0 {
		quo.Add(quo, big.NewInt(1))
	}
	return quo.Int64()
}

func TestRefundShare(t *testing.T) {
	// Refunding all but one of the largest sale at the largest cost: the
	// product passes 64 bits, and the answer is checked with math/big.
	bigShare := roundHalfUpBig(MaxQuantity-1, MaxValue, MaxQuantity)
	tests := []struct {
		name           string
		soldQuantity   int64
		cost           int64
		refundedBefore int64
		quantity       int64
		want           int64
		wantErr        error
	}{
		// A sale of 3 that cost 3172: 1 x 3172 / 3 is 1057.33, so 1057.
		{name: "one of three", soldQuantity: 3, cost: 3172, refundedBefore: 0, quantity: 1, want: 1057},
		// 3 x 3172 / 3 is 3172, less the 1057 already refunded.
		{name: "the other two after one", soldQuantity: 3, cost: 3172, refundedBefore: 1, quantity: 2, want: 2115},
		// 2 x 3172 / 3 is 2114.67, so 2115, less 1057.
		{name: "the second of three one at a time", soldQuantity: 3, cost: 3172, refundedBefore: 1, quantity: 1, want: 1058},
		// 3172 less the 2115 of the first two.
		{name: "the last of three one at a time", soldQuantity: 3, cost: 3172, refundedBefore: 2, quantity: 1, want: 1057},
		{name: "all at once costs exactly the sale", soldQuantity: 3, cost: 3172, refundedBefore: 0, quantity: 3, want: 3172},
		{name: "exactly a half rounds up", soldQuantity: 2, cost: 3, refundedBefore: 0, quantity: 1, want: 2},
		{name: "a sale that cost nothing", soldQuantity: 2, cost: 0, refundedBefore: 0, quantity: 1, want: 0},
		{name: "a product past 64 bits is exact", soldQuantity: MaxQuantity, cost: MaxValue, refundedBefore: 0, quantity: MaxQuantity - 1, want: bigShare},
		{name: "more than were sold", soldQuantity: 3, cost: 3172, refundedBefore: 0, quantity: 4, wantErr: ErrRefundTooMany},
		{name: "more than were sold in total", soldQuantity: 3, cost: 3172, refundedBefore: 2, quantity: 2, wantErr: ErrRefundTooMany},
		{name: "a quantity too big to add", soldQuantity: 3, cost: 3172, refundedBefore: 1, quantity: math.MaxInt64, wantErr: ErrRefundTooMany},
		{name: "a quantity of 0", soldQuantity: 3, cost: 3172, refundedBefore: 0, quantity: 0, wantErr: ErrInvalidQuantity},
		{name: "a sold quantity of 0", soldQuantity: 0, cost: 3172, refundedBefore: 0, quantity: 1, wantErr: ErrInvalidQuantity},
		{name: "a negative quantity refunded before", soldQuantity: 3, cost: 3172, refundedBefore: -1, quantity: 1, wantErr: ErrInvalidQuantity},
		{name: "a negative cost", soldQuantity: 3, cost: -1, refundedBefore: 0, quantity: 1, wantErr: ErrInvalidValue},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := RefundShare(tt.soldQuantity, tt.cost, tt.refundedBefore, tt.quantity)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("RefundShare(%d, %d, %d, %d) error = %v; want %v", tt.soldQuantity, tt.cost, tt.refundedBefore, tt.quantity, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("RefundShare(%d, %d, %d, %d) = %d; want %d", tt.soldQuantity, tt.cost, tt.refundedBefore, tt.quantity, got, tt.want)
			}
		})
	}
}

func TestAddRefunded(t *testing.T) {
	tests := []struct {
		name     string
		stock    Stock
		share    int64
		quantity int64
		want     Stock
		wantErr  error
	}{
		{name: "into some stock", stock: Stock{Quantity: 4, Value: 4000}, share: 1000, quantity: 1, want: Stock{Quantity: 5, Value: 5000}},
		{name: "into no stock", stock: Stock{}, share: 2115, quantity: 2, want: Stock{Quantity: 2, Value: 2115}},
		{name: "a share of 0 adds nothing to the value", stock: Stock{Quantity: 4, Value: 4000}, share: 0, quantity: 2, want: Stock{Quantity: 6, Value: 4000}},
		{name: "quantity exactly at the limit", stock: Stock{Quantity: MaxQuantity - 1, Value: 5}, share: 0, quantity: 1, want: Stock{Quantity: MaxQuantity, Value: 5}},
		{name: "quantity one past the limit", stock: Stock{Quantity: MaxQuantity, Value: 5}, share: 0, quantity: 1, wantErr: ErrQuantityLimit},
		{name: "a quantity too big to add", stock: Stock{Quantity: 1}, share: 0, quantity: math.MaxInt64, wantErr: ErrQuantityLimit},
		{name: "value exactly at the limit", stock: Stock{Quantity: 9, Value: MaxValue - 1}, share: 1, quantity: 1, want: Stock{Quantity: 10, Value: MaxValue}},
		{name: "value one past the limit", stock: Stock{Quantity: 9, Value: MaxValue}, share: 1, quantity: 1, wantErr: ErrValueLimit},
		{name: "a share too big to add", stock: Stock{Quantity: 9, Value: 1}, share: math.MaxInt64, quantity: 1, wantErr: ErrValueLimit},
		{name: "a quantity of 0", stock: Stock{Quantity: 1, Value: 1}, share: 5, quantity: 0, wantErr: ErrInvalidQuantity},
		{name: "a negative share", stock: Stock{Quantity: 1, Value: 1}, share: -1, quantity: 1, wantErr: ErrInvalidValue},
		{name: "the quantity is named before the value", stock: Stock{Quantity: MaxQuantity, Value: MaxValue}, share: 1, quantity: 1, wantErr: ErrQuantityLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AddRefunded(tt.stock, tt.share, tt.quantity)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("AddRefunded(%+v, %d, %d) error = %v; want %v", tt.stock, tt.share, tt.quantity, err, tt.wantErr)
			}
			if tt.wantErr != nil {
				// A refusal hands the stock back as it was.
				tt.want = tt.stock
			}
			if got != tt.want {
				t.Errorf("AddRefunded(%+v, %d, %d) = %+v; want %+v", tt.stock, tt.share, tt.quantity, got, tt.want)
			}
		})
	}
}

func TestAddAtAverage(t *testing.T) {
	tests := []struct {
		name     string
		stock    Stock
		quantity int64
		want     Stock
		wantCost int64
		wantErr  error
	}{
		{name: "one unit at an even average", stock: Stock{Quantity: 8, Value: 40}, quantity: 1, want: Stock{Quantity: 9, Value: 45}, wantCost: 5},
		{name: "rounding 6.67 up to 7", stock: Stock{Quantity: 3, Value: 10}, quantity: 2, want: Stock{Quantity: 5, Value: 17}, wantCost: 7},
		{name: "no value on hand costs 0", stock: Stock{Quantity: 5, Value: 0}, quantity: 3, want: Stock{Quantity: 8, Value: 0}, wantCost: 0},
		{name: "no stock has no average", stock: Stock{}, quantity: 1, wantErr: ErrNoAverage},
		{name: "a quantity of 0", stock: Stock{Quantity: 5, Value: 10}, quantity: 0, wantErr: ErrInvalidQuantity},
		{name: "a negative value on hand", stock: Stock{Quantity: 5, Value: -1}, quantity: 1, wantErr: ErrInvalidValue},
		{name: "quantity exactly at the limit", stock: Stock{Quantity: MaxQuantity - 1, Value: 0}, quantity: 1, want: Stock{Quantity: MaxQuantity, Value: 0}},
		{name: "quantity one past the limit", stock: Stock{Quantity: MaxQuantity, Value: 0}, quantity: 1, wantErr: ErrQuantityLimit},
		{name: "value exactly at the limit", stock: Stock{Quantity: 3, Value: 6_755_399_441_055_743}, quantity: 1, want: Stock{Quantity: 4, Value: MaxValue}, wantCost: 2_251_799_813_685_248},
		{name: "value one past the limit", stock: Stock{Quantity: 1, Value: MaxValue}, quantity: 1, wantErr: ErrValueLimit},
		{name: "a cost too big to be a number is over the value limit", stock: Stock{Quantity: 1000, Value: 1_000_000_000_000_000}, quantity: 99_999_000, wantErr: ErrValueLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, cost, err := AddAtAverage(tt.stock, tt.quantity)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("AddAtAverage(%+v, %d) error = %v; want %v", tt.stock, tt.quantity, err, tt.wantErr)
			}
			if tt.wantErr != nil {
				// A refusal hands the stock back as it was.
				tt.want = tt.stock
			}
			if got != tt.want || cost != tt.wantCost {
				t.Errorf("AddAtAverage(%+v, %d) = %+v, %d; want %+v, %d", tt.stock, tt.quantity, got, cost, tt.want, tt.wantCost)
			}
		})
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

func TestMulDivRound(t *testing.T) {
	tests := []struct {
		name    string
		a, b, c int64
		want    int64
		wantOK  bool
	}{
		{name: "exact", a: 3, b: 10, c: 5, want: 6, wantOK: true},
		{name: "exactly a half rounds up", a: 1, b: 3, c: 2, want: 2, wantOK: true},
		{name: "just under a half rounds down", a: 1, b: 499_999_999, c: 1_000_000_000, want: 0, wantOK: true},
		{name: "a product past 64 bits", a: 1 << 32, b: 1 << 32, c: 1 << 4, want: 1 << 60, wantOK: true},
		{name: "a quotient past 64 bits", a: math.MaxInt64, b: math.MaxInt64, c: 1, wantOK: false},
		{name: "a quotient past int64", a: math.MaxInt64, b: 2, c: 1, wantOK: false},
		{name: "rounding up passes int64", a: 1<<32 - 1, b: 1<<32 + 1, c: 2, wantOK: false},
		{name: "a divisor of 0", a: 1, b: 1, c: 0, wantOK: false},
		{name: "negative operand", a: -1, b: 5, c: 1, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := mulDivRound(tt.a, tt.b, tt.c)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("mulDivRound(%d, %d, %d) = %d, %t; want %d, %t", tt.a, tt.b, tt.c, got, ok, tt.want, tt.wantOK)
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
