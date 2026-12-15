package ledger

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // so that the zones are found on every machine

	"github.com/AhmdSkr/invend/internal/db"
)

// aroundNow is the days from yesterday to the day after tomorrow in UTC,
// which hold every document a test makes now.
func aroundNow() ReportPeriod {
	y, m, d := time.Now().UTC().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return ReportPeriod{Location: time.UTC, From: today.AddDate(0, 0, -1), To: today.AddDate(0, 0, 3)}
}

func mustSalesAndPurchases(t *testing.T, s *Purchases, q SalesAndPurchasesQuery) SalesAndPurchasesReport {
	t.Helper()
	got, err := s.SalesAndPurchases(t.Context(), q)
	if err != nil {
		t.Fatalf("SalesAndPurchases(%+v) = %v", q, err)
	}
	return got
}

func mustStockMovement(t *testing.T, s *Purchases, q StockMovementQuery) StockMovementReport {
	t.Helper()
	got, err := s.StockMovement(t.Context(), q)
	if err != nil {
		t.Fatalf("StockMovement(%+v) = %v", q, err)
	}
	return got
}

func mustStockValue(t *testing.T, s *Purchases, q StockValueQuery) StockValueReport {
	t.Helper()
	got, err := s.StockValue(t.Context(), q)
	if err != nil {
		t.Fatalf("StockValue(%+v) = %v", q, err)
	}
	return got
}

func mustLosses(t *testing.T, s *Purchases, q LossesQuery) LossesReport {
	t.Helper()
	got, err := s.Losses(t.Context(), q)
	if err != nil {
		t.Fatalf("Losses(%+v) = %v", q, err)
	}
	return got
}

// salesText is a row's label and figures: units sold, net sales, units
// bought and net purchases.
func salesText(r SalesAndPurchasesRow) string {
	label := r.Name
	if !r.Day.IsZero() {
		label = r.Day.Format("2006-01-02")
	}
	return fmt.Sprintf("%s %d %d %d %d", label, r.UnitsSold, r.NetSales, r.UnitsBought, r.NetPurchases)
}

func salesTexts(rows []SalesAndPurchasesRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, salesText(r))
	}
	return out
}

func movementText(r StockMovementRow) string {
	return fmt.Sprintf("%s %d %d %d %d %d", r.Name, r.Opening, r.Bought, r.Sold, r.Other, r.Closing)
}

func movementTexts(rows []StockMovementRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, movementText(r))
	}
	return out
}

func lossesText(r LossesRow) string {
	label := r.Name
	if !r.Day.IsZero() {
		label = r.Day.Format("2006-01-02")
	}
	return fmt.Sprintf("%s %d %d %d %d %d", label, r.UnitsWasted, r.CostWasted, r.StocktakeUnits, r.StocktakeCost, r.StockLost)
}

func lossesTexts(rows []LossesRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, lossesText(r))
	}
	return out
}

func valueTexts(rows []StockValueRow) []string {
	out := []string{}
	for _, r := range rows {
		last := "none"
		if r.LastMovement != nil {
			last = r.LastMovement.Format("2006-01-02")
		}
		out = append(out, fmt.Sprintf("%s %d %d %s", r.Name, r.Quantity, r.Value, last))
	}
	return out
}

// repColaShop is the worked example on item A, the cola: 10 bought at 5.00, 6
// sold at 8.00, 1 refunded, 1 wasted and a stocktake counting 2 of the 4 on
// hand. It returns the sale and the waste.
func repColaShop(t *testing.T, d *db.DB, p *Purchases) (Sale, Waste) {
	t.Helper()
	mustBuy(t, p, buy(1, 10, "5.00"))
	sale := mustSell(t, NewSales(d), sell(1, 6, "8.00"))
	mustRefund(t, NewRefunds(d), sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	waste, _, err := NewWastes(d).Create(t.Context(), actor, "", NewWaste{Note: "broken", Lines: []NewWasteLine{{ItemID: 1, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = NewStocktakes(d).Create(t.Context(), actor, "", NewStocktake{Note: "count", Lines: []NewStocktakeLine{{ItemID: 1, Expected: 4, Counted: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	return sale, waste
}

func TestReportsAddUpTheColaExampleByHand(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	repColaShop(t, d, p)
	period := aroundNow()

	byItem := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem})
	equalLines(t, "sales and purchases by item", salesTexts(byItem.Rows), []string{"Item A 5 4000 10 5000"})
	if got, want := salesText(byItem.Totals), " 5 4000 10 5000"; got != want {
		t.Errorf("totals %q, want %q", got, want)
	}
	byDay := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownDay})
	if len(byDay.Rows) != 4 {
		t.Fatalf("%d days, want 4", len(byDay.Rows))
	}
	if got, want := salesText(byDay.Totals), " 5 4000 10 5000"; got != want {
		t.Errorf("day totals %q, want %q", got, want)
	}

	moved := mustStockMovement(t, p, StockMovementQuery{ReportPeriod: period})
	equalLines(t, "movement", movementTexts(moved.Rows), []string{"Item A 0 10 -5 -3 2"})
	if got, want := movementText(moved.Totals), " 0 10 -5 -3 2"; got != want {
		t.Errorf("movement totals %q, want %q", got, want)
	}

	today := time.Now().UTC().Format("2006-01-02")
	value := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownItem})
	equalLines(t, "stock value", valueTexts(value.Rows), []string{"Item A 2 1000 " + today})
	if value.Totals.Quantity != 2 || value.Totals.Value != 1000 {
		t.Errorf("stock value totals %+v, want 2 and 1000", value.Totals)
	}
	byCategory := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownCategory})
	equalLines(t, "stock value by category", valueTexts(byCategory.Rows), []string{"No category 2 1000 " + today})

	lost := mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownItem})
	equalLines(t, "losses by item", lossesTexts(lost.Rows), []string{"Item A 1 500 -2 -1000 1500"})
	if got, want := lossesText(lost.Totals), " 1 500 -2 -1000 1500"; got != want {
		t.Errorf("losses totals %q, want %q", got, want)
	}
	lostByDay := mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownDay})
	if len(lostByDay.Rows) != 4 || lostByDay.Totals.StockLost != 1500 {
		t.Errorf("%d days losing %d, want 4 losing 1500", len(lostByDay.Rows), lostByDay.Totals.StockLost)
	}
}

func TestReportsLeaveOutAVoidedDocumentUntilItIsRestored(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	sale, waste := repColaShop(t, d, p)
	period := aroundNow()
	sales, wastes := NewSales(d), NewWastes(d)

	voided, err := sales.Void(t.Context(), actor, sale.ID, repGetSale(t, sales, sale.ID).Version)
	if err != nil {
		t.Fatal(err)
	}
	// 10 bought, 1 wasted and 4 lost to the count, which expected 4.
	got := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem})
	equalLines(t, "voided sale", salesTexts(got.Rows), []string{"Item A 0 0 10 5000"})

	wasteVoided, err := wastes.Void(t.Context(), actor, waste.ID, waste.Version)
	if err != nil {
		t.Fatal(err)
	}
	lost := mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownItem})
	equalLines(t, "voided waste", lossesTexts(lost.Rows), []string{"Item A 0 0 -2 -1000 1000"})

	if _, err := wastes.Restore(t.Context(), actor, waste.ID, wasteVoided.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := sales.Restore(t.Context(), actor, sale.ID, voided.Version); err != nil {
		t.Fatal(err)
	}
	got = mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem})
	equalLines(t, "restored sale", salesTexts(got.Rows), []string{"Item A 5 4000 10 5000"})
	lost = mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownItem})
	equalLines(t, "restored waste", lossesTexts(lost.Rows), []string{"Item A 1 500 -2 -1000 1500"})
}

func repGetSale(t *testing.T, s *Sales, id int64) Sale {
	t.Helper()
	got, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSalesAndPurchasesTakeAReturnAtTheCostOfThePurchaseLine(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	first := mustBuy(t, p, buy(1, 10, "5.00"))
	mustBuy(t, p, buy(1, 4, "7.00"), buy(2, 2, "3.00"))
	mustReturn(t, NewPurchaseReturns(d), first, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 3})

	got := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: aroundNow(), Group: BreakdownItem})
	// Item A: 14 bought for 5000 + 2800, 3 returned at 5.00.
	equalLines(t, "net purchases", salesTexts(got.Rows), []string{"Item A 0 0 11 6300", "Item B 0 0 2 600"})
	moved := mustStockMovement(t, p, StockMovementQuery{ReportPeriod: aroundNow()})
	equalLines(t, "movement", movementTexts(moved.Rows), []string{"Item A 0 11 0 0 11", "Item B 0 2 0 0 2"})
}

func TestReportsCountArchivedItemsAndSortNamesIgnoringCase(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	exec(t, d, "UPDATE items SET name = 'banana', category = 'fruit', version = version + 1 WHERE id = 1")
	exec(t, d, "UPDATE items SET name = 'Apple', category = 'fruit', version = version + 1 WHERE id = 2")
	exec(t, d, "UPDATE items SET name = 'cherry', version = version + 1 WHERE id = 3")
	mustBuy(t, p, buy(1, 1, "1.00"), buy(2, 2, "2.00"), buy(3, 3, "3.00"))
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 2")
	period := aroundNow()

	got := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem})
	equalLines(t, "all", salesTexts(got.Rows), []string{"Apple 0 0 2 400", "banana 0 0 1 100", "cherry 0 0 3 900"})
	got = mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem, Category: "fruit"})
	equalLines(t, "fruit", salesTexts(got.Rows), []string{"Apple 0 0 2 400", "banana 0 0 1 100"})
	if got.Totals.NetPurchases != 500 {
		t.Errorf("fruit totals %d, want 500", got.Totals.NetPurchases)
	}
	got = mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem, Category: " fruit "})
	equalLines(t, "fruit with spaces", salesTexts(got.Rows), nil)

	value := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownItem})
	if len(value.Rows) != 3 || value.Rows[0].Name != "Apple" {
		t.Errorf("stock value rows %v, want 3 starting with the archived Apple", valueTexts(value.Rows))
	}
	value = mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownItem, Category: "fruit"})
	if len(value.Rows) != 2 || value.Totals.Value != 500 {
		t.Errorf("fruit stock %v totalling %d, want 2 items totalling 500", valueTexts(value.Rows), value.Totals.Value)
	}
	byCategory := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownCategory})
	if len(byCategory.Rows) != 2 {
		t.Fatalf("categories %v, want fruit and No category", valueTexts(byCategory.Rows))
	}
	names := []string{byCategory.Rows[0].Name, byCategory.Rows[1].Name}
	slices.Sort(names)
	equalLines(t, "category names", names, []string{"No category", "fruit"})
}

func TestStockMovementFiltersBySearchWithWildcardsAsText(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	exec(t, d, "UPDATE items SET name = '100% Juice', version = version + 1 WHERE id = 1")
	exec(t, d, "UPDATE items SET name = 'Plain', sku = 'a_b', version = version + 1 WHERE id = 2")
	mustBuy(t, p, buy(1, 1, "1.00"), buy(2, 1, "1.00"), buy(3, 1, "1.00"))
	period := aroundNow()
	names := func(search string) []string {
		var out []string
		for _, r := range mustStockMovement(t, p, StockMovementQuery{ReportPeriod: period, Search: search}).Rows {
			out = append(out, r.Name)
		}
		return out
	}
	equalLines(t, "percent", names("0% j"), []string{"100% Juice"})
	equalLines(t, "underscore", names("A_B"), []string{"Plain"})
	equalLines(t, "every item", names("item"), []string{"Item C"})
	equalLines(t, "no wildcard", names("%"), []string{"100% Juice"})
	equalLines(t, "a backslash", names(`\`), nil)
	if _, err := p.StockMovement(t.Context(), StockMovementQuery{ReportPeriod: period, Search: strings.Repeat("x", 201)}); err == nil {
		t.Error("a search of 201 characters was not refused")
	}
}

// repDocAt stores a document made at at, and returns its ID.
func repDocAt(t *testing.T, d *db.DB, table string, at time.Time) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO "+table+" (version, created_at, updated_at) VALUES (1, ?1, ?1) RETURNING id", at.UnixMilli()).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func repPurchaseAt(t *testing.T, d *db.DB, at time.Time, itemID, quantity, unitCost int64) {
	t.Helper()
	exec(t, d, insertPurchaseLineSQL, repDocAt(t, d, "purchases", at), 1, itemID, quantity, unitCost, at.UnixMilli())
}

func repSaleAt(t *testing.T, d *db.DB, at time.Time, itemID, quantity int64) {
	t.Helper()
	soldAt(t, d, at.UnixMilli(), soldLine{itemID: itemID, quantity: quantity, cost: 100 * quantity})
}

func repWasteAt(t *testing.T, d *db.DB, at time.Time, itemID, quantity int64) {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO wastes (note, version, created_at, updated_at) VALUES ('broken', 1, ?1, ?1) RETURNING id", at.UnixMilli()).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, insertWasteLineSQL, id, 1, itemID, quantity, 100*quantity, at.UnixMilli())
}

func TestReportsPutDocumentsOnTheDayOfTheTimeZoneAndKeepTheEndOut(t *testing.T) {
	t.Parallel()
	for _, zone := range []string{"Asia/Beirut", "Pacific/Auckland", "UTC"} {
		t.Run(zone, func(t *testing.T) {
			t.Parallel()
			loc, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatal(err)
			}
			d, p := openShop(t)
			from := time.Date(2026, time.January, 10, 0, 0, 0, 0, loc)
			day := func(n int) time.Time { return from.AddDate(0, 0, n) }
			repPurchaseAt(t, d, day(-9), 1, 1000, 50)
			// A sale and a waste of the units given, a minute before the
			// period, at its start, a minute before its repErr day, at that
			// day, a minute before its end, and at its end.
			ats := []time.Time{day(0).Add(-time.Minute), day(0), day(1).Add(-time.Minute), day(1), day(2).Add(-time.Minute), day(2)}
			for i, units := range []int64{1, 2, 4, 8, 16, 32} {
				repSaleAt(t, d, ats[i], 1, units)
				repWasteAt(t, d, ats[i], 1, units)
			}
			// The last two are on the repErr day and past the period.
			q := ReportPeriod{Location: loc, From: from, To: day(2)}

			byDay := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: q, Group: BreakdownDay})
			lostByDay := mustLosses(t, p, LossesQuery{ReportPeriod: q, Group: BreakdownDay})
			if len(byDay.Rows) != 2 || len(lostByDay.Rows) != 2 {
				t.Fatalf("%d and %d days, want 2", len(byDay.Rows), len(lostByDay.Rows))
			}
			// The documents before the repErr day's midnight, 2 and 4, are on
			// the first day, and those from it to the end, 8 and 16, on the
			// repErr.
			got := []int64{byDay.Rows[0].UnitsSold, byDay.Rows[1].UnitsSold, lostByDay.Rows[0].CostWasted, lostByDay.Rows[1].CostWasted}
			if want := []int64{6, 24, 600, 2400}; !slices.Equal(got, want) {
				t.Errorf("units sold and cost wasted by day %v, want %v", got, want)
			}
			for i, r := range byDay.Rows {
				if !r.Day.Equal(day(i)) {
					t.Errorf("day %d starts at %v, want %v", i, r.Day, day(i))
				}
			}
			moved := mustStockMovement(t, p, StockMovementQuery{ReportPeriod: q})
			// 998 were left before the period, the 32 at its end are not in it.
			equalLines(t, "movement", movementTexts(moved.Rows), []string{"Item A 998 0 -30 -30 938"})
		})
	}
}

func TestReportsOfAnEmptyShopHaveNoRowsAndZeroTotals(t *testing.T) {
	t.Parallel()
	_, p := openShop(t)
	period := aroundNow()
	var zero SalesAndPurchasesRow

	byItem := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem})
	if byItem.Rows == nil || len(byItem.Rows) != 0 || byItem.Totals != zero {
		t.Errorf("sales by item %+v, want no rows and zero totals", byItem)
	}
	byDay := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownDay})
	if len(byDay.Rows) != 4 || byDay.Totals != zero {
		t.Errorf("sales by day: %d rows with totals %+v, want 4 and zero", len(byDay.Rows), byDay.Totals)
	}
	moved := mustStockMovement(t, p, StockMovementQuery{ReportPeriod: period})
	if moved.Rows == nil || len(moved.Rows) != 0 || moved.Totals != (StockMovementRow{}) {
		t.Errorf("movement %+v, want none", moved)
	}
	for _, group := range []Breakdown{BreakdownItem, BreakdownCategory} {
		value := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: group})
		if value.Rows == nil || len(value.Rows) != 0 || value.Totals != (StockValueRow{}) {
			t.Errorf("stock value by %s %+v, want none", group, value)
		}
	}
	lostByItem := mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownItem})
	if lostByItem.Rows == nil || len(lostByItem.Rows) != 0 || lostByItem.Totals != (LossesRow{}) {
		t.Errorf("losses by item %+v, want none", lostByItem)
	}
	lostByDay := mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownDay})
	if len(lostByDay.Rows) != 4 || lostByDay.Totals != (LossesRow{}) {
		t.Errorf("losses by day: %d rows with totals %+v, want 4 and zero", len(lostByDay.Rows), lostByDay.Totals)
	}
}

func TestReportsRefuseNoTimeZoneAnEmptyPeriodAndAWrongBreakdown(t *testing.T) {
	t.Parallel()
	_, p := openShop(t)
	good := aroundNow()
	noZone := ReportPeriod{From: good.From, To: good.To}
	empty := ReportPeriod{Location: time.UTC, From: good.To, To: good.From}
	for name, err := range map[string]error{
		"sales without a zone":  repErr(p.SalesAndPurchases(t.Context(), SalesAndPurchasesQuery{ReportPeriod: noZone, Group: BreakdownDay})),
		"sales over no time":    repErr(p.SalesAndPurchases(t.Context(), SalesAndPurchasesQuery{ReportPeriod: empty, Group: BreakdownDay})),
		"sales by category":     repErr(p.SalesAndPurchases(t.Context(), SalesAndPurchasesQuery{ReportPeriod: good, Group: BreakdownCategory})),
		"movement without zone": repErr(p.StockMovement(t.Context(), StockMovementQuery{ReportPeriod: noZone})),
		"value by day":          repErr(p.StockValue(t.Context(), StockValueQuery{Location: time.UTC, Group: BreakdownDay})),
		"value without a zone":  repErr(p.StockValue(t.Context(), StockValueQuery{Group: BreakdownItem})),
		"losses over no time":   repErr(p.Losses(t.Context(), LossesQuery{ReportPeriod: empty, Group: BreakdownItem})),
		"losses by category":    repErr(p.Losses(t.Context(), LossesQuery{ReportPeriod: good, Group: BreakdownCategory})),
	} {
		if err == nil {
			t.Errorf("%s was not refused", name)
		}
	}
}

// repErr is the error of a call that returns a value and an error.
func repErr[T any](_ T, err error) error { return err }

func TestStockValueListsTheLongestUnmovedFirstAndGroupsItemsWithoutACategory(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	exec(t, d, "UPDATE items SET category = 'toys', version = version + 1 WHERE id IN (1, 2)")
	day := func(n int) time.Time { return time.Date(2026, time.March, n, 12, 0, 0, 0, time.UTC) }
	// A moved last on the 5th, B on the 3rd, and C has stock but no row in the
	// corrected ledger.
	repPurchaseAt(t, d, day(1), 1, 3, 100)
	repPurchaseAt(t, d, day(5), 1, 2, 100)
	repPurchaseAt(t, d, day(3), 2, 4, 100)
	exec(t, d, "INSERT INTO item_stock (item_id, quantity, value) VALUES (1, 5, 500), (2, 4, 400), (3, 7, 70)")

	got := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownItem})
	equalLines(t, "by item", valueTexts(got.Rows), []string{"Item C 7 70 none", "Item B 4 400 2026-03-03", "Item A 5 500 2026-03-05"})
	if got.Totals.Quantity != 16 || got.Totals.Value != 970 {
		t.Errorf("totals %+v, want 16 and 970", got.Totals)
	}
	got = mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownCategory})
	equalLines(t, "by category", valueTexts(got.Rows), []string{"No category 7 70 none", "toys 9 900 2026-03-05"})
}

// repRandomShop makes a shop of three items and ops random documents, any that
// the rules refuse left out, all dated now.
func repRandomShop(t *testing.T, d *db.DB, p *Purchases, seed uint64, ops int) {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, seed+1))
	sales, refunds, returns := NewSales(d), NewRefunds(d), NewPurchaseReturns(d)
	wastes, stocktakes := NewWastes(d), NewStocktakes(d)
	type sold struct {
		id    int64
		lines []int64 // units of each line still to refund
	}
	type bought struct {
		id    int64
		lines []int64
	}
	var saleList []sold
	var purchaseList []bought
	var voided []func() error
	item := func() int64 { return int64(r.IntN(3) + 1) }
	onHand := func(id int64) int64 {
		var n int64
		if err := d.QueryRowContext(t.Context(), "SELECT coalesce((SELECT quantity FROM item_stock WHERE item_id = ?), 0)", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for range ops {
		switch r.IntN(10) {
		case 0, 1, 2:
			lines := []NewLine{buy(item(), int64(r.IntN(20)+1), fmt.Sprintf("%d.%02d", r.IntN(9)+1, r.IntN(100)))}
			if got, _, err := p.Create(t.Context(), actor, "", NewPurchase{Lines: lines}); err == nil {
				purchaseList = append(purchaseList, bought{got.ID, []int64{lines[0].Quantity}})
			}
		case 3, 4, 5:
			id := item()
			if have := onHand(id); have > 0 {
				units := int64(r.IntN(int(have)) + 1)
				if got, _, err := sales.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(id, units, fmt.Sprintf("%d.%02d", r.IntN(15)+1, r.IntN(100)))}}); err == nil {
					saleList = append(saleList, sold{got.ID, []int64{units}})
				}
			}
		case 6:
			if len(saleList) > 0 {
				s := saleList[r.IntN(len(saleList))]
				if s.lines[0] > 0 {
					units := int64(r.IntN(int(s.lines[0])) + 1)
					if _, _, err := refunds.Create(t.Context(), actor, "", NewRefund{SaleID: s.id, Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: units}}}); err == nil {
						s.lines[0] -= units
					}
				}
			}
		case 7:
			if len(purchaseList) > 0 {
				b := purchaseList[r.IntN(len(purchaseList))]
				if b.lines[0] > 0 {
					units := int64(r.IntN(int(b.lines[0])) + 1)
					if _, _, err := returns.Create(t.Context(), actor, "", NewPurchaseReturn{PurchaseID: b.id, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: units}}}); err == nil {
						b.lines[0] -= units
					}
				}
			}
		case 8:
			id := item()
			if have := onHand(id); have > 0 {
				_, _, _ = wastes.Create(t.Context(), actor, "", NewWaste{Note: "w", Lines: []NewWasteLine{{ItemID: id, Quantity: int64(r.IntN(int(have)) + 1)}}})
			}
		case 9:
			id := item()
			have := onHand(id)
			line := NewStocktakeLine{ItemID: id, Expected: have, Counted: int64(r.IntN(int(have) + 4))}
			if line.Counted > line.Expected {
				line.UnitCost = fmt.Sprintf("%d.%02d", r.IntN(9)+1, r.IntN(100))
			}
			_, _, _ = stocktakes.Create(t.Context(), actor, "", NewStocktake{Note: "c", Lines: []NewStocktakeLine{line}})
		}
		// Now and then a sale is voided, and a voided one restored.
		if r.IntN(8) == 0 && len(saleList) > 0 {
			id := saleList[r.IntN(len(saleList))].id
			if cur, err := sales.Get(t.Context(), id); err == nil {
				if v, err := sales.Void(t.Context(), actor, id, cur.Version); err == nil {
					voided = append(voided, func() error { _, err := sales.Restore(t.Context(), actor, id, v.Version); return err })
				}
			}
		}
		if r.IntN(5) == 0 && len(voided) > 0 {
			i := r.IntN(len(voided))
			if voided[i]() == nil {
				voided = slices.Delete(voided, i, i+1)
			}
		}
	}
}

func TestReportsAgreeWithEachOtherAndWithTheHomePageOnRandomChanges(t *testing.T) {
	t.Parallel()
	for seed := uint64(1); seed <= 4; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) {
			t.Parallel()
			d, p := openShop(t)
			now := time.Now()
			repRandomShop(t, d, p, seed, 120)

			y, m, dd := now.UTC().Date()
			today := time.Date(y, m, dd, 0, 0, 0, 0, time.UTC)
			// The 30 days of the home page, and a day more after them for
			// documents made past midnight.
			period := ReportPeriod{Location: time.UTC, From: today.AddDate(0, 0, -29), To: today.AddDate(0, 0, 2)}
			home := mustHome(t, p, HomeQuery{Location: time.UTC, Now: now})

			moved := mustStockMovement(t, p, StockMovementQuery{ReportPeriod: period})
			var held int64
			for _, r := range moved.Rows {
				if r.Opening+r.Bought+r.Sold+r.Other != r.Closing {
					t.Errorf("%s: %d + %d + %d + %d is not %d", r.Name, r.Opening, r.Bought, r.Sold, r.Other, r.Closing)
				}
				held += r.Closing
			}
			if moved.Totals.Opening+moved.Totals.Bought+moved.Totals.Sold+moved.Totals.Other != moved.Totals.Closing {
				t.Errorf("movement totals %+v do not add up", moved.Totals)
			}
			// A later window finds what this one closed on as its opening.
			later := mustStockMovement(t, p, StockMovementQuery{ReportPeriod: ReportPeriod{Location: time.UTC, From: period.To, To: period.To.AddDate(0, 0, 1)}})
			if later.Totals.Opening != moved.Totals.Closing || later.Totals.Closing != moved.Totals.Closing {
				t.Errorf("a later day opens at %d and closes at %d, want both %d", later.Totals.Opening, later.Totals.Closing, moved.Totals.Closing)
			}

			sums := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem})
			days := mustSalesAndPurchases(t, p, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownDay})
			if sums.Totals != days.Totals {
				t.Errorf("by item %+v and by day %+v differ", sums.Totals, days.Totals)
			}
			if sums.Totals.NetSales != home.Last30Days.NetSales || sums.Totals.NetPurchases != home.Last30Days.NetPurchases {
				t.Errorf("net sales %d and purchases %d, the home page has %d and %d",
					sums.Totals.NetSales, sums.Totals.NetPurchases, home.Last30Days.NetSales, home.Last30Days.NetPurchases)
			}
			if sums.Totals.UnitsBought != moved.Totals.Bought || -sums.Totals.UnitsSold != moved.Totals.Sold {
				t.Errorf("units bought %d and sold %d, movement has %d and %d", sums.Totals.UnitsBought, sums.Totals.UnitsSold, moved.Totals.Bought, moved.Totals.Sold)
			}

			lost := mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownItem})
			lostDays := mustLosses(t, p, LossesQuery{ReportPeriod: period, Group: BreakdownDay})
			if lost.Totals != lostDays.Totals || lost.Totals.StockLost != home.Last30Days.StockLost {
				t.Errorf("losses by item %+v, by day %+v, the home page has %d", lost.Totals, lostDays.Totals, home.Last30Days.StockLost)
			}
			if !slices.IsSortedFunc(lost.Rows, func(a, b LossesRow) int {
				if a.StockLost != b.StockLost {
					return int(b.StockLost - a.StockLost)
				}
				return compareNames(a.Name, a.ItemID, b.Name, b.ItemID)
			}) {
				t.Errorf("losses are not by most lost first: %v", lossesTexts(lost.Rows))
			}

			var stored, storedValue int64
			if err := d.QueryRowContext(t.Context(), "SELECT coalesce(sum(quantity), 0), coalesce(sum(value), 0) FROM item_stock").Scan(&stored, &storedValue); err != nil {
				t.Fatal(err)
			}
			value := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownItem})
			byCategory := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownCategory})
			if value.Totals.Value != storedValue || value.Totals.Quantity != stored || value.Totals.Value != home.StockValue {
				t.Errorf("stock value %+v, item_stock holds %d of %d and the home page %d", value.Totals, stored, storedValue, home.StockValue)
			}
			if byCategory.Totals != value.Totals {
				t.Errorf("by category %+v, by item %+v", byCategory.Totals, value.Totals)
			}
			if held != stored {
				t.Errorf("movement closes at %d units, item_stock holds %d", held, stored)
			}
			if moved.Totals.Closing == 0 && stored != 0 {
				t.Errorf("no closing stock but %d held", stored)
			}
		})
	}
}

func TestStockValueByCategoryKeepsNoCategoryApartFromACategoryNamedThat(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	exec(t, d, "UPDATE items SET category = 'No category', version = version + 1 WHERE id = 1")
	exec(t, d, "UPDATE items SET category = '', version = version + 1 WHERE id IN (2, 3)")
	exec(t, d, "INSERT INTO item_stock (item_id, quantity, value) VALUES (1, 5, 500), (2, 4, 400), (3, 7, 70)")

	got := mustStockValue(t, p, StockValueQuery{Location: time.UTC, Group: BreakdownCategory})
	equalLines(t, "by category", valueTexts(got.Rows), []string{"No category 11 470 none", "“No category” 5 500 none"})
	if got.Totals.Quantity != 16 || got.Totals.Value != 970 {
		t.Errorf("totals %+v, want 16 and 970", got.Totals)
	}
}
