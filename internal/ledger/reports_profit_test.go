package ledger

import (
	"fmt"
	"slices"
	"testing"
	"time"
	_ "time/tzdata" // so that the zones are found on every machine
)

// profitWindow is a period of whole UTC days from before today to after it,
// so that what a test makes now falls in it.
func profitWindow() ReportPeriod {
	y, m, d := time.Now().UTC().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return ReportPeriod{Location: time.UTC, From: today.AddDate(0, 0, -3), To: today.AddDate(0, 0, 4)}
}

func mustProfit(t *testing.T, s *Purchases, p ReportPeriod, g ProfitGroup) ProfitReport {
	t.Helper()
	got, err := s.ProfitReport(t.Context(), ProfitQuery{Period: p, Group: g})
	if err != nil {
		t.Fatalf("ProfitReport(%s) = %v", g, err)
	}
	return got
}

// profitLine is a row's group and figures as one line of text, with the margin
// in tenths of a percent or a dash.
func profitLine(r ProfitRow) string {
	margin := "-"
	if r.Margin != nil {
		margin = fmt.Sprint(*r.Margin)
	}
	return fmt.Sprintf("%s: %d sales, qty %d, net %d, cost %d, profit %d, margin %s",
		r.Label, r.Sales, r.NetQuantity, r.NetSales, r.CostOfSold, r.GrossProfit, margin)
}

func profitLines(rows []ProfitRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, profitLine(r))
	}
	return out
}

// tradedProfitRows are the rows that have any sales or money.
func tradedProfitRows(rows []ProfitRow) []ProfitRow {
	return slices.DeleteFunc(slices.Clone(rows), func(r ProfitRow) bool {
		return r.Sales == 0 && r.NetQuantity == 0 && r.NetSales == 0 && r.CostOfSold == 0
	})
}

// itemRow is the row of the item with ID id.
func itemRow(t *testing.T, rows []ProfitRow, id int64) ProfitRow {
	t.Helper()
	for _, r := range rows {
		if r.ItemID == id {
			return r
		}
	}
	t.Fatalf("no row for item %d in %v", id, profitLines(rows))
	return ProfitRow{}
}

// categoryRow is the row of the category with the label label.
func categoryRow(t *testing.T, rows []ProfitRow, label string) ProfitRow {
	t.Helper()
	for _, r := range rows {
		if r.Label == label {
			return r
		}
	}
	t.Fatalf("no row for category %q in %v", label, profitLines(rows))
	return ProfitRow{}
}

func wantFigures(t *testing.T, what string, got ProfitFigures, quantity, netSales, cost, profit int64, margin *int64) {
	t.Helper()
	ok := got.NetQuantity == quantity && got.NetSales == netSales && got.CostOfSold == cost && got.GrossProfit == profit
	if ok && (got.Margin == nil) != (margin == nil) || ok && margin != nil && *got.Margin != *margin {
		ok = false
	}
	if !ok {
		t.Errorf("%s: qty %d, net sales %d, cost %d, profit %d, margin %v; want %d, %d, %d, %d, %v",
			what, got.NetQuantity, got.NetSales, got.CostOfSold, got.GrossProfit, deref(got.Margin), quantity, netSales, cost, profit, deref(margin))
	}
}

func deref(p *int64) any {
	if p == nil {
		return "none"
	}
	return *p
}

// sumOfRows adds up what the rows come to.
func sumOfRows(rows []ProfitRow) (quantity, netSales, cost, profit int64) {
	for _, r := range rows {
		quantity += r.NetQuantity
		netSales += r.NetSales
		cost += r.CostOfSold
		profit += r.GrossProfit
	}
	return
}

// wantRowsAddUp fails unless the rows of each grouping of the period come to
// the report's totals, and those to the items' own lifetime totals of the
// items listed, when the period holds every document.
func wantRowsAddUp(t *testing.T, s *Purchases, p ReportPeriod, itemIDs []int64, what string) {
	t.Helper()
	var wantProfit, wantNet, wantCost, wantQuantity int64
	for _, id := range itemIDs {
		totals := mustTotals(t, s, id)
		wantProfit += totals.GrossProfit
		wantNet += totals.Sold.Money - totals.Refunded.Money
		wantCost += totals.CostOfGoodsSold
		wantQuantity += totals.Sold.Units - totals.Refunded.Units
	}
	for _, g := range []ProfitGroup{ProfitByItem, ProfitByCategory, ProfitByDay, ProfitByWeek, ProfitByMonth} {
		got := mustProfit(t, s, p, g)
		quantity, netSales, cost, profit := sumOfRows(got.Rows)
		if got.Totals.GrossProfit != wantProfit || got.Totals.NetSales != wantNet || got.Totals.CostOfSold != wantCost || got.Totals.NetQuantity != wantQuantity {
			t.Fatalf("%s: by %s totals are profit %d, net %d, cost %d, qty %d; the items' own come to %d, %d, %d, %d",
				what, g, got.Totals.GrossProfit, got.Totals.NetSales, got.Totals.CostOfSold, got.Totals.NetQuantity,
				wantProfit, wantNet, wantCost, wantQuantity)
		}
		if profit != wantProfit || netSales != wantNet || cost != wantCost || quantity != wantQuantity {
			t.Fatalf("%s: by %s the rows come to profit %d, net %d, cost %d, qty %d; want %d, %d, %d, %d",
				what, g, profit, netSales, cost, quantity, wantProfit, wantNet, wantCost, wantQuantity)
		}
	}
}

func TestProfitWorkedExampleByItemCategoryAndDay(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	exec(t, d, "UPDATE items SET category = 'Drinks', version = version + 1 WHERE id = 1")
	exec(t, d, "UPDATE items SET category = 'Snacks', version = version + 1 WHERE id = 2")
	sales, refunds := NewSales(d), NewRefunds(d)
	p := profitWindow()

	mustBuy(t, purchases, buy(1, 10, "5.00"), buy(2, 10, "2.00"))
	sale := mustSell(t, sales, sell(1, 6, "8.00"), sell(2, 4, "3.00"))

	byItem := mustProfit(t, purchases, p, ProfitByItem)
	equalLines(t, "by item", profitLines(byItem.Rows), []string{
		"Item A: 1 sales, qty 6, net 4800, cost 3000, profit 1800, margin 375",
		"Item B: 1 sales, qty 4, net 1200, cost 800, profit 400, margin 333",
	})
	cola, chips := itemRow(t, byItem.Rows, 1), itemRow(t, byItem.Rows, 2)
	if cola.SKU != "A" || cola.Name != "Item A" || chips.SKU != "B" {
		t.Errorf("item rows name %+v and %+v", cola, chips)
	}
	wantFigures(t, "totals", byItem.Totals, 10, 6000, 3800, 2200, ptr(int64(367)))
	if byItem.Totals.Sales != 1 {
		t.Errorf("totals count %d sales, want the one sale once", byItem.Totals.Sales)
	}

	byCategory := mustProfit(t, purchases, p, ProfitByCategory)
	equalLines(t, "by category", profitLines(byCategory.Rows), []string{
		"Drinks: 1 sales, qty 6, net 4800, cost 3000, profit 1800, margin 375",
		"Snacks: 1 sales, qty 4, net 1200, cost 800, profit 400, margin 333",
	})

	byDay := mustProfit(t, purchases, p, ProfitByDay)
	if len(byDay.Rows) != 7 {
		t.Errorf("%d day rows, want 7", len(byDay.Rows))
	}
	traded := tradedProfitRows(byDay.Rows)
	if len(traded) != 1 {
		t.Fatalf("%d days trade, want 1", len(traded))
	}
	wantFigures(t, "the day", traded[0].ProfitFigures, 10, 6000, 3800, 2200, ptr(int64(367)))

	mustRefund(t, refunds, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	byItem = mustProfit(t, purchases, p, ProfitByItem)
	wantFigures(t, "Cola after the refund", itemRow(t, byItem.Rows, 1).ProfitFigures, 5, 4000, 2500, 1500, ptr(int64(375)))
	wantFigures(t, "Chips after the refund", itemRow(t, byItem.Rows, 2).ProfitFigures, 4, 1200, 800, 400, ptr(int64(333)))
	if itemRow(t, byItem.Rows, 1).Sales != 1 {
		t.Errorf("a refund changed the sales of Cola to %d", itemRow(t, byItem.Rows, 1).Sales)
	}
}

func TestProfitItemRowsComeByProfitThenNameIgnoringAsciiCase(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	exec(t, d, "UPDATE items SET name = 'beta', version = version + 1 WHERE id = 1")
	exec(t, d, "UPDATE items SET name = 'Alpha', version = version + 1 WHERE id = 2")
	exec(t, d, "UPDATE items SET name = 'Zed', version = version + 1 WHERE id = 3")
	at := time.Now().UnixMilli()
	// Items 1 and 2 earn the same, item 3 more.
	soldAt(t, d, at, soldLine{itemID: 1, quantity: 1, cost: 100}, soldLine{itemID: 2, quantity: 1, cost: 100}, soldLine{itemID: 3, quantity: 2, cost: 100})

	got := mustProfit(t, purchases, profitWindow(), ProfitByItem)
	var ids []int64
	for _, r := range got.Rows {
		ids = append(ids, r.ItemID)
	}
	if want := []int64{3, 2, 1}; !slices.Equal(ids, want) {
		t.Errorf("items come as %v, want %v", ids, want)
	}
	if got.Totals.Sales != 1 {
		t.Errorf("totals count %d sales, want the one sale once though it has three groups", got.Totals.Sales)
	}
	var sum int
	for _, r := range got.Rows {
		sum += r.Sales
	}
	if sum != 3 {
		t.Errorf("rows count %d sales between them, want 3", sum)
	}
}

func TestProfitCategoriesMatchExactlyAndItemsWithNoneShareOneGroup(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	exec(t, d, "UPDATE items SET category = 'Drinks', version = version + 1 WHERE id = 1")
	exec(t, d, "UPDATE items SET category = 'drinks', version = version + 1 WHERE id = 2")
	// Item 3 has none. A fourth has an empty one.
	exec(t, d, "INSERT INTO items (sku, name, category, created_at, updated_at) VALUES ('D', 'Item D', '', 0, 0)")
	soldAt(t, d, time.Now().UnixMilli(),
		soldLine{itemID: 1, quantity: 1, cost: 100}, soldLine{itemID: 2, quantity: 1, cost: 100},
		soldLine{itemID: 3, quantity: 1, cost: 100}, soldLine{itemID: 4, quantity: 1, cost: 100})

	got := mustProfit(t, purchases, profitWindow(), ProfitByCategory)
	equalLines(t, "categories", profitLines(got.Rows), []string{
		"No category: 1 sales, qty 2, net 3000, cost 200, profit 2800, margin 933",
		"Drinks: 1 sales, qty 1, net 1500, cost 100, profit 1400, margin 933",
		"drinks: 1 sales, qty 1, net 1500, cost 100, profit 1400, margin 933",
	})
}

func TestProfitCountsArchivedItems(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	soldAt(t, d, time.Now().UnixMilli(), soldLine{itemID: 1, quantity: 2, cost: 100})
	exec(t, d, "UPDATE items SET archived_at = 1, version = version + 1 WHERE id = 1")
	got := mustProfit(t, purchases, profitWindow(), ProfitByItem)
	if len(got.Rows) != 1 || got.Rows[0].ItemID != 1 || got.Totals.GrossProfit != 2900 {
		t.Errorf("rows %v, totals %+v; want the archived item's sale", profitLines(got.Rows), got.Totals)
	}
}

func TestProfitShowsALossOnTheDayOfARefundOfAnEarlierSale(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	// 3 sold for a cost of 100 are refunded one by one, at 33, 34 and 33.
	sale := soldAt(t, d, utc(time.June, 1, 12).UnixMilli(), soldLine{itemID: 1, quantity: 3, cost: 100})
	refundedAt(t, d, utc(time.June, 3, 12).UnixMilli(), sale, 1, 1)
	refundedAt(t, d, utc(time.June, 3, 13).UnixMilli(), sale, 1, 1)
	p := ReportPeriod{Location: time.UTC, From: utc(time.June, 1, 0), To: utc(time.June, 5, 0)}

	got := mustProfit(t, purchases, p, ProfitByDay)
	equalLines(t, "days", profitLines(got.Rows), []string{
		"2026-06-01: 1 sales, qty 3, net 4500, cost 100, profit 4400, margin 978",
		"2026-06-02: 0 sales, qty 0, net 0, cost 0, profit 0, margin -",
		"2026-06-03: 0 sales, qty -2, net -3000, cost -67, profit -2933, margin -",
		"2026-06-04: 0 sales, qty 0, net 0, cost 0, profit 0, margin -",
	})
	if loss := got.Rows[2]; loss.GrossProfit >= 0 {
		t.Errorf("the refund day shows a profit of %d, want a loss", loss.GrossProfit)
	}
	wantFigures(t, "totals", got.Totals, 1, 1500, 33, 1467, ptr(int64(978)))

	// Seen from the refunds' days alone, the refund of an earlier sale still
	// takes its share after the refund before the range.
	late := ReportPeriod{Location: time.UTC, From: utc(time.June, 3, 12).Add(30 * time.Minute), To: utc(time.June, 5, 0)}
	byItem := mustProfit(t, purchases, late, ProfitByItem)
	wantFigures(t, "the later refund", byItem.Totals, -1, -1500, -34, -1466, nil)
	if byItem.Totals.Sales != 0 {
		t.Errorf("a period with no sale counts %d", byItem.Totals.Sales)
	}
}

func TestProfitLeavesOutAVoidedSaleUntilItIsRestored(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	sales, refunds := NewSales(d), NewRefunds(d)
	p := profitWindow()
	mustBuy(t, purchases, buy(1, 10, "5.00"))
	sale := mustSell(t, sales, sell(1, 4, "8.00"))
	mustRefund(t, refunds, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	want := func(step string, quantity, netSales, cost int64) {
		t.Helper()
		got := mustProfit(t, purchases, p, ProfitByItem)
		wantFigures(t, step, got.Totals, quantity, netSales, cost, netSales-cost, ptr(int64(375)))
	}
	want("made", 3, 2400, 1500)
	current, err := sales.Get(t.Context(), sale.ID)
	if err != nil {
		t.Fatal(err)
	}
	voided, err := sales.Void(t.Context(), actor, sale.ID, current.Version)
	if err != nil {
		t.Fatal(err)
	}
	got := mustProfit(t, purchases, p, ProfitByItem)
	if len(got.Rows) != 0 || got.Totals.Sales != 0 || got.Totals.NetSales != 0 || got.Totals.GrossProfit != 0 || got.Totals.Margin != nil {
		t.Errorf("a voided sale shows %v, totals %+v", profitLines(got.Rows), got.Totals)
	}
	if _, err := sales.Restore(t.Context(), actor, sale.ID, voided.Version); err != nil {
		t.Fatal(err)
	}
	got = mustProfit(t, purchases, p, ProfitByItem)
	if got.Totals.Sales != 1 {
		t.Errorf("a restored sale counts %d times", got.Totals.Sales)
	}
	// The refund comes back with the sale.
	want("restored", 3, 2400, 1500)
}

func TestProfitFollowsACorrectionOfAPurchaseCost(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	sales := NewSales(d)
	p := profitWindow()
	bought := mustBuy(t, purchases, buy(1, 10, "5.00"))
	mustSell(t, sales, sell(1, 6, "8.00"))
	if got := mustProfit(t, purchases, p, ProfitByItem); got.Totals.GrossProfit != 1800 {
		t.Fatalf("profit %d, want 1800", got.Totals.GrossProfit)
	}
	if _, err := purchases.Edit(t.Context(), actor, bought, edit(1, buy(1, 10, "6.00"))); err != nil {
		t.Fatal(err)
	}
	got := mustProfit(t, purchases, p, ProfitByItem)
	wantFigures(t, "after the edit", got.Totals, 6, 4800, 3600, 1200, ptr(int64(250)))
}

func TestProfitPutsADocumentAtADayBoundaryInTheDayOfTheTimeZone(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"Asia/Beirut", "Pacific/Auckland", "America/Los_Angeles"} {
		t.Run(zone, func(t *testing.T) {
			t.Parallel()
			loc, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatal(err)
			}
			d, purchases := openShop(t)
			at := func(day, hour, minute int) int64 {
				return time.Date(2026, time.March, day, hour, minute, 0, 0, loc).UnixMilli()
			}
			// Each sale takes a number of units that tells it apart.
			soldAt(t, d, at(9, 23, 59), soldLine{itemID: 1, quantity: 1, cost: 100})
			soldAt(t, d, at(10, 0, 0), soldLine{itemID: 1, quantity: 2, cost: 200})
			soldAt(t, d, at(10, 23, 59), soldLine{itemID: 1, quantity: 4, cost: 400})
			soldAt(t, d, at(11, 0, 0), soldLine{itemID: 1, quantity: 8, cost: 800})
			soldAt(t, d, at(12, 0, 0), soldLine{itemID: 1, quantity: 16, cost: 1600})
			p := ReportPeriod{Location: loc, From: time.Date(2026, time.March, 10, 0, 0, 0, 0, loc), To: time.Date(2026, time.March, 12, 0, 0, 0, 0, loc)}

			days := mustProfit(t, purchases, p, ProfitByDay)
			if len(days.Rows) != 2 || days.Rows[0].Key != "2026-03-10" || days.Rows[1].Key != "2026-03-11" {
				t.Fatalf("days %v", profitLines(days.Rows))
			}
			if days.Rows[0].NetQuantity != 6 || days.Rows[1].NetQuantity != 8 || days.Totals.NetQuantity != 14 {
				t.Errorf("days hold %d and %d units, totals %d, want 6, 8 and 14", days.Rows[0].NetQuantity, days.Rows[1].NetQuantity, days.Totals.NetQuantity)
			}
			if !days.Rows[0].Start.Equal(p.From) || days.Rows[0].Start.Location() != loc {
				t.Errorf("first day starts %v, want %v", days.Rows[0].Start, p.From)
			}
			// The week and the month start before the period but hold only
			// its days: 10 March is a Tuesday.
			week := mustProfit(t, purchases, p, ProfitByWeek)
			if len(week.Rows) != 1 || week.Rows[0].Key != "2026-03-09" || week.Rows[0].NetQuantity != 14 || week.Rows[0].Sales != 3 {
				t.Errorf("week %v", profitLines(week.Rows))
			}
			month := mustProfit(t, purchases, p, ProfitByMonth)
			if len(month.Rows) != 1 || month.Rows[0].Label != "2026-03" || month.Rows[0].NetQuantity != 14 {
				t.Errorf("month %v", profitLines(month.Rows))
			}
		})
	}
}

func TestProfitListsEveryWeekAndMonthTheRangeTouchesWithMondayWeeks(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	// 2026-03-29 is a Sunday, and in Beirut the clocks skip midnight.
	loc, err := time.LoadLocation("Asia/Beirut")
	if err != nil {
		t.Fatal(err)
	}
	soldAt(t, d, time.Date(2026, time.March, 29, 12, 0, 0, 0, loc).UnixMilli(), soldLine{itemID: 1, quantity: 1, cost: 100})
	soldAt(t, d, time.Date(2026, time.April, 6, 12, 0, 0, 0, loc).UnixMilli(), soldLine{itemID: 1, quantity: 2, cost: 200})
	p := ReportPeriod{Location: loc, From: time.Date(2026, time.March, 28, 0, 0, 0, 0, loc), To: time.Date(2026, time.April, 8, 0, 0, 0, 0, loc)}

	weeks := mustProfit(t, purchases, p, ProfitByWeek)
	var keys, units []string
	for _, r := range weeks.Rows {
		keys = append(keys, r.Key)
		units = append(units, fmt.Sprint(r.NetQuantity))
	}
	// Weeks of 23 March, 30 March and 6 April, the middle one empty.
	equalLines(t, "weeks", keys, []string{"2026-03-23", "2026-03-30", "2026-04-06"})
	equalLines(t, "week units", units, []string{"1", "0", "2"})
	months := mustProfit(t, purchases, p, ProfitByMonth)
	if len(months.Rows) != 2 || months.Rows[0].NetQuantity != 1 || months.Rows[1].NetQuantity != 2 {
		t.Errorf("months %v", profitLines(months.Rows))
	}
	days := mustProfit(t, purchases, p, ProfitByDay)
	if len(days.Rows) != 11 {
		t.Errorf("%d days, want 11", len(days.Rows))
	}
	for i, day := range days.Rows {
		want := time.Date(2026, time.March, 28+i, 0, 0, 0, 0, time.UTC)
		if day.Key != want.Format("2006-01-02") {
			t.Errorf("day %d is %s, want %s", i, day.Key, want.Format("2006-01-02"))
		}
	}
}

func TestProfitOfAnEmptyShopIsZeroWithNoItemRowsAndEveryPeriodListed(t *testing.T) {
	t.Parallel()
	purchases := NewPurchases(openDB(t))
	p := profitWindow()
	for _, g := range []ProfitGroup{ProfitByItem, ProfitByCategory} {
		got := mustProfit(t, purchases, p, g)
		if got.Rows == nil || len(got.Rows) != 0 || got.Totals != (ProfitFigures{}) {
			t.Errorf("by %s: %+v, want no rows and zero totals", g, got)
		}
	}
	days := mustProfit(t, purchases, p, ProfitByDay)
	if len(days.Rows) != 7 || len(tradedProfitRows(days.Rows)) != 0 || days.Totals != (ProfitFigures{}) {
		t.Errorf("days %v, totals %+v", profitLines(days.Rows), days.Totals)
	}
	if got := mustProfit(t, purchases, p, ProfitByMonth); len(got.Rows) < 1 || len(got.Rows) > 2 {
		t.Errorf("%d months over 7 days, want 1 or 2", len(got.Rows))
	}
}

func TestProfitMarginIsInTenthsOfAPercentRoundedHalfUpAndAbsentWithoutSales(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		netSales, cost int64
		want           *int64
	}{
		{4800, 3000, ptr(int64(375))},
		{1200, 800, ptr(int64(333))},
		{600, 400, ptr(int64(333))},
		{2000, 1999, ptr(int64(1))},  // exactly half a tenth rounds up
		{800, 799, ptr(int64(1))},    // 1.25 tenths
		{1600, 1600, ptr(int64(0))},  // nothing earned
		{2000, 2001, ptr(int64(0))},  // minus half a tenth rounds up to 0
		{1600, 1601, ptr(int64(-1))}, // minus 0.625 tenths
		{16, 17, ptr(int64(-62))},    // minus 62.5 tenths rounds up
		{-1500, -34, nil},            // a day of refunds: no margin
		{0, 0, nil},
		{0, 100, nil}, // a day of refunds that net to nothing
	} {
		f := ProfitFigures{NetSales: c.netSales, CostOfSold: c.cost}
		f.finish()
		if (f.Margin == nil) != (c.want == nil) || f.Margin != nil && *f.Margin != *c.want {
			t.Errorf("margin of %d sales at %d cost = %v, want %v", c.netSales, c.cost, deref(f.Margin), deref(c.want))
		}
	}
}

func TestProfitRefusesAnUnknownGroupingAndAPeriodWithNoDay(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "year", "Day", "items", "each"} {
		if _, err := ParseProfitGroup(s); err == nil {
			t.Errorf("ParseProfitGroup(%q) = nil, want an error", s)
		}
	}
	for _, g := range []ProfitGroup{ProfitByDay, ProfitByWeek, ProfitByMonth, ProfitByItem, ProfitByCategory} {
		if got, err := ParseProfitGroup(string(g)); err != nil || got != g {
			t.Errorf("ParseProfitGroup(%q) = %q, %v", g, got, err)
		}
	}
	s := NewPurchases(openDB(t))
	p := profitWindow()
	for name, q := range map[string]ProfitQuery{
		"no zone":      {Period: ReportPeriod{From: p.From, To: p.To}, Group: ProfitByDay},
		"no day":       {Period: ReportPeriod{Location: time.UTC, From: p.From, To: p.From}, Group: ProfitByDay},
		"backwards":    {Period: ReportPeriod{Location: time.UTC, From: p.To, To: p.From}, Group: ProfitByDay},
		"bad grouping": {Period: p, Group: "year"},
	} {
		if _, err := s.ProfitReport(t.Context(), q); err == nil {
			t.Errorf("%s: ProfitReport = nil, want an error", name)
		}
	}
}

func TestProfitCountsASaleDatedAfterNowWhenTheRangeHoldsIt(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	soldAt(t, d, utc(time.June, 2, 9).UnixMilli(), soldLine{itemID: 1, quantity: 1, cost: 100})
	future := time.Now().AddDate(1, 0, 0)
	soldAt(t, d, future.UnixMilli(), soldLine{itemID: 1, quantity: 2, cost: 200})
	soon := ReportPeriod{Location: time.UTC, From: utc(time.June, 1, 0), To: utc(time.June, 4, 0)}
	if got := mustProfit(t, purchases, soon, ProfitByItem); got.Totals.NetQuantity != 1 {
		t.Errorf("a range before the future sale holds %d units, want 1", got.Totals.NetQuantity)
	}
	all := ReportPeriod{Location: time.UTC, From: utc(time.January, 1, 0), To: future.AddDate(0, 0, 2)}
	got := mustProfit(t, purchases, all, ProfitByItem)
	wantFigures(t, "everything", got.Totals, 3, 4500, 300, 4200, ptr(int64(933)))
	wantRowsAddUp(t, purchases, all, []int64{1, 2, 3}, "with a future sale")
}

func TestProfitByItemAddsUpToTheItemsOwnTotals(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	exec(t, d, "UPDATE items SET category = 'Drinks', version = version + 1 WHERE id IN (1, 2)")
	day := func(n int) int64 { return utc(time.June, n, 10).UnixMilli() }
	boughtAt(t, d, day(1), 1, 50, 300)
	boughtAt(t, d, day(1), 2, 50, 200)
	boughtAt(t, d, day(1), 3, 50, 700)
	first := soldAt(t, d, day(2), soldLine{itemID: 1, quantity: 7, cost: 2100}, soldLine{itemID: 3, quantity: 3, cost: 2100})
	second := soldAt(t, d, day(9), soldLine{itemID: 2, quantity: 5, cost: 1000}, soldLine{itemID: 1, quantity: 3, cost: 900})
	soldAt(t, d, day(20), soldLine{itemID: 3, quantity: 1, cost: 700})
	refundedAt(t, d, day(3), first, 1, 2)
	refundedAt(t, d, day(10), second, 1, 3)
	refundedAt(t, d, day(12), first, 1, 1)
	// A future sale, and a voided one.
	soldAt(t, d, time.Now().AddDate(0, 1, 0).UnixMilli(), soldLine{itemID: 2, quantity: 2, cost: 400})
	voidedAt := day(5)
	gone := soldAt(t, d, voidedAt, soldLine{itemID: 1, quantity: 4, cost: 1200})
	exec(t, d, "UPDATE sales SET voided_at = ?, version = version + 1 WHERE id = ?", voidedAt, gone)
	exec(t, d, "UPDATE sale_lines SET removed_at = ?, cause = 'void', version = version + 1 WHERE sale_id = ?", voidedAt, gone)

	all := ReportPeriod{Location: time.UTC, From: utc(time.January, 1, 0), To: time.Now().AddDate(0, 2, 0)}
	wantRowsAddUp(t, purchases, all, []int64{1, 2, 3}, "a shop with refunds, a future sale and a voided one")
	// The grouping by item also holds every item's own total.
	byItem := mustProfit(t, purchases, all, ProfitByItem)
	for _, id := range []int64{1, 2, 3} {
		if got, want := itemRow(t, byItem.Rows, id).GrossProfit, mustTotals(t, purchases, id).GrossProfit; got != want {
			t.Errorf("item %d: row profit %d, own totals %d", id, got, want)
		}
	}
}

func TestProfitAgreesWithTotalsAfterRandomChanges(t *testing.T) {
	t.Parallel()
	seed, steps := *randomSeed, *randomSteps
	s := newRandomShop(t, seed)
	exec(t, s.d, "UPDATE items SET category = 'Drinks', version = version + 1 WHERE id IN (1, 2)")
	p := profitWindow()
	actions := s.actions()
	for step := 1; step <= steps; step++ {
		action, c := s.choose(actions)
		if err := c.run(); err != nil && !isRefusal(err, c.isStale) {
			t.Fatalf("seed %d, step %d, %s: %v", seed, step, action.name, err)
		}
		wantRowsAddUp(t, s.purchases, p, []int64{1, 2, 3}, fmt.Sprintf("seed %d, step %d, %s", seed, step, action.name))

		var want int
		if err := s.d.QueryRowContext(t.Context(), "SELECT count(*) FROM sales WHERE voided_at IS NULL").Scan(&want); err != nil {
			t.Fatal(err)
		}
		if got := mustProfit(t, s.purchases, p, ProfitByItem).Totals.Sales; got != want {
			t.Fatalf("seed %d, step %d, %s: %d sales, want %d", seed, step, action.name, got, want)
		}
	}
}

func TestProfitCategoryFilterKeepsOnlyThatCategoryInEveryGroupingAndTheTotals(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	exec(t, d, "UPDATE items SET category = 'Drinks', version = version + 1 WHERE id IN (1, 2)")
	exec(t, d, "UPDATE items SET category = 'drinks', version = version + 1 WHERE id = 3")
	day := func(n int) int64 { return utc(time.June, n, 10).UnixMilli() }
	first := soldAt(t, d, day(2), soldLine{itemID: 1, quantity: 4, cost: 400}, soldLine{itemID: 3, quantity: 2, cost: 200}, soldLine{itemID: 2, quantity: 1, cost: 100})
	soldAt(t, d, day(9), soldLine{itemID: 2, quantity: 3, cost: 300}, soldLine{itemID: 3, quantity: 5, cost: 500})
	refundedAt(t, d, day(3), first, 1, 1)
	refundedAt(t, d, day(10), first, 2, 1)
	all := ReportPeriod{Location: time.UTC, From: utc(time.June, 1, 0), To: utc(time.June, 30, 0)}

	filtered := func(g ProfitGroup, category string) ProfitReport {
		t.Helper()
		got, err := purchases.ProfitReport(t.Context(), ProfitQuery{Period: all, Group: g, Category: category})
		if err != nil {
			t.Fatalf("ProfitReport(%s, %q) = %v", g, category, err)
		}
		return got
	}

	byItem := filtered(ProfitByItem, "Drinks")
	if len(byItem.Rows) != 2 || byItem.Rows[0].ItemID == 3 || byItem.Rows[1].ItemID == 3 {
		t.Errorf("by item rows = %v, want items 1 and 2 only", profitLines(byItem.Rows))
	}
	byDay := filtered(ProfitByDay, "Drinks")
	if got := len(tradedProfitRows(byDay.Rows)); got != 3 {
		t.Errorf("%d days trade in Drinks, want 3 (two sale days, one refund day)", got)
	}
	if byDay.Totals.Sales != 2 {
		t.Errorf("Drinks totals count %d sales, want 2", byDay.Totals.Sales)
	}
	// The totals of the category equal the sum of its items, in every grouping.
	var want ProfitFigures
	for _, id := range []int64{1, 2} {
		row := itemRow(t, filtered(ProfitByItem, "").Rows, id)
		want.NetQuantity += row.NetQuantity
		want.NetSales += row.NetSales
		want.CostOfSold += row.CostOfSold
		want.GrossProfit += row.GrossProfit
	}
	for _, g := range []ProfitGroup{ProfitByItem, ProfitByCategory, ProfitByDay, ProfitByWeek, ProfitByMonth} {
		got := filtered(g, "Drinks")
		quantity, netSales, cost, profit := sumOfRows(got.Rows)
		if got.Totals.NetQuantity != want.NetQuantity || got.Totals.NetSales != want.NetSales || got.Totals.CostOfSold != want.CostOfSold || got.Totals.GrossProfit != want.GrossProfit {
			t.Errorf("by %s: Drinks totals = %+v, want the items' sum %+v", g, got.Totals, want)
		}
		if quantity != want.NetQuantity || netSales != want.NetSales || cost != want.CostOfSold || profit != want.GrossProfit {
			t.Errorf("by %s: Drinks rows add up to %d, %d, %d, %d, want %+v", g, quantity, netSales, cost, profit, want)
		}
	}
	if rows := filtered(ProfitByCategory, "Drinks").Rows; len(rows) != 1 || rows[0].Label != "Drinks" {
		t.Errorf("by category with a filter = %v, want only Drinks", profitLines(rows))
	}
	// The match is exact: capitals and spaces count, an empty filter is none, and nothing
	// matches the items with no category.
	if got := filtered(ProfitByItem, "drinks").Rows; len(got) != 1 || got[0].ItemID != 3 {
		t.Errorf("drinks matched %v, want item 3 only", profitLines(got))
	}
	if got := filtered(ProfitByItem, "").Rows; len(got) != 3 {
		t.Errorf("an empty category left %d rows, want all 3", len(got))
	}
	if got := filtered(ProfitByItem, "  ").Rows; len(got) != 0 {
		t.Errorf("a category of spaces matched %v, want none as it is read exactly", profitLines(got))
	}
	if got := filtered(ProfitByItem, "Nothing"); len(got.Rows) != 0 || got.Totals.Sales != 0 || got.Totals.NetSales != 0 {
		t.Errorf("an unknown category gave %v and totals %+v, want none", profitLines(got.Rows), got.Totals)
	}
}

func TestProfitByCategoryLabelsItemsWithNoneApartFromACategoryNamedNoCategory(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	exec(t, d, "UPDATE items SET category = 'No category', version = version + 1 WHERE id = 1")
	soldAt(t, d, time.Now().UnixMilli(),
		soldLine{itemID: 1, quantity: 1, cost: 100}, soldLine{itemID: 2, quantity: 1, cost: 100},
		soldLine{itemID: 3, quantity: 1, cost: 100})

	got := mustProfit(t, purchases, profitWindow(), ProfitByCategory)
	labels := map[string]int{}
	for _, r := range got.Rows {
		labels[r.Label] += r.Sales
	}
	if len(got.Rows) != 2 || labels["No category"] != 1 || labels["“No category”"] != 1 {
		t.Errorf("rows = %v, want two with distinct labels", profitLines(got.Rows))
	}
	if got.Totals.Sales != 1 || got.Totals.NetQuantity != 3 {
		t.Errorf("totals = %+v, want the whole sale", got.Totals)
	}
}
