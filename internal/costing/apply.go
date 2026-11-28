package costing

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"

	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/load_stock.sql
	loadStockSQL string
	//go:embed queries/apply_stock.sql
	applyStockSQL string
)

// Load reads what itemID has on hand, on the pool or inside a transaction. An
// item with no row has none, so the zero Stock comes back.
func Load(ctx context.Context, q db.Querier, itemID int64) (Stock, error) {
	var s Stock
	err := q.QueryRowContext(ctx, loadStockSQL, itemID).Scan(&s.Quantity, &s.Value)
	if errors.Is(err, sql.ErrNoRows) {
		return Stock{}, nil
	}
	if err != nil {
		return Stock{}, fmt.Errorf("load stock of item %d: %w", itemID, err)
	}
	return s, nil
}

// Apply stores s as what itemID has on hand, in the transaction of the line
// change that caused it. This is the only place in the program that writes
// item_stock. It refuses nothing itself: the steps that made s and the
// table's checks already guard it.
func Apply(ctx context.Context, tx *sql.Tx, itemID int64, s Stock) error {
	if _, err := tx.ExecContext(ctx, applyStockSQL, itemID, s.Quantity, s.Value); err != nil {
		return fmt.Errorf("apply stock of item %d: %w", itemID, err)
	}
	return nil
}
