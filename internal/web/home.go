package web

import (
	"net/http"
	"slices"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// homePage is the signed-in start page, the same for every user: the items
// low on stock, the figures of today and of the last 7 and 30 days, each
// day's net sales and gross profit, and the latest documents.
type homePage struct {
	viewer
	prices
	LowStock      []catalog.LowStockItem
	LowStockTotal int
	// SaleCounts and Figures hold today's, the last 7 days' and the last 30
	// days', in that order.
	SaleCounts []int
	Figures    []homeFigureRow
	StockValue *shownPrice
	// Days are newest first. Zone is the time zone they are counted in, and
	// Decimals the currency's, for the chart's money axis.
	Days     []homeDayRow
	Zone     string
	Decimals int
	// NetAverage is the days' net sales on average, as the table says it, and
	// NetAverageData the same as a plain number for the chart's reference line,
	// empty while no currency is set or there are no days.
	NetAverage     *shownPrice
	NetAverageData string
	Latest         []homeDocumentRow
}

func (homePage) templateName() string { return "home" }
func (homePage) Title() string        { return "Home" }
func (homePage) Section() string      { return "home" }

// homeFigureRow is one money figure of each period.
type homeFigureRow struct {
	Name   string
	Values []*shownPrice
}

// homeDayRow is one day of the chart and its table. NetData and GrossData are
// the money as plain numbers for the chart, empty while no currency is set.
type homeDayRow struct {
	Date        figureDate
	NetSales    *shownPrice
	GrossProfit *shownPrice
	NetData     string
	GrossData   string
}

// homeDocumentRow is one of the latest documents. HasTotal is false for a
// stocktake, which shows no total.
type homeDocumentRow struct {
	Label    string
	Number   string
	Href     string
	At       time.Time
	HasTotal bool
	Total    *shownPrice
	IsVoided bool
}

// homeKinds are the kinds of document the home page lists, as the ledger
// names them.
var homeKinds = map[string]documentKind{
	"purchase":  purchaseDocs,
	"return":    returnDocs,
	"sale":      saleDocs,
	"refund":    refundDocs,
	"waste":     wasteDocs,
	"stocktake": stocktakeDocs,
}

func (s *site) home(w http.ResponseWriter, r *http.Request) {
	p := homePage{viewer: viewerOf(r.Context())}
	var err error
	if p.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	zone := readerZone(r)
	home, err := s.purchases.Home(r.Context(), ledger.HomeQuery{Location: zone, Now: time.Now()})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Zone = zone.String()
	p.fill(home)
	s.show(w, r, http.StatusOK, p)
}

// fill puts what was read into the page, its money in the page's currency.
func (p *homePage) fill(h ledger.Home) {
	p.LowStock, p.LowStockTotal = h.LowStock, h.LowStockTotal
	p.StockValue = p.Money(h.StockValue)
	if p.setting != nil {
		p.Decimals = max(p.setting.Currency.Exponent, 0)
	}

	periods := []ledger.HomeFigures{h.Today, h.Last7Days, h.Last30Days}
	row := func(name string, of func(ledger.HomeFigures) int64) homeFigureRow {
		out := homeFigureRow{Name: name}
		for _, f := range periods {
			out.Values = append(out.Values, p.Money(of(f)))
		}
		return out
	}
	for _, f := range periods {
		p.SaleCounts = append(p.SaleCounts, f.Sales)
	}
	p.Figures = []homeFigureRow{
		row("Net sales", func(f ledger.HomeFigures) int64 { return f.NetSales }),
		row("Gross profit", func(f ledger.HomeFigures) int64 { return f.GrossProfit }),
		row("Net purchases", func(f ledger.HomeFigures) int64 { return f.NetPurchases }),
		row("Stock lost", func(f ledger.HomeFigures) int64 { return f.StockLost }),
	}

	// The days are walked newest first, so until is where the day ends.
	var until time.Time
	for _, day := range slices.Backward(h.Days) {
		if until.IsZero() {
			until = day.At.AddDate(0, 0, 1)
		}
		date := figureDateOf(day.At, ledger.GroupDay)
		date.Until, until = until, day.At
		p.Days = append(p.Days, homeDayRow{
			Date:        date,
			NetSales:    p.Money(day.NetSales),
			GrossProfit: p.Money(day.GrossProfit),
			NetData:     p.plainMoney(&day.NetSales),
			GrossData:   p.plainMoney(&day.GrossProfit),
		})
	}

	if len(h.Days) > 0 {
		var total int64
		for _, day := range h.Days {
			total += day.NetSales
		}
		mean := meanRounded(total, int64(len(h.Days)))
		p.NetAverage, p.NetAverageData = p.Money(mean), p.plainMoney(&mean)
	}

	for _, d := range h.Latest {
		doc := document{documentKind: homeKinds[d.Kind], ID: d.ID, ParentID: d.ParentID}
		p.Latest = append(p.Latest, homeDocumentRow{
			Label:    doc.Label,
			Number:   doc.Number(),
			Href:     doc.Href(),
			At:       d.CreatedAt,
			HasTotal: d.Total != nil,
			Total:    p.Price(d.Total),
			IsVoided: d.IsVoided,
		})
	}
}

// meanRounded is total over count, to the nearest whole, halves away from zero.
func meanRounded(total, count int64) int64 {
	half := count / 2
	if total < 0 {
		half = -half
	}
	return (total + half) / count
}
