package ledger

// Benchmark of the read of the home page over a shop with a year of documents
// of every kind.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

const (
	homeBenchItems = 2_000
	// homeBenchDocuments documents of homeBenchLines lines each, the last
	// homeBenchRecent of them made in the last 30 days.
	homeBenchDocuments = 20_000
	homeBenchRecent    = 2_000
	homeBenchLines     = 5
)

// homeBenchKinds is the order documents are made in, over and over. A return
// follows the purchase it sends back.
var homeBenchKinds = []string{
	kindPurchase, "return", kindSale, kindSale, kindPurchase, kindSale, kindSale, kindRefund, kindSale, kindWaste,
	kindPurchase, kindSale, kindSale, kindStocktake, kindSale, kindPurchase, kindSale, kindSale, kindPurchase, kindSale,
}

// BenchmarkHome times Purchases.Home.
func BenchmarkHome(b *testing.B) {
	d := newHomeBenchShop(b)
	s := NewPurchases(d)
	q := HomeQuery{Location: time.Local, Now: time.Now()}
	b.ReportAllocs()
	for b.Loop() {
		got, err := s.Home(context.Background(), q)
		if err != nil {
			b.Fatal(err)
		}
		if got.Last30Days.Sales == 0 || got.LowStockTotal == 0 || len(got.LowStock) != homeLowStock || len(got.Latest) != homeLatest {
			b.Fatalf("%d sales, %d low, %d and %d listed", got.Last30Days.Sales, got.LowStockTotal, len(got.LowStock), len(got.Latest))
		}
	}
}

// benchSold is a line of a sale or purchase a later document can take back.
type benchSold struct {
	lineID, itemID, cost, unitCost int64
}

// homeBenchShop writes the documents of the benchmark, keeping each item's
// stock as it goes.
type homeBenchShop struct {
	tx    *sql.Tx
	stmts map[string]*sql.Stmt
	stock []costing.Stock
}

// exec runs query, prepared once, and returns the ID of the row it made.
func (s *homeBenchShop) exec(ctx context.Context, query string, args ...any) (int64, error) {
	stmt, ok := s.stmts[query]
	if !ok {
		var err error
		if stmt, err = s.tx.PrepareContext(ctx, query); err != nil {
			return 0, err
		}
		s.stmts[query] = stmt
	}
	res, err := stmt.ExecContext(ctx, args...)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", query, err)
	}
	return res.LastInsertId()
}

// newHomeBenchShop makes a database file of homeBenchItems items and
// homeBenchDocuments documents, every other item low. It writes the rows the
// store would, all in one transaction, and proves them with Check.
func newHomeBenchShop(b *testing.B) *db.DB {
	b.Helper()
	ctx := context.Background()
	started := time.Now()
	progress := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+" (%s)\n", append(args, time.Since(started).Round(time.Second))...)
	}
	d, err := db.Open(ctx, filepath.Join(b.TempDir(), "invend.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { d.Close() })

	err = db.InTx(ctx, d, func(tx *sql.Tx) error {
		s := &homeBenchShop{tx: tx, stmts: map[string]*sql.Stmt{}, stock: make([]costing.Stock, homeBenchItems+1)}
		if _, err := s.exec(ctx, "INSERT INTO currency (id, code, exponent, symbol) VALUES (1, 'USD', 2, '$')"); err != nil {
			return err
		}
		for id := 1; id <= homeBenchItems; id++ {
			// A threshold no stock reaches makes every other item low.
			var threshold any
			if id%2 == 0 {
				threshold = 1_000_000
			}
			_, err := s.exec(ctx, "INSERT INTO items (id, sku, name, low_stock_threshold, created_at, updated_at) VALUES (?, ?, ?, ?, 0, 0)",
				id, fmt.Sprintf("S%05d", id), fmt.Sprintf("Item %05d", id), threshold)
			if err != nil {
				return err
			}
		}
		progress("made %d items", homeBenchItems)

		now := time.Now()
		old := homeBenchDocuments - homeBenchRecent
		timeOf := func(i int) int64 {
			if i < old {
				start := now.AddDate(-1, 0, 0)
				return start.Add(now.AddDate(0, 0, -31).Sub(start) / time.Duration(old) * time.Duration(i)).UnixMilli()
			}
			start := now.AddDate(0, 0, -28)
			return start.Add(now.Sub(start) / homeBenchRecent * time.Duration(i-old)).UnixMilli()
		}

		// sales are those not yet refunded, oldest first, and bought the
		// lines of the newest purchase.
		var sales [][]benchSold
		var saleIDs []int64
		var bought []benchSold
		var purchaseID int64
		// The first documents buy every item, so that no later one runs short.
		const opening = homeBenchItems / homeBenchLines
		next := 0
		for i := range homeBenchDocuments {
			at := timeOf(i)
			kind := kindPurchase
			if i >= opening {
				kind = homeBenchKinds[i%len(homeBenchKinds)]
			}
			items := make([]int64, homeBenchLines)
			for n := range items {
				items[n] = int64(next%homeBenchItems) + 1
				next++
			}
			var err error
			switch kind {
			case kindPurchase:
				purchaseID, err = s.exec(ctx, "INSERT INTO purchases (version, created_at, updated_at) VALUES (1, ?1, ?1)", at)
				if err != nil {
					return err
				}
				bought = bought[:0]
				for n, item := range items {
					quantity, unitCost := int64(20), int64(500+i%7*10)
					if i < opening {
						quantity = 1_000
					}
					if s.stock[item], err = costing.AddIncoming(s.stock[item], quantity, unitCost); err != nil {
						return err
					}
					lineID, err := s.exec(ctx, insertPurchaseLineSQL, purchaseID, n+1, item, quantity, unitCost, at)
					if err != nil {
						return err
					}
					bought = append(bought, benchSold{lineID: lineID, itemID: item, unitCost: unitCost})
				}
			case "return":
				id, err := s.exec(ctx, "INSERT INTO purchase_returns (purchase_id, version, created_at, updated_at) VALUES (?1, 1, ?2, ?2)", purchaseID, at)
				if err != nil {
					return err
				}
				for n, l := range bought {
					st := s.stock[l.itemID]
					s.stock[l.itemID] = costing.Stock{Quantity: st.Quantity - 1, Value: st.Value - l.unitCost}
					if _, err := s.exec(ctx, insertPurchaseReturnLineSQL, id, n+1, l.lineID, l.itemID, 1, at); err != nil {
						return err
					}
					if _, err := s.exec(ctx, "UPDATE purchase_lines SET returned = 1, cause = 'return', version = 2 WHERE id = ?", l.lineID); err != nil {
						return err
					}
				}
			case kindSale:
				id, err := s.exec(ctx, "INSERT INTO sales (version, created_at, updated_at) VALUES (1, ?1, ?1)", at)
				if err != nil {
					return err
				}
				var sold []benchSold
				for n, item := range items {
					stock, cost, err := costing.TakeOutgoing(s.stock[item], 3)
					if err != nil {
						return err
					}
					s.stock[item] = stock
					lineID, err := s.exec(ctx, insertSaleLineSQL, id, n+1, item, 3, 900, cost, at)
					if err != nil {
						return err
					}
					sold = append(sold, benchSold{lineID: lineID, itemID: item, cost: cost})
				}
				sales, saleIDs = append(sales, sold), append(saleIDs, id)
			case kindRefund:
				// The oldest sale not yet refunded, so most are far older
				// than their refund.
				lines, saleID := sales[0], saleIDs[0]
				sales, saleIDs = sales[1:], saleIDs[1:]
				id, err := s.exec(ctx, "INSERT INTO refunds (sale_id, version, created_at, updated_at) VALUES (?1, 1, ?2, ?2)", saleID, at)
				if err != nil {
					return err
				}
				for n, l := range lines {
					share, err := costing.RefundShare(3, l.cost, 0, 1)
					if err != nil {
						return err
					}
					if s.stock[l.itemID], err = costing.AddRefunded(s.stock[l.itemID], share, 1); err != nil {
						return err
					}
					if _, err := s.exec(ctx, insertRefundLineSQL, id, n+1, l.lineID, l.itemID, 1, at); err != nil {
						return err
					}
					if _, err := s.exec(ctx, "UPDATE sale_lines SET refunded = 1, cause = 'refund', version = 2 WHERE id = ?", l.lineID); err != nil {
						return err
					}
				}
			case kindWaste:
				id, err := s.exec(ctx, "INSERT INTO wastes (note, version, created_at, updated_at) VALUES ('broken', 1, ?1, ?1)", at)
				if err != nil {
					return err
				}
				for n, item := range items {
					stock, cost, err := costing.TakeOutgoing(s.stock[item], 1)
					if err != nil {
						return err
					}
					s.stock[item] = stock
					if _, err := s.exec(ctx, insertWasteLineSQL, id, n+1, item, 1, cost, at); err != nil {
						return err
					}
				}
			case kindStocktake:
				id, err := s.exec(ctx, "INSERT INTO stocktakes (note, version, created_at, updated_at) VALUES ('count', 1, ?1, ?1)", at)
				if err != nil {
					return err
				}
				for n, item := range items {
					expected := s.stock[item].Quantity
					stock, cost, err := costing.TakeOutgoing(s.stock[item], 1)
					if err != nil {
						return err
					}
					s.stock[item] = stock
					if _, err := s.exec(ctx, insertStocktakeLineSQL, id, n+1, item, expected, expected-1, nil, cost, at); err != nil {
						return err
					}
				}
			}
			if done := i + 1; done%2_000 == 0 {
				progress("building shop: %d/%d documents", done, homeBenchDocuments)
			}
		}
		for item := 1; item <= homeBenchItems; item++ {
			if err := costing.Apply(ctx, tx, int64(item), s.stock[item]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	// So that no benchmark starts with the whole build still in the log.
	if _, err := d.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		b.Fatal(err)
	}
	progress("checking the shop")
	benchCheck(b, d)
	var lines, recent int
	err = d.QueryRowContext(ctx, "SELECT count(*), count(*) FILTER (WHERE at >= ?) FROM ledger_corrected",
		time.Now().AddDate(0, 0, -29).UnixMilli()).Scan(&lines, &recent)
	if err != nil {
		b.Fatal(err)
	}
	progress("shop ready: %d ledger lines, %d in the last 30 days", lines, recent)
	return d
}
