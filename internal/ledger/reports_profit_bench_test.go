package ledger

// Benchmark of the profit report over a shop with 2,000 items and 100,000
// document lines over a year.

import (
	"context"
	"testing"
	"time"
)

// BenchmarkProfit times Purchases.ProfitReport by item and by day over the
// whole year, and reports each in milliseconds.
func BenchmarkProfit(b *testing.B) {
	d := newHomeBenchShop(b)
	s := NewPurchases(d)
	y, m, day := time.Now().Date()
	today := time.Date(y, m, day, 0, 0, 0, 0, time.Local)
	period := ReportPeriod{Location: time.Local, From: today.AddDate(-1, 0, -10), To: today.AddDate(0, 0, 2)}
	for _, g := range []ProfitGroup{ProfitByItem, ProfitByDay} {
		b.Run(string(g), func(b *testing.B) {
			b.ReportAllocs()
			var rows int
			start := time.Now()
			for b.Loop() {
				got, err := s.ProfitReport(context.Background(), ProfitQuery{Period: period, Group: g})
				if err != nil {
					b.Fatal(err)
				}
				if got.Totals.Sales == 0 || len(got.Rows) == 0 {
					b.Fatalf("%d sales, %d rows", got.Totals.Sales, len(got.Rows))
				}
				rows = len(got.Rows)
			}
			b.ReportMetric(float64(time.Since(start).Milliseconds())/float64(b.N), "ms/report")
			b.ReportMetric(float64(rows), "rows")
		})
	}
}
