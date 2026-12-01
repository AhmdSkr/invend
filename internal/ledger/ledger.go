// Package ledger stores the documents that move stock, purchases and sales,
// and keeps each item's stock in step with them.
package ledger

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
)

var (
	// ErrNoCurrency means a cost cannot be entered until root sets the
	// currency.
	ErrNoCurrency = errors.New("no cost can be entered until root sets the currency")
	// ErrArchived means a purchase or a sale named an archived item.
	ErrArchived = errors.New("an archived item cannot be bought or sold; unarchive it first")
	// ErrStockLimit means a purchase would take an item's stock past a limit.
	ErrStockLimit = errors.New("the purchase would take an item's stock over its limit")
	// ErrNoPurchase means there is no such purchase.
	ErrNoPurchase = errors.New("no such purchase")
	// ErrNotEnoughStock means a sale would take more of an item than it holds.
	ErrNotEnoughStock = errors.New("a sale cannot take more than an item holds")
	// ErrNoSale means there is no such sale.
	ErrNoSale = errors.New("no such sale")
)

// The limits a LimitError can name.
const (
	LimitQuantity = "quantity"
	LimitValue    = "value"
)

// ArchivedError names an archived item that refused a purchase or a sale, and
// Line the 0-based index of its line in the request.
type ArchivedError struct {
	Line   int
	ItemID int64
	SKU    string
}

func (e *ArchivedError) Error() string {
	return "item " + e.SKU + " is archived; unarchive it first"
}

func (e *ArchivedError) Unwrap() error { return ErrArchived }

// LineIndex is the 0-based index of the refused line.
func (e *ArchivedError) LineIndex() int { return e.Line }

// LimitError names an item whose stock a purchase would take over a limit,
// which limit: LimitQuantity or LimitValue, and Line the 0-based index of its
// line in the request.
type LimitError struct {
	Line   int
	ItemID int64
	SKU    string
	Limit  string
	cause  error
}

func (e *LimitError) Error() string {
	return "item " + e.SKU + ": the " + e.Limit + " on hand would be over its limit"
}

// Unwrap lets errors.Is find ErrStockLimit and the costing limit behind it.
func (e *LimitError) Unwrap() []error { return []error{ErrStockLimit, e.cause} }

// LineIndex is the 0-based index of the refused line.
func (e *LimitError) LineIndex() int { return e.Line }

// StockError names an item a sale would take more of than it holds, OnHand
// being what it holds in Unit, and Line the 0-based index of its line in the
// request.
type StockError struct {
	Line   int
	ItemID int64
	SKU    string
	Unit   string
	OnHand int64
}

func (e *StockError) Error() string {
	return "item " + e.SKU + ": only " + strconv.FormatInt(e.OnHand, 10) + " " + e.Unit + " in stock"
}

func (e *StockError) Unwrap() error { return ErrNotEnoughStock }

// LineIndex is the 0-based index of the refused line.
func (e *StockError) LineIndex() int { return e.Line }

// LineError is a refusal of one line of a purchase or a sale: an
// *ArchivedError, a *LimitError or a *StockError.
type LineError interface {
	error
	LineIndex() int
}

// LineErrors returns every line refusal in err's tree, in line order, and
// none for an error that holds no line refusal.
func LineErrors(err error) []LineError {
	found := []LineError{}
	var walk func(err error)
	walk = func(err error) {
		switch e := err.(type) {
		case LineError:
			found = append(found, e)
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				walk(child)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	slices.SortStableFunc(found, func(a, b LineError) int { return cmp.Compare(a.LineIndex(), b.LineIndex()) })
	return found
}
