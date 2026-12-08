package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"
)

var (
	//go:embed queries/sale_refunds.sql
	saleRefundsSQL string
	//go:embed queries/list_refunds.sql
	listRefundsSQL string
	//go:embed queries/sale_refund_lines.sql
	saleRefundLinesSQL string
)

// RefundRow is a refund as a list shows it. Lines counts the lines it holds,
// Units sums their quantity and Total, in minor units, sums each one's
// quantity times its sale line's unit price: the lines held are the live
// ones, or for a voided refund those its void removed, so it shows what it
// held. It holds no cost. MadeByID is 0 and MadeByName empty where the audit
// has no first action. VoidedAt is the zero time while the refund is live.
// Version is the refund's ETag, as Refund's.
type RefundRow struct {
	ID         int64
	SaleID     int64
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

// RefundFilter picks the refunds a list shows. Its zero value is every one
// that is not voided.
type RefundFilter struct {
	// SaleID keeps the refunds of this sale; 0 is any.
	SaleID int64
	// IncludeVoided lists voided ones too.
	IncludeVoided bool
}

// ListForSale returns every refund of the sale saleID, voided ones included,
// oldest first by creation time and then ID, in one statement. A sale with no
// refund, or no such sale, has none.
func (r *Refunds) ListForSale(ctx context.Context, saleID int64) ([]RefundRow, error) {
	rows, err := r.listRows(ctx, saleRefundsSQL, saleID)
	if err != nil {
		return nil, fmt.Errorf("list refunds of sale %d: %w", saleID, err)
	}
	return rows, nil
}

// List returns up to limit of the refunds f picks that come after the
// cursor, newest first by creation time and then ID, in one statement. The
// zero Cursor starts at the newest.
func (r *Refunds) List(ctx context.Context, f RefundFilter, after Cursor, limit int) ([]RefundRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list refunds: limit %d is out of range", limit)
	}
	var saleID any
	if f.SaleID != 0 {
		saleID = f.SaleID
	}
	createdAt, id := after.CreatedAt.UnixMilli(), after.ID
	if after == (Cursor{}) {
		// Past the newest possible row.
		createdAt, id = 1<<62, 1<<62
	}
	rows, err := r.listRows(ctx, listRefundsSQL, saleID, f.IncludeVoided, createdAt, id, limit)
	if err != nil {
		return nil, fmt.Errorf("list refunds: %w", err)
	}
	return rows, nil
}

// listRows runs query, whose columns are sale_refunds.sql's.
func (r *Refunds) listRows(ctx context.Context, query string, args ...any) ([]RefundRow, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RefundRow{}
	for rows.Next() {
		var row RefundRow
		var note, madeByName sql.NullString
		var madeByID, voided sql.NullInt64
		var created int64
		err := rows.Scan(&row.ID, &row.SaleID, &note, &row.Lines, &row.Units, &row.Total,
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

// LinesOfSale returns the lines of every refund of the sale saleID, by refund
// ID, each in line order and removed ones included, with the version and
// removal time a line carries, in one statement. A refund with no lines, a
// sale with no refund and no such sale have no entry.
func (r *Refunds) LinesOfSale(ctx context.Context, saleID int64) (map[int64][]RefundLine, error) {
	rows, err := r.db.QueryContext(ctx, saleRefundLinesSQL, saleID)
	if err != nil {
		return nil, fmt.Errorf("read lines of refunds of sale %d: %w", saleID, err)
	}
	defer rows.Close()
	out := make(map[int64][]RefundLine)
	for rows.Next() {
		var refundID int64
		var removed sql.NullInt64
		var l RefundLine
		err := rows.Scan(&refundID, &l.LineNo, &l.SaleLineNo, &l.ItemID, &l.Quantity, &l.UnitPrice, &l.Version, &removed)
		if err != nil {
			return nil, fmt.Errorf("read lines of refunds of sale %d: %w", saleID, err)
		}
		// As in loadRefund: a refunded quantity is at most its sale line's.
		l.LineTotal = l.Quantity * l.UnitPrice
		if removed.Valid {
			l.RemovedAt = time.UnixMilli(removed.Int64)
		}
		out[refundID] = append(out[refundID], l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read lines of refunds of sale %d: %w", saleID, err)
	}
	return out, nil
}
