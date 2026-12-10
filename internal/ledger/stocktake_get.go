package ledger

import (
	"context"
	"fmt"
)

// Get returns the stocktake with id, its lines and who made it, or
// ErrNoStocktake. MadeByID is the user of the action of version 1 and
// LastChangedByID the user of the action of the stocktake's current version,
// the highest across its header and lines; either is 0 if the audit has no
// such action. MadeByName is the first user's name as it is now.
//
// Everything comes from one statement, so it is all from one moment.
func (s *Stocktakes) Get(ctx context.Context, id int64) (Stocktake, error) {
	stocktake, err := loadStocktake(ctx, s.db, id)
	if err != nil {
		return Stocktake{}, fmt.Errorf("get stocktake %d: %w", id, err)
	}
	return stocktake, nil
}
