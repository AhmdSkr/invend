package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"slices"
	"time"
)

//go:embed queries/report_stock_value.sql
var reportStockValueSQL string

// StockValueQuery says which report to read, as of now. Group is
// BreakdownItem or BreakdownCategory. Category, when set, keeps the items of
// that category, matched exactly. Times are given in Location.
type StockValueQuery struct {
	Location *time.Location
	Group    Breakdown
	Category string
}

// StockValueRow is what one item or category holds, value in minor units.
// LastMovement is when the newest row of the corrected ledger was made, of
// the item or of the newest of the category's items, nil when there is none.
// A row by item has ItemID, SKU and Name, a row by category has Name only,
// "No category" for the items that have none.
type StockValueRow struct {
	ItemID       int64
	SKU, Name    string
	Quantity     int64
	Value        int64
	LastMovement *time.Time
}

// StockValueReport is a row for each item or category that holds stock, those
// longest without a movement first, and the quantity and value held in all.
type StockValueReport struct {
	Rows   []StockValueRow
	Totals StockValueRow
}

// StockValue returns what the stock held now is worth. Items with stock of
// any quantity but zero are listed, archived ones too. Rows are by oldest
// last movement first, none being the oldest, then by name ignoring ASCII
// case, then ID. It reads in one read-only transaction.
func (s *Purchases) StockValue(ctx context.Context, q StockValueQuery) (StockValueReport, error) {
	if q.Location == nil {
		return StockValueReport{}, fmt.Errorf("read stock value: no time zone")
	}
	if q.Group != BreakdownItem && q.Group != BreakdownCategory {
		return StockValueReport{}, fmt.Errorf("read stock value: %w", ErrBadBreakdown)
	}
	type held struct {
		StockValueRow
		category string
		at       int64 // 0 for none, as no document is dated at the epoch
		has      bool
	}
	var items []held
	err := s.readOnly(ctx, "stock value", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, reportStockValueSQL, categoryArg(q.Category))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h held
			var at sql.NullInt64
			if err := rows.Scan(&h.ItemID, &h.SKU, &h.Name, &h.category, &h.Quantity, &h.Value, &at); err != nil {
				return err
			}
			h.at, h.has = at.Int64, at.Valid
			items = append(items, h)
		}
		return rows.Err()
	})
	if err != nil {
		return StockValueReport{}, err
	}

	if q.Group == BreakdownCategory {
		byCategory := map[string]*held{}
		var merged []*held
		for _, h := range items {
			name := h.category
			if name == "" {
				name = noCategory
			}
			g := byCategory[name]
			if g == nil {
				g = &held{}
				g.Name = name
				byCategory[name] = g
				merged = append(merged, g)
			}
			g.Quantity += h.Quantity
			g.Value += h.Value
			if h.has && (!g.has || h.at > g.at) {
				g.at, g.has = h.at, true
			}
		}
		items = items[:0]
		for _, g := range merged {
			items = append(items, *g)
		}
	}
	slices.SortFunc(items, func(a, b held) int {
		switch {
		case a.has != b.has:
			if !a.has {
				return -1
			}
			return 1
		case a.at != b.at:
			if a.at < b.at {
				return -1
			}
			return 1
		}
		return compareNames(a.Name, a.ItemID, b.Name, b.ItemID)
	})
	out := StockValueReport{Rows: []StockValueRow{}}
	for _, h := range items {
		r := h.StockValueRow
		if h.has {
			at := time.UnixMilli(h.at).In(q.Location)
			r.LastMovement = &at
		}
		out.Rows = append(out.Rows, r)
		out.Totals.Quantity += r.Quantity
		out.Totals.Value += r.Value
	}
	return out, nil
}
