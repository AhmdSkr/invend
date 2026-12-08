package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/purchase.sql
	purchaseSQL string
)

// Purchase is a purchase as stored. Optional text that is absent is empty:
// the store never keeps an empty string.
type Purchase struct {
	ID        int64
	Supplier  string
	Reference string
	Note      string
	// Lines are in line order, removed ones included.
	Lines []Line
	// Version is the purchase's ETag: the highest version across its header
	// and its lines.
	Version int64
	// VoidedAt is the zero time while the purchase is live.
	VoidedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// VoidedByID is the user of the action that voided the purchase, 0 while
	// it is live or where the audit has no such action, and VoidedByName that
	// user's name as it is now. After a restore and a new void it is the user
	// of the new void.
	VoidedByID   int64
	VoidedByName string
	// Total is the sum of quantity times unit cost over the lines that are
	// not removed, in minor units. It is worked out on reading, never stored.
	Total int64
	// MadeByID is the user who took the purchase's first action, and
	// LastChangedByID the user of the action of its latest version; 0 where
	// the audit has no such action. MadeByName is that first user's name as
	// it is now.
	MadeByID        int64
	MadeByName      string
	LastChangedByID int64
}

// Line is one line of a purchase as stored. UnitCost is in minor units of the
// stored currency.
type Line struct {
	ID     int64
	LineNo int64
	ItemID int64
	// ItemSKU, ItemName and ItemUnit are the item's SKU, name and unit as
	// they are now; ItemUnit is empty for an item with no unit.
	ItemSKU  string
	ItemName string
	ItemUnit string
	Quantity int64
	// Returned is how many of Quantity were sent back.
	Returned int64
	UnitCost int64
	// Cause is what last changed the line, or empty if nothing has.
	Cause   string
	Version int64
	// RemovedAt is the zero time while the line is live.
	RemovedAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// load reads the purchase with id, its lines and who made and last changed
// it in one statement, or returns ErrNoPurchase.
func load(ctx context.Context, q db.Querier, id int64) (Purchase, error) {
	rows, err := q.QueryContext(ctx, purchaseSQL, id)
	if err != nil {
		return Purchase{}, fmt.Errorf("read purchase %d: %w", id, err)
	}
	defer rows.Close()
	var p Purchase
	found := false
	for rows.Next() {
		var supplier, reference, note, cause, madeByName, voidedByName, itemSKU, itemName, itemUnit sql.NullString
		var voided, madeByID, lastByID, voidedByID, lineID, lineNo, itemID, quantity, returned, unitCost, lineVersion, removed, lineCreated, lineUpdated sql.NullInt64
		var created, updated int64
		var header Purchase
		err := rows.Scan(&header.ID, &supplier, &reference, &note, &voided, &header.Version, &created, &updated,
			&madeByID, &madeByName, &lastByID, &voidedByID, &voidedByName,
			&lineID, &lineNo, &itemID, &quantity, &returned, &unitCost, &cause, &lineVersion, &removed,
			&lineCreated, &lineUpdated, &itemSKU, &itemName, &itemUnit)
		if err != nil {
			return Purchase{}, fmt.Errorf("read purchase %d: %w", id, err)
		}
		if !found {
			found = true
			p = header
			p.Supplier, p.Reference, p.Note = supplier.String, reference.String, note.String
			if voided.Valid {
				p.VoidedAt = time.UnixMilli(voided.Int64)
			}
			p.CreatedAt, p.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
			p.MadeByID, p.MadeByName, p.LastChangedByID = madeByID.Int64, madeByName.String, lastByID.Int64
			p.VoidedByID, p.VoidedByName = voidedByID.Int64, voidedByName.String
		}
		if !lineID.Valid {
			continue // a purchase with no lines
		}
		l := Line{
			ID: lineID.Int64, LineNo: lineNo.Int64, ItemID: itemID.Int64, ItemSKU: itemSKU.String, ItemName: itemName.String, ItemUnit: itemUnit.String, Quantity: quantity.Int64,
			Returned: returned.Int64, UnitCost: unitCost.Int64, Cause: cause.String, Version: lineVersion.Int64,
			CreatedAt: time.UnixMilli(lineCreated.Int64), UpdatedAt: time.UnixMilli(lineUpdated.Int64),
		}
		if removed.Valid {
			l.RemovedAt = time.UnixMilli(removed.Int64)
		} else {
			p.Total += l.Quantity * l.UnitCost
		}
		if l.Version > p.Version {
			p.Version = l.Version
		}
		p.Lines = append(p.Lines, l)
	}
	if err := rows.Err(); err != nil {
		return Purchase{}, fmt.Errorf("read purchase %d: %w", id, err)
	}
	if !found {
		return Purchase{}, ErrNoPurchase
	}
	return p, nil
}
