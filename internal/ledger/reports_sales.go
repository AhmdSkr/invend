package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/report_sales_items.sql
	reportSalesItemsSQL string
	//go:embed queries/report_sales_days.sql
	reportSalesDaysSQL string
)

// SalesAndPurchasesQuery says which report to read. Group is BreakdownItem
// or BreakdownDay. Category, when set, keeps the items of that category, as
// matched exactly.
type SalesAndPurchasesQuery struct {
	ReportPeriod
	Group    Breakdown
	Category string
}

// SalesAndPurchasesRow is the figures of one item or day, money in minor
// units. UnitsSold and NetSales are net of refunds, UnitsBought and
// NetPurchases net of returns. A row by item has ItemID, SKU and Name, a row
// by day has Day, the start of the day.
type SalesAndPurchasesRow struct {
	ItemID       int64
	SKU, Name    string
	Day          time.Time
	UnitsSold    int64
	NetSales     int64
	UnitsBought  int64
	NetPurchases int64
}

// add adds the figures of o to r.
func (r *SalesAndPurchasesRow) add(o SalesAndPurchasesRow) {
	r.UnitsSold += o.UnitsSold
	r.NetSales += o.NetSales
	r.UnitsBought += o.UnitsBought
	r.NetPurchases += o.NetPurchases
}

// addKind adds what documents of kind came to: units and money.
func (r *SalesAndPurchasesRow) addKind(kind string, units, money int64) {
	switch kind {
	case kindPurchase:
		r.UnitsBought += units
		r.NetPurchases += money
	case "return":
		r.UnitsBought -= units
		r.NetPurchases -= money
	case kindSale:
		r.UnitsSold += units
		r.NetSales += money
	case kindRefund:
		r.UnitsSold -= units
		r.NetSales -= money
	}
}

// SalesAndPurchasesReport is every row, in order, and the figures of all of
// them.
type SalesAndPurchasesReport struct {
	Rows   []SalesAndPurchasesRow
	Totals SalesAndPurchasesRow
}

// SalesAndPurchases returns what was sold and bought over every item in the
// period, from the corrected ledger, each document counted on its own date.
// By item it lists the items with any such line, by name ignoring ASCII case,
// then ID. By day it lists every day, oldest first, those with nothing too.
// It reads in one read-only transaction.
func (s *Purchases) SalesAndPurchases(ctx context.Context, q SalesAndPurchasesQuery) (SalesAndPurchasesReport, error) {
	if err := q.check(); err != nil {
		return SalesAndPurchasesReport{}, fmt.Errorf("read sales and purchases: %w", err)
	}
	if q.Group != BreakdownItem && q.Group != BreakdownDay {
		return SalesAndPurchasesReport{}, fmt.Errorf("read sales and purchases: %w", ErrBadBreakdown)
	}
	out := SalesAndPurchasesReport{Rows: []SalesAndPurchasesRow{}}
	err := s.readOnly(ctx, "sales and purchases", func(tx *sql.Tx) error {
		var err error
		if q.Group == BreakdownItem {
			out.Rows, err = salesAndPurchasesByItem(ctx, tx, q)
		} else {
			out.Rows, err = salesAndPurchasesByDay(ctx, tx, q)
		}
		return err
	})
	if err != nil {
		return SalesAndPurchasesReport{}, err
	}
	for _, r := range out.Rows {
		out.Totals.add(r)
	}
	return out, nil
}

// salesAndPurchasesByItem is a row for each item with a line in the period.
func salesAndPurchasesByItem(ctx context.Context, tx db.Querier, q SalesAndPurchasesQuery) ([]SalesAndPurchasesRow, error) {
	from, to := q.bounds()
	rows, err := tx.QueryContext(ctx, reportSalesItemsSQL, from, to, categoryArg(q.Category))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SalesAndPurchasesRow{}
	for rows.Next() {
		var r SalesAndPurchasesRow
		var kind string
		var units, money int64
		if err := rows.Scan(&r.ItemID, &r.SKU, &r.Name, &kind, &units, &money); err != nil {
			return nil, err
		}
		// An item's kinds come one after another.
		if n := len(out); n == 0 || out[n-1].ItemID != r.ItemID {
			out = append(out, r)
		}
		out[len(out)-1].addKind(kind, units, money)
	}
	return out, rows.Err()
}

// salesAndPurchasesByDay is a row for each day of the period.
func salesAndPurchasesByDay(ctx context.Context, tx db.Querier, q SalesAndPurchasesQuery) ([]SalesAndPurchasesRow, error) {
	from, to := q.bounds()
	rows, err := tx.QueryContext(ctx, reportSalesDaysSQL, from, to, categoryArg(q.Category))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	c := q.calendar()
	byDay := map[time.Time]*SalesAndPurchasesRow{}
	for rows.Next() {
		var kind string
		var at, units, money int64
		if err := rows.Scan(&kind, &at, &units, &money); err != nil {
			return nil, err
		}
		day := c.periodOf(time.UnixMilli(at))
		if byDay[day] == nil {
			byDay[day] = &SalesAndPurchasesRow{}
		}
		byDay[day].addKind(kind, units, money)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []SalesAndPurchasesRow{}
	for _, day := range q.days() {
		r := SalesAndPurchasesRow{Day: c.startOf(day)}
		if f := byDay[day]; f != nil {
			r.add(*f)
		}
		out = append(out, r)
	}
	return out, nil
}
