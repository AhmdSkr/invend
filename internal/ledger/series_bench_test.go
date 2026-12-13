package ledger

// Benchmarks of the chart series and totals of a busy item whose ledger has
// been corrected many times, so the recorded view has old versions to read.

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// benchEdits is how many times the oldest purchase's unit cost is changed
// before timing. Each change writes a new version of every sale.
const benchEdits = 10

// newEditedBenchLedger is newBenchLedger after benchEdits changes.
func newEditedBenchLedger(b *testing.B, lines int) benchLedger {
	b.Helper()
	l := newBenchLedger(b, lines)
	s := NewPurchases(l.db)
	for i := range benchEdits {
		unitCost := benchCostBText
		if i%2 == 1 {
			unitCost = benchCostAText
		}
		_, err := s.Edit(context.Background(), actor, l.purchaseID, PurchaseEdit{
			Version: int64(i + 1),
			Purchase: NewPurchase{Lines: []NewLine{
				{ItemID: benchItem, Quantity: benchFirstQuantity, UnitCost: unitCost},
			}},
		})
		if err != nil {
			b.Fatal(err)
		}
		fmt.Fprintf(os.Stderr, "correcting ledger of %d lines: %d/%d\n", lines, i+1, benchEdits)
	}
	benchCheck(b, l.db)
	return l
}

// BenchmarkSeries times Purchases.Series over an item's whole life, in each
// view and grouping. A grouping that gives too many points is timed as the
// coarser one it becomes, with the work of finding that out.
func BenchmarkSeries(b *testing.B) {
	for _, lines := range benchSizes {
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			l := newEditedBenchLedger(b, lines)
			s := NewPurchases(l.db)
			for _, view := range []struct {
				name string
				view View
			}{{"corrected", Corrected}, {"recorded", Recorded}} {
				for _, group := range groups {
					b.Run(fmt.Sprintf("view=%s/group=%s", view.name, group), func(b *testing.B) {
						q := SeriesQuery{Range: RangeAll, Group: group, View: view.view, Location: time.UTC, Now: time.Now()}
						b.ReportAllocs()
						for b.Loop() {
							got, err := s.Series(context.Background(), benchItem, q)
							if err != nil {
								b.Fatal(err)
							}
							if len(got.Stock) == 0 || len(got.Prices) == 0 {
								b.Fatalf("%d and %d points", len(got.Stock), len(got.Prices))
							}
						}
					})
				}
			}
		})
	}
}

// BenchmarkTotals times Purchases.Totals.
func BenchmarkTotals(b *testing.B) {
	for _, lines := range benchSizes {
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			l := newEditedBenchLedger(b, lines)
			s := NewPurchases(l.db)
			b.ReportAllocs()
			for b.Loop() {
				got, err := s.Totals(context.Background(), benchItem)
				if err != nil {
					b.Fatal(err)
				}
				if got.Sold.Units != int64(l.sales) {
					b.Fatalf("%d units sold, want %d", got.Sold.Units, l.sales)
				}
			}
		})
	}
}

// BenchmarkItemPageReads times the reads of an item's page together: the
// stock, the newest page of the ledger, and the figures with the totals.
func BenchmarkItemPageReads(b *testing.B) {
	for _, lines := range benchSizes {
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			l := newEditedBenchLedger(b, lines)
			s := NewPurchases(l.db)
			for _, view := range []struct {
				name string
				view View
			}{{"corrected", Corrected}, {"recorded", Recorded}} {
				b.Run("view="+view.name, func(b *testing.B) {
					q := SeriesQuery{Range: Range90Days, Group: GroupEach, View: view.view, Location: time.UTC, Now: time.Now()}
					for b.Loop() {
						ctx := context.Background()
						if _, err := s.ItemStock(ctx, benchItem); err != nil {
							b.Fatal(err)
						}
						if _, _, err := s.LedgerRows(ctx, benchItem, view.view, 0, benchPageRows); err != nil {
							b.Fatal(err)
						}
						if _, _, err := s.SeriesAndTotals(ctx, benchItem, q); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}
