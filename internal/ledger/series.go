package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
)

//go:embed queries/item_newest_document.sql
var itemNewestDocumentSQL string

var (
	// ErrBadRange refuses a range that is none of the five.
	ErrBadRange = errors.New("the range is 7d, 30d, 90d, 1y or all")
	// ErrBadGroup refuses a grouping that is none of the five.
	ErrBadGroup = errors.New("the grouping is each, day, week, month or year")
)

// Range is how far back a series reaches.
type Range string

// The ranges a series can have.
const (
	Range7Days  Range = "7d"
	Range30Days Range = "30d"
	Range90Days Range = "90d"
	RangeYear   Range = "1y"
	RangeAll    Range = "all"
)

// ParseRange returns the range s names, or ErrBadRange.
func ParseRange(s string) (Range, error) {
	switch r := Range(s); r {
	case Range7Days, Range30Days, Range90Days, RangeYear, RangeAll:
		return r, nil
	}
	return "", ErrBadRange
}

// start is where the range begins when it ends at end, and false for all of
// an item's life.
func (r Range) start(end time.Time) (time.Time, bool) {
	switch r {
	case Range7Days:
		return end.AddDate(0, 0, -7), true
	case Range30Days:
		return end.AddDate(0, 0, -30), true
	case Range90Days:
		return end.AddDate(0, 0, -90), true
	case RangeYear:
		return end.AddDate(-1, 0, 0), true
	}
	return time.Time{}, false
}

// Group is what one point of a series stands for.
type Group string

// The groupings a series can have, finest first. A week starts on Monday.
const (
	GroupEach  Group = "each"
	GroupDay   Group = "day"
	GroupWeek  Group = "week"
	GroupMonth Group = "month"
	GroupYear  Group = "year"
)

// groups is every grouping, finest first.
var groups = []Group{GroupEach, GroupDay, GroupWeek, GroupMonth, GroupYear}

// ParseGroup returns the grouping s names, or ErrBadGroup.
func ParseGroup(s string) (Group, error) {
	if g := Group(s); slices.Contains(groups, g) {
		return g, nil
	}
	return "", ErrBadGroup
}

// maxPoints is the most points a series has.
const maxPoints = 500

// SeriesQuery says which series of an item to read. Days, weeks, months and
// years are those of Location, and Now is the time the range ends at, unless
// the item has a newer document.
type SeriesQuery struct {
	Range    Range
	Group    Group
	View     View
	Location *time.Location
	Now      time.Time
}

// Series is an item's chart figures, oldest first. Group is the grouping used,
// which is coarser than the one asked for when that would give too many
// points. Money is in minor units.
type Series struct {
	Group  Group
	Stock  []StockPoint
	Prices []PricePoint
}

// StockPoint is what an item held at At, or, grouped by a period, at the end
// of the period starting at At. Changes is how many documents have rows in the
// period, and Unfinished says the period has not ended; both are zero grouped
// by each change.
type StockPoint struct {
	At         time.Time
	Quantity   int64
	Value      int64
	Changes    int
	Unfinished bool
}

// PricePoint is the price and cost per unit at At, or over the period starting
// at At, each nil when there is none.
type PricePoint struct {
	At           time.Time
	SalePrice    *int64
	PurchaseCost *int64
	AverageCost  *int64
}

// Series returns the item's stock and price figures. Stock follows q.View;
// prices and costs are always the corrected ones. An unknown item has no
// points rather than an error. It reads in one transaction, so everything is
// from one moment.
func (s *Purchases) Series(ctx context.Context, itemID int64, q SeriesQuery) (Series, error) {
	out, _, err := s.seriesAndRows(ctx, itemID, q)
	return out, err
}

// SeriesAndTotals returns what Series and Totals do, reading the corrected
// ledger once for both, so they are from one moment.
func (s *Purchases) SeriesAndTotals(ctx context.Context, itemID int64, q SeriesQuery) (Series, Totals, error) {
	out, rows, err := s.seriesAndRows(ctx, itemID, q)
	if err != nil {
		return Series{}, Totals{}, err
	}
	return out, totalsOf(rows), nil
}

// seriesAndRows is Series, with the corrected rows it read.
func (s *Purchases) seriesAndRows(ctx context.Context, itemID int64, q SeriesQuery) (Series, []figureRow, error) {
	if _, err := ParseRange(string(q.Range)); err != nil {
		return Series{}, nil, fmt.Errorf("read series: %w", err)
	}
	if _, err := ParseGroup(string(q.Group)); err != nil {
		return Series{}, nil, fmt.Errorf("read series: %w", err)
	}
	if q.View != Recorded && q.View != Corrected {
		return Series{}, nil, fmt.Errorf("read series: %w", ErrBadView)
	}
	if q.Location == nil {
		return Series{}, nil, errors.New("read series: no time zone")
	}

	// A read-only transaction takes no write lock.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Series{}, nil, fmt.Errorf("read series of item %d: %w", itemID, err)
	}
	defer tx.Rollback() // nothing was written, so there is nothing to commit

	rows, err := correctedFigures(ctx, tx, itemID)
	if err != nil {
		return Series{}, nil, fmt.Errorf("read series of item %d: %w", itemID, err)
	}
	var moves []stockMove
	if q.View == Recorded {
		if moves, err = recordedMoves(ctx, tx, itemID); err != nil {
			return Series{}, nil, fmt.Errorf("read series of item %d: %w", itemID, err)
		}
	} else {
		moves = correctedMoves(rows)
	}
	var newest sql.NullInt64
	if err := tx.QueryRowContext(ctx, itemNewestDocumentSQL, itemID).Scan(&newest); err != nil {
		return Series{}, nil, fmt.Errorf("read newest document of item %d: %w", itemID, err)
	}

	// The range never ends before a movement, so the last point is what the
	// item holds now.
	end := q.Now.UnixMilli()
	if newest.Valid {
		end = max(end, newest.Int64)
	}
	if len(moves) > 0 {
		end = max(end, moves[len(moves)-1].At)
	}
	if len(rows) > 0 {
		end = max(end, rows[len(rows)-1].At)
	}
	return buildSeries(q, time.UnixMilli(end).In(q.Location), moves, rows), rows, nil
}

// buildSeries groups the movements and the corrected rows, both oldest first,
// with the finest grouping from q.Group on that gives no more than maxPoints.
func buildSeries(q SeriesQuery, end time.Time, moves []stockMove, rows []figureRow) Series {
	start, hasStart := q.Range.start(end)
	var out Series
	for _, g := range groups[slices.Index(groups, q.Group):] {
		out = Series{Group: g}
		if g == GroupEach {
			out.Stock = eachStock(moves, start, hasStart, q.Location)
			out.Prices = eachPrices(rows, start, hasStart, q.Location)
		} else {
			c := calendar{group: g, loc: q.Location, now: q.Now, last: end}
			if hasStart {
				c.first = start
			}
			out.Stock = c.stock(moves)
			out.Prices = c.prices(rows)
		}
		if len(out.Stock) <= maxPoints && len(out.Prices) <= maxPoints {
			break
		}
	}
	return out
}

// eachStock is a point for each moment the quantity or the value moves from
// start on, after one at start with what was held then if anything moved
// before it. Without a start it is every moment.
func eachStock(moves []stockMove, start time.Time, hasStart bool, loc *time.Location) []StockPoint {
	out := []StockPoint{}
	var quantity, value int64
	i := 0
	if hasStart {
		from := start.UnixMilli()
		for ; i < len(moves) && moves[i].At < from; i++ {
			quantity += moves[i].Quantity
			value += moves[i].Value
		}
		// A movement at the start itself has its own point.
		if i > 0 && (i == len(moves) || moves[i].At > from) {
			out = append(out, StockPoint{At: time.UnixMilli(from).In(loc), Quantity: quantity, Value: value})
		}
	}
	for i < len(moves) {
		at := moves[i].At
		var dq, dv int64
		for ; i < len(moves) && moves[i].At == at; i++ {
			dq += moves[i].Quantity
			dv += moves[i].Value
		}
		if dq == 0 && dv == 0 {
			continue
		}
		quantity += dq
		value += dv
		out = append(out, StockPoint{At: time.UnixMilli(at).In(loc), Quantity: quantity, Value: value})
	}
	return out
}

// eachPrices is a point for each moment from start on that has a purchase or a
// sale, or that changes the average cost, after one at start with the average
// held then if anything moved before it. Without a start it is every such
// moment.
func eachPrices(rows []figureRow, start time.Time, hasStart bool, loc *time.Location) []PricePoint {
	out := []PricePoint{}
	var stock costing.Stock
	i := 0
	if hasStart {
		from := start.UnixMilli()
		for ; i < len(rows) && rows[i].At < from; i++ {
			stock.Quantity += rows[i].Quantity
			stock.Value += rows[i].Value
		}
	}
	// The opening point is still owed if anything moved before the start.
	owesOpening := i > 0
	opening := PricePoint{At: start.In(loc), AverageCost: averageCost(stock)}
	for i < len(rows) {
		at := rows[i].At
		before := averageCost(stock)
		point := PricePoint{At: time.UnixMilli(at).In(loc)}
		for ; i < len(rows) && rows[i].At == at; i++ {
			r := rows[i]
			stock.Quantity += r.Quantity
			stock.Value += r.Value
			switch r.Kind {
			case kindPurchase:
				point.PurchaseCost = &r.UnitAmount
			case kindSale:
				point.SalePrice = &r.UnitAmount
			}
		}
		point.AverageCost = averageCost(stock)
		isPriced := point.SalePrice != nil || point.PurchaseCost != nil
		if !isPriced && sameAmount(before, point.AverageCost) {
			continue
		}
		// A point at the start itself takes the opening point's place.
		if owesOpening && at > start.UnixMilli() {
			out = append(out, opening)
		}
		owesOpening = false
		out = append(out, point)
	}
	if owesOpening {
		out = append(out, opening)
	}
	return out
}

// sameAmount says a and b are both none or the same amount.
func sameAmount(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// averageCost is the average cost of the stock, or nil when there is none.
func averageCost(s costing.Stock) *int64 {
	avg, ok := costing.Average(s)
	if !ok {
		return nil
	}
	return &avg
}

// calendar is the periods of a grouped series: from the one first falls in, or
// the one of the item's first row if that is later or first is zero, to the
// one last falls in. A period is named by its first day, held as midnight UTC
// so that no change of clocks upsets the arithmetic.
type calendar struct {
	group Group
	loc   *time.Location
	now   time.Time
	first time.Time
	last  time.Time
}

// periodOf is the period t falls in.
func (c calendar) periodOf(t time.Time) time.Time {
	y, m, d := t.In(c.loc).Date()
	switch c.group {
	case GroupWeek:
		day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	case GroupMonth:
		d = 1
	case GroupYear:
		m, d = time.January, 1
	}
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// next is the period after p.
func (c calendar) next(p time.Time) time.Time {
	switch c.group {
	case GroupWeek:
		return p.AddDate(0, 0, 7)
	case GroupMonth:
		return p.AddDate(0, 1, 0)
	case GroupYear:
		return p.AddDate(1, 0, 0)
	}
	return p.AddDate(0, 0, 1)
}

// startOf is the moment the period p starts in the calendar's time zone.
func (c calendar) startOf(p time.Time) time.Time {
	y, m, d := p.Date()
	t := time.Date(y, m, d, 0, 0, 0, 0, c.loc)
	// Where the clocks skip midnight, t can land on the day before.
	if t.Day() != d {
		t = t.Add(time.Hour)
	}
	return t
}

// from is the first period of a series whose first row is at at.
func (c calendar) from(at int64) time.Time {
	from := c.periodOf(time.UnixMilli(at))
	if !c.first.IsZero() {
		if p := c.periodOf(c.first); p.After(from) {
			return p
		}
	}
	return from
}

// stock is a point for each period with what was held at its end.
func (c calendar) stock(moves []stockMove) []StockPoint {
	out := []StockPoint{}
	if len(moves) == 0 {
		return out
	}
	var quantity, value int64
	i := 0
	from, to := c.from(moves[0].At), c.periodOf(c.last)
	for ; i < len(moves) && c.periodOf(time.UnixMilli(moves[i].At)).Before(from); i++ {
		quantity += moves[i].Quantity
		value += moves[i].Value
	}
	type document struct {
		kind string
		id   int64
	}
	for p := from; !p.After(to); p = c.next(p) {
		changed := map[document]bool{}
		for ; i < len(moves) && !c.periodOf(time.UnixMilli(moves[i].At)).After(p); i++ {
			m := moves[i]
			quantity += m.Quantity
			value += m.Value
			if m.Kind != "" {
				changed[document{m.Kind, m.DocumentID}] = true
			}
		}
		out = append(out, StockPoint{
			At: c.startOf(p), Quantity: quantity, Value: value,
			Changes: len(changed), Unfinished: c.startOf(c.next(p)).After(c.now),
		})
	}
	return out
}

// weighted adds up unit amounts weighted by units.
type weighted struct{ money, units int64 }

func (w *weighted) add(unitAmount, units int64) {
	w.money += unitAmount * units
	w.units += units
}

// average is the weighted average, rounded half up, or nil with no units.
func (w weighted) average() *int64 {
	return averageCost(costing.Stock{Quantity: w.units, Value: w.money})
}

// prices is a point for each period with the average sale price and purchase
// cost of the units kept, and the average cost at its end.
func (c calendar) prices(rows []figureRow) []PricePoint {
	out := []PricePoint{}
	if len(rows) == 0 {
		return out
	}
	var stock costing.Stock
	i := 0
	from, to := c.from(rows[0].At), c.periodOf(c.last)
	for ; i < len(rows) && c.periodOf(time.UnixMilli(rows[i].At)).Before(from); i++ {
		stock.Quantity += rows[i].Quantity
		stock.Value += rows[i].Value
	}
	for p := from; !p.After(to); p = c.next(p) {
		var sold, bought weighted
		for ; i < len(rows) && !c.periodOf(time.UnixMilli(rows[i].At)).After(p); i++ {
			r := rows[i]
			stock.Quantity += r.Quantity
			stock.Value += r.Value
			switch r.Kind {
			case kindPurchase:
				bought.add(r.UnitAmount, r.Kept)
			case kindSale:
				sold.add(r.UnitAmount, r.Kept)
			}
		}
		out = append(out, PricePoint{
			At: c.startOf(p), SalePrice: sold.average(), PurchaseCost: bought.average(), AverageCost: averageCost(stock),
		})
	}
	return out
}
