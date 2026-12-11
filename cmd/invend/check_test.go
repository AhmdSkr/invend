package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// lampShop creates a database at a new path in USD with one item, of which 10
// were bought at 42.50 and 1 was then sold. It is left open, as a running
// server would leave it.
func lampShop(t *testing.T) (*db.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "invend.db")
	database, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	root, _, err := auth.NewUsers(database).CreateRoot(t.Context(), "root")
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, database, "INSERT INTO currency (id, code, exponent, symbol) VALUES (1, 'USD', 2, '$')")
	execSQL(t, database, `INSERT INTO items (sku, name, unit, created_at, updated_at)
		VALUES ('LMP', 'Desk lamp', 'pcs', 0, 0)`)

	who := audit.Actor{UserID: root.ID, Via: audit.ViaCLI}
	_, _, err = ledger.NewPurchases(database).Create(t.Context(), who, "", ledger.NewPurchase{
		Lines: []ledger.NewLine{{ItemID: 1, Quantity: 10, UnitCost: "42.50"}},
	})
	if err != nil {
		t.Fatalf("buy: %v", err)
	}
	_, _, err = ledger.NewSales(database).Create(t.Context(), who, "", ledger.NewSale{
		Lines: []ledger.NewSaleLine{{ItemID: 1, Quantity: 1, UnitPrice: "60.00"}},
	})
	if err != nil {
		t.Fatalf("sell: %v", err)
	}
	return database, path
}

func execSQL(t *testing.T, database *db.DB, query string) {
	t.Helper()
	if _, err := database.ExecContext(t.Context(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func TestCheckLedgerPrintsEveryMismatchAndExitsByWhatItFound(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		corrupt    []string
		wantCode   int
		wantStdout string
	}{
		{
			name:       "a clean database",
			wantCode:   0,
			wantStdout: "checked 1 item: no mismatches\n",
		},
		{
			name:     "one mismatch",
			corrupt:  []string{"UPDATE item_stock SET value = 1"},
			wantCode: 1,
			wantStdout: "LMP Desk lamp: stock value is 0.01, should be 382.50\n" +
				"checked 1 item: 1 mismatch in 1 item\n",
		},
		{
			name: "several mismatches in one item",
			corrupt: []string{
				"UPDATE item_stock SET quantity = 7",
				"UPDATE sale_lines SET line_cost = 4500, version = version + 1",
			},
			wantCode: 1,
			wantStdout: "LMP Desk lamp: stock is 7 pcs, should be 9 pcs\n" +
				"LMP Desk lamp: stock is 7 pcs, but the corrected ledger adds up to 9 pcs\n" +
				"LMP Desk lamp: stock is 7 pcs, but the recorded ledger adds up to 9 pcs\n" +
				"LMP Desk lamp: Sale #0001: cost is 45.00, should be 42.50\n" +
				"checked 1 item: 4 mismatches in 1 item\n",
		},
		{
			name: "mismatches in two items",
			corrupt: []string{
				"UPDATE item_stock SET value = 1",
				"INSERT INTO items (sku, name, created_at, updated_at) VALUES ('MUG', 'Mug', 0, 0)",
				"INSERT INTO item_stock (item_id, quantity, value) VALUES (2, 1, 0)",
			},
			wantCode: 1,
			wantStdout: "LMP Desk lamp: stock value is 0.01, should be 382.50\n" +
				"MUG Mug: stock is 1 pcs, should be 0 pcs\n" +
				"MUG Mug: stock is 1 pcs, but the corrected ledger adds up to 0 pcs\n" +
				"MUG Mug: stock is 1 pcs, but the recorded ledger adds up to 0 pcs\n" +
				"checked 2 items: 4 mismatches in 2 items\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			database, path := lampShop(t)
			for _, query := range tt.corrupt {
				execSQL(t, database, query)
			}
			var stdout, stderr bytes.Buffer
			// The database setting is the only one read: a bad port must not matter.
			vars := env(map[string]string{"INVEND_DB_PATH": path, "INVEND_PORT": "nope"})

			code := run(nil, []string{"check-ledger"}, vars, &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if stdout.String() != tt.wantStdout {
				t.Errorf("stdout =\n%s\nwant\n%s", stdout.String(), tt.wantStdout)
			}
			if stderr.Len() != 0 {
				t.Errorf("stderr = %q, want nothing", stderr.String())
			}
		})
	}
}

func TestCheckLedgerRunsWhileAnotherConnectionIsWriting(t *testing.T) {
	t.Parallel()
	database, path := lampShop(t)
	tx, err := database.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), "UPDATE item_stock SET value = 1"); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer

	code := run(nil, []string{"check-ledger"}, env(map[string]string{"INVEND_DB_PATH": path}), &stdout, &stderr)

	// The write is not committed, so it is not there to be found.
	if code != 0 || stdout.String() != "checked 1 item: no mismatches\n" {
		t.Errorf("exit code %d, stdout %q, stderr %q; want a clean check", code, stdout.String(), stderr.String())
	}
}

func TestCheckLedgerFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		args       []string
		corrupt    string
		isMissing  bool
		wantStderr string
	}{
		{name: "no database", isMissing: true, wantStderr: "missing.db"},
		{name: "an extra argument", args: []string{"all"}, wantStderr: `unexpected argument "all"`},
		{
			// Forgetting the record makes every built-in migration pending again.
			name:       "a database that needs migrating",
			corrupt:    "DELETE FROM schema_migrations",
			wantStderr: "start the server once first",
		},
		{name: "a check that cannot finish", corrupt: "DROP VIEW ledger_recorded", wantStderr: "ledger_recorded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			database, path := lampShop(t)
			if tt.corrupt != "" {
				execSQL(t, database, tt.corrupt)
			}
			if tt.isMissing {
				path = filepath.Join(t.TempDir(), "missing.db")
			}
			var stdout, stderr bytes.Buffer
			args := append([]string{"check-ledger"}, tt.args...)

			code := run(nil, args, env(map[string]string{"INVEND_DB_PATH": path}), &stdout, &stderr)

			if code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}
			got := stderr.String()
			if !strings.HasPrefix(got, "invend: ") || !strings.Contains(got, tt.wantStderr) {
				t.Errorf("stderr = %q, want an invend error containing %q", got, tt.wantStderr)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", stdout.String())
			}
			if _, err := os.Stat(path); tt.isMissing && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("check-ledger created the missing database: %v", err)
			}
			if snaps, _ := filepath.Glob(path + ".before-*"); len(snaps) != 0 {
				t.Errorf("check-ledger snapshotted the database to migrate it: %v", snaps)
			}
		})
	}
}

func TestCheckLedgerStopsWhenItsContextIsCancelled(t *testing.T) {
	t.Parallel()
	_, path := lampShop(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var stdout bytes.Buffer

	err := checkLedger(ctx, env(map[string]string{"INVEND_DB_PATH": path}), &stdout)

	if !errors.Is(err, context.Canceled) {
		t.Errorf("checkLedger = %v, want context.Canceled", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
}

type brokenWriter struct{ err error }

func (w brokenWriter) Write([]byte) (int, error) { return 0, w.err }

func TestCheckLedgerReportsOutputItCannotWrite(t *testing.T) {
	t.Parallel()
	_, path := lampShop(t)
	broken := errors.New("pipe closed")

	err := checkLedger(t.Context(), env(map[string]string{"INVEND_DB_PATH": path}), brokenWriter{err: broken})

	if !errors.Is(err, broken) {
		t.Errorf("checkLedger = %v, want the write error", err)
	}
}

func TestMismatchLineWordsEachComparison(t *testing.T) {
	t.Parallel()
	usd := ledger.Report{Currency: currency.Currency{Code: "USD", Exponent: 2}, HasCurrency: true}
	lamp := func(c ledger.Comparison, stored, expected int64) ledger.Mismatch {
		return ledger.Mismatch{
			SKU: "LMP", Name: "Desk lamp", Unit: "pcs", Comparison: c, Stored: stored, Expected: expected,
		}
	}
	onDocument := func(m ledger.Mismatch, kind string, id int64) ledger.Mismatch {
		m.DocumentKind, m.DocumentID = kind, id
		return m
	}
	refused := func(reason error) ledger.Mismatch {
		m := onDocument(lamp(ledger.ComparisonRefusedRow, 0, 0), "waste", 3)
		m.Reason = reason
		return m
	}
	unitless := lamp(ledger.ComparisonQuantity, 7, 8)
	unitless.Unit = ""
	const later = ", so this item's stock and later costs weren't checked"

	tests := []struct {
		name     string
		report   ledger.Report
		mismatch ledger.Mismatch
		// want is the line after the item's SKU and name.
		want string
	}{
		{name: "quantity", report: usd, mismatch: lamp(ledger.ComparisonQuantity, 7, 8),
			want: "stock is 7 pcs, should be 8 pcs"},
		{name: "quantity with no unit", report: usd, mismatch: unitless, want: "stock is 7, should be 8"},
		{name: "value", report: usd, mismatch: lamp(ledger.ComparisonValue, 123456789, 5),
			want: "stock value is 1,234,567.89, should be 0.05"},
		{name: "value with no currency", mismatch: lamp(ledger.ComparisonValue, 4500, 4250),
			want: "stock value is 4500, should be 4250"},
		{name: "line cost of a sale", report: usd,
			mismatch: onDocument(lamp(ledger.ComparisonLineCost, 4500, 4250), "sale", 12),
			want:     "Sale #0012: cost is 45.00, should be 42.50"},
		{name: "line cost of a stocktake with a long number", report: usd,
			mismatch: onDocument(lamp(ledger.ComparisonLineCost, 5, 0), "stocktake", 12345),
			want:     "Stocktake #12345: cost is 0.05, should be 0.00"},
		{name: "refunded", report: usd, mismatch: onDocument(lamp(ledger.ComparisonRefunded, 2, 1), "sale", 1),
			want: "Sale #0001: refunded is 2 pcs, should be 1 pcs"},
		{name: "returned", report: usd, mismatch: onDocument(lamp(ledger.ComparisonReturned, 3, 2), "purchase", 1),
			want: "Purchase #0001: returned is 3 pcs, should be 2 pcs"},
		{name: "corrected sum", report: usd, mismatch: lamp(ledger.ComparisonCorrectedSum, 3, -96),
			want: "stock is 3 pcs, but the corrected ledger adds up to -96 pcs"},
		{name: "recorded sum", report: usd, mismatch: lamp(ledger.ComparisonRecordedSum, 3, 1),
			want: "stock is 3 pcs, but the recorded ledger adds up to 1 pcs"},
		{name: "refused for running short", report: usd, mismatch: refused(&ledger.ShortfallError{Stock: -1}),
			want: "Waste #0003: this takes stock below zero" + later},
		{name: "refused for having no average", report: usd, mismatch: refused(&ledger.NoAverageError{}),
			want: "Waste #0003: there is no stock to take an average cost from" + later},
		{name: "refused for the stock limit", report: usd,
			mismatch: refused(&ledger.TimelineLimitError{Limit: ledger.LimitQuantity}),
			want:     "Waste #0003: this goes over a limit" + later},
		{name: "refused for a line limit", report: usd,
			mismatch: refused(fmt.Errorf("replay: %w", costing.ErrLineValueLimit)),
			want:     "Waste #0003: this goes over a limit" + later},
		{name: "refused refund with no sale", report: usd,
			mismatch: refused(fmt.Errorf("replay: %w", costing.ErrRefundTarget)),
			want:     "Waste #0003: this refund has no sale before it" + later},
		{name: "refused refund of too much", report: usd,
			mismatch: refused(fmt.Errorf("replay: %w", costing.ErrRefundTooMany)),
			want:     "Waste #0003: this refunds more than was sold" + later},
		{name: "refused for another reason", report: usd, mismatch: refused(errors.New("something else")),
			want: "Waste #0003: this line can't be costed" + later},
		{name: "a comparison with no wording", report: usd, mismatch: lamp("colour", 1, 2),
			want: "colour is 1, should be 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := "LMP Desk lamp: " + tt.want

			if got := mismatchLine(tt.mismatch, tt.report); got != want {
				t.Errorf("mismatchLine = %q, want %q", got, want)
			}
		})
	}
}
