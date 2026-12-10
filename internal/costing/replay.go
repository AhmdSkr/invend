package costing

import (
	"errors"
	"fmt"
)

// Row is one line of an item's timeline, in ledger order. An incoming row (a
// purchase line) carries Quantity and UnitCost; an outgoing row (a sale line)
// carries Quantity only, since its cost is worked out from the stock before it.
// A refund row (Refund set) brings back Quantity units of the sale row at index
// Of in the same rows; its cost is worked out from that sale row's cost, and
// Incoming and UnitCost are ignored. A row with AtAverage set takes in
// Quantity units valued at the average cost of the stock before it; Incoming,
// UnitCost, Refund and Of are ignored.
type Row struct {
	Incoming bool
	Quantity int64
	UnitCost int64
	Refund   bool
	Of       int
	// AtAverage marks units taken in at the current average cost.
	AtAverage bool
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
//  3. A refund row is taken in with AddRefunded; its cost is its share of
//     the replayed cost of the sale row it names (RefundShare). A refund that
//     does not name a sale row before it is refused (ErrRefundTarget).
//  4. A row that would take the stock below zero stops the replay with a
//     *ShortError naming it.
//  5. Any other refusal stops the replay with the core's error, wrapped in a
//     *RowError naming the row.
//  6. An at-average row is taken in with AddAtAverage; its cost is quantity x
//     V / Q of the stock before it. With no stock before it the row is refused
//     (ErrNoAverage), as in step 5.
//
// rows is only read: it is neither changed nor kept.
func Replay(rows []Row) (Result, error) {
	costs := make([]int64, 0, len(rows))
	left := make([]int64, 0, len(rows))
	// refunded holds, for each sale row, the units refunded so far.
	refunded := make([]int64, len(rows))
	var s Stock

	for i, row := range rows {
		// Step 6: an at-average row adds units valued at the stock's average,
		// so the average does not move beyond rounding.
		if row.AtAverage {
			next, cost, err := AddAtAverage(s, row.Quantity)
			if err != nil {
				return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: err}
			}
			s = next
			costs = append(costs, cost)
			left = append(left, s.Quantity)
			continue
		}

		// Step 3, checked next since a refund row's Incoming is ignored: a
		// refund row brings back units of an earlier sale row, at its share
		// of that row's cost. Every earlier row already has its cost in costs.
		if row.Refund {
			earlier := row.Of >= 0 && row.Of < i
			if !earlier || rows[row.Of].Incoming || rows[row.Of].Refund {
				return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: fmt.Errorf("%w: got row %d", ErrRefundTarget, row.Of)}
			}
			share, err := RefundShare(rows[row.Of].Quantity, costs[row.Of], refunded[row.Of], row.Quantity)
			if err != nil {
				return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: err}
			}
			next, err := AddRefunded(s, share, row.Quantity)
			if err != nil {
				return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: err}
			}
			// RefundShare refused a total over the sale's quantity, which
			// TakeOutgoing kept at most MaxQuantity, so a plain addition is
			// safe.
			refunded[row.Of] += row.Quantity
			s = next
			costs = append(costs, share)
			left = append(left, s.Quantity)
			continue
		}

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

		// Step 4: too few on hand. TakeOutgoing refuses a quantity below 1
		// first, so here the quantity is at least 1 and Q is between 0 and
		// MaxQuantity: Q - quantity cannot pass int64, and a plain subtraction
		// is safe.
		if errors.Is(err, ErrNotEnoughStock) {
			return Result{Costs: []int64{}, Left: []int64{}}, &ShortError{Row: i, Stock: s.Quantity - row.Quantity}
		}

		// Step 5: any other refusal.
		if err != nil {
			return Result{Costs: []int64{}, Left: []int64{}}, &RowError{Row: i, Err: err}
		}
		s = next
		costs = append(costs, cost)
		left = append(left, s.Quantity)
	}

	return Result{Costs: costs, Left: left, Stock: s}, nil
}
