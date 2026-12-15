package api

import (
	"net/http"
	"net/url"
	"time"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// dashboardBody is the figures of today and of the last 7 and 30 days, the
// cost of the stock held, a decimal string in the stored currency, and each
// day's figures, oldest first.
type dashboardBody struct {
	Today      dashboardFiguresBody `json:"today"`
	Last7Days  dashboardFiguresBody `json:"last_7_days"`
	Last30Days dashboardFiguresBody `json:"last_30_days"`
	StockValue string               `json:"stock_value"`
	Days       []dashboardDayBody   `json:"days"`
}

// dashboardFiguresBody is the figures of a period, the money decimal strings in
// the stored currency.
type dashboardFiguresBody struct {
	Sales        int    `json:"sales"`
	NetSales     string `json:"net_sales"`
	GrossProfit  string `json:"gross_profit"`
	NetPurchases string `json:"net_purchases"`
	StockLost    string `json:"stock_lost"`
}

// dashboardDayBody is the figures of the day starting at At, decimal strings in
// the stored currency.
type dashboardDayBody struct {
	At          string `json:"at"`
	NetSales    string `json:"net_sales"`
	GrossProfit string `json:"gross_profit"`
}

// getDashboard answers the figures over every item, its days those of tz.
func (a *api) getDashboard(w http.ResponseWriter, r *http.Request) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return errBadQuery
	}
	loc, err := readTimeZone(q)
	if err != nil {
		return err
	}
	home, err := a.o.Purchases.Home(r.Context(), ledger.HomeQuery{Location: loc, Now: time.Now()})
	if err != nil {
		return err
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body := dashboardBody{Days: make([]dashboardDayBody, 0, len(home.Days))}
	for _, period := range []struct {
		body    *dashboardFiguresBody
		figures ledger.HomeFigures
	}{
		{&body.Today, home.Today},
		{&body.Last7Days, home.Last7Days},
		{&body.Last30Days, home.Last30Days},
	} {
		if *period.body, err = newDashboardFiguresBody(period.figures, cur); err != nil {
			return err
		}
	}
	if body.StockValue, err = formatMoney(cur, home.StockValue); err != nil {
		return err
	}
	for _, d := range home.Days {
		day := dashboardDayBody{At: timestamp(d.At)}
		if day.NetSales, err = formatMoney(cur, d.NetSales); err != nil {
			return err
		}
		if day.GrossProfit, err = formatMoney(cur, d.GrossProfit); err != nil {
			return err
		}
		body.Days = append(body.Days, day)
	}
	return writeJSON(w, body)
}

// newDashboardFiguresBody shows f, its money formatted in cur, which is nil
// before a currency is set.
func newDashboardFiguresBody(f ledger.HomeFigures, cur *currency.Currency) (dashboardFiguresBody, error) {
	body := dashboardFiguresBody{Sales: f.Sales}
	var err error
	if body.NetSales, err = formatMoney(cur, f.NetSales); err != nil {
		return dashboardFiguresBody{}, err
	}
	if body.GrossProfit, err = formatMoney(cur, f.GrossProfit); err != nil {
		return dashboardFiguresBody{}, err
	}
	if body.NetPurchases, err = formatMoney(cur, f.NetPurchases); err != nil {
		return dashboardFiguresBody{}, err
	}
	if body.StockLost, err = formatMoney(cur, f.StockLost); err != nil {
		return dashboardFiguresBody{}, err
	}
	return body, nil
}
