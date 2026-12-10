package ledger

import (
	"context"
	"fmt"
)

// Get returns the waste with id, its lines, its cost and who made it, or
// ErrNoWaste. MadeByID is the user of the action of version 1 and
// LastChangedByID the user of the action of the waste's current version, the
// highest across its header and lines; either is 0 if the audit has no such
// action. MadeByName is the first user's name as it is now.
//
// Everything comes from one statement, so it is all from one moment.
func (s *Wastes) Get(ctx context.Context, id int64) (Waste, error) {
	waste, err := loadWaste(ctx, s.db, id)
	if err != nil {
		return Waste{}, fmt.Errorf("get waste %d: %w", id, err)
	}
	return waste, nil
}
