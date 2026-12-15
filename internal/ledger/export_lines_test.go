package ledger

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

func mustExportLines(t *testing.T, s *Purchases, from, to time.Time) ExportLines {
	t.Helper()
	got, err := s.ExportLines(t.Context(), ExportLinesQuery{From: from, To: to})
	if err != nil {
		t.Fatalf("ExportLines(%v, %v) = %v", from, to, err)
	}
	return got
}

// exportRows is each line as: kind, document, line, item, quantity, expected,
// unit amount, total, and "voided" when the document is.
func exportRows(lines ExportLines) []string {
	out := []string{}
	for _, l := range lines {
		expected, unit := "-", "-"
		if l.Expected != nil {
			expected = fmt.Sprint(*l.Expected)
		}
		if l.UnitAmount != nil {
			unit = fmt.Sprint(*l.UnitAmount)
		}
		text := fmt.Sprintf("%s %d.%d item%d qty %d expected %s unit %s total %d",
			l.Kind, l.DocumentID, l.LineNo, l.ItemID, l.Quantity, expected, unit, l.Total)
		if l.Voided {
			text += " voided"
		}
		out = append(out, text)
	}
	return out
}

// countedLinesAt stores a stocktake dated at, with a line for each of items, each
// as [item, expected, counted, cost], and returns its ID.
func countedLinesAt(t *testing.T, d *db.DB, at int64, lines ...[4]int64) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "INSERT INTO stocktakes (note, version, created_at, updated_at) VALUES ('count', 1, ?1, ?1) RETURNING id", at).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range lines {
		exec(t, d, "INSERT INTO stocktake_lines (stocktake_id, line_no, item_id, expected, counted, line_cost, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)",
			id, i+1, l[0], l[1], l[2], l[3], at, at)
	}
	return id
}

func TestExportLinesHoldsEveryKindOfLineOnceInLedgerOrder(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	at := func(day, hour int) int64 { return utc(time.June, day, hour).UnixMilli() }

	// A purchase whose first line an edit removed and replaced.
	edited := boughtAt(t, d, at(2, 10), 1, 10, 500)
	exec(t, d, "UPDATE purchase_lines SET removed_at = ?, cause = 'edit', version = 2 WHERE purchase_id = ?", at(2, 11), edited)
	exec(t, d, "INSERT INTO purchase_lines (purchase_id, line_no, item_id, quantity, unit_cost, version, created_at, updated_at) VALUES (?, 2, 1, 8, 600, 2, ?, ?)",
		edited, at(2, 11), at(2, 11))
	exec(t, d, "UPDATE purchases SET version = 2 WHERE id = ?", edited)
	bought := boughtAt(t, d, at(2, 12), 2, 5, 200)

	sold := soldAt(t, d, at(3, 10), soldLine{itemID: 1, quantity: 3, cost: 300})
	exec(t, d, "UPDATE sale_lines SET refunded = 1, version = 2 WHERE sale_id = ?", sold)
	refunded := refundedAt(t, d, at(4, 10), sold, 1, 1)
	returned := returnedAt(t, d, at(5, 10), bought, 2)
	wasted := wastedAt(t, d, at(6, 10), 3, 2, 700)
	counted := countedLinesAt(t, d, at(7, 10), [4]int64{1, 5, 8, 900}, [4]int64{2, 4, 1, 300}, [4]int64{3, 2, 2, 0})

	// A sale one edit changed and then a void took away: only the line the
	// void removed is its own, marked voided.
	gone := soldAt(t, d, at(8, 10), soldLine{itemID: 1, quantity: 9, cost: 900}, soldLine{itemID: 2, quantity: 1, cost: 100})
	exec(t, d, "UPDATE sale_lines SET removed_at = ?, cause = 'edit', version = 2 WHERE sale_id = ? AND line_no = 1", at(8, 11), gone)
	exec(t, d, "UPDATE sale_lines SET removed_at = ?, cause = 'void', version = 3 WHERE sale_id = ? AND line_no = 2", at(8, 12), gone)
	exec(t, d, "UPDATE sales SET voided_at = ?, version = 3 WHERE id = ?", at(8, 12), gone)

	// Outside the period, on both sides.
	boughtAt(t, d, utc(time.May, 31, 23).UnixMilli(), 1, 1, 1)
	soldAt(t, d, utc(time.July, 1, 0).UnixMilli(), soldLine{itemID: 1, quantity: 1, cost: 1})

	got := mustExportLines(t, purchases, utc(time.June, 1, 0), utc(time.July, 1, 0))
	want := []string{
		fmt.Sprintf("purchase %d.2 item1 qty 8 expected - unit 600 total 4800", edited),
		fmt.Sprintf("purchase %d.1 item2 qty 5 expected - unit 200 total 1000", bought),
		fmt.Sprintf("sale %d.1 item1 qty 3 expected - unit 1500 total 4500", sold),
		fmt.Sprintf("refund %d.1 item1 qty 1 expected - unit 1500 total 1500", refunded),
		fmt.Sprintf("return %d.1 item2 qty 2 expected - unit 200 total 400", returned),
		fmt.Sprintf("waste %d.1 item3 qty 2 expected - unit - total 700", wasted),
		fmt.Sprintf("stocktake %d.1 item1 qty 8 expected 5 unit - total 900", counted),
		fmt.Sprintf("stocktake %d.2 item2 qty 1 expected 4 unit - total -300", counted),
		fmt.Sprintf("stocktake %d.3 item3 qty 2 expected 2 unit - total 0", counted),
		fmt.Sprintf("sale %d.2 item2 qty 1 expected - unit 1500 total 1500 voided", gone),
	}
	// The stocktake is dated after the waste, so it follows it.
	equalLines(t, "lines", exportRows(got), want)
	if first := got[0]; first.SKU != "A" || first.Name != "Item A" || !first.Date.Equal(utc(time.June, 2, 10)) {
		t.Errorf("first line = %+v, want item A dated 2 June 10:00", first)
	}
}

func TestExportLinesPutsDocumentsOfOneInstantInLedgerOrder(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	now := utc(time.June, 2, 12).UnixMilli()
	bought := boughtAt(t, d, now, 1, 10, 100)
	sold := soldAt(t, d, now, soldLine{itemID: 1, quantity: 2, cost: 200})
	refunded := refundedAt(t, d, now, sold, 1, 1)
	returned := returnedAt(t, d, now, bought, 1)
	wasted := wastedAt(t, d, now, 1, 1, 100)
	counted := countedLinesAt(t, d, now, [4]int64{1, 3, 2, 100})

	got := mustExportLines(t, purchases, utc(time.June, 1, 0), utc(time.June, 3, 0))
	var kinds []string
	for _, l := range got {
		kinds = append(kinds, fmt.Sprintf("%s %d", l.Kind, l.DocumentID))
	}
	equalLines(t, "order", kinds, []string{
		fmt.Sprintf("purchase %d", bought), fmt.Sprintf("stocktake %d", counted), fmt.Sprintf("sale %d", sold),
		fmt.Sprintf("refund %d", refunded), fmt.Sprintf("return %d", returned), fmt.Sprintf("waste %d", wasted),
	})
}

func TestExportLinesTakesTheDaysOfTheCallersTimeZone(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	// The 5th of June in UTC+3 runs from 21:00 UTC on the 4th to 21:00 on the 5th.
	local := time.FixedZone("plus3", 3*60*60)
	edge := func(day, hour, minute int, ms int) int64 {
		return time.Date(2026, time.June, day, hour, minute, 0, ms*1e6, time.UTC).UnixMilli()
	}
	soldAt(t, d, edge(4, 20, 59, 999), soldLine{itemID: 1, quantity: 1, cost: 1}) // the 4th, local
	soldAt(t, d, edge(4, 21, 0, 0), soldLine{itemID: 1, quantity: 2, cost: 1})    // the first instant of the 5th
	soldAt(t, d, edge(5, 20, 59, 999), soldLine{itemID: 1, quantity: 3, cost: 1}) // the last instant of the 5th
	soldAt(t, d, edge(5, 21, 0, 0), soldLine{itemID: 1, quantity: 4, cost: 1})    // the 6th, local

	from := time.Date(2026, time.June, 5, 0, 0, 0, 0, local)
	got := mustExportLines(t, purchases, from, from.AddDate(0, 0, 1))
	equalLines(t, "lines", exportRows(got), []string{
		"sale 2.1 item1 qty 2 expected - unit 1500 total 3000",
		"sale 3.1 item1 qty 3 expected - unit 1500 total 4500",
	})
}

func TestExportLinesIncludesADocumentDatedAfterNow(t *testing.T) {
	t.Parallel()
	d, purchases := openShop(t)
	now := time.Now()
	ahead := soldAt(t, d, now.Add(24*time.Hour).UnixMilli(), soldLine{itemID: 1, quantity: 1, cost: 1})
	soldAt(t, d, now.Add(96*time.Hour).UnixMilli(), soldLine{itemID: 1, quantity: 1, cost: 1})

	got := mustExportLines(t, purchases, now.Add(-48*time.Hour), now.Add(72*time.Hour))
	if len(got) != 1 || got[0].DocumentID != ahead {
		t.Errorf("lines = %v, want only sale %d, dated a day ahead", exportRows(got), ahead)
	}
}

func TestExportLinesOfAnEmptyShopIsEmpty(t *testing.T) {
	t.Parallel()
	_, purchases := openShop(t)
	got := mustExportLines(t, purchases, utc(time.January, 1, 0), utc(time.December, 31, 0))
	if got == nil || len(got) != 0 {
		t.Errorf("lines = %v, want an empty list", got)
	}
}

// This test changes maxExportLines, so it is not parallel.
func TestExportLinesRefusesMoreLinesThanTheCap(t *testing.T) {
	d, purchases := openShop(t)
	for day := 1; day <= 3; day++ {
		soldAt(t, d, utc(time.June, day, 12).UnixMilli(), soldLine{itemID: 1, quantity: 1, cost: 1})
	}
	defer func(old int) { maxExportLines = old }(maxExportLines)
	q := ExportLinesQuery{From: utc(time.June, 1, 0), To: utc(time.July, 1, 0)}

	maxExportLines = 3
	if got, err := purchases.ExportLines(t.Context(), q); err != nil || len(got) != 3 {
		t.Errorf("at the cap: %d lines, %v, want 3 and no error", len(got), err)
	}
	maxExportLines = 2
	if got, err := purchases.ExportLines(t.Context(), q); !errors.Is(err, ErrTooManyRows) || got != nil {
		t.Errorf("over the cap: %v, %v, want ErrTooManyRows and no lines", got, err)
	}
}
