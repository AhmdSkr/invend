package catalog

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/AhmdSkr/invend/internal/db"
)

//go:embed queries/low_stock_items.sql
var lowStockItemsSQL string

// LowStockItem is an item that is low: not archived, with a low-stock
// threshold and no more than it on hand.
type LowStockItem struct {
	ID        int64
	Name      string
	Stock     int64
	Threshold int64
}

// IsOut says the item has none on hand.
func (i LowStockItem) IsOut() bool { return i.Stock == 0 }

// LowStock returns up to limit of the low items, the least stocked first, then
// by name ignoring ASCII case, then ID, and how many items are low in all. It
// reads through q, so that a transaction makes both from one moment.
func LowStock(ctx context.Context, q db.Querier, limit int) ([]LowStockItem, int, error) {
	if limit < 1 {
		return nil, 0, fmt.Errorf("list low stock: limit %d is out of range", limit)
	}
	args, err := Filter{LowStock: true}.args()
	if err != nil {
		return nil, 0, fmt.Errorf("list low stock: %w", err)
	}
	var total int
	if err := q.QueryRowContext(ctx, countItemsSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count low stock: %w", err)
	}
	rows, err := q.QueryContext(ctx, lowStockItemsSQL, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("list low stock: %w", err)
	}
	defer rows.Close()
	out := []LowStockItem{}
	for rows.Next() {
		var i LowStockItem
		if err := rows.Scan(&i.ID, &i.Name, &i.Stock, &i.Threshold); err != nil {
			return nil, 0, fmt.Errorf("list low stock: %w", err)
		}
		out = append(out, i)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list low stock: %w", err)
	}
	return out, total, nil
}
