package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

// ErrNoRefund means there is no such refund.
var ErrNoRefund = errors.New("no such refund")

var (
	//go:embed queries/refund.sql
	refundSQL string
)

// Refund is a refund as stored. A note that is absent is empty: the store
// never keeps an empty string. It holds no cost: what its goods cost is
// worked out from its sale's.
type Refund struct {
	ID     int64
	SaleID int64
	Note   string
	// Lines are in line order, removed ones included.
	Lines []RefundLine
	// Version is the refund's ETag: the highest version across its header
	// and its lines.
	Version int64
	// VoidedAt is the zero time while the refund is live.
	VoidedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// VoidedByID is the user of the action that voided the refund, or of the
	// void of its parent that voided it too; 0 while it is live or where the
	// audit has no such action. VoidedByName is that user's name as it is now.
	VoidedByID   int64
	VoidedByName string
	// Total is the sum of LineTotal over the lines that are not removed, in
	// minor units. It is worked out on reading, never stored.
	Total int64
	// MadeByID is the user who took the refund's first action, 0 where the
	// audit has no such action, and MadeByName that user's name as it is now.
	MadeByID   int64
	MadeByName string
}

// RefundLine is one line of a refund as stored: Quantity units brought back
// of the line SaleLineNo of the refund's sale, which holds ItemID. UnitPrice
// is that sale line's unit price and LineTotal is Quantity times it, in minor
// units of the stored currency, worked out on reading.
type RefundLine struct {
	LineNo     int64
	SaleLineNo int64
	ItemID     int64
	Quantity   int64
	UnitPrice  int64
	LineTotal  int64
	// Version is the version that last wrote the line. A void removes the
	// lines it held at its own version.
	Version int64
	// RemovedAt is the zero time while the line is live.
	RemovedAt time.Time
}

// loadRefund reads the refund with id, its lines and who made it in one
// statement, or returns ErrNoRefund.
func loadRefund(ctx context.Context, q db.Querier, id int64) (Refund, error) {
	rows, err := q.QueryContext(ctx, refundSQL, id)
	if err != nil {
		return Refund{}, fmt.Errorf("read refund %d: %w", id, err)
	}
	defer rows.Close()
	var r Refund
	found := false
	for rows.Next() {
		var note, madeByName, voidedByName sql.NullString
		var voided, madeByID, voidedByID, lineNo, saleLineNo, itemID, quantity, unitPrice, lineVersion, removed sql.NullInt64
		var created, updated int64
		var header Refund
		err := rows.Scan(&header.ID, &header.SaleID, &note, &voided, &header.Version, &created, &updated,
			&madeByID, &madeByName, &voidedByID, &voidedByName,
			&lineNo, &saleLineNo, &itemID, &quantity, &unitPrice, &lineVersion, &removed)
		if err != nil {
			return Refund{}, fmt.Errorf("read refund %d: %w", id, err)
		}
		if !found {
			found = true
			r = header
			r.Note = note.String
			if voided.Valid {
				r.VoidedAt = time.UnixMilli(voided.Int64)
			}
			r.CreatedAt, r.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
			r.MadeByID, r.MadeByName = madeByID.Int64, madeByName.String
			r.VoidedByID, r.VoidedByName = voidedByID.Int64, voidedByName.String
			r.Lines = []RefundLine{}
		}
		if !lineNo.Valid {
			continue // a refund with no lines
		}
		// A refunded quantity is at most its sale line's, whose total was
		// checked within the limit of a line, so this cannot overflow.
		l := RefundLine{
			LineNo: lineNo.Int64, SaleLineNo: saleLineNo.Int64, ItemID: itemID.Int64, Quantity: quantity.Int64,
			UnitPrice: unitPrice.Int64, LineTotal: quantity.Int64 * unitPrice.Int64, Version: lineVersion.Int64,
		}
		if removed.Valid {
			l.RemovedAt = time.UnixMilli(removed.Int64)
		} else {
			r.Total += l.LineTotal
		}
		if lineVersion.Int64 > r.Version {
			r.Version = lineVersion.Int64
		}
		r.Lines = append(r.Lines, l)
	}
	if err := rows.Err(); err != nil {
		return Refund{}, fmt.Errorf("read refund %d: %w", id, err)
	}
	if !found {
		return Refund{}, ErrNoRefund
	}
	return r, nil
}
