package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	//go:embed queries/item_stock.sql
	itemStockSQL string
	//go:embed queries/count_ledger_rows.sql
	countLedgerRowsSQL string
	//go:embed queries/ledger_rows.sql
	ledgerRowsSQL string
	//go:embed queries/ledger_rows_after.sql
	ledgerRowsAfterSQL string
)

var (
	// ErrNoItem means there is no such item.
	ErrNoItem = errors.New("no such item")
	// ErrBadView refuses a view that is neither Recorded nor Corrected.
	ErrBadView = errors.New("the ledger view is recorded or corrected")
)

// View is a ledger view: how an item's stock rows are read.
type View string

const (
	// Recorded reads the ledger as it was written, one row for each change
	// of a line's quantity.
	Recorded View = "ledger_recorded"
	// Corrected reads the ledger as it stands now, one row for each live
	// line.
	Corrected View = "ledger_corrected"
)

// withView puts the view's name into query. It is the only text put into a
// query, and only one of the two names above.
func withView(query string, v View) (string, error) {
	if v != Recorded && v != Corrected {
		return "", ErrBadView
	}
	return strings.ReplaceAll(query, "{view}", string(v)), nil
}

// ItemStockInfo is what an item has on hand. Value is in minor units.
// LatestCost is the unit cost of the item's last purchase line that is not
// removed, in ledger order, or nil if it has none.
type ItemStockInfo struct {
	Quantity   int64
	Value      int64
	LatestCost *int64
}

// ItemStock returns what the item has on hand and its latest cost, or
// ErrNoItem. An archived item is read like any other, and an item that was
// never bought has none and no latest cost. It is one statement, so it is all
// from one moment.
func (s *Purchases) ItemStock(ctx context.Context, itemID int64) (ItemStockInfo, error) {
	var info ItemStockInfo
	var cost sql.NullInt64
	err := s.db.QueryRowContext(ctx, itemStockSQL, itemID).Scan(&info.Quantity, &info.Value, &cost)
	if errors.Is(err, sql.ErrNoRows) {
		return ItemStockInfo{}, ErrNoItem
	}
	if err != nil {
		return ItemStockInfo{}, fmt.Errorf("read stock of item %d: %w", itemID, err)
	}
	if cost.Valid {
		info.LatestCost = &cost.Int64
	}
	return info, nil
}

// LedgerRow is one row of an item's ledger. Balance is the item's quantity
// after this row, in ledger order. UnitCost is the cost the line had at this
// version, set on purchase rows, and on return rows the cost of the purchase
// line returned. UnitPrice is the price the line had, set on sale rows, and on
// refund rows the price of the sale line refunded. ParentID is the sale a
// refund belongs to or the purchase a return belongs to, so a page can link to
// it, and 0 for other kinds. What a sale's goods cost is never read.
type LedgerRow struct {
	Kind       string
	DocumentID int64
	LineNo     int64
	Version    int64
	At         time.Time
	Quantity   int64
	Balance    int64
	UnitCost   *int64
	UnitPrice  *int64
	ParentID   int64
}

// LedgerCursor is the position of a row in the newest-first ledger: the row's
// own key. LedgerRowsAfter with the zero cursor starts at the newest row.
type LedgerCursor struct {
	At         time.Time
	Kind       string
	DocumentID int64
	LineNo     int64
	Version    int64
}

// CursorOf is the cursor that continues after r.
func CursorOf(r LedgerRow) LedgerCursor {
	return LedgerCursor{At: r.At, Kind: r.Kind, DocumentID: r.DocumentID, LineNo: r.LineNo, Version: r.Version}
}

// LedgerRows returns a page of the item's ledger rows in view, newest first,
// and how many rows it has in all. The order is the ledger's: time, then kind
// (purchase, stocktake, sale, refund, return, waste), document, line and
// version. A view that is neither Recorded nor Corrected is ErrBadView, and
// an unknown item has no rows rather than an error.
//
// Each row's balance and the total are computed over all the item's rows
// before the page is cut, in the one statement that reads the page, so a page
// costs a pass over the item's whole ledger. Only a page past the end has no
// row to carry the total, and then a second statement counts.
func (s *Purchases) LedgerRows(ctx context.Context, itemID int64, view View, offset, limit int) ([]LedgerRow, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list ledger: offset %d and limit %d are out of range", offset, limit)
	}
	count, err := withView(countLedgerRowsSQL, view)
	if err != nil {
		return nil, 0, fmt.Errorf("list ledger: %w", err)
	}
	query, _ := withView(ledgerRowsSQL, view)
	rows, total, err := s.ledgerPage(ctx, query, true, itemID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list ledger of item %d: %w", itemID, err)
	}
	if len(rows) == 0 && offset > 0 {
		if err := s.db.QueryRowContext(ctx, count, itemID).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count ledger rows of item %d: %w", itemID, err)
		}
	}
	return rows, total, nil
}

// LedgerRowsAfter returns up to limit of the item's ledger rows in view that
// come after the cursor, newest first, as LedgerRows orders them.
func (s *Purchases) LedgerRowsAfter(ctx context.Context, itemID int64, view View, after LedgerCursor, limit int) ([]LedgerRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list ledger: limit %d is out of range", limit)
	}
	query, err := withView(ledgerRowsAfterSQL, view)
	if err != nil {
		return nil, fmt.Errorf("list ledger: %w", err)
	}
	at, kind := after.At.UnixMilli(), after.Kind
	docID, lineNo, version := after.DocumentID, after.LineNo, after.Version
	if after == (LedgerCursor{}) {
		// Past the newest possible row.
		at, kind, docID, lineNo, version = 1<<62, "waste", 1<<62, 1<<62, 1<<62
	}
	rows, _, err := s.ledgerPage(ctx, query, false, itemID, at, kind, docID, lineNo, version, limit)
	if err != nil {
		return nil, fmt.Errorf("list ledger of item %d: %w", itemID, err)
	}
	return rows, nil
}

// ledgerPage runs query, whose columns are ledger_rows.sql's, the last one
// only if withTotal. The total is 0 for a page with no rows.
func (s *Purchases) ledgerPage(ctx context.Context, query string, withTotal bool, args ...any) ([]LedgerRow, int, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []LedgerRow{}
	var total int
	for rows.Next() {
		var r LedgerRow
		var at int64
		var cost, price, parent sql.NullInt64
		dest := []any{&r.Kind, &r.DocumentID, &r.LineNo, &r.Version, &at, &r.Quantity, &r.Balance, &cost, &price, &parent}
		if withTotal {
			dest = append(dest, &total)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, err
		}
		r.At = time.UnixMilli(at)
		if cost.Valid {
			r.UnitCost = &cost.Int64
		}
		if price.Valid {
			r.UnitPrice = &price.Int64
		}
		r.ParentID = parent.Int64
		out = append(out, r)
	}
	return out, total, rows.Err()
}
