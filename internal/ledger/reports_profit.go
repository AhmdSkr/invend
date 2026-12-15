package ledger

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/report_profit_sales.sql
	reportProfitSalesSQL string
	//go:embed queries/report_profit_refunds.sql
	reportProfitRefundsSQL string
)

// ErrBadProfitGroup refuses a grouping that is none of the five.
var ErrBadProfitGroup = errors.New("the grouping is day, week, month, item or category")

// ProfitGroup is what one row of the profit report stands for.
type ProfitGroup string

// The groupings of the profit report. A week starts on Monday.
const (
	ProfitByDay      ProfitGroup = "day"
	ProfitByWeek     ProfitGroup = "week"
	ProfitByMonth    ProfitGroup = "month"
	ProfitByItem     ProfitGroup = "item"
	ProfitByCategory ProfitGroup = "category"
)

// ParseProfitGroup returns the grouping s names, or ErrBadProfitGroup.
func ParseProfitGroup(s string) (ProfitGroup, error) {
	switch g := ProfitGroup(s); g {
	case ProfitByDay, ProfitByWeek, ProfitByMonth, ProfitByItem, ProfitByCategory:
		return g, nil
	}
	return "", ErrBadProfitGroup
}

// NoCategory is the label of the group of the items with no category.
const NoCategory = "No category"

// CategoryLabel is what a report shows for a category as stored: "No category"
// for none, and the text in curly quotes for a real category that is itself
// named "No category", so the two stay apart.
func CategoryLabel(category string) string {
	switch category {
	case "":
		return NoCategory
	case NoCategory:
		return "“" + NoCategory + "”"
	}
	return category
}

// ProfitQuery says which profit report to read.
type ProfitQuery struct {
	Period ReportPeriod
	Group  ProfitGroup
	// Category, when not empty, keeps only the items whose category is exactly
	// it, in every grouping and in the totals.
	Category string
}

// ProfitFigures are the figures of a group, in minor units, from the corrected
// ledger. Sales is how many sale documents have a live line in it. NetQuantity
// is the units sold less those refunded, NetSales the sale money less the
// refund money (refunded units at their sale line's unit price), CostOfSold
// the cost of what was sold less the cost share of the refunds, and
// GrossProfit the difference of the two. Margin is the gross profit as a
// percentage of net sales in tenths of a percent, rounded half up, and nil
// when net sales are 0.
type ProfitFigures struct {
	Sales       int
	NetQuantity int64
	NetSales    int64
	CostOfSold  int64
	GrossProfit int64
	Margin      *int64
}

// ProfitRow is the figures of one group. Key names the group: the first day
// of a day, week or month period as 2006-01-02, the ID of an item, or the category
// as stored, empty for none. Label is what is shown, a month as 2006-01. Start is
// where a period starts in the time zone, and ItemID, SKU and Name are those of an
// item row; each is empty for the other groupings.
type ProfitRow struct {
	Key    string
	Label  string
	Start  time.Time
	ItemID int64
	SKU    string
	Name   string
	ProfitFigures
}

// ProfitReport is every row of the report and the figures of the whole
// period. Totals counts each sale once, so its Sales is not always the sum of
// the rows'.
type ProfitReport struct {
	Group  ProfitGroup
	Period ReportPeriod
	Rows   []ProfitRow
	Totals ProfitFigures
}

// profitAcc adds up the figures of a group, and remembers the last sale it
// counted, as the lines of a sale come together.
type profitAcc struct {
	row      ProfitRow
	lastSale int64
}

func (a *profitAcc) sell(saleID, quantity, price, cost int64) {
	if a.lastSale != saleID {
		a.lastSale = saleID
		a.row.Sales++
	}
	a.row.NetQuantity += quantity
	a.row.NetSales += quantity * price
	a.row.CostOfSold += cost
}

func (a *profitAcc) refund(quantity, money, share int64) {
	a.row.NetQuantity -= quantity
	a.row.NetSales -= money
	a.row.CostOfSold -= share
}

// finish works out the profit and the margin.
func (f *ProfitFigures) finish() {
	f.GrossProfit = f.NetSales - f.CostOfSold
	f.Margin = nil
	if f.NetSales <= 0 {
		return
	}
	// Half up of profit / sales in tenths of a percent.
	num, den := f.GrossProfit*1000, f.NetSales
	m := floorDiv(2*num+den, 2*den)
	f.Margin = &m
}

// floorDiv is a / b rounded down, for a positive b.
func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}

// profitKey names a group while the report is read: the period, item or
// category it stands for, as the grouping uses it.
type profitKey struct {
	period   time.Time
	item     int64
	category string
}

// profitItem is what a ledger line says of its item.
type profitItem struct {
	id                  int64
	sku, name, category string
}

// profitReader adds the lines of a read to the groups of a report.
type profitReader struct {
	group ProfitGroup
	// category is the category kept, when filtered is set.
	category string
	filtered bool
	cal      calendar
	accs     map[profitKey]*profitAcc
	totals   profitAcc
}

// skips says the filter leaves the item out.
func (r *profitReader) skips(item profitItem) bool {
	return r.filtered && item.category != r.category
}

// acc returns the group of a line made at at for item.
func (r *profitReader) acc(at int64, item profitItem) *profitAcc {
	var k profitKey
	switch r.group {
	case ProfitByItem:
		k.item = item.id
	case ProfitByCategory:
		k.category = item.category
	default:
		k.period = r.cal.periodOf(time.UnixMilli(at))
	}
	a := r.accs[k]
	if a == nil {
		a = &profitAcc{}
		switch r.group {
		case ProfitByItem:
			a.row = ProfitRow{Key: strconv.FormatInt(item.id, 10), Label: item.name, ItemID: item.id, SKU: item.sku, Name: item.name}
		case ProfitByCategory:
			a.row = ProfitRow{Key: item.category, Label: CategoryLabel(item.category)}
		}
		r.accs[k] = a
	}
	return a
}

// ProfitReport returns the profit report. It reads in one read-only
// transaction, so everything is from one moment, and returns every row.
func (s *Purchases) ProfitReport(ctx context.Context, q ProfitQuery) (ProfitReport, error) {
	if _, err := ParseProfitGroup(string(q.Group)); err != nil {
		return ProfitReport{}, fmt.Errorf("read profit report: %w", err)
	}
	if err := q.Period.check(); err != nil {
		return ProfitReport{}, fmt.Errorf("read profit report: %w", err)
	}
	// A read-only transaction takes no write lock.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ProfitReport{}, fmt.Errorf("read profit report: %w", err)
	}
	defer tx.Rollback() // nothing was written, so there is nothing to commit

	r := &profitReader{group: q.Group, accs: map[profitKey]*profitAcc{}}
	r.category, r.filtered = categoryArg(q.Category).(string)
	from, to := q.Period.From.UnixMilli(), q.Period.To.UnixMilli()
	if q.Group == ProfitByDay || q.Group == ProfitByWeek || q.Group == ProfitByMonth {
		r.cal, _, _ = q.Period.calendarOf(Group(q.Group))
	}
	if err := r.addSales(ctx, tx, from, to); err != nil {
		return ProfitReport{}, fmt.Errorf("read profit report: %w", err)
	}
	if err := r.addRefunds(ctx, tx, from, to); err != nil {
		return ProfitReport{}, fmt.Errorf("read profit report: %w", err)
	}
	out := ProfitReport{Group: q.Group, Period: q.Period, Rows: r.rows(q.Period), Totals: r.totals.row.ProfitFigures}
	out.Totals.finish()
	return out, nil
}

// addSales adds the sale lines dated in [from, to).
func (r *profitReader) addSales(ctx context.Context, q db.Querier, from, to int64) error {
	rows, err := q.QueryContext(ctx, reportProfitSalesSQL, from, to)
	if err != nil {
		return fmt.Errorf("read sales: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var saleID, at, quantity, price, cost int64
		var item profitItem
		if err := rows.Scan(&saleID, &at, &item.id, &item.sku, &item.name, &item.category, &quantity, &price, &cost); err != nil {
			return fmt.Errorf("read sales: %w", err)
		}
		if r.skips(item) {
			continue
		}
		r.acc(at, item).sell(saleID, quantity, price, cost)
		r.totals.sell(saleID, quantity, price, cost)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read sales: %w", err)
	}
	return nil
}

// addRefunds adds the refund lines made in [from, to). The earlier refunds of
// their sale lines are read too, to count each share after them.
func (r *profitReader) addRefunds(ctx context.Context, q db.Querier, from, to int64) error {
	rows, err := q.QueryContext(ctx, reportProfitRefundsSQL, from, to)
	if err != nil {
		return fmt.Errorf("read refunds: %w", err)
	}
	defer rows.Close()
	// refunded is the units refunded so far of each sale line, by its ID.
	refunded := map[int64]int64{}
	for rows.Next() {
		var at, saleLineID, quantity, price, sold, cost int64
		var item profitItem
		err := rows.Scan(&at, &saleLineID, &item.id, &item.sku, &item.name, &item.category, &quantity, &price, &sold, &cost)
		if err != nil {
			return fmt.Errorf("read refunds: %w", err)
		}
		share, err := costing.RefundShare(sold, cost, refunded[saleLineID], quantity)
		if err != nil {
			return fmt.Errorf("share of a refund of sale line %d: %w", saleLineID, err)
		}
		refunded[saleLineID] += quantity
		if at < from || at >= to || r.skips(item) {
			continue
		}
		r.acc(at, item).refund(quantity, quantity*price, share)
		r.totals.refund(quantity, quantity*price, share)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read refunds: %w", err)
	}
	return nil
}

// rows returns the finished rows in the order of the grouping: every period
// of the range oldest first, or the groups by profit, highest first.
func (r *profitReader) rows(p ReportPeriod) []ProfitRow {
	out := []ProfitRow{}
	switch r.group {
	case ProfitByItem, ProfitByCategory:
		for _, a := range r.accs {
			a.row.finish()
			out = append(out, a.row)
		}
		slices.SortFunc(out, func(a, b ProfitRow) int {
			if c := cmp.Compare(b.GrossProfit, a.GrossProfit); c != 0 {
				return c
			}
			if c := cmp.Compare(asciiLower(a.Label), asciiLower(b.Label)); c != 0 {
				return c
			}
			if c := cmp.Compare(a.ItemID, b.ItemID); c != 0 {
				return c
			}
			return cmp.Compare(a.Key, b.Key)
		})
		return out
	}
	_, first, last := p.calendarOf(Group(r.group))
	layout := "2006-01-02"
	if r.group == ProfitByMonth {
		layout = "2006-01"
	}
	for day := first; !day.After(last); day = r.cal.next(day) {
		row := ProfitRow{Key: day.Format("2006-01-02"), Label: day.Format(layout), Start: r.cal.startOf(day)}
		if a := r.accs[profitKey{period: day}]; a != nil {
			row.ProfitFigures = a.row.ProfitFigures
		}
		row.finish()
		out = append(out, row)
	}
	return out
}

// asciiLower is s with its ASCII capitals lower-cased and nothing else
// changed.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
