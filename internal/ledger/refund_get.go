package ledger

import (
	"context"
	"fmt"
)

// Get returns the refund with id, its lines, its total and who made it, or
// ErrNoRefund. Each line's price is its sale line's, and the total is worked
// out from them as a sale's is, over the lines that are not removed.
//
// Everything comes from one statement, so it is all from one moment.
func (r *Refunds) Get(ctx context.Context, id int64) (Refund, error) {
	refund, err := loadRefund(ctx, r.db, id)
	if err != nil {
		return Refund{}, fmt.Errorf("get refund %d: %w", id, err)
	}
	return refund, nil
}
