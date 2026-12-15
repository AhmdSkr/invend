package api

import (
	"net/http"
	"net/url"
	"time"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
)

// seriesBody is an item's chart figures, oldest first. Group is the grouping
// used.
type seriesBody struct {
	Group  string           `json:"group"`
	Stock  []stockPointBody `json:"stock"`
	Prices []pricePointBody `json:"prices"`
}

// stockPointBody is what an item held at At, or at the end of the period
// starting at At. Value is a decimal string in the stored currency. Changes
// and unfinished are sent only when grouped by a period.
type stockPointBody struct {
	At         string `json:"at"`
	Quantity   int64  `json:"quantity"`
	Value      string `json:"value"`
	Changes    *int   `json:"changes,omitempty"`
	Unfinished *bool  `json:"unfinished,omitempty"`
}

// pricePointBody is the price and cost per unit at At, or over the period
// starting at At, each a decimal string in the stored currency or null when
// there is none.
type pricePointBody struct {
	At           string  `json:"at"`
	SalePrice    *string `json:"sale_price"`
	PurchaseCost *string `json:"purchase_cost"`
	AverageCost  *string `json:"average_cost"`
}

// totalsAmountBody is a number of units and the money they come to, a decimal
// string in the stored currency.
type totalsAmountBody struct {
	Units int64  `json:"units"`
	Money string `json:"money"`
}

// totalsBody is an item's figures over its whole life.
type totalsBody struct {
	Bought          totalsAmountBody `json:"bought"`
	Returned        totalsAmountBody `json:"returned"`
	Sold            totalsAmountBody `json:"sold"`
	Refunded        totalsAmountBody `json:"refunded"`
	CostOfGoodsSold string           `json:"cost_of_goods_sold"`
	Wasted          totalsAmountBody `json:"wasted"`
	Stocktake       totalsAmountBody `json:"stocktake"`
	GrossProfit     string           `json:"gross_profit"`
}

var (
	errBadRange = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "range takes only the value 7d, 30d, 90d, 1y or all, given once.",
	}
	errBadGroup = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "group takes only the value each, day, week, month or year, given once.",
	}
	errBadTimeZone = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "tz must be an IANA time zone name, given once.",
	}
)

// getItemSeries answers an item's chart figures. The request is checked before
// anything is read. The store has no error for an item it doesn't know, so a
// series with no points is the one case that asks whether the item exists.
func (a *api) getItemSeries(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	query, err := readSeriesQuery(r)
	if err != nil {
		return err
	}
	series, err := a.o.Purchases.Series(r.Context(), id, query)
	if err != nil {
		return purchaseProblem(err)
	}
	if len(series.Stock) == 0 && len(series.Prices) == 0 {
		if _, err := a.o.Purchases.ItemStock(r.Context(), id); err != nil {
			return purchaseProblem(err)
		}
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body := seriesBody{
		Group:  string(series.Group),
		Stock:  make([]stockPointBody, 0, len(series.Stock)),
		Prices: make([]pricePointBody, 0, len(series.Prices)),
	}
	for _, p := range series.Stock {
		point := stockPointBody{At: timestamp(p.At), Quantity: p.Quantity}
		if point.Value, err = formatMoney(cur, p.Value); err != nil {
			return err
		}
		if series.Group != ledger.GroupEach {
			point.Changes, point.Unfinished = &p.Changes, &p.Unfinished
		}
		body.Stock = append(body.Stock, point)
	}
	for _, p := range series.Prices {
		point := pricePointBody{At: timestamp(p.At)}
		if point.SalePrice, err = optionalMoney(cur, p.SalePrice); err != nil {
			return err
		}
		if point.PurchaseCost, err = optionalMoney(cur, p.PurchaseCost); err != nil {
			return err
		}
		if point.AverageCost, err = optionalMoney(cur, p.AverageCost); err != nil {
			return err
		}
		body.Prices = append(body.Prices, point)
	}
	return writeJSON(w, body)
}

// getItemTotals answers an item's figures over its whole life. Totals of zero
// are the one case that asks whether the item exists.
func (a *api) getItemTotals(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	totals, err := a.o.Purchases.Totals(r.Context(), id)
	if err != nil {
		return purchaseProblem(err)
	}
	if totals == (ledger.Totals{}) {
		if _, err := a.o.Purchases.ItemStock(r.Context(), id); err != nil {
			return purchaseProblem(err)
		}
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	var body totalsBody
	for _, amount := range []struct {
		body  *totalsAmountBody
		total ledger.TotalsAmount
	}{
		{&body.Bought, totals.Bought},
		{&body.Returned, totals.Returned},
		{&body.Sold, totals.Sold},
		{&body.Refunded, totals.Refunded},
		{&body.Wasted, totals.Wasted},
		{&body.Stocktake, totals.Stocktake},
	} {
		amount.body.Units = amount.total.Units
		if amount.body.Money, err = formatMoney(cur, amount.total.Money); err != nil {
			return err
		}
	}
	if body.CostOfGoodsSold, err = formatMoney(cur, totals.CostOfGoodsSold); err != nil {
		return err
	}
	if body.GrossProfit, err = formatMoney(cur, totals.GrossProfit); err != nil {
		return err
	}
	return writeJSON(w, body)
}

// readSeriesQuery reads range, group, view and tz from r's query. Each left
// out has its default: 90d, each, corrected and UTC. One that can't be read,
// or given twice, is a 400 problem.
func readSeriesQuery(r *http.Request) (ledger.SeriesQuery, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return ledger.SeriesQuery{}, errBadQuery
	}
	// one is the single value of name, or byDefault when it is left out.
	one := func(name, byDefault string) (string, bool) {
		values, ok := q[name]
		if !ok {
			return byDefault, true
		}
		if len(values) != 1 {
			return "", false
		}
		return values[0], true
	}
	query := ledger.SeriesQuery{Now: time.Now()}

	value, ok := one("range", string(ledger.Range90Days))
	if query.Range, err = ledger.ParseRange(value); !ok || err != nil {
		return ledger.SeriesQuery{}, errBadRange
	}
	value, ok = one("group", string(ledger.GroupEach))
	if query.Group, err = ledger.ParseGroup(value); !ok || err != nil {
		return ledger.SeriesQuery{}, errBadGroup
	}
	if query.View, err = readView(r); err != nil {
		return ledger.SeriesQuery{}, err
	}
	if query.Location, err = readTimeZone(q); err != nil {
		return ledger.SeriesQuery{}, err
	}
	return query, nil
}

// readTimeZone reads tz from q, UTC when it is left out. One that is not a
// zone's name, or given twice, is a 400 problem.
func readTimeZone(q url.Values) (*time.Location, error) {
	values, ok := q["tz"]
	if !ok {
		return time.UTC, nil
	}
	// LoadLocation reads "" as UTC and "Local" as the server's own zone,
	// neither of which is a zone's name.
	if len(values) != 1 || values[0] == "" || values[0] == "Local" {
		return nil, errBadTimeZone
	}
	loc, err := time.LoadLocation(values[0])
	if err != nil {
		return nil, errBadTimeZone
	}
	return loc, nil
}

// optionalMoney is nil, sent as null, for no amount.
func optionalMoney(cur *currency.Currency, minor *int64) (*string, error) {
	if minor == nil {
		return nil, nil
	}
	s, err := formatMoney(cur, *minor)
	if err != nil {
		return nil, err
	}
	return &s, nil
}
