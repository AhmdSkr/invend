package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"slices"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/report_losses_items.sql
	reportLossesItemsSQL string
	//go:embed queries/report_losses_days.sql
	reportLossesDaysSQL string
)

// LossesQuery says which report to read. Group is BreakdownItem or
// BreakdownDay. Category, when set, keeps the items of that category, matched
// exactly.
type LossesQuery struct {
	ReportPeriod
	Group    Breakdown
	Category string
}

// LossesRow is what one item or day lost, money in minor units. UnitsWasted
// and CostWasted are those of waste. StocktakeUnits is what stocktakes found,
// counted less expected, negative when they found fewer, and StocktakeCost
// what that cost, positive when they found more. StockLost is CostWasted less
// StocktakeCost, as the home page has it. A row by item has ItemID, SKU and
// Name, a row by day has Day, the start of the day.
type LossesRow struct {
	ItemID         int64
	SKU, Name      string
	Day            time.Time
	UnitsWasted    int64
	CostWasted     int64
	StocktakeUnits int64
	StocktakeCost  int64
	StockLost      int64
}

// add adds the figures of o to r.
func (r *LossesRow) add(o LossesRow) {
	r.UnitsWasted += o.UnitsWasted
	r.CostWasted += o.CostWasted
	r.StocktakeUnits += o.StocktakeUnits
	r.StocktakeCost += o.StocktakeCost
	r.StockLost += o.StockLost
}

// LossesReport is every row, in order, and the figures of all of them.
type LossesReport struct {
	Rows   []LossesRow
	Totals LossesRow
}

// Losses returns what was wasted and what stocktakes found over every item in
// the period, from the corrected ledger, each document counted on its own
// date. By item it lists the items with any waste or stocktake line, those
// that lost most first, then by name ignoring ASCII case, then ID. By day it
// lists every day, oldest first, those with nothing too. It reads in one
// read-only transaction.
func (s *Purchases) Losses(ctx context.Context, q LossesQuery) (LossesReport, error) {
	if err := q.check(); err != nil {
		return LossesReport{}, fmt.Errorf("read losses: %w", err)
	}
	if q.Group != BreakdownItem && q.Group != BreakdownDay {
		return LossesReport{}, fmt.Errorf("read losses: %w", ErrBadBreakdown)
	}
	out := LossesReport{Rows: []LossesRow{}}
	err := s.readOnly(ctx, "losses", func(tx *sql.Tx) error {
		var err error
		if q.Group == BreakdownItem {
			out.Rows, err = lossesByItem(ctx, tx, q)
		} else {
			out.Rows, err = lossesByDay(ctx, tx, q)
		}
		return err
	})
	if err != nil {
		return LossesReport{}, err
	}
	for _, r := range out.Rows {
		out.Totals.add(r)
	}
	return out, nil
}

// lossesByItem is a row for each item with a waste or stocktake line.
func lossesByItem(ctx context.Context, tx db.Querier, q LossesQuery) ([]LossesRow, error) {
	from, to := q.bounds()
	rows, err := tx.QueryContext(ctx, reportLossesItemsSQL, from, to, categoryArg(q.Category))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LossesRow{}
	for rows.Next() {
		var r LossesRow
		if err := rows.Scan(&r.ItemID, &r.SKU, &r.Name, &r.UnitsWasted, &r.CostWasted, &r.StocktakeUnits, &r.StocktakeCost); err != nil {
			return nil, err
		}
		r.StockLost = r.CostWasted - r.StocktakeCost
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b LossesRow) int {
		if a.StockLost != b.StockLost {
			if a.StockLost > b.StockLost {
				return -1
			}
			return 1
		}
		return compareNames(a.Name, a.ItemID, b.Name, b.ItemID)
	})
	return out, nil
}

// lossesByDay is a row for each day of the period.
func lossesByDay(ctx context.Context, tx db.Querier, q LossesQuery) ([]LossesRow, error) {
	from, to := q.bounds()
	rows, err := tx.QueryContext(ctx, reportLossesDaysSQL, from, to, categoryArg(q.Category))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	c := q.calendar()
	byDay := map[time.Time]*LossesRow{}
	for rows.Next() {
		var r LossesRow
		var at int64
		if err := rows.Scan(&at, &r.UnitsWasted, &r.CostWasted, &r.StocktakeUnits, &r.StocktakeCost); err != nil {
			return nil, err
		}
		r.StockLost = r.CostWasted - r.StocktakeCost
		day := c.periodOf(time.UnixMilli(at))
		if byDay[day] == nil {
			byDay[day] = &LossesRow{}
		}
		byDay[day].add(r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []LossesRow{}
	for _, day := range q.days() {
		r := LossesRow{Day: c.startOf(day)}
		if f := byDay[day]; f != nil {
			r.add(*f)
		}
		out = append(out, r)
	}
	return out, nil
}
