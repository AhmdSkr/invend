// Package costing works out what incoming and outgoing goods cost and what
// stock on hand is worth. It is arithmetic only: it takes numbers in and gives numbers out,
// with no database and no I/O.
//
// Every number is a whole number of the currency's minor unit (or of units, for
// quantities). The steps, in order, for one incoming line (1 to 3) and one
// outgoing line (4 and 5):
//
//  1. The line's cost is quantity x unit cost, checked for overflow and
//     refused over MaxLineValue (LineCost).
//  2. The new Q is Q + quantity, refused over MaxQuantity (AddIncoming).
//  3. The new V is V + the line's cost, refused over MaxValue (AddIncoming).
//     A cost of 0 adds nothing to V.
//  4. The outgoing line's cost is quantity x V divided by Q, formed in 128
//     bits and rounded half up once; a line that takes all of Q costs
//     exactly V. A quantity over Q is refused (TakeOutgoing).
//  5. The new Q is Q - quantity and the new V is V - the line's cost
//     (TakeOutgoing).
//  6. The average, for display only, is V divided by Q in minor units,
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
	ErrInvalidValue    = errors.New("a value on hand is not negative")
	ErrNotEnoughStock  = errors.New("the quantity is more than is on hand")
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

// TakeOutgoing takes quantity units out of stock s, running steps 4 and 5 in
// order, and returns the new stock and the line's cost. A quantity below 1 is
// refused (ErrInvalidQuantity), as is one over Q, which includes any quantity
// when Q is 0 (ErrNotEnoughStock), and a negative V (ErrInvalidValue). On any
// error s comes back unchanged.
func TakeOutgoing(s Stock, quantity int64) (Stock, int64, error) {
	if quantity < 1 {
		return s, 0, fmt.Errorf("%w: got %d", ErrInvalidQuantity, quantity)
	}
	if quantity > s.Quantity {
		return s, 0, fmt.Errorf("%w: %d taken out of %d on hand", ErrNotEnoughStock, quantity, s.Quantity)
	}
	if s.Value < 0 {
		return s, 0, fmt.Errorf("%w: got %d", ErrInvalidValue, s.Value)
	}

	// Step 4: the line's cost. Taking all of Q costs exactly V; otherwise
	// quantity x V / Q, rounded half up once.
	cost := s.Value
	if quantity < s.Quantity {
		var ok bool
		cost, ok = mulDivRound(quantity, s.Value, s.Quantity)
		if !ok {
			return s, 0, fmt.Errorf("%w: %d x %d / %d does not fit", ErrLineValueLimit, quantity, s.Value, s.Quantity)
		}
	}

	// Step 5: the new Q and the new V. The cost is never more than V, since
	// quantity is never more than Q.
	return Stock{Quantity: s.Quantity - quantity, Value: s.Value - cost}, cost, nil
}

// Average is step 6: the cost of one unit on hand, V divided by Q, in minor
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

// mulDivRound returns a x b / c rounded half up, for non-negative a and b and
// c of at least 1, and false when the answer does not fit in an int64. The
// product is formed in 128 bits, so it may pass 64 bits on the way.
func mulDivRound(a, b, c int64) (int64, bool) {
	negative := a < 0 || b < 0
	if negative || c < 1 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	// Div64 panics when the quotient would not fit in 64 bits, which is when
	// hi is c or more.
	if hi >= uint64(c) {
		return 0, false
	}
	quo, rem := bits.Div64(hi, lo, uint64(c))
	if quo > math.MaxInt64 {
		return 0, false
	}
	// Half or more of c left over rounds up, as in Average.
	if rem < uint64(c)-rem {
		return int64(quo), true
	}
	return addChecked(int64(quo), 1)
}

// addChecked returns a + b for non-negative a and b, and false when the sum
// does not fit in an int64.
func addChecked(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}
