package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/home_documents.sql
	homeDocumentsSQL string
	//go:embed queries/home_refunds.sql
	homeRefundsSQL string
	//go:embed queries/home_stock_value.sql
	homeStockValueSQL string
	//go:embed queries/home_latest.sql
	homeLatestSQL string
)

const (
	// homeDays is how many days the longest period of the home page has,
	// today included, and homeWeek how many the middle one has.
	homeDays = 30
	homeWeek = 7
	// homeLowStock and homeLatest are the most low items and documents the
	// home page lists.
	homeLowStock = 8
	homeLatest   = 8
)

// HomeQuery says when the home page is read. Days are those of Location, and
// today is the day Now falls on in it.
type HomeQuery struct {
	Location *time.Location
	Now      time.Time
}

// Home is what the home page shows. Money is in minor units. Days are the
// last 30, oldest first, running on past today to the newest document dated
// after it, so they add up to Last30Days. LowStock holds the first of the low
// items and LowStockTotal how many there are. Latest is the newest documents,
// newest first.
type Home struct {
	Today         HomeFigures
	Last7Days     HomeFigures
	Last30Days    HomeFigures
	StockValue    int64
	Days          []HomeDay
	LowStock      []catalog.LowStockItem
	LowStockTotal int
	Latest        []HomeDocument
}

// HomeFigures are the figures of a period over every item, from the corrected
// ledger, each document counted on its own date. Sales is how many sales there
// are. NetSales is sale money less refund money, GrossProfit that less the
// cost of what was sold net of refunds, NetPurchases the cost of purchases
// less that of returns, and StockLost the cost wasted less the net cost that
// stocktakes found, negative when they found more than was lost.
type HomeFigures struct {
	Sales        int
	NetSales     int64
	GrossProfit  int64
	NetPurchases int64
	StockLost    int64
}

// add adds o to f.
func (f *HomeFigures) add(o HomeFigures) {
	f.Sales += o.Sales
	f.NetSales += o.NetSales
	f.GrossProfit += o.GrossProfit
	f.NetPurchases += o.NetPurchases
	f.StockLost += o.StockLost
}

// HomeDay is the net sales and gross profit of the day starting at At.
type HomeDay struct {
	At          time.Time
	NetSales    int64
	GrossProfit int64
}

// HomeDocument is one of the newest documents. Kind is "purchase", "return",
// "sale", "refund", "waste" or "stocktake", as a ledger row has it. ParentID
// is the sale of a refund or the purchase of a return, and 0 for other kinds.
// Total is what the document's own list shows, nil for a stocktake, whose list
// shows none.
type HomeDocument struct {
	Kind      string
	ID        int64
	ParentID  int64
	CreatedAt time.Time
	Total     *int64
	IsVoided  bool
}

// Home returns what the home page shows. It reads in one read-only
// transaction, so everything is from one moment.
func (s *Purchases) Home(ctx context.Context, q HomeQuery) (Home, error) {
	if q.Location == nil {
		return Home{}, errors.New("read home: no time zone")
	}
	// A read-only transaction takes no write lock.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Home{}, fmt.Errorf("read home: %w", err)
	}
	defer tx.Rollback() // nothing was written, so there is nothing to commit

	var out Home
	if err := homePeriods(ctx, tx, q, &out); err != nil {
		return Home{}, fmt.Errorf("read home figures: %w", err)
	}
	if err := tx.QueryRowContext(ctx, homeStockValueSQL).Scan(&out.StockValue); err != nil {
		return Home{}, fmt.Errorf("read home stock value: %w", err)
	}
	out.LowStock, out.LowStockTotal, err = catalog.LowStock(ctx, tx, homeLowStock)
	if err != nil {
		return Home{}, fmt.Errorf("read home: %w", err)
	}
	if out.Latest, err = homeDocuments(ctx, tx, q.Location); err != nil {
		return Home{}, fmt.Errorf("read home documents: %w", err)
	}
	return out, nil
}

// homeByDay is the figures of each day that has any, a day named as calendar
// names it.
type homeByDay map[time.Time]HomeFigures

// homePeriods fills in the figures of the three periods and of each day.
func homePeriods(ctx context.Context, q db.Querier, query HomeQuery, out *Home) error {
	c := calendar{group: GroupDay, loc: query.Location}
	today := c.periodOf(query.Now)
	first := today.AddDate(0, 0, 1-homeDays)
	// Two days before the first is before it starts in any time zone. What
	// is read from then to its start is left out by its day.
	from := first.AddDate(0, 0, -2).UnixMilli()

	byDay := homeByDay{}
	if err := addHomeDocuments(ctx, q, c, from, byDay); err != nil {
		return err
	}
	if err := addHomeRefunds(ctx, q, c, from, byDay); err != nil {
		return err
	}

	last := today
	for day := range byDay {
		if day.After(last) {
			last = day
		}
	}
	week := today.AddDate(0, 0, 1-homeWeek)
	out.Days = []HomeDay{}
	for day := first; !day.After(last); day = c.next(day) {
		f := byDay[day]
		out.Days = append(out.Days, HomeDay{At: c.startOf(day), NetSales: f.NetSales, GrossProfit: f.GrossProfit})
		out.Last30Days.add(f)
		if !day.Before(week) {
			out.Last7Days.add(f)
		}
		// A day after today counts in every period.
		if !day.Before(today) {
			out.Today.add(f)
		}
	}
	return nil
}

// addHomeDocuments adds to byDay every document but refunds made from from on.
func addHomeDocuments(ctx context.Context, q db.Querier, c calendar, from int64, byDay homeByDay) error {
	rows, err := q.QueryContext(ctx, homeDocumentsSQL, from)
	if err != nil {
		return fmt.Errorf("read documents: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var at, money, cost int64
		if err := rows.Scan(&kind, &at, &money, &cost); err != nil {
			return fmt.Errorf("read documents: %w", err)
		}
		var f HomeFigures
		switch kind {
		case kindPurchase:
			f.NetPurchases = money
		case "return":
			f.NetPurchases = -money
		case kindSale:
			f.Sales, f.NetSales, f.GrossProfit = 1, money, money-cost
		case kindWaste:
			f.StockLost = money
		case kindStocktake:
			f.StockLost = -money
		}
		day := c.periodOf(time.UnixMilli(at))
		sum := byDay[day]
		sum.add(f)
		byDay[day] = sum
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read documents: %w", err)
	}
	return nil
}

// addHomeRefunds adds to byDay the refunds made from from on. The earlier
// refunds of their sale lines are read too, to count each share after them.
func addHomeRefunds(ctx context.Context, q db.Querier, c calendar, from int64, byDay homeByDay) error {
	rows, err := q.QueryContext(ctx, homeRefundsSQL, from)
	if err != nil {
		return fmt.Errorf("read refunds: %w", err)
	}
	defer rows.Close()
	// refunded is the units refunded so far of each sale line, by its ID.
	refunded := map[int64]int64{}
	for rows.Next() {
		var at, saleLineID, quantity, unitPrice, sold, cost int64
		if err := rows.Scan(&at, &saleLineID, &quantity, &unitPrice, &sold, &cost); err != nil {
			return fmt.Errorf("read refunds: %w", err)
		}
		share, err := costing.RefundShare(sold, cost, refunded[saleLineID], quantity)
		if err != nil {
			return fmt.Errorf("share of a refund of sale line %d: %w", saleLineID, err)
		}
		refunded[saleLineID] += quantity
		if at < from {
			continue
		}
		money := quantity * unitPrice
		day := c.periodOf(time.UnixMilli(at))
		sum := byDay[day]
		sum.add(HomeFigures{NetSales: -money, GrossProfit: share - money})
		byDay[day] = sum
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read refunds: %w", err)
	}
	return nil
}

// homeDocuments returns the newest documents, their times in loc.
func homeDocuments(ctx context.Context, q db.Querier, loc *time.Location) ([]HomeDocument, error) {
	rows, err := q.QueryContext(ctx, homeLatestSQL, homeLatest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HomeDocument{}
	for rows.Next() {
		var d HomeDocument
		var created int64
		var total sql.NullInt64
		if err := rows.Scan(&d.Kind, &d.ID, &d.ParentID, &created, &d.IsVoided, &total); err != nil {
			return nil, err
		}
		d.CreatedAt = time.UnixMilli(created).In(loc)
		if total.Valid {
			d.Total = &total.Int64
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
