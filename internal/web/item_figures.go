package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// The query parameters that pick how far back an item's figures reach and
// what one of them stands for.
const (
	rangeParam = "range"
	groupParam = "group"
)

// The sections of an item's page a switch's link returns the reader to.
const (
	figuresAnchor = "figures"
	ledgerAnchor  = "ledger"
)

// zoneCookie names the reader's time zone, which time-zone.js sets.
const zoneCookie = "tz"

// readerZone is the time zone r's cookie names, or UTC when it names none that
// is known. "Local" would be the server's own zone, so it is not one.
func readerZone(r *http.Request) *time.Location {
	c, err := r.Cookie(zoneCookie)
	if err != nil || c.Value == "Local" {
		return time.UTC
	}
	loc, err := time.LoadLocation(c.Value)
	if err != nil {
		return time.UTC
	}
	return loc
}

// figureRange is the range r asks for, 90 days when it names none that exists.
func figureRange(r *http.Request) ledger.Range {
	rng, err := ledger.ParseRange(r.URL.Query().Get(rangeParam))
	if err != nil {
		return ledger.Range90Days
	}
	return rng
}

// figureGroup is the grouping r asks for, each change when it names none that
// exists.
func figureGroup(r *http.Request) ledger.Group {
	g, err := ledger.ParseGroup(r.URL.Query().Get(groupParam))
	if err != nil {
		return ledger.GroupEach
	}
	return g
}

// choiceLink is one link of a switch kept in the address.
type choiceLink struct {
	Label   string
	URL     string
	Current bool
}

var (
	viewChoices  = []choice{{Value: "recorded", Label: "Recorded"}, {Value: "corrected", Label: "Corrected"}}
	rangeChoices = []choice{
		{Value: string(ledger.Range7Days), Label: "7d"},
		{Value: string(ledger.Range30Days), Label: "30d"},
		{Value: string(ledger.Range90Days), Label: "90d"},
		{Value: string(ledger.RangeYear), Label: "1y"},
		{Value: string(ledger.RangeAll), Label: "All"},
	}
	groupChoices = []choice{
		{Value: string(ledger.GroupEach), Label: "Each change"},
		{Value: string(ledger.GroupDay), Label: "Day"},
		{Value: string(ledger.GroupWeek), Label: "Week"},
		{Value: string(ledger.GroupMonth), Label: "Month"},
		{Value: string(ledger.GroupYear), Label: "Year"},
	}
)

// choiceLinks is a link to r's page for each choice of param, every other
// parameter kept but those dropped, at the section anchor names. The default
// choice drops param.
func choiceLinks(r *http.Request, anchor, param string, choices []choice, current, byDefault string, drop ...string) []choiceLink {
	links := make([]choiceLink, len(choices))
	for i, c := range choices {
		q := r.URL.Query()
		for _, name := range drop {
			q.Del(name)
		}
		if c.Value == byDefault {
			q.Del(param)
		} else {
			q.Set(param, c.Value)
		}
		u := url.URL{Path: r.URL.Path, RawQuery: q.Encode(), Fragment: anchor}
		links[i] = choiceLink{Label: c.Label, URL: u.String(), Current: c.Value == current}
	}
	return links
}

// viewName is the view as the address and the page name it.
func viewName(v ledger.View) string {
	if v == ledger.Recorded {
		return "recorded"
	}
	return "corrected"
}

// itemFigures is what an item's page shows of its history: the lifetime
// totals, and its stock and price figures newest first. Ranges and Groups are
// the links that choose what the figures cover, and Views those that choose the
// view, as the movements' switch does.
type itemFigures struct {
	Ranges []choiceLink
	Groups []choiceLink
	Views  []choiceLink
	// View names the view quantity and value follow.
	View string
	// Zone is the time zone the figures are dated in.
	Zone string
	// End is where the charts end: now, or the newest figure when that is
	// later. Decimals is the currency's, for the charts' money axes.
	End       time.Time
	Decimals  int
	IsGrouped bool
	// Coarsened names the grouping used and the one asked for when they
	// differ.
	Coarsened *coarsened
	Stock     []stockFigure
	Prices    []priceFigure
	Totals    []totalRow
}

// coarsened is a grouping used in place of a finer one.
type coarsened struct{ Used, Chosen string }

// figureDate is when a figure is from. At is zero for a period, which is
// named by its first day alone, so that no script moves it to another. Instant
// is the moment the figure or its period starts, and Until where its period
// ends, zero grouped by each change. They place the figure on a chart.
type figureDate struct {
	At      time.Time
	Text    string
	Instant time.Time
	Until   time.Time
}

type stockFigure struct {
	Date       figureDate
	Quantity   int64
	Value      *shownPrice
	Changes    int
	Unfinished bool
	// ValueData is Value as a plain number for the charts, empty when there is
	// none, as are the price figure's.
	ValueData string
}

type priceFigure struct {
	Date         figureDate
	SalePrice    *shownPrice
	PurchaseCost *shownPrice
	AverageCost  *shownPrice
	Unfinished   bool
	SaleData     string
	CostData     string
	AverageData  string
}

// totalRow is one lifetime total. Units is empty for a total of money alone.
type totalRow struct {
	Name  string
	Units string
	Money *shownPrice
}

// groupName is a grouping as a sentence names it.
func groupName(g ledger.Group) string {
	if g == ledger.GroupEach {
		return "each change"
	}
	return string(g)
}

// figureDateOf is at as a figure of grouping g shows it, in at's time zone.
func figureDateOf(at time.Time, g ledger.Group) figureDate {
	d := figureDate{Instant: at}
	switch g {
	case ledger.GroupEach:
		d.At, d.Text = at, at.Format("2 Jan 2006, 15:04 MST")
	case ledger.GroupWeek:
		d.Text = "Week of " + at.Format("2 Jan 2006")
	case ledger.GroupMonth:
		d.Text = at.Format("Jan 2006")
	case ledger.GroupYear:
		d.Text = at.Format("2006")
	default:
		d.Text = at.Format("2 Jan 2006")
	}
	return d
}

// periodEnd is where on a chart the period starting at at ends: where next, the
// one after it, starts, or now while it is still running, as it is when next is
// zero or ahead of now. A period ahead of now ends where it starts.
func periodEnd(at, next, now time.Time) time.Time {
	if !next.IsZero() && !next.After(now) {
		return next
	}
	if now.Before(at) {
		return at
	}
	return now
}

// plainMoney is minor units of the stored currency as a bare decimal number,
// empty when there is no price to show.
func (p prices) plainMoney(minorUnits *int64) string {
	if minorUnits == nil || p.setting == nil {
		return ""
	}
	return p.setting.Currency.Format(*minorUnits)
}

// figureControls is the figures' switches as r has them, with no figure read.
func figureControls(r *http.Request) itemFigures {
	return itemFigures{
		Ranges: choiceLinks(r, figuresAnchor, rangeParam, rangeChoices, string(figureRange(r)), string(ledger.Range90Days)),
		Groups: choiceLinks(r, figuresAnchor, groupParam, groupChoices, string(figureGroup(r)), string(ledger.GroupEach)),
		Views:  viewLinks(r, figuresAnchor),
	}
}

// viewLinks is the switch between the views, its links at the section anchor
// names. Another view has another number of rows, so its link starts them over.
func viewLinks(r *http.Request, anchor string) []choiceLink {
	return choiceLinks(r, anchor, viewParam, viewChoices, viewName(ledgerView(r)), viewName(ledger.Corrected), pageParam(ledgerTable))
}

// readFigures fills p.Figures with item id's totals and the figures r asks
// for.
func (s *site) readFigures(r *http.Request, id int64, p *itemPage) error {
	q := ledger.SeriesQuery{
		Range:    figureRange(r),
		Group:    figureGroup(r),
		View:     p.View,
		Location: readerZone(r),
		Now:      time.Now(),
	}
	series, totals, err := s.purchases.SeriesAndTotals(r.Context(), id, q)
	if err != nil {
		return err
	}
	f := &p.Figures
	f.View = viewName(p.View)
	f.Zone = q.Location.String()
	f.IsGrouped = series.Group != ledger.GroupEach
	f.End = q.Now
	if p.setting != nil {
		f.Decimals = max(p.setting.Currency.Exponent, 0)
	}
	if series.Group != q.Group {
		f.Coarsened = &coarsened{Used: groupName(series.Group), Chosen: groupName(q.Group)}
	}
	// A price point has no flag of its own: its period is unfinished when the
	// stock point of the same period is.
	unfinished := map[int64]bool{}
	// The points are walked newest first, so next is the period after.
	var next time.Time
	dateOf := func(at time.Time) figureDate {
		d := figureDateOf(at, series.Group)
		if f.IsGrouped {
			d.Until = periodEnd(at, next, q.Now)
			next = at
		}
		return d
	}
	for _, point := range slices.Backward(series.Stock) {
		unfinished[point.At.Unix()] = point.Unfinished
		f.Stock = append(f.Stock, stockFigure{
			Date:       dateOf(point.At),
			Quantity:   point.Quantity,
			Value:      p.Money(point.Value),
			Changes:    point.Changes,
			Unfinished: point.Unfinished,
			ValueData:  p.plainMoney(&point.Value),
		})
		if point.At.After(f.End) {
			f.End = point.At
		}
	}
	next = time.Time{}
	for _, point := range slices.Backward(series.Prices) {
		f.Prices = append(f.Prices, priceFigure{
			Date:         dateOf(point.At),
			SalePrice:    p.Price(point.SalePrice),
			PurchaseCost: p.Price(point.PurchaseCost),
			AverageCost:  p.Price(point.AverageCost),
			Unfinished:   unfinished[point.At.Unix()],
			SaleData:     p.plainMoney(point.SalePrice),
			CostData:     p.plainMoney(point.PurchaseCost),
			AverageData:  p.plainMoney(point.AverageCost),
		})
		if point.At.After(f.End) {
			f.End = point.At
		}
	}
	f.Totals = totalRows(p.prices, totals)
	return nil
}

// totalRows is the totals as the page lists them. What stocktakes changed is
// signed.
func totalRows(p prices, t ledger.Totals) []totalRow {
	row := func(name string, a ledger.TotalsAmount) totalRow {
		return totalRow{Name: name, Units: strconv.FormatInt(a.Units, 10), Money: p.Money(a.Money)}
	}
	stocktake := row("Stocktake changes", t.Stocktake)
	if t.Stocktake.Units > 0 {
		stocktake.Units = fmt.Sprintf("%+d", t.Stocktake.Units)
	}
	return []totalRow{
		row("Bought", t.Bought),
		row("Returned to supplier", t.Returned),
		row("Sold", t.Sold),
		row("Refunded", t.Refunded),
		{Name: "Cost of goods sold", Money: p.Money(t.CostOfGoodsSold)},
		row("Wasted", t.Wasted),
		stocktake,
		{Name: "Gross profit", Money: p.Money(t.GrossProfit)},
	}
}
