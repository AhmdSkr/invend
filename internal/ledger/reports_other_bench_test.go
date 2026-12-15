package ledger

// Benchmark of the four all-item reports over the shop of the home page
// benchmark: 2,000 items and 100,000 lines over a year.

import (
	"context"
	"testing"
	"time"
)

// BenchmarkReports times each of the reports over the year, by item and by
// day.
func BenchmarkReports(b *testing.B) {
	d := newHomeBenchShop(b)
	s := NewPurchases(d)
	ctx := context.Background()
	now := time.Now()
	y, m, day := now.Date()
	today := time.Date(y, m, day, 0, 0, 0, 0, time.Local)
	period := ReportPeriod{Location: time.Local, From: today.AddDate(-1, 0, 0), To: today.AddDate(0, 0, 2)}

	b.Run("sales and purchases by item", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got, err := s.SalesAndPurchases(ctx, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownItem})
			if err != nil || len(got.Rows) == 0 {
				b.Fatalf("%d rows, %v", len(got.Rows), err)
			}
		}
	})
	b.Run("sales and purchases by day", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got, err := s.SalesAndPurchases(ctx, SalesAndPurchasesQuery{ReportPeriod: period, Group: BreakdownDay})
			if err != nil || len(got.Rows) < 365 {
				b.Fatalf("%d rows, %v", len(got.Rows), err)
			}
		}
	})
	b.Run("stock movement", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got, err := s.StockMovement(ctx, StockMovementQuery{ReportPeriod: period})
			if err != nil || len(got.Rows) == 0 {
				b.Fatalf("%d rows, %v", len(got.Rows), err)
			}
		}
	})
	b.Run("stock value by item", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got, err := s.StockValue(ctx, StockValueQuery{Location: time.Local, Group: BreakdownItem})
			if err != nil || len(got.Rows) == 0 {
				b.Fatalf("%d rows, %v", len(got.Rows), err)
			}
		}
	})
	b.Run("losses by item", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got, err := s.Losses(ctx, LossesQuery{ReportPeriod: period, Group: BreakdownItem})
			if err != nil || len(got.Rows) == 0 {
				b.Fatalf("%d rows, %v", len(got.Rows), err)
			}
		}
	})
	b.Run("losses by day", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			got, err := s.Losses(ctx, LossesQuery{ReportPeriod: period, Group: BreakdownDay})
			if err != nil || len(got.Rows) < 365 {
				b.Fatalf("%d rows, %v", len(got.Rows), err)
			}
		}
	})
}
