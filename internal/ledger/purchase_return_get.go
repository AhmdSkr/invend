package ledger

import (
	"context"
	"fmt"
)

// Get returns the return with id, its lines, its total and who made it, or
// ErrNoPurchaseReturn. Each line's cost is its purchase line's unit cost, and
// the total is worked out from them over the lines that are not removed.
//
// Everything comes from one statement, so it is all from one moment.
func (r *PurchaseReturns) Get(ctx context.Context, id int64) (PurchaseReturn, error) {
	ret, err := loadPurchaseReturn(ctx, r.db, id)
	if err != nil {
		return PurchaseReturn{}, fmt.Errorf("get return %d: %w", id, err)
	}
	return ret, nil
}
