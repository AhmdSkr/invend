package ledger

import (
	"context"
	"fmt"
)

// Get returns the sale with id, its lines, its total and who made it, or
// ErrNoSale. MadeByID is the user of the action of version 1 and
// LastChangedByID the user of the action of the sale's current version, the
// highest across its header and lines; either is 0 if the audit has no such
// action. MadeByName is the first user's name as it is now.
//
// Everything comes from one statement, so it is all from one moment.
func (s *Sales) Get(ctx context.Context, id int64) (Sale, error) {
	sale, err := loadSale(ctx, s.db, id)
	if err != nil {
		return Sale{}, fmt.Errorf("get sale %d: %w", id, err)
	}
	return sale, nil
}
