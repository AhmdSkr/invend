package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/AhmdSkr/invend/internal/config"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// errMismatches means the check finished and found something wrong. The
// report has already said what, so it only sets the exit code.
var errMismatches = errors.New("the ledger has mismatches")

// documentNames is how the report names each kind of document.
var documentNames = map[string]string{
	"purchase":  "Purchase",
	"sale":      "Sale",
	"refund":    "Refund",
	"waste":     "Waste",
	"stocktake": "Stocktake",
}

// checkLedger prints everything stored differently from what the documents
// give, then a summary, and returns errMismatches if there was anything. It
// only reads, so it can run beside a server.
func checkLedger(ctx context.Context, getenv func(string) string, stdout io.Writer) error {
	dbPath := config.LoadDBPath(getenv)
	// Named here so a mistyped path reports a missing file, not SQLite's
	// "unable to open".
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("check ledger: %w", err)
	}
	database, err := db.OpenCurrentReadOnly(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("check ledger: %w", err)
	}
	defer database.Close()

	report, err := ledger.Check(ctx, database)
	if err != nil {
		return err
	}
	if err := writeReport(stdout, report); err != nil {
		return fmt.Errorf("write ledger report: %w", err)
	}
	if len(report.Mismatches) > 0 {
		return errMismatches
	}
	return nil
}

// writeReport writes one line for each mismatch, then the summary.
func writeReport(w io.Writer, report ledger.Report) error {
	// A bufio.Writer keeps its first error, which Flush returns.
	out := bufio.NewWriter(w)
	for _, m := range report.Mismatches {
		fmt.Fprintln(out, mismatchLine(m, report))
	}
	fmt.Fprintln(out, summaryLine(report))
	return out.Flush()
}

// summaryLine says how many items were checked and what was found in them.
func summaryLine(report ledger.Report) string {
	checked := "checked " + counted(report.ItemsChecked, "item", "items")
	if len(report.Mismatches) == 0 {
		return checked + ": no mismatches"
	}
	wrong := map[int64]bool{}
	for _, m := range report.Mismatches {
		wrong[m.ItemID] = true
	}
	return checked + ": " + counted(len(report.Mismatches), "mismatch", "mismatches") +
		" in " + counted(len(wrong), "item", "items")
}

// counted is n followed by the noun that agrees with it.
func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// mismatchLine is the report's line for m: the item, the document if m is
// about one, and what is wrong. report says how to write money.
func mismatchLine(m ledger.Mismatch, report ledger.Report) string {
	subject := m.SKU + " " + m.Name + ": "
	if m.DocumentKind != "" {
		name, ok := documentNames[m.DocumentKind]
		if !ok {
			name = m.DocumentKind
		}
		subject += fmt.Sprintf("%s #%04d: ", name, m.DocumentID)
	}
	return subject + problem(m, report)
}

// problem says what m found wrong.
func problem(m ledger.Mismatch, report ledger.Report) string {
	quantity := func(n int64) string {
		if m.Unit == "" {
			return strconv.FormatInt(n, 10)
		}
		return strconv.FormatInt(n, 10) + " " + m.Unit
	}
	money := func(n int64) string {
		if !report.HasCurrency {
			return strconv.FormatInt(n, 10)
		}
		return report.Currency.Display(n)
	}
	differs := func(what string, write func(int64) string) string {
		return what + " is " + write(m.Stored) + ", should be " + write(m.Expected)
	}
	addsUpTo := func(view string) string {
		return "stock is " + quantity(m.Stored) + ", but the " + view + " ledger adds up to " + quantity(m.Expected)
	}

	switch m.Comparison {
	case ledger.ComparisonQuantity:
		return differs("stock", quantity)
	case ledger.ComparisonValue:
		return differs("stock value", money)
	case ledger.ComparisonLineCost:
		return differs("cost", money)
	case ledger.ComparisonRefunded:
		return differs("refunded", quantity)
	case ledger.ComparisonReturned:
		return differs("returned", quantity)
	case ledger.ComparisonCorrectedSum:
		return addsUpTo("corrected")
	case ledger.ComparisonRecordedSum:
		return addsUpTo("recorded")
	case ledger.ComparisonRefusedRow:
		return refusalText(m.Reason) + ", so this item's stock and later costs weren't checked"
	default:
		// The numbers are left raw: nothing says what they count.
		return differs(string(m.Comparison), func(n int64) string { return strconv.FormatInt(n, 10) })
	}
}

// refusalText says why a line could not be replayed. The error's own text is
// worded for a write being refused, and nothing is being written here.
func refusalText(reason error) string {
	if _, ok := errors.AsType[*ledger.ShortfallError](reason); ok {
		return "this takes stock below zero"
	}
	if _, ok := errors.AsType[*ledger.NoAverageError](reason); ok {
		return "there is no stock to take an average cost from"
	}
	_, isTimelineLimit := errors.AsType[*ledger.TimelineLimitError](reason)
	isLineLimit := errors.Is(reason, costing.ErrUnitCostLimit) || errors.Is(reason, costing.ErrLineValueLimit)
	switch {
	case isTimelineLimit || isLineLimit:
		return "this goes over a limit"
	case errors.Is(reason, costing.ErrRefundTarget):
		return "this refund has no sale before it"
	case errors.Is(reason, costing.ErrRefundTooMany):
		return "this refunds more than was sold"
	default:
		return "this line can't be costed"
	}
}
