package ledger

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

// recordedFiguresSQL reads the recorded ledger's rows of one item.
const recordedFiguresSQL = `SELECT at, kind, document_id, quantity
FROM ledger_recorded
WHERE item_id = ?1;`

func mustSeries(t *testing.T, s *Purchases, itemID int64, q SeriesQuery) Series {
	t.Helper()
	got, err := s.Series(t.Context(), itemID, q)
	if err != nil {
		t.Fatalf("Series(%d, %+v) = %v", itemID, q, err)
	}
	return got
}

func mustTotals(t *testing.T, s *Purchases, itemID int64) Totals {
	t.Helper()
	got, err := s.Totals(t.Context(), itemID)
	if err != nil {
		t.Fatalf("Totals(%d) = %v", itemID, err)
	}
	return got
}

// everyChange asks for every change of an item's whole life in view.
func everyChange(view View) SeriesQuery {
	return SeriesQuery{Range: RangeAll, Group: GroupEach, View: view, Location: time.UTC, Now: time.Now()}
}

// heldAt is each point's quantity and value.
func heldAt(points []StockPoint) []string {
	out := []string{}
	for _, p := range points {
		out = append(out, fmt.Sprintf("%d %d", p.Quantity, p.Value))
	}
	return out
}

// periodsOf is each point's time, quantity, value and changes, with a star on
// an unfinished one.
func periodsOf(points []StockPoint) []string {
	out := []string{}
	for _, p := range points {
		text := fmt.Sprintf("%s %d %d %d", p.At.Format("2006-01-02 15:04"), p.Quantity, p.Value, p.Changes)
		if p.Unfinished {
			text += " *"
		}
		out = append(out, text)
	}
	return out
}

// pricesOf is each point's time, sale price, purchase cost and average cost.
func pricesOf(points []PricePoint) []string {
	amount := func(a *int64) string {
		if a == nil {
			return "-"
		}
		return fmt.Sprint(*a)
	}
	out := []string{}
	for _, p := range points {
		out = append(out, fmt.Sprintf("%s %s %s %s", p.At.Format("2006-01-02 15:04"),
			amount(p.SalePrice), amount(p.PurchaseCost), amount(p.AverageCost)))
	}
	return out
}

func equalLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\ngot  %q\nwant %q", what, got, want)
	}
}

func TestSeriesAndTotalsFollowAnItemThroughACorrectionAndAReturn(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	sales, returns := NewSales(d), NewPurchaseReturns(d)
	// So that no two actions share a moment.
	pause := func() { time.Sleep(5 * time.Millisecond) }

	first := mustBuy(t, purchases, buy(1, 10, "5.00"))
	pause()
	mustSell(t, sales, sell(1, 2, "8.00"))
	pause()
	second := mustBuy(t, purchases, buy(1, 10, "7.00"))
	for _, view := range []View{Corrected, Recorded} {
		got := mustSeries(t, purchases, 1, everyChange(view))
		equalLines(t, "as bought, "+string(view), heldAt(got.Stock), []string{"10 5000", "8 4000", "18 11000"})
	}

	pause()
	if _, err := purchases.Edit(t.Context(), actor, first, edit(1, buy(1, 10, "6.00"))); err != nil {
		t.Fatal(err)
	}
	want := Totals{
		Bought: TotalsAmount{Units: 20, Money: 13000}, Sold: TotalsAmount{Units: 2, Money: 1600},
		CostOfGoodsSold: 1200, GrossProfit: 400,
	}
	if got := mustTotals(t, purchases, 1); got != want {
		t.Errorf("Totals = %+v, want %+v", got, want)
	}

	pause()
	_, _, err := returns.Create(t.Context(), actor, "", NewPurchaseReturn{
		PurchaseID: second, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 10}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want.Returned = TotalsAmount{Units: 10, Money: 7000}
	if got := mustTotals(t, purchases, 1); got != want {
		t.Errorf("Totals after the return = %+v, want %+v", got, want)
	}

	corrected := mustSeries(t, purchases, 1, everyChange(Corrected))
	equalLines(t, "corrected", heldAt(corrected.Stock), []string{"10 6000", "8 4800", "18 11800", "8 4800"})
	recorded := mustSeries(t, purchases, 1, everyChange(Recorded))
	equalLines(t, "recorded", heldAt(recorded.Stock), []string{"10 5000", "8 4000", "18 11000", "18 11800", "8 4800"})
	if !reflect.DeepEqual(corrected.Prices, recorded.Prices) {
		t.Errorf("prices differ between the views: %q and %q", pricesOf(corrected.Prices), pricesOf(recorded.Prices))
	}
}

func TestSeriesAndTotalsEndAtTheStoredStockAfterRandomChanges(t *testing.T) {
	t.Parallel()
	seed, steps := *randomSeed, *randomSteps
	s := newRandomShop(t, seed)
	actions := s.actions()
	for step := 1; step <= steps; step++ {
		action, c := s.choose(actions)
		if err := c.run(); err != nil && !isRefusal(err, c.isStale) {
			t.Fatalf("seed %d, step %d, %s: %v", seed, step, action.name, err)
		}
		for _, itemID := range []int64{1, 2, 3} {
			held := stockOf(t, s.d, itemID)
			for _, view := range []View{Corrected, Recorded} {
				for _, group := range []Group{GroupEach, GroupDay} {
					q := everyChange(view)
					q.Group = group
					points := mustSeries(t, s.purchases, itemID, q).Stock
					var last StockPoint
					if len(points) > 0 {
						last = points[len(points)-1]
					}
					if last.Quantity != held.Quantity || last.Value != held.Value {
						t.Fatalf("seed %d, step %d, %s: item %d, %s by %s, ends at %d worth %d, stored %d worth %d",
							seed, step, action.name, itemID, view, group, last.Quantity, last.Value, held.Quantity, held.Value)
					}
				}
			}
			got := mustTotals(t, s.purchases, itemID)
			value := got.Bought.Money - got.Returned.Money - got.CostOfGoodsSold - got.Wasted.Money + got.Stocktake.Money
			units := got.Bought.Units - got.Returned.Units - got.Sold.Units + got.Refunded.Units -
				got.Wasted.Units + got.Stocktake.Units
			if value != held.Value || units != held.Quantity {
				t.Fatalf("seed %d, step %d, %s: item %d, totals %+v come to %d worth %d, stored %d worth %d",
					seed, step, action.name, itemID, got, units, value, held.Quantity, held.Value)
			}
		}
	}
}

func TestRecordedMovementsFollowTheRecordedLedgerAfterRandomChanges(t *testing.T) {
	t.Parallel()
	seed, steps := *randomSeed, *randomSteps
	s := newRandomShop(t, seed)
	actions := s.actions()
	for step := 1; step <= steps; step++ {
		action, c := s.choose(actions)
		if err := c.run(); err != nil && !isRefusal(err, c.isStale) {
			t.Fatalf("seed %d, step %d, %s: %v", seed, step, action.name, err)
		}
	}
	for _, itemID := range []int64{1, 2, 3} {
		moves, err := recordedMoves(t.Context(), s.d, itemID)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, m := range moves {
			if m.Quantity != 0 {
				got = append(got, fmt.Sprintf("%d %s %d %d", m.At, m.Kind, m.DocumentID, m.Quantity))
			} else if m.Kind != "" || m.DocumentID != 0 {
				t.Errorf("seed %d, item %d: a change of value alone names %s %d", seed, itemID, m.Kind, m.DocumentID)
			}
		}
		want := recordedMovesOfView(t, s.d, itemID)
		if len(want) == 0 {
			t.Errorf("seed %d, item %d has no recorded rows", seed, itemID)
		}
		// Movements of one moment are in no particular order.
		slices.Sort(got)
		slices.Sort(want)
		equalLines(t, fmt.Sprintf("seed %d, item %d", seed, itemID), got, want)
	}
}

// recordedMovesOfView is the date, document and quantity of each of the item's rows
// of the recorded ledger.
func recordedMovesOfView(t *testing.T, d *db.DB, itemID int64) []string {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), recordedFiguresSQL, itemID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var at, documentID, quantity int64
		var kind string
		if err := rows.Scan(&at, &kind, &documentID, &quantity); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d %s %d %d", at, kind, documentID, quantity))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSeriesAndTotalsTogetherMatchEachAlone(t *testing.T) {
	t.Parallel()
	purchases := NewPurchases(checkedShop(t))
	for _, view := range []View{Corrected, Recorded} {
		q := everyChange(view)
		series, totals, err := purchases.SeriesAndTotals(t.Context(), 1, q)
		if err != nil {
			t.Fatal(err)
		}
		if want := mustSeries(t, purchases, 1, q); !reflect.DeepEqual(series, want) {
			t.Errorf("%s: series = %+v, want %+v", view, series, want)
		}
		if want := mustTotals(t, purchases, 1); totals != want {
			t.Errorf("%s: totals = %+v, want %+v", view, totals, want)
		}
	}
	q := everyChange(Corrected)
	q.Range = ""
	if _, _, err := purchases.SeriesAndTotals(t.Context(), 1, q); !errors.Is(err, ErrBadRange) {
		t.Errorf("SeriesAndTotals(%+v) = %v, want %v", q, err, ErrBadRange)
	}
}

func TestTotalsCountEveryKindOfDocument(t *testing.T) {
	t.Parallel()
	d := checkedShop(t)
	want := Totals{
		Bought:          TotalsAmount{Units: 10, Money: 10000},
		Returned:        TotalsAmount{Units: 2, Money: 2000},
		Sold:            TotalsAmount{Units: 7, Money: 10500},
		Refunded:        TotalsAmount{Units: 1, Money: 1500},
		CostOfGoodsSold: 5700,
		Wasted:          TotalsAmount{Units: 1, Money: 1000},
		Stocktake:       TotalsAmount{Units: 2, Money: 1400},
		GrossProfit:     3300,
	}
	if got := mustTotals(t, NewPurchases(d), 1); got != want {
		t.Errorf("Totals = %+v, want %+v", got, want)
	}
}

// plus3 is a time zone three hours ahead of UTC.
var plus3 = time.FixedZone("plus3", 3*60*60)

func utc(month time.Month, day, hour int) time.Time {
	return time.Date(2026, month, day, hour, 0, 0, 0, time.UTC)
}

// chartShop is openShop with a ledger of item A, at times of 2026 in UTC:
//
//	31 Jan 23:00  10 bought at 100
//	 3 Mar 12:00  4 sold at 300, costing 400
//	 4 Mar 12:00  1 of them brought back
//	 5 Mar 12:00  2 sold at 600, costing 200
func chartShop(t *testing.T) (*db.DB, *Purchases) {
	t.Helper()
	d, purchases := openShop(t)
	boughtAt(t, d, utc(time.January, 31, 23).UnixMilli(), 1, 10, 100)
	first := soldAt(t, d, utc(time.March, 3, 12).UnixMilli(), soldLine{itemID: 1, quantity: 4, cost: 400})
	exec(t, d, "UPDATE sale_lines SET unit_price = 300, refunded = 1, version = version + 1 WHERE sale_id = ?", first)
	refundedAt(t, d, utc(time.March, 4, 12).UnixMilli(), first, 1, 1)
	second := soldAt(t, d, utc(time.March, 5, 12).UnixMilli(), soldLine{itemID: 1, quantity: 2, cost: 200})
	exec(t, d, "UPDATE sale_lines SET unit_price = 600, version = version + 1 WHERE sale_id = ?", second)
	return d, purchases
}

func TestSeriesGroupsByThePeriodsOfTheTimeZone(t *testing.T) {
	t.Parallel()
	_, purchases := chartShop(t)
	q := SeriesQuery{Range: RangeAll, Group: GroupMonth, View: Corrected, Location: plus3, Now: utc(time.May, 15, 12)}

	got := mustSeries(t, purchases, 1, q)
	equalLines(t, "months", periodsOf(got.Stock), []string{
		"2026-02-01 00:00 10 1000 1",
		"2026-03-01 00:00 5 500 3",
		"2026-04-01 00:00 5 500 0",
		"2026-05-01 00:00 5 500 0 *",
	})
	equalLines(t, "monthly prices", pricesOf(got.Prices), []string{
		"2026-02-01 00:00 - 100 100",
		"2026-03-01 00:00 420 - 100",
		"2026-04-01 00:00 - - 100",
		"2026-05-01 00:00 - - 100",
	})

	q.Location = time.UTC
	got = mustSeries(t, purchases, 1, q)
	if first := periodsOf(got.Stock)[0]; first != "2026-01-01 00:00 10 1000 1" {
		t.Errorf("first month in UTC = %q", first)
	}

	q.Group, q.Now = GroupWeek, utc(time.March, 10, 12)
	q.Range = Range7Days
	got = mustSeries(t, purchases, 1, q)
	equalLines(t, "weeks", periodsOf(got.Stock), []string{
		"2026-03-02 00:00 5 500 3",
		"2026-03-09 00:00 5 500 0 *",
	})

	q.Group, q.Range = GroupYear, RangeYear
	got = mustSeries(t, purchases, 1, q)
	equalLines(t, "years", periodsOf(got.Stock), []string{"2026-01-01 00:00 5 500 4 *"})
}

func TestSeriesStartsARangeWithWhatWasHeld(t *testing.T) {
	t.Parallel()
	_, purchases := chartShop(t)
	q := SeriesQuery{Range: Range7Days, Group: GroupEach, View: Corrected, Location: time.UTC, Now: utc(time.March, 6, 12)}

	got := mustSeries(t, purchases, 1, q)
	equalLines(t, "each", periodsOf(got.Stock), []string{
		"2026-02-27 12:00 10 1000 0",
		"2026-03-03 12:00 6 600 0",
		"2026-03-04 12:00 7 700 0",
		"2026-03-05 12:00 5 500 0",
	})
	equalLines(t, "each price", pricesOf(got.Prices), []string{
		"2026-02-27 12:00 - - 100",
		"2026-03-03 12:00 300 - 100",
		"2026-03-05 12:00 600 - 100",
	})

	q.Group = GroupDay
	got = mustSeries(t, purchases, 1, q)
	equalLines(t, "days", periodsOf(got.Stock), []string{
		"2026-02-27 00:00 10 1000 0",
		"2026-02-28 00:00 10 1000 0",
		"2026-03-01 00:00 10 1000 0",
		"2026-03-02 00:00 10 1000 0",
		"2026-03-03 00:00 6 600 1",
		"2026-03-04 00:00 7 700 1",
		"2026-03-05 00:00 5 500 1",
		"2026-03-06 00:00 5 500 0 *",
	})

	// A clock before the newest document leaves the range ending at it.
	q.Now = utc(time.January, 1, 0)
	q.Range, q.Group = RangeAll, GroupMonth
	got = mustSeries(t, purchases, 1, q)
	if len(got.Stock) != 3 || got.Stock[2].Quantity != 5 {
		t.Errorf("months to the newest document = %q", periodsOf(got.Stock))
	}
}

func TestSeriesPricesMarkEveryChangeOfTheAverageCost(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	boughtAt(t, d, utc(time.March, 1, 12).UnixMilli(), 1, 10, 100)
	second := boughtAt(t, d, utc(time.March, 2, 12).UnixMilli(), 1, 10, 200)
	returnedAt(t, d, utc(time.March, 3, 12).UnixMilli(), second, 10)
	// Wasting some leaves the average as it was, and the rest leaves none.
	wastedAt(t, d, utc(time.March, 4, 12).UnixMilli(), 1, 4, 400)
	wastedAt(t, d, utc(time.March, 5, 12).UnixMilli(), 1, 6, 600)

	got := mustSeries(t, purchases, 1, everyChange(Corrected))
	equalLines(t, "whole life", pricesOf(got.Prices), []string{
		"2026-03-01 12:00 - 100 100",
		"2026-03-02 12:00 - 200 150",
		"2026-03-03 12:00 - - 100",
		"2026-03-05 12:00 - - -",
	})
}

func TestSeriesPricesStartARangeWithTheAverageHeld(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	boughtAt(t, d, utc(time.March, 1, 12).UnixMilli(), 1, 10, 100)
	q := SeriesQuery{Range: Range7Days, Group: GroupEach, View: Corrected, Location: time.UTC, Now: utc(time.March, 20, 12)}

	got := mustSeries(t, purchases, 1, q)
	equalLines(t, "nothing in range", pricesOf(got.Prices), []string{"2026-03-13 12:00 - - 100"})

	// A purchase at the start itself has its own point and no other.
	q.Now = utc(time.March, 8, 12)
	got = mustSeries(t, purchases, 1, q)
	equalLines(t, "bought at the start", pricesOf(got.Prices), []string{"2026-03-01 12:00 - 100 100"})
}

func TestSeriesGroupsMoreCoarselyPast500Points(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	first := utc(time.March, 1, 0)
	for i := range maxPoints {
		boughtAt(t, d, first.Add(time.Duration(i)*time.Hour).UnixMilli(), 1, 1, 100)
	}
	q := everyChange(Corrected)
	q.Now = utc(time.April, 1, 0)

	got := mustSeries(t, purchases, 1, q)
	if got.Group != GroupEach || len(got.Stock) != maxPoints || len(got.Prices) != maxPoints {
		t.Errorf("at the limit: grouped by %s, %d and %d points", got.Group, len(got.Stock), len(got.Prices))
	}

	boughtAt(t, d, first.Add(maxPoints*time.Hour).UnixMilli(), 1, 1, 100)
	got = mustSeries(t, purchases, 1, q)
	// 1 March to 1 April is 32 days.
	if got.Group != GroupDay || len(got.Stock) != 32 || len(got.Prices) != 32 {
		t.Errorf("past the limit: grouped by %s, %d and %d points", got.Group, len(got.Stock), len(got.Prices))
	}
}

func TestSeriesAndTotalsOfAnUnknownItemAreEmpty(t *testing.T) {
	t.Parallel()
	_, purchases := openShop(t)
	for _, group := range groups {
		q := everyChange(Recorded)
		q.Group = group
		got := mustSeries(t, purchases, 99, q)
		want := Series{Group: group, Stock: []StockPoint{}, Prices: []PricePoint{}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Series = %+v, want %+v", got, want)
		}
	}
	if got := mustTotals(t, purchases, 99); got != (Totals{}) {
		t.Errorf("Totals = %+v, want zero", got)
	}
}

func TestSeriesRefusesWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	_, purchases := openShop(t)
	for _, s := range []string{"", "8d", "ALL"} {
		if got, err := ParseRange(s); !errors.Is(err, ErrBadRange) {
			t.Errorf("ParseRange(%q) = %q, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "hour", "Day"} {
		if got, err := ParseGroup(s); !errors.Is(err, ErrBadGroup) {
			t.Errorf("ParseGroup(%q) = %q, %v", s, got, err)
		}
	}
	tests := []struct {
		change func(*SeriesQuery)
		want   error
	}{
		{change: func(q *SeriesQuery) { q.Range = "" }, want: ErrBadRange},
		{change: func(q *SeriesQuery) { q.Group = "" }, want: ErrBadGroup},
		{change: func(q *SeriesQuery) { q.View = "" }, want: ErrBadView},
	}
	for _, tt := range tests {
		q := everyChange(Corrected)
		tt.change(&q)
		if _, err := purchases.Series(t.Context(), 1, q); !errors.Is(err, tt.want) {
			t.Errorf("Series(%+v) = %v, want %v", q, err, tt.want)
		}
	}
}
