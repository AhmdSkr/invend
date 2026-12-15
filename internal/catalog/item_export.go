package catalog

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"
)

//go:embed queries/export_items.sql
var exportItemsSQL string

// maxExportItems is the most items one export holds. Only tests change it.
var maxExportItems = 100000

// ErrTooMany means more items exist than an export holds.
var ErrTooMany = errors.New("too many items to export")

// ExportItem is an item as an export shows it. Money is in minor units of
// Currency, which is empty before a currency is set. SellingPrice,
// LowStockThreshold and ArchivedAt are nil or zero when the item has none.
// Stock and StockValue are what is on hand and what it cost, 0 for an item
// with no stock row.
type ExportItem struct {
	ID                int64
	SKU               string
	Name              string
	Description       string
	Unit              string
	Category          string
	Tags              []string
	SellingPrice      *int64
	Currency          string
	LowStockThreshold *int64
	ArchivedAt        *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
	Stock             int64
	StockValue        int64
}

// ExportItems returns every item, archived ones too, by ID. More than 100000
// items are refused with ErrTooMany.
func (s *Items) ExportItems(ctx context.Context) ([]ExportItem, error) {
	rows, err := s.db.QueryContext(ctx, exportItemsSQL, maxExportItems+1)
	if err != nil {
		return nil, fmt.Errorf("export items: %w", err)
	}
	defer rows.Close()
	out := []ExportItem{}
	for rows.Next() {
		var e ExportItem
		var description, unit, category, code, tags sql.NullString
		var price, threshold, archived sql.NullInt64
		var created, updated int64
		if err := rows.Scan(&e.ID, &e.SKU, &e.Name, &description, &unit, &category, &price, &code,
			&threshold, &archived, &created, &updated, &e.Stock, &e.StockValue, &tags); err != nil {
			return nil, fmt.Errorf("export items: %w", err)
		}
		e.Description, e.Unit, e.Category, e.Currency = description.String, unit.String, category.String, code.String
		e.Tags = splitTags(tags.String)
		if price.Valid {
			e.SellingPrice = &price.Int64
		}
		if threshold.Valid {
			e.LowStockThreshold = &threshold.Int64
		}
		if archived.Valid {
			at := time.UnixMilli(archived.Int64)
			e.ArchivedAt = &at
		}
		e.CreatedAt, e.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
		if len(out) == maxExportItems {
			return nil, ErrTooMany
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("export items: %w", err)
	}
	return out, nil
}
