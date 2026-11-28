package ledger

import (
	"context"
	"fmt"
)

// Get returns the purchase with id, its lines, its total and who made it, or
// ErrNoPurchase. MadeByID is the user of the action of version 1 and
// LastChangedByID the user of the action of the purchase's current version,
// the highest across its header and lines; either is 0 if the audit has no
// such action. MadeByName is the first user's name as it is now.
//
// Everything comes from one statement, so it is all from one moment.
func (s *Purchases) Get(ctx context.Context, id int64) (Purchase, error) {
	p, err := load(ctx, s.db, id)
	if err != nil {
		return Purchase{}, fmt.Errorf("get purchase %d: %w", id, err)
	}
	return p, nil
}
