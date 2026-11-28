// Package costing works out what incoming goods cost and what stock on hand
// is worth. It is arithmetic only: it takes numbers in and gives numbers out,
// with no database and no I/O.
//
// Every number is a whole number of the currency's minor unit (or of units, for
// quantities). The steps, in order, for one incoming line:
//
//  1. The line's cost is quantity x unit cost, checked for overflow and
//     refused over MaxLineValue (LineCost).
//  2. The new Q is Q + quantity, refused over MaxQuantity (AddIncoming).
//  3. The new V is V + the line's cost, refused over MaxValue (AddIncoming).
//     A cost of 0 adds nothing to V.
//  4. The average, for display only, is V divided by Q in minor units,
//     rounded half up (Average). It is never stored.
//
// Arithmetic never wraps: where a result does not fit, the answer is an error.
package costing

import (
	"errors"
	"fmt"
	"math"
	"math/bits"
)

// Limits on what is stored and on what one line may carry.
const (
	// MaxQuantity is the most units one item may have on hand, or one line carry.
	MaxQuantity int64 = 1_000_000_000
	// MaxValue is the most an item's stock may be worth, in minor units.
	MaxValue int64 = 9_007_199_254_740_991
	// MaxUnitCost is the largest cost of one unit, in minor units.
	MaxUnitCost int64 = 1_000_000_000_000
	// MaxLineValue is the largest cost of one line, quantity x unit cost.
	MaxLineValue int64 = 1_000_000_000_000
)

// Each error below names one limit that was passed, or one kind of bad input,
// so callers can say which. Errors returned by this package wrap one of them.
var (
	ErrInvalidQuantity = errors.New("a quantity is at least 1")
	ErrInvalidUnitCost = errors.New("a unit cost is not negative")
	ErrUnitCostLimit   = errors.New("the unit cost is over its limit")
	ErrLineValueLimit  = errors.New("the line's cost is over its limit")
	ErrQuantityLimit   = errors.New("the quantity on hand would be over its limit")
	ErrValueLimit      = errors.New("the value on hand would be over its limit")
)

// Stock is what an item has on hand: Quantity (Q) units, worth Value (V) in
// minor units. The zero Stock is an item with none.
type Stock struct {
	Quantity int64
	Value    int64
}

// LineCost is step 1: the cost of a line, quantity x unitCost. It refuses a
// quantity below 1 or a negative cost (ErrInvalidQuantity, ErrInvalidUnitCost),
// a cost over MaxUnitCost (ErrUnitCostLimit), and a product over MaxLineValue
// or too big to be a number at all (ErrLineValueLimit).
func LineCost(quantity, unitCost int64) (int64, error) {
	if quantity < 1 {
		return 0, fmt.Errorf("%w: got %d", ErrInvalidQuantity, quantity)
	}
	if unitCost < 0 {
		return 0, fmt.Errorf("%w: got %d", ErrInvalidUnitCost, unitCost)
	}
	if unitCost > MaxUnitCost {
		return 0, fmt.Errorf("%w: %d is over %d", ErrUnitCostLimit, unitCost, MaxUnitCost)
	}
	cost, ok := mulChecked(quantity, unitCost)
	if !ok || cost > MaxLineValue {
		return 0, fmt.Errorf("%w: %d x %d is over %d", ErrLineValueLimit, quantity, unitCost, MaxLineValue)
	}
	return cost, nil
}

// AddIncoming takes quantity units bought at unitCost into stock s, running
// steps 1 to 3 in order. The first step that fails decides the error, and s
// comes back unchanged. The new quantity is refused over MaxQuantity
// (ErrQuantityLimit) and the new value over MaxValue (ErrValueLimit); the
// errors of LineCost apply too.
func AddIncoming(s Stock, quantity, unitCost int64) (Stock, error) {
	// Step 1: the line's cost.
	cost, err := LineCost(quantity, unitCost)
	if err != nil {
		return s, err
	}

	// Step 2: the new Q.
	newQuantity, ok := addChecked(s.Quantity, quantity)
	if !ok || newQuantity > MaxQuantity {
		return s, fmt.Errorf("%w: %d on hand and %d more is over %d", ErrQuantityLimit, s.Quantity, quantity, MaxQuantity)
	}

	// Step 3: the new V. A cost of 0 leaves it as it was.
	newValue, ok := addChecked(s.Value, cost)
	if !ok || newValue > MaxValue {
		return s, fmt.Errorf("%w: %d on hand and %d more is over %d", ErrValueLimit, s.Value, cost, MaxValue)
	}

	return Stock{Quantity: newQuantity, Value: newValue}, nil
}

// Average is step 4: the cost of one unit on hand, V divided by Q, in minor
// units rounded half up. It is for display only. With no stock (Q is 0) there
// is no average, and ok is false.
func Average(s Stock) (minor int64, ok bool) {
	if s.Quantity <= 0 {
		return 0, false
	}
	minor, rem := s.Value/s.Quantity, s.Value%s.Quantity
	// Half or more of Q left over rounds up; written as a subtraction so
	// nothing is doubled.
	if rem >= s.Quantity-rem {
		minor++
	}
	return minor, true
}

// mulChecked returns a x b for non-negative a and b, and false when the
// product does not fit in an int64. The full 128-bit product is formed first,
// so nothing is converted until it is known to fit.
func mulChecked(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	if hi != 0 || lo > math.MaxInt64 {
		return 0, false
	}
	return int64(lo), true
}

// addChecked returns a + b for non-negative a and b, and false when the sum
// does not fit in an int64.
func addChecked(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}
