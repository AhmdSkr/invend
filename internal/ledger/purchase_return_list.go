package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"
)

var (
	//go:embed queries/purchase_returns_of_purchase.sql
	purchaseReturnsOfPurchaseSQL string
	//go:embed queries/list_purchase_returns.sql
	listPurchaseReturnsSQL string
	//go:embed queries/purchase_return_lines.sql
	purchaseReturnLinesSQL string
)

// PurchaseReturnRow is a return as a list shows it. Lines counts the lines it
// holds, Units sums their quantity and Total, in minor units, sums each one's
// quantity times its purchase line's unit cost: the lines held are the live
// ones, or for a voided return those its void removed, so it shows what it
// held. It holds no other cost. MadeByID is 0 and MadeByName empty where the
// audit has no first action. VoidedAt is the zero time while the return is
// live. Version is the return's ETag, as PurchaseReturn's.
type PurchaseReturnRow struct {
	ID         int64
	PurchaseID int64
	Note       string
	Lines      int
	Units      int64
	Total      int64
	MadeByID   int64
	MadeByName string
	CreatedAt  time.Time
	VoidedAt   time.Time
	Version    int64
}

// PurchaseReturnFilter picks the returns a list shows. Its zero value is
// every one that is not voided.
type PurchaseReturnFilter struct {
	// PurchaseID keeps the returns of this purchase; 0 is any.
	PurchaseID int64
	// IncludeVoided lists voided ones too.
	IncludeVoided bool
}

// ListForPurchase returns every return of the purchase purchaseID, voided ones
// included, oldest first by creation time and then ID, in one statement. A
// purchase with no return, or no such purchase, has none.
func (r *PurchaseReturns) ListForPurchase(ctx context.Context, purchaseID int64) ([]PurchaseReturnRow, error) {
	rows, err := r.listRows(ctx, purchaseReturnsOfPurchaseSQL, purchaseID)
	if err != nil {
		return nil, fmt.Errorf("list returns of purchase %d: %w", purchaseID, err)
	}
	return rows, nil
}

// List returns up to limit of the returns f picks that come after the
// cursor, newest first by creation time and then ID, in one statement. The
// zero Cursor starts at the newest.
func (r *PurchaseReturns) List(ctx context.Context, f PurchaseReturnFilter, after Cursor, limit int) ([]PurchaseReturnRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list returns: limit %d is out of range", limit)
	}
	var purchaseID any
	if f.PurchaseID != 0 {
		purchaseID = f.PurchaseID
	}
	createdAt, id := after.CreatedAt.UnixMilli(), after.ID
	if after == (Cursor{}) {
		// Past the newest possible row.
		createdAt, id = 1<<62, 1<<62
	}
	rows, err := r.listRows(ctx, listPurchaseReturnsSQL, purchaseID, f.IncludeVoided, createdAt, id, limit)
	if err != nil {
		return nil, fmt.Errorf("list returns: %w", err)
	}
	return rows, nil
}

// listRows runs query, whose columns are purchase_returns_of_purchase.sql's.
func (r *PurchaseReturns) listRows(ctx context.Context, query string, args ...any) ([]PurchaseReturnRow, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PurchaseReturnRow{}
	for rows.Next() {
		var row PurchaseReturnRow
		var note, madeByName sql.NullString
		var madeByID, voided sql.NullInt64
		var created int64
		err := rows.Scan(&row.ID, &row.PurchaseID, &note, &row.Lines, &row.Units, &row.Total,
			&madeByID, &madeByName, &created, &voided, &row.Version)
		if err != nil {
			return nil, err
		}
		row.Note, row.MadeByName = note.String, madeByName.String
		row.MadeByID = madeByID.Int64
		row.CreatedAt = time.UnixMilli(created)
		if voided.Valid {
			row.VoidedAt = time.UnixMilli(voided.Int64)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// LinesOfPurchase returns the lines of every return of the purchase
// purchaseID, by return ID, each in line order and removed ones included, with
// the version and removal time a line carries, in one statement. A return
// with no lines, a purchase with no return and no such purchase have no
// entry.
func (r *PurchaseReturns) LinesOfPurchase(ctx context.Context, purchaseID int64) (map[int64][]PurchaseReturnLine, error) {
	rows, err := r.db.QueryContext(ctx, purchaseReturnLinesSQL, purchaseID)
	if err != nil {
		return nil, fmt.Errorf("read lines of returns of purchase %d: %w", purchaseID, err)
	}
	defer rows.Close()
	out := make(map[int64][]PurchaseReturnLine)
	for rows.Next() {
		var returnID int64
		var removed sql.NullInt64
		var l PurchaseReturnLine
		err := rows.Scan(&returnID, &l.LineNo, &l.PurchaseLineNo, &l.ItemID, &l.Quantity, &l.UnitCost, &l.Version, &removed)
		if err != nil {
			return nil, fmt.Errorf("read lines of returns of purchase %d: %w", purchaseID, err)
		}
		// As in loadPurchaseReturn: a returned quantity is at most its purchase line's.
		l.LineTotal = l.Quantity * l.UnitCost
		if removed.Valid {
			l.RemovedAt = time.UnixMilli(removed.Int64)
		}
		out[returnID] = append(out[returnID], l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read lines of returns of purchase %d: %w", purchaseID, err)
	}
	return out, nil
}
