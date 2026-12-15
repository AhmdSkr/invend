package ledger

import (
	"cmp"
	"fmt"
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // so that the zones are found on every machine

	"github.com/AhmdSkr/invend/internal/catalog"
)

func mustHome(t *testing.T, s *Purchases, q HomeQuery) Home {
	t.Helper()
	got, err := s.Home(t.Context(), q)
	if err != nil {
		t.Fatalf("Home(%+v) = %v", q, err)
	}
	return got
}

// latestOf is each document's kind, ID, parent, total and whether it is
// voided.
func latestOf(docs []HomeDocument) []string {
	out := []string{}
	for _, d := range docs {
		total := "-"
		if d.Total != nil {
			total = fmt.Sprint(*d.Total)
		}
		text := fmt.Sprintf("%s %d %d %s", d.Kind, d.ID, d.ParentID, total)
		if d.IsVoided {
			text += " voided"
		}
		out = append(out, text)
	}
	return out
}

// tradedDays are the days with any sales or profit, each as its date, net
// sales and gross profit.
func tradedDays(days []HomeDay) []string {
	out := []string{}
	for _, d := range days {
		if d.NetSales != 0 || d.GrossProfit != 0 {
			out = append(out, fmt.Sprintf("%s %d %d", d.At.Format("2006-01-02"), d.NetSales, d.GrossProfit))
		}
	}
	return out
}

// wantPeriods fails unless the three periods of got hold today, week and
// month.
func wantPeriods(t *testing.T, got Home, today, week, month HomeFigures) {
	t.Helper()
	if got.Today != today || got.Last7Days != week || got.Last30Days != month {
		t.Errorf("figures:\ngot  today %+v\n     7 days %+v\n     30 days %+v\nwant today %+v\n     7 days %+v\n     30 days %+v",
			got.Today, got.Last7Days, got.Last30Days, today, week, month)
	}
}

func TestHomeFollowsASaleARefundAWasteAndACorrection(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	exec(t, d, "UPDATE items SET low_stock_threshold = 5, version = version + 1 WHERE id = 1")
	sales, refunds, wastes := NewSales(d), NewRefunds(d), NewWastes(d)
	// Taken before anything is made, so that what is made after midnight is
	// dated after today and still counts in it.
	q := HomeQuery{Location: time.UTC, Now: time.Now()}
	check := func(step string, want HomeFigures, stock, value int64) {
		t.Helper()
		got := mustHome(t, purchases, q)
		if got.Today != want || got.Last7Days != want || got.Last30Days != want {
			t.Errorf("%s: figures %+v, %+v and %+v, want %+v in each", step, got.Today, got.Last7Days, got.Last30Days, want)
		}
		low := []catalog.LowStockItem{{ID: 1, Name: "Item A", Stock: stock, Threshold: 5}}
		if !slices.Equal(got.LowStock, low) || got.LowStockTotal != 1 {
			t.Errorf("%s: low stock %+v of %d, want %+v of 1", step, got.LowStock, got.LowStockTotal, low)
		}
		if got.StockValue != value {
			t.Errorf("%s: stock value %d, want %d", step, got.StockValue, value)
		}
		var netSales, grossProfit int64
		for _, day := range got.Days {
			netSales += day.NetSales
			grossProfit += day.GrossProfit
		}
		if netSales != want.NetSales || grossProfit != want.GrossProfit {
			t.Errorf("%s: days come to %d and %d, want %d and %d", step, netSales, grossProfit, want.NetSales, want.GrossProfit)
		}
	}

	bought := mustBuy(t, purchases, buy(1, 10, "5.00"))
	sale := mustSell(t, sales, sell(1, 6, "8.00"))
	check("sold", HomeFigures{Sales: 1, NetSales: 4800, GrossProfit: 1800, NetPurchases: 5000}, 4, 2000)

	mustRefund(t, refunds, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	check("refunded", HomeFigures{Sales: 1, NetSales: 4000, GrossProfit: 1500, NetPurchases: 5000}, 5, 2500)

	_, _, err := wastes.Create(t.Context(), actor, "", NewWaste{Note: "broken", Lines: []NewWasteLine{{ItemID: 1, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	check("wasted", HomeFigures{Sales: 1, NetSales: 4000, GrossProfit: 1500, NetPurchases: 5000, StockLost: 500}, 4, 2000)

	if _, err := purchases.Edit(t.Context(), actor, bought, edit(1, buy(1, 10, "6.00"))); err != nil {
		t.Fatal(err)
	}
	check("corrected", HomeFigures{Sales: 1, NetSales: 4000, GrossProfit: 1000, NetPurchases: 6000, StockLost: 600}, 4, 2400)
}

func TestHomeCountsDaysOfTheTimeZoneThroughAClockChange(t *testing.T) {
	t.Parallel()
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	d, purchases := openShop(t)
	// The clocks went forward on 29 March, so midnight is 00:00 UTC before it
	// and 23:00 UTC the day before after it. Each sale takes a number of units
	// that tells it apart, at 1500 each, costing 100 each.
	utcTime := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, time.UTC)
	}
	sold := func(at time.Time, units int64) {
		soldAt(t, d, at.UnixMilli(), soldLine{itemID: 1, quantity: units, cost: 100 * units})
	}
	sold(utcTime(time.March, 3, 23, 59), 1)  // 3 March: before the 30 days
	sold(utcTime(time.March, 4, 0, 0), 2)    // 4 March: the first of them
	sold(utcTime(time.March, 26, 23, 59), 4) // 26 March: before the 7 days
	sold(utcTime(time.March, 27, 0, 0), 8)   // 27 March: the first of them
	sold(utcTime(time.March, 29, 23, 0), 16) // 30 March
	sold(utcTime(time.April, 1, 22, 59), 32) // 1 April: yesterday
	sold(utcTime(time.April, 1, 23, 0), 64)  // 2 April: today

	got := mustHome(t, purchases, HomeQuery{Location: london, Now: utcTime(time.April, 2, 12, 0)})
	figures := func(sales int, units int64) HomeFigures {
		return HomeFigures{Sales: sales, NetSales: 1500 * units, GrossProfit: 1400 * units}
	}
	wantPeriods(t, got, figures(1, 64), figures(4, 8+16+32+64), figures(6, 2+4+8+16+32+64))
	equalLines(t, "days", tradedDays(got.Days), []string{
		"2026-03-04 3000 2800", "2026-03-26 6000 5600", "2026-03-27 12000 11200", "2026-03-30 24000 22400",
		"2026-04-01 48000 44800", "2026-04-02 96000 89600",
	})
	if len(got.Days) != 30 {
		t.Fatalf("%d days, want 30", len(got.Days))
	}
	for i, day := range got.Days {
		y, m, dd := time.Date(2026, time.March, 4+i, 12, 0, 0, 0, time.UTC).Date()
		if want := time.Date(y, m, dd, 0, 0, 0, 0, london); !day.At.Equal(want) || day.At.Location() != london {
			t.Errorf("day %d starts %v, want %v", i, day.At, want)
		}
	}
}

func TestHomeCountsADocumentDatedAfterTodayInEveryPeriod(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	now := utc(time.June, 10, 12)
	soldAt(t, d, utc(time.June, 10, 9).UnixMilli(), soldLine{itemID: 1, quantity: 1, cost: 100})
	boughtAt(t, d, utc(time.June, 12, 9).UnixMilli(), 1, 3, 200)
	soldAt(t, d, utc(time.June, 13, 9).UnixMilli(), soldLine{itemID: 1, quantity: 2, cost: 200})
	// A voided document is nowhere, so the days do not run on to it.
	voided := utc(time.June, 20, 9).UnixMilli()
	gone := soldAt(t, d, voided, soldLine{itemID: 1, quantity: 5, cost: 500})
	exec(t, d, "UPDATE sales SET voided_at = ?, version = version + 1 WHERE id = ?", voided, gone)
	exec(t, d, "UPDATE sale_lines SET removed_at = ?, cause = 'void', version = version + 1 WHERE sale_id = ?", voided, gone)

	got := mustHome(t, purchases, HomeQuery{Location: time.UTC, Now: now})
	all := HomeFigures{Sales: 2, NetSales: 4500, GrossProfit: 4200, NetPurchases: 600}
	wantPeriods(t, got, all, all, all)
	equalLines(t, "days", tradedDays(got.Days), []string{"2026-06-10 1500 1400", "2026-06-13 3000 2800"})
	if len(got.Days) != 33 || !got.Days[0].At.Equal(utc(time.May, 12, 0)) || !got.Days[32].At.Equal(utc(time.June, 13, 0)) {
		t.Errorf("%d days from %v to %v, want 33 from 12 May to 13 June", len(got.Days), got.Days[0].At, got.Days[len(got.Days)-1].At)
	}
}

func TestHomeCountsARefundsShareAfterTheRefundsBeforeTheWindow(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	// 3 sold for a cost of 100 are refunded one by one, at 33, 34 and 33.
	sale := soldAt(t, d, utc(time.March, 1, 12).UnixMilli(), soldLine{itemID: 1, quantity: 3, cost: 100})
	refundedAt(t, d, utc(time.April, 1, 12).UnixMilli(), sale, 1, 1)
	refundedAt(t, d, utc(time.June, 5, 12).UnixMilli(), sale, 1, 1)

	got := mustHome(t, purchases, HomeQuery{Location: time.UTC, Now: utc(time.June, 10, 12)})
	refund := HomeFigures{NetSales: -1500, GrossProfit: -(1500 - 34)}
	wantPeriods(t, got, HomeFigures{}, refund, refund)
	equalLines(t, "days", tradedDays(got.Days), []string{"2026-06-05 -1500 -1466"})
}

func TestHomeLeavesOutVoidedDocumentsUntilTheyAreRestored(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	sales, refunds, returns := NewSales(d), NewRefunds(d), NewPurchaseReturns(d)
	wastes, stocktakes := NewWastes(d), NewStocktakes(d)
	q := HomeQuery{Location: time.UTC, Now: time.Now()}

	bought := mustBuy(t, purchases, buy(1, 10, "5.00"))
	sale := mustSell(t, sales, sell(1, 4, "8.00"))
	refund := mustRefund(t, refunds, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	waste, _, err := wastes.Create(t.Context(), actor, "", NewWaste{Note: "broken", Lines: []NewWasteLine{{ItemID: 1, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	back := mustReturn(t, returns, bought, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	found, _, err := stocktakes.Create(t.Context(), actor, "", NewStocktake{
		Note: "count", Lines: []NewStocktakeLine{{ItemID: 1, Expected: 5, Counted: 7}},
	})
	if err != nil {
		t.Fatal(err)
	}

	check := func(step string, want HomeFigures, latest []string) {
		t.Helper()
		got := mustHome(t, purchases, q)
		if got.Last30Days != want {
			t.Errorf("%s: figures %+v, want %+v", step, got.Last30Days, want)
		}
		equalLines(t, step, latestOf(got.Latest), latest)
	}
	// line is a latest document's line, with voided after it if asked.
	line := func(kind string, id, parent int64, total string, isVoided bool) string {
		text := fmt.Sprintf("%s %d %d %s", kind, id, parent, total)
		if isVoided {
			text += " voided"
		}
		return text
	}
	latest := func(stocktakeVoided, returnVoided, wasteVoided, saleVoided bool) []string {
		return []string{
			line("stocktake", found.ID, 0, "-", stocktakeVoided),
			line("return", back.ID, bought, "500", returnVoided),
			line("waste", waste.ID, 0, "500", wasteVoided),
			line("refund", refund.ID, sale.ID, "800", saleVoided),
			line("sale", sale.ID, 0, "3200", saleVoided),
			line("purchase", bought, 0, "5000", false),
		}
	}
	all := HomeFigures{Sales: 1, NetSales: 2400, GrossProfit: 900, NetPurchases: 4500, StockLost: -500}
	check("made", all, latest(false, false, false, false))

	if _, err := stocktakes.Void(t.Context(), actor, found.ID, found.Version); err != nil {
		t.Fatal(err)
	}
	voidedWaste, err := wastes.Void(t.Context(), actor, waste.ID, waste.Version)
	if err != nil {
		t.Fatal(err)
	}
	current, err := sales.Get(t.Context(), sale.ID)
	if err != nil {
		t.Fatal(err)
	}
	voidedSale, err := sales.Void(t.Context(), actor, sale.ID, current.Version)
	if err != nil {
		t.Fatal(err)
	}
	check("voided", HomeFigures{NetPurchases: 4500}, latest(true, false, true, true))

	if _, err := sales.Restore(t.Context(), actor, sale.ID, voidedSale.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := wastes.Restore(t.Context(), actor, waste.ID, voidedWaste.Version); err != nil {
		t.Fatal(err)
	}
	restored := all
	restored.StockLost = 500
	check("restored", restored, latest(true, false, false, false))

	if _, err := returns.Void(t.Context(), actor, back.ID, back.Version); err != nil {
		t.Fatal(err)
	}
	restored.NetPurchases = 5000
	check("return voided", restored, latest(true, true, false, false))
}

func TestHomeListsTheNewestEightDocuments(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	at := func(hour int) int64 { return utc(time.June, 1, hour).UnixMilli() }
	old := boughtAt(t, d, at(1), 1, 20, 100)
	bought := boughtAt(t, d, at(2), 1, 10, 100)
	sale := soldAt(t, d, at(3), soldLine{itemID: 1, quantity: 4, cost: 400})
	refund := refundedAt(t, d, at(4), sale, 1, 1)
	back := returnedAt(t, d, at(5), old, 2)
	waste := wastedAt(t, d, at(6), 1, 1, 100)
	counted := countedAt(t, d, at(7), 1, 5, 6, nil, 100)
	second := soldAt(t, d, at(8), soldLine{itemID: 1, quantity: 1, cost: 100})
	third := boughtAt(t, d, at(9), 2, 1, 300)

	got := mustHome(t, purchases, HomeQuery{Location: plus3, Now: utc(time.June, 2, 0)})
	equalLines(t, "latest", latestOf(got.Latest), []string{
		fmt.Sprintf("purchase %d 0 300", third), fmt.Sprintf("sale %d 0 1500", second),
		fmt.Sprintf("stocktake %d 0 -", counted), fmt.Sprintf("waste %d 0 100", waste),
		fmt.Sprintf("return %d %d 200", back, old), fmt.Sprintf("refund %d %d 1500", refund, sale),
		fmt.Sprintf("sale %d 0 6000", sale), fmt.Sprintf("purchase %d 0 1000", bought),
	})
	if newest := got.Latest[0].CreatedAt; !newest.Equal(utc(time.June, 1, 9)) || newest.Location() != plus3 {
		t.Errorf("newest made at %v, want 9:00 UTC in the zone asked for", newest)
	}
}

func TestHomeOfAnEmptyShopIsZero(t *testing.T) {
	t.Parallel()
	got := mustHome(t, NewPurchases(openDB(t)), HomeQuery{Location: time.UTC, Now: time.Now()})
	wantPeriods(t, got, HomeFigures{}, HomeFigures{}, HomeFigures{})
	if got.StockValue != 0 || got.LowStockTotal != 0 || got.LowStock == nil || len(got.LowStock) != 0 ||
		got.Latest == nil || len(got.Latest) != 0 {
		t.Errorf("Home = %+v, want nothing", got)
	}
	if len(got.Days) != 30 || len(tradedDays(got.Days)) != 0 {
		t.Errorf("days = %+v, want 30 of zero", got.Days)
	}
}

func TestHomeNeedsATimeZone(t *testing.T) {
	t.Parallel()
	if _, err := NewPurchases(openDB(t)).Home(t.Context(), HomeQuery{Now: time.Now()}); err == nil {
		t.Error("Home with no time zone = nil, want an error")
	}
}

func TestHomeAgreesWithTotalsAndListsAfterRandomChanges(t *testing.T) {
	t.Parallel()
	seed, steps := *randomSeed, *randomSteps
	// Taken before anything is made, so that everything made counts.
	q := HomeQuery{Location: time.UTC, Now: time.Now()}
	s := newRandomShop(t, seed)
	actions := s.actions()
	for step := 1; step <= steps; step++ {
		action, c := s.choose(actions)
		if err := c.run(); err != nil && !isRefusal(err, c.isStale) {
			t.Fatalf("seed %d, step %d, %s: %v", seed, step, action.name, err)
		}
		got := mustHome(t, s.purchases, q)

		var want HomeFigures
		var value int64
		for _, itemID := range []int64{1, 2, 3} {
			totals := mustTotals(t, s.purchases, itemID)
			want.NetSales += totals.Sold.Money - totals.Refunded.Money
			want.GrossProfit += totals.GrossProfit
			want.NetPurchases += totals.Bought.Money - totals.Returned.Money
			want.StockLost += totals.Wasted.Money - totals.Stocktake.Money
			value += stockOf(t, s.d, itemID).Value
		}
		if err := s.d.QueryRowContext(t.Context(), "SELECT count(*) FROM sales WHERE voided_at IS NULL").Scan(&want.Sales); err != nil {
			t.Fatal(err)
		}
		if got.Today != want || got.Last7Days != want || got.Last30Days != want || got.StockValue != value {
			t.Fatalf("seed %d, step %d, %s: figures %+v, %+v and %+v, stock value %d; want %+v and %d",
				seed, step, action.name, got.Today, got.Last7Days, got.Last30Days, got.StockValue, want, value)
		}
		equalLines(t, fmt.Sprintf("seed %d, step %d, %s: latest", seed, step, action.name),
			latestOf(got.Latest), latestOf(listedDocuments(t, s)))
		if t.Failed() {
			t.FailNow()
		}
	}
}

// listedDocuments is the newest documents as the six lists show them.
func listedDocuments(t *testing.T, s *randomShop) []HomeDocument {
	t.Helper()
	const most = 8
	all := []HomeDocument{}
	add := func(kind string, id, parent int64, at time.Time, total *int64, voidedAt time.Time) {
		all = append(all, HomeDocument{Kind: kind, ID: id, ParentID: parent, CreatedAt: at, Total: total, IsVoided: !voidedAt.IsZero()})
	}
	every := Filter{IncludeVoided: true}

	bought, _, err := s.purchases.List(t.Context(), every, 0, most)
	for _, r := range must(t, bought, err) {
		add("purchase", r.ID, 0, r.CreatedAt, &r.Total, r.VoidedAt)
	}
	sold, _, err := s.sales.List(t.Context(), every, 0, most)
	for _, r := range must(t, sold, err) {
		add("sale", r.ID, 0, r.CreatedAt, &r.Total, r.VoidedAt)
	}
	wasted, _, err := s.wastes.List(t.Context(), every, 0, most)
	for _, r := range must(t, wasted, err) {
		add("waste", r.ID, 0, r.CreatedAt, &r.TotalCost, r.VoidedAt)
	}
	counted, _, err := s.stocktakes.List(t.Context(), every, 0, most)
	for _, r := range must(t, counted, err) {
		add("stocktake", r.ID, 0, r.CreatedAt, nil, r.VoidedAt)
	}
	refunded, err := s.refunds.List(t.Context(), RefundFilter{IncludeVoided: true}, Cursor{}, most)
	for _, r := range must(t, refunded, err) {
		add("refund", r.ID, r.SaleID, r.CreatedAt, &r.Total, r.VoidedAt)
	}
	returned, err := s.returns.List(t.Context(), PurchaseReturnFilter{IncludeVoided: true}, Cursor{}, most)
	for _, r := range must(t, returned, err) {
		add("return", r.ID, r.PurchaseID, r.CreatedAt, &r.Total, r.VoidedAt)
	}

	slices.SortFunc(all, func(a, b HomeDocument) int { return cmp.Compare(b.CreatedAt.UnixMilli(), a.CreatedAt.UnixMilli()) })
	return all[:min(most, len(all))]
}
