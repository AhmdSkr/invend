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
	//go:embed queries/sale.sql
	saleSQL string
)

// Sale is a sale as stored. Optional text that is absent is empty: the store
// never keeps an empty string. What its goods cost is never read.
type Sale struct {
	ID        int64
	Client    string
	Reference string
	Note      string
	// Lines are in line order, removed ones included.
	Lines []SaleLine
	// Version is the sale's ETag: the highest version across its header and
	// its lines.
	Version int64
	// VoidedAt is the zero time while the sale is live.
	VoidedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// VoidedByID is the user of the action that voided the sale, 0 while it
	// is live or where the audit has no such action, and VoidedByName that
	// user's name as it is now. After a restore and a new void it is the user
	// of the new void.
	VoidedByID   int64
	VoidedByName string
	// Total is the sum of quantity times unit price over the lines that are
	// not removed, in minor units. It is worked out on reading, never stored.
	Total int64
	// MadeByID is the user who took the sale's first action, and
	// LastChangedByID the user of the action of its latest version; 0 where
	// the audit has no such action. MadeByName is that first user's name as
	// it is now.
	MadeByID        int64
	MadeByName      string
	LastChangedByID int64
}

// SaleLine is one line of a sale as stored. UnitPrice is in minor units of
// the stored currency.
type SaleLine struct {
	ID     int64
	LineNo int64
	ItemID int64
	// ItemSKU, ItemName and ItemUnit are the item's SKU, name and unit as
	// they are now.
	ItemSKU  string
	ItemName string
	ItemUnit string
	Quantity int64
	// Refunded is how many of Quantity were refunded.
	Refunded  int64
	UnitPrice int64
	// Cause is what last changed the line, or empty if nothing has.
	Cause   string
	Version int64
	// RemovedAt is the zero time while the line is live.
	RemovedAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// loadSale reads the sale with id, its lines and who made and last changed
// it in one statement, or returns ErrNoSale.
func loadSale(ctx context.Context, q db.Querier, id int64) (Sale, error) {
	rows, err := q.QueryContext(ctx, saleSQL, id)
	if err != nil {
		return Sale{}, fmt.Errorf("read sale %d: %w", id, err)
	}
	defer rows.Close()
	var s Sale
	found := false
	for rows.Next() {
		var client, reference, note, cause, madeByName, voidedByName, itemSKU, itemName, itemUnit sql.NullString
		var voided, madeByID, lastByID, voidedByID, lineID, lineNo, itemID, quantity, refunded, unitPrice, lineVersion, removed, lineCreated, lineUpdated sql.NullInt64
		var created, updated int64
		var header Sale
		err := rows.Scan(&header.ID, &client, &reference, &note, &voided, &header.Version, &created, &updated,
			&madeByID, &madeByName, &lastByID, &voidedByID, &voidedByName,
			&lineID, &lineNo, &itemID, &quantity, &refunded, &unitPrice, &cause, &lineVersion, &removed,
			&lineCreated, &lineUpdated, &itemSKU, &itemName, &itemUnit)
		if err != nil {
			return Sale{}, fmt.Errorf("read sale %d: %w", id, err)
		}
		if !found {
			found = true
			s = header
			s.Client, s.Reference, s.Note = client.String, reference.String, note.String
			if voided.Valid {
				s.VoidedAt = time.UnixMilli(voided.Int64)
			}
			s.CreatedAt, s.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
			s.MadeByID, s.MadeByName, s.LastChangedByID = madeByID.Int64, madeByName.String, lastByID.Int64
			s.VoidedByID, s.VoidedByName = voidedByID.Int64, voidedByName.String
		}
		if !lineID.Valid {
			continue // a sale with no lines
		}
		l := SaleLine{
			ID: lineID.Int64, LineNo: lineNo.Int64, ItemID: itemID.Int64, ItemSKU: itemSKU.String, ItemName: itemName.String, ItemUnit: itemUnit.String, Quantity: quantity.Int64,
			Refunded: refunded.Int64, UnitPrice: unitPrice.Int64, Cause: cause.String, Version: lineVersion.Int64,
			CreatedAt: time.UnixMilli(lineCreated.Int64), UpdatedAt: time.UnixMilli(lineUpdated.Int64),
		}
		if removed.Valid {
			l.RemovedAt = time.UnixMilli(removed.Int64)
		} else {
			s.Total += l.Quantity * l.UnitPrice
		}
		if l.Version > s.Version {
			s.Version = l.Version
		}
		s.Lines = append(s.Lines, l)
	}
	if err := rows.Err(); err != nil {
		return Sale{}, fmt.Errorf("read sale %d: %w", id, err)
	}
	if !found {
		return Sale{}, ErrNoSale
	}
	return s, nil
}
