package ledger

// Benchmarks of correcting the oldest purchase of a busy item, which re-costs
// every later sale while holding the database's write lock, and of the reads
// around it. Each runs on one item with a ledger of benchSizes lines.

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// benchSizes are how many lines the item's ledger holds.
var benchSizes = []int{1_000, 10_000, 100_000}

const (
	benchItem int64 = 1
	// benchEvery is how often a line is a purchase; the rest sell one unit.
	benchEvery = 20
	// The first purchase is large beside the later ones, so the stock never
	// runs out and a change to its unit cost still moves the average, and so
	// the cost of a sale, by far more than rounding at the end of the ledger.
	benchFirstQuantity int64 = 1_000_000
	// The first purchase's two unit costs, as stored and as typed.
	benchCostA     int64 = 50_000
	benchCostB     int64 = 90_000
	benchCostAText       = "500.00"
	benchCostBText       = "900.00"
	benchLaterCost int64 = 70_000
	benchPrice     int64 = 150_000
	// benchPageRows is how many ledger rows the item page shows.
	benchPageRows = 20
)

// benchLedger is a database holding one item's ledger.
type benchLedger struct {
	db *db.DB
	// purchaseID is the oldest purchase.
	purchaseID int64
	// sales is how many sales there are, all after that purchase.
	sales int
}

// BenchmarkCorrectOldestPurchase times Purchases.Edit changing the unit cost
// of the oldest purchase: the whole transaction, so how long the write lock is
// held. Every iteration re-costs every sale. Each iteration also leaves a
// history row and an audit effect per sale, so the database grows as it runs.
func BenchmarkCorrectOldestPurchase(b *testing.B) {
	for _, lines := range benchSizes {
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			l := newBenchLedger(b, lines)
			s := NewPurchases(l.db)
			ctx := context.Background()
			version := int64(1)
			edit := func(unitCost string) {
				p, err := s.Edit(ctx, actor, l.purchaseID, PurchaseEdit{
					Version: version,
					Purchase: NewPurchase{Lines: []NewLine{
						{ItemID: benchItem, Quantity: benchFirstQuantity, UnitCost: unitCost},
					}},
				})
				if err != nil {
					b.Fatal(err)
				}
				if p.Version != version+1 {
					b.Fatalf("purchase is at version %d, want %d: the edit changed nothing", p.Version, version+1)
				}
				version = p.Version
			}

			// One edit before timing, to prove that it re-costs every sale.
			edit(benchCostBText)
			var recosted int
			err := l.db.QueryRowContext(ctx, `SELECT count(*)
				FROM sale_lines AS s
				JOIN sale_lines_history AS h ON h.id = s.id AND h.version = 1
				WHERE s.cause = 'recost' AND s.line_cost <> h.line_cost`).Scan(&recosted)
			if err != nil {
				b.Fatal(err)
			}
			if recosted != l.sales {
				b.Fatalf("the edit re-costed %d sales, want all %d", recosted, l.sales)
			}

			next, after := benchCostAText, benchCostBText
			b.ReportAllocs()
			for b.Loop() {
				edit(next)
				next, after = after, next
			}
		})
	}
}

// BenchmarkPlanOldestPurchaseCorrection times the calculating part of that
// edit alone: reading the item's timeline and replaying it into the list of
// sales to re-cost, in a transaction that writes nothing.
func BenchmarkPlanOldestPurchaseCorrection(b *testing.B) {
	for _, lines := range benchSizes {
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			l := newBenchLedger(b, lines)
			ctx := context.Background()
			// The purchase's new cost with no sale re-costed yet, which is
			// what the edit sees when it plans.
			_, err := l.db.ExecContext(ctx,
				"UPDATE purchase_lines SET unit_cost = ?, cause = 'edit', version = 2 WHERE purchase_id = ?",
				benchCostB, l.purchaseID)
			if err != nil {
				b.Fatal(err)
			}

			b.ReportAllocs()
			for b.Loop() {
				err := db.InTx(ctx, l.db, func(tx *sql.Tx) error {
					rows, err := loadTimeline(ctx, tx, benchItem)
					if err != nil {
						return err
					}
					plan, err := planCascade(benchItem, rows)
					if err != nil {
						return err
					}
					if len(plan.Recosts) != l.sales {
						return fmt.Errorf("planned %d re-costs, want %d", len(plan.Recosts), l.sales)
					}
					return nil
				})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkCheck times Check over the whole database. It takes no write lock.
func BenchmarkCheck(b *testing.B) {
	for _, lines := range benchSizes {
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			l := newBenchLedger(b, lines)
			b.ReportAllocs()
			for b.Loop() {
				benchCheck(b, l.db)
			}
		})
	}
}

// BenchmarkItemPage times what opening the item's page reads from the ledger:
// its stock and the first page of its movements, in each view. The ledger has
// had no corrections, so the recorded view has no old versions to read.
func BenchmarkItemPage(b *testing.B) {
	for _, lines := range benchSizes {
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			l := newBenchLedger(b, lines)
			s := NewPurchases(l.db)
			ctx := context.Background()
			for _, view := range []struct {
				name string
				view View
			}{{"corrected", Corrected}, {"recorded", Recorded}} {
				b.Run("view="+view.name, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						if _, err := s.ItemStock(ctx, benchItem); err != nil {
							b.Fatal(err)
						}
						rows, total, err := s.LedgerRows(ctx, benchItem, view.view, 0, benchPageRows)
						if err != nil {
							b.Fatal(err)
						}
						if len(rows) != benchPageRows || total != lines {
							b.Fatalf("%d rows of %d, want %d of %d", len(rows), total, benchPageRows, lines)
						}
					}
				})
			}
		})
	}
}

// benchCheck runs Check and fails on any mismatch.
func benchCheck(b *testing.B, d *db.DB) {
	b.Helper()
	report, err := Check(context.Background(), d)
	if err != nil {
		b.Fatal(err)
	}
	if len(report.Mismatches) > 0 {
		b.Fatalf("%d mismatches, the first %+v", len(report.Mismatches), report.Mismatches[0])
	}
}

// newBenchLedger makes a database file holding one item with a ledger of
// lines documents of one line each, a purchase every benchEvery lines and
// first, the rest sales. It writes the rows the store would, all in one
// transaction, and proves them with Check.
func newBenchLedger(b *testing.B, lines int) benchLedger {
	b.Helper()
	ctx := context.Background()
	started := time.Now()
	d, err := db.Open(ctx, filepath.Join(b.TempDir(), "invend.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { d.Close() })

	out := benchLedger{db: d}
	err = db.InTx(ctx, d, func(tx *sql.Tx) error {
		for _, query := range []string{
			"INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', zeroblob(32), 1, 0, 0)",
			"INSERT INTO currency (id, code, exponent, symbol) VALUES (1, 'USD', 2, '$')",
			"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'A', 'Item A', 0, 0)",
		} {
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return err
			}
		}
		var stmts [4]*sql.Stmt
		for i, query := range []string{insertPurchaseSQL, insertPurchaseLineSQL, insertSaleSQL, insertSaleLineSQL} {
			stmt, err := tx.PrepareContext(ctx, query)
			if err != nil {
				return err
			}
			defer stmt.Close()
			stmts[i] = stmt
		}
		purchase, purchaseLine, sale, saleLine := stmts[0], stmts[1], stmts[2], stmts[3]

		var stock costing.Stock
		// A minute apart, ending about now.
		first := time.Now().Add(-time.Duration(lines) * time.Minute)
		for i := range lines {
			at := first.Add(time.Duration(i) * time.Minute).UnixMilli()
			action := audit.Action{Name: "sale.create", Resource: saleResource}
			var id int64
			if i%benchEvery == 0 {
				quantity, unitCost := int64(benchEvery-1), benchLaterCost
				if i == 0 {
					quantity, unitCost = benchFirstQuantity, benchCostA
				}
				next, err := costing.AddIncoming(stock, quantity, unitCost)
				if err != nil {
					return err
				}
				stock = next
				if err := purchase.QueryRowContext(ctx, nil, nil, nil, at).Scan(&id); err != nil {
					return err
				}
				if _, err := purchaseLine.ExecContext(ctx, id, 1, benchItem, quantity, unitCost, at); err != nil {
					return err
				}
				if i == 0 {
					out.purchaseID = id
				}
				action = audit.Action{Name: "purchase.create", Resource: resource}
			} else {
				next, cost, err := costing.TakeOutgoing(stock, 1)
				if err != nil {
					return err
				}
				stock = next
				if err := sale.QueryRowContext(ctx, nil, nil, nil, at).Scan(&id); err != nil {
					return err
				}
				if _, err := saleLine.ExecContext(ctx, id, 1, benchItem, 1, benchPrice, cost, at); err != nil {
					return err
				}
				out.sales++
			}
			version := int64(1)
			action.ResourceID, action.Version = id, &version
			if _, err := audit.Record(ctx, tx, actor, action); err != nil {
				return err
			}
			if done := i + 1; done%10_000 == 0 || done == lines {
				fmt.Fprintf(os.Stderr, "building ledger: %d/%d lines (%s)\n", done, lines, time.Since(started).Round(time.Second))
			}
		}
		return costing.Apply(ctx, tx, benchItem, stock)
	})
	if err != nil {
		b.Fatal(err)
	}
	// So that no benchmark starts with the whole build still in the log.
	if _, err := d.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		b.Fatal(err)
	}
	fmt.Fprintf(os.Stderr, "checking ledger of %d lines\n", lines)
	benchCheck(b, d)
	fmt.Fprintf(os.Stderr, "ledger of %d lines ready (%s)\n", lines, time.Since(started).Round(time.Second))
	return out
}
