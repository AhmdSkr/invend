package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/stocktake.sql
	stocktakeSQL string
)

// ErrNoStocktake means there is no such stocktake.
var ErrNoStocktake = errors.New("no such stocktake")

// Stocktake is a stocktake as stored: what was counted against what the books
// expected, with the note that says why. It shows no cost but the one typed.
type Stocktake struct {
	ID   int64
	Note string
	// Lines are in line order, removed ones included.
	Lines []StocktakeLine
	// Version is the stocktake's ETag: the highest version across its header
	// and its lines.
	Version int64
	// VoidedAt is the zero time while the stocktake is live.
	VoidedAt  time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// VoidedByID is the user of the action that voided the stocktake, 0 while
	// it is live or where the audit has no such action, and VoidedByName that
	// user's name as it is now.
	VoidedByID   int64
	VoidedByName string
	// MadeByID is the user who took the stocktake's first action, and
	// LastChangedByID the user of the action of its latest version; 0 where
	// the audit has no such action. MadeByName is that first user's name as
	// it is now.
	MadeByID        int64
	MadeByName      string
	LastChangedByID int64
}

// StocktakeLine is one line of a stocktake as stored.
type StocktakeLine struct {
	ID     int64
	LineNo int64
	ItemID int64
	// SKU, Name and Unit are the item's SKU, name and unit as they are now.
	SKU  string
	Name string
	Unit string
	// Expected is what the books held and Counted what was found; Change is
	// Counted less Expected.
	Expected int64
	Counted  int64
	Change   int64
	// UnitCost is the cost typed for each unit found, written in the stored
	// currency, or empty if none was typed.
	UnitCost string
	// Cause is what last changed the line, or empty if nothing has.
	Cause   string
	Version int64
	// RemovedAt is the zero time while the line is live.
	RemovedAt time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
}

// loadStocktake reads the stocktake with id, its lines and who made and last
// changed it in one statement, or returns ErrNoStocktake. A line's stored
// cost is never read.
func loadStocktake(ctx context.Context, q db.Querier, id int64) (Stocktake, error) {
	// The currency is read before the stocktake, as a statement cannot be run
	// while the rows of another are open. A typed cost only exists with one.
	cur, hasCurrency, err := readStocktakeCurrency(ctx, q)
	if err != nil {
		return Stocktake{}, err
	}
	rows, err := q.QueryContext(ctx, stocktakeSQL, id)
	if err != nil {
		return Stocktake{}, fmt.Errorf("read stocktake %d: %w", id, err)
	}
	defer rows.Close()
	var s Stocktake
	found := false
	for rows.Next() {
		var madeByName, voidedByName, cause, itemSKU, itemName, itemUnit sql.NullString
		var voided, madeByID, lastByID, voidedByID, lineID, lineNo, itemID, expected, counted, unitCost sql.NullInt64
		var lineVersion, removed, lineCreated, lineUpdated sql.NullInt64
		var created, updated int64
		var header Stocktake
		var version int64
		err := rows.Scan(
			&header.ID, &header.Note, &voided, &header.Version, &created, &updated,
			&madeByID, &madeByName, &lastByID, &voidedByID, &voidedByName, &version,
			&lineID, &lineNo, &itemID, &expected, &counted, &unitCost, &cause, &lineVersion, &removed,
			&lineCreated, &lineUpdated, &itemSKU, &itemName, &itemUnit,
		)
		if err != nil {
			return Stocktake{}, fmt.Errorf("read stocktake %d: %w", id, err)
		}
		if !found {
			found = true
			s = header
			s.Lines = []StocktakeLine{}
			if voided.Valid {
				s.VoidedAt = time.UnixMilli(voided.Int64)
			}
			s.CreatedAt, s.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
			s.MadeByID, s.MadeByName, s.LastChangedByID = madeByID.Int64, madeByName.String, lastByID.Int64
			s.VoidedByID, s.VoidedByName = voidedByID.Int64, voidedByName.String
		}
		if !lineID.Valid {
			continue // a stocktake with no lines
		}
		l := StocktakeLine{
			ID:        lineID.Int64,
			LineNo:    lineNo.Int64,
			ItemID:    itemID.Int64,
			SKU:       itemSKU.String,
			Name:      itemName.String,
			Unit:      itemUnit.String,
			Expected:  expected.Int64,
			Counted:   counted.Int64,
			Change:    counted.Int64 - expected.Int64,
			Cause:     cause.String,
			Version:   lineVersion.Int64,
			CreatedAt: time.UnixMilli(lineCreated.Int64),
			UpdatedAt: time.UnixMilli(lineUpdated.Int64),
		}
		if removed.Valid {
			l.RemovedAt = time.UnixMilli(removed.Int64)
		}
		if unitCost.Valid {
			if !hasCurrency {
				return Stocktake{}, fmt.Errorf("read stocktake %d: a typed cost and no currency", id)
			}
			l.UnitCost = cur.Format(unitCost.Int64)
		}
		s.Lines = append(s.Lines, l)
	}
	if err := rows.Err(); err != nil {
		return Stocktake{}, fmt.Errorf("read stocktake %d: %w", id, err)
	}
	if !found {
		return Stocktake{}, ErrNoStocktake
	}
	return s, nil
}

// readStocktakeCurrency reads the stored currency a typed cost is written in;
// hasCurrency is false while none is set.
func readStocktakeCurrency(ctx context.Context, q db.Querier) (cur currency.Currency, hasCurrency bool, err error) {
	err = q.QueryRowContext(ctx, currencySQL).Scan(&cur.Code, &cur.Exponent)
	if errors.Is(err, sql.ErrNoRows) {
		return currency.Currency{}, false, nil
	}
	if err != nil {
		return currency.Currency{}, false, fmt.Errorf("read currency: %w", err)
	}
	return cur, true, nil
}
