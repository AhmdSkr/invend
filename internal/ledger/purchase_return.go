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

// ErrNoPurchaseReturn means there is no such return.
var ErrNoPurchaseReturn = errors.New("no such return")

var (
	//go:embed queries/purchase_return.sql
	purchaseReturnSQL string
)

// PurchaseReturn is a return of a purchase's goods as stored. A note that is
// absent is empty: the store never keeps an empty string. It holds no cost
// beyond what its purchase's lines cost.
type PurchaseReturn struct {
	ID         int64
	PurchaseID int64
	Note       string
	// Lines are in line order, removed ones included.
	Lines []PurchaseReturnLine
	// Version is the return's ETag: the highest version across its header
	// and its lines.
	Version int64
	// VoidedAt is the zero time while the return is live.
	VoidedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// VoidedByID is the user of the action that voided the return, or of the
	// void of its parent that voided it too; 0 while it is live or where the
	// audit has no such action. VoidedByName is that user's name as it is now.
	VoidedByID   int64
	VoidedByName string
	// Total is the sum of LineTotal over the lines that are not removed, in
	// minor units. It is worked out on reading, never stored.
	Total int64
	// MadeByID is the user who took the return's first action, 0 where the
	// audit has no such action, and MadeByName that user's name as it is now.
	MadeByID   int64
	MadeByName string
}

// PurchaseReturnLine is one line of a return as stored: Quantity units sent
// back of the line PurchaseLineNo of the return's purchase, which holds
// ItemID. UnitCost is that purchase line's unit cost and LineTotal is
// Quantity times it, in minor units of the stored currency, worked out on
// reading.
type PurchaseReturnLine struct {
	LineNo         int64
	PurchaseLineNo int64
	ItemID         int64
	Quantity       int64
	UnitCost       int64
	LineTotal      int64
	// Version is the version that last wrote the line. A void removes the
	// lines it held at its own version.
	Version int64
	// RemovedAt is the zero time while the line is live.
	RemovedAt time.Time
}

// loadPurchaseReturn reads the return with id, its lines and who made it in
// one statement, or returns ErrNoPurchaseReturn.
func loadPurchaseReturn(ctx context.Context, q db.Querier, id int64) (PurchaseReturn, error) {
	rows, err := q.QueryContext(ctx, purchaseReturnSQL, id)
	if err != nil {
		return PurchaseReturn{}, fmt.Errorf("read return %d: %w", id, err)
	}
	defer rows.Close()
	var r PurchaseReturn
	found := false
	for rows.Next() {
		var note, madeByName, voidedByName sql.NullString
		var voided, madeByID, voidedByID, lineNo, purchaseLineNo, itemID, quantity, unitCost, lineVersion, removed sql.NullInt64
		var created, updated int64
		var header PurchaseReturn
		err := rows.Scan(&header.ID, &header.PurchaseID, &note, &voided, &header.Version, &created, &updated,
			&madeByID, &madeByName, &voidedByID, &voidedByName,
			&lineNo, &purchaseLineNo, &itemID, &quantity, &unitCost, &lineVersion, &removed)
		if err != nil {
			return PurchaseReturn{}, fmt.Errorf("read return %d: %w", id, err)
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
			r.Lines = []PurchaseReturnLine{}
		}
		if !lineNo.Valid {
			continue // a return with no lines
		}
		// A returned quantity is at most its purchase line's, whose cost is
		// held within the limit of a line, so this cannot overflow.
		l := PurchaseReturnLine{
			LineNo: lineNo.Int64, PurchaseLineNo: purchaseLineNo.Int64, ItemID: itemID.Int64, Quantity: quantity.Int64,
			UnitCost: unitCost.Int64, LineTotal: quantity.Int64 * unitCost.Int64, Version: lineVersion.Int64,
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
		return PurchaseReturn{}, fmt.Errorf("read return %d: %w", id, err)
	}
	if !found {
		return PurchaseReturn{}, ErrNoPurchaseReturn
	}
	return r, nil
}
