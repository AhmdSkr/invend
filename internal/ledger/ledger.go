// Package ledger stores the documents that move stock, starting with
// purchases, and keeps each item's stock in step with them.
package ledger

import "errors"

var (
	// ErrNoCurrency means a cost cannot be entered until root sets the
	// currency.
	ErrNoCurrency = errors.New("no cost can be entered until root sets the currency")
	// ErrArchived means a purchase named an archived item.
	ErrArchived = errors.New("an archived item cannot be bought; unarchive it first")
	// ErrStockLimit means a purchase would take an item's stock past a limit.
	ErrStockLimit = errors.New("the purchase would take an item's stock over its limit")
	// ErrNoPurchase means there is no such purchase.
	ErrNoPurchase = errors.New("no such purchase")
)

// The limits a LimitError can name.
const (
	LimitQuantity = "quantity"
	LimitValue    = "value"
)

// ArchivedError names the archived item that refused a purchase.
type ArchivedError struct {
	ItemID int64
	SKU    string
}

func (e *ArchivedError) Error() string {
	return "item " + e.SKU + " is archived; unarchive it before buying it"
}

func (e *ArchivedError) Unwrap() error { return ErrArchived }

// LimitError names the item whose stock a purchase would take over a limit,
// and which limit: LimitQuantity or LimitValue.
type LimitError struct {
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
