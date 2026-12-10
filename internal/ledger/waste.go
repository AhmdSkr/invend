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

var (
	//go:embed queries/waste.sql
	wasteSQL string
)

// ErrNoWaste means there is no such waste.
var ErrNoWaste = errors.New("no such waste")

// Waste is a waste as stored: stock written off, with the note that says why.
type Waste struct {
	ID   int64
	Note string
	// Lines are in line order, removed ones included.
	Lines []WasteLine
	// Version is the waste's ETag: the highest version across its header and
	// its lines.
	Version int64
	// VoidedAt is the zero time while the waste is live.
	VoidedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// VoidedByID is the user of the action that voided the waste, 0 while it
	// is live or where the audit has no such action, and VoidedByName that
	// user's name as it is now.
	VoidedByID   int64
	VoidedByName string
	// TotalCost is the sum of the cost of the lines the waste holds, in minor
	// units: the live lines, or for a voided waste those its void removed. It
	// is worked out on reading, never stored.
	TotalCost int64
	// MadeByID is the user who took the waste's first action, and
	// LastChangedByID the user of the action of its latest version; 0 where
	// the audit has no such action. MadeByName is that first user's name as
	// it is now.
	MadeByID        int64
	MadeByName      string
	LastChangedByID int64
}

// WasteLine is one line of a waste as stored. LineCost is what the units
// wasted cost, in minor units of the stored currency.
type WasteLine struct {
	ID     int64
	LineNo int64
	ItemID int64
	// ItemSKU, ItemName and ItemUnit are the item's SKU, name and unit as
	// they are now.
	ItemSKU  string
	ItemName string
	ItemUnit string
	Quantity int64
	LineCost int64
	// Cause is what last changed the line, or empty if nothing has.
	Cause   string
	Version int64
	// RemovedAt is the zero time while the line is live.
	RemovedAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// loadWaste reads the waste with id, its lines and who made and last changed
// it in one statement, or returns ErrNoWaste.
func loadWaste(ctx context.Context, q db.Querier, id int64) (Waste, error) {
	rows, err := q.QueryContext(ctx, wasteSQL, id)
	if err != nil {
		return Waste{}, fmt.Errorf("read waste %d: %w", id, err)
	}
	defer rows.Close()
	var w Waste
	var headerVersion int64
	found := false
	for rows.Next() {
		var madeByName, voidedByName, cause, itemSKU, itemName, itemUnit sql.NullString
		var voided, madeByID, lastByID, voidedByID, lineID, lineNo, itemID, quantity, lineCost sql.NullInt64
		var lineVersion, removed, lineCreated, lineUpdated sql.NullInt64
		var created, updated int64
		var header Waste
		var version int64
		err := rows.Scan(
			&header.ID, &header.Note, &voided, &header.Version, &created, &updated,
			&madeByID, &madeByName, &lastByID, &voidedByID, &voidedByName, &version,
			&lineID, &lineNo, &itemID, &quantity, &lineCost, &cause, &lineVersion, &removed,
			&lineCreated, &lineUpdated, &itemSKU, &itemName, &itemUnit,
		)
		if err != nil {
			return Waste{}, fmt.Errorf("read waste %d: %w", id, err)
		}
		if !found {
			found = true
			w = header
			headerVersion = version
			if voided.Valid {
				w.VoidedAt = time.UnixMilli(voided.Int64)
			}
			w.CreatedAt, w.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
			w.MadeByID, w.MadeByName, w.LastChangedByID = madeByID.Int64, madeByName.String, lastByID.Int64
			w.VoidedByID, w.VoidedByName = voidedByID.Int64, voidedByName.String
		}
		if !lineID.Valid {
			continue // a waste with no lines
		}
		l := WasteLine{
			ID:        lineID.Int64,
			LineNo:    lineNo.Int64,
			ItemID:    itemID.Int64,
			ItemSKU:   itemSKU.String,
			ItemName:  itemName.String,
			ItemUnit:  itemUnit.String,
			Quantity:  quantity.Int64,
			LineCost:  lineCost.Int64,
			Cause:     cause.String,
			Version:   lineVersion.Int64,
			CreatedAt: time.UnixMilli(lineCreated.Int64),
			UpdatedAt: time.UnixMilli(lineUpdated.Int64),
		}
		if removed.Valid {
			l.RemovedAt = time.UnixMilli(removed.Int64)
		}
		// A live waste holds its live lines; a voided one holds the lines its
		// void removed, which carry the version of the void.
		isHeld := w.VoidedAt.IsZero() && !removed.Valid ||
			!w.VoidedAt.IsZero() && removed.Valid && l.Version == headerVersion
		if isHeld {
			w.TotalCost += l.LineCost
		}
		w.Lines = append(w.Lines, l)
	}
	if err := rows.Err(); err != nil {
		return Waste{}, fmt.Errorf("read waste %d: %w", id, err)
	}
	if !found {
		return Waste{}, ErrNoWaste
	}
	return w, nil
}
