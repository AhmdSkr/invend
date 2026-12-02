package costing

import (
	"errors"
	"fmt"
)

// Row is one line of an item's timeline, in ledger order. An incoming row (a
// purchase line) carries Quantity and UnitCost; an outgoing row (a sale line)
// carries Quantity only, since its cost is worked out from the stock before it.
type Row struct {
	Incoming bool
	Quantity int64
	UnitCost int64
}

// Result is what a replay gives back: Costs holds one line cost per row and
// Left the units on hand after each row, both in the rows' order, and Stock
// is what is on hand after the last row. Both slices are new, never the
// input's.
type Result struct {
	Costs []int64
	Left  []int64
	Stock Stock
}

// ShortError says the stock ran short: the row at index Row would take the
// quantity on hand below zero, to Stock (a negative number).
type ShortError struct {
	Row   int
	Stock int64
}

func (e *ShortError) Error() string {
	return fmt.Sprintf("row %d: %v: stock would reach %d", e.Row, ErrNotEnoughStock, e.Stock)
}

// Unwrap lets errors.Is find ErrNotEnoughStock in a ShortError.
func (e *ShortError) Unwrap() error {
	return ErrNotEnoughStock
}

// RowError is any other refusal of a replay: the row at index Row was
// refused with Err, which wraps one of the core's errors.
type RowError struct {
	Row int
	Err error
}

func (e *RowError) Error() string {
	return fmt.Sprintf("row %d: %v", e.Row, e.Err)
}

// Unwrap lets errors.Is find the core's error in a RowError.
func (e *RowError) Unwrap() error {
	return e.Err
}

// Replay runs an item's whole timeline from no stock, row by row, and returns
// each row's line cost, the units left after it and the stock at the end.
// The steps, in order, for each row:
//
//  1. An incoming row is taken in with AddIncoming; its cost is quantity x
//     unit cost (LineCost).
//  2. An outgoing row is taken out with TakeOutgoing; its cost is the new
//     moving-average cost.
//  3. A row that would take the stock below zero stops the replay with a
//     *ShortError naming it.
//  4. Any other refusal stops the replay with the core's error, wrapped in a
//     *RowError naming the row.
//
// rows is only read: it is neither changed nor kept.
func Replay(rows []Row) (Result, error) {
	costs := make([]int64, 0, len(rows))
	left := make([]int64, 0, len(rows))
	var s Stock

	for i, row := range rows {
		// Step 1: an incoming row adds to the stock at its own cost.
		if row.Incoming {
			cost, err := LineCost(row.Quantity, row.UnitCost)
			if err != nil {
				return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: err}
			}
			next, err := AddIncoming(s, row.Quantity, row.UnitCost)
			if err != nil {
				return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: err}
			}
			s = next
			costs = append(costs, cost)
			left = append(left, s.Quantity)
			continue
		}

		// Step 2: an outgoing row takes from the stock at the average cost.
		next, cost, err := TakeOutgoing(s, row.Quantity)

		// Step 3: too few on hand. TakeOutgoing refuses a quantity below 1
		// first, so here the quantity is at least 1 and Q is between 0 and
		// MaxQuantity: Q - quantity cannot pass int64, and a plain subtraction
		// is safe.
		if errors.Is(err, ErrNotEnoughStock) {
			return Result{Costs: []int64{}, Left: []int64{}}, &ShortError{Row: i, Stock: s.Quantity - row.Quantity}
		}

		// Step 4: any other refusal.
		if err != nil {
			return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: err}
		}
		s = next
		costs = append(costs, cost)
		left = append(left, s.Quantity)
	}

	return Result{Costs: costs, Left: left, Stock: s}, nil
}
