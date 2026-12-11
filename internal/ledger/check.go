package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/check_items.sql
	checkItemsSQL string
	//go:embed queries/check_view_sums.sql
	checkViewSumsSQL string
	//go:embed queries/check_lines.sql
	checkLinesSQL string
)

// Comparison names what a Mismatch compared.
type Comparison string

// The comparisons Check makes. Each says what a Mismatch's Stored and
// Expected hold.
const (
	// ComparisonQuantity is an item's stored quantity against the one a
	// replay of its documents ends with.
	ComparisonQuantity Comparison = "stock_quantity"
	// ComparisonValue is an item's stored value against the one a replay of
	// its documents ends with, both in minor units.
	ComparisonValue Comparison = "stock_value"
	// ComparisonLineCost is the stored cost of a sale, waste or stocktake line
	// against the replayed one, both in minor units.
	ComparisonLineCost Comparison = "line_cost"
	// ComparisonRefunded is what a sale line says was refunded against the sum
	// of its live refund lines.
	ComparisonRefunded Comparison = "refunded"
	// ComparisonReturned is what a purchase line says was returned against the
	// sum of its live return lines.
	ComparisonReturned Comparison = "returned"
	// ComparisonCorrectedSum is an item's stored quantity against the sum of
	// its rows in the corrected ledger, which is Expected.
	ComparisonCorrectedSum Comparison = "corrected_sum"
	// ComparisonRecordedSum is an item's stored quantity against the sum of
	// its rows in the recorded ledger, which is Expected.
	ComparisonRecordedSum Comparison = "recorded_sum"
	// ComparisonRefusedRow is a line the replay cannot take, such as one that
	// takes the stock below zero. Stored and Expected are 0 and Reason says
	// why.
	ComparisonRefusedRow Comparison = "refused_row"
)

// Mismatch is one thing stored differently from what the documents give.
// DocumentKind, DocumentID, LineNo and At, the document's date, name the line
// compared, and are zero for a comparison of the item as a whole. Unit is
// empty for an item with none.
//
// Reason is set on a ComparisonRefusedRow alone. It is a *ShortfallError, a
// *NoAverageError or a *TimelineLimitError, or else wraps the costing error
// that refused the row, costing.ErrRefundTarget for a refund whose sale line
// is not before it.
type Mismatch struct {
	ItemID       int64
	SKU          string
	Name         string
	Unit         string
	Comparison   Comparison
	DocumentKind string
	DocumentID   int64
	LineNo       int
	At           time.Time
	Stored       int64
	Expected     int64
	Reason       error
}

// Report is what Check found: how many items it checked, the currency the
// amounts are minor units of, when HasCurrency says one is set, and every
// mismatch, by item ID. An item's own comparisons come first, then those of
// its lines in ledger order.
type Report struct {
	ItemsChecked int
	Currency     currency.Currency
	HasCurrency  bool
	Mismatches   []Mismatch
}

// checkedItem is an item to check, with the stock stored for it.
type checkedItem struct {
	ID     int64
	SKU    string
	Name   string
	Unit   string
	Stored costing.Stock
}

// mismatch is m as a mismatch of the item.
func (it checkedItem) mismatch(m Mismatch) Mismatch {
	m.ItemID, m.SKU, m.Name, m.Unit = it.ID, it.SKU, it.Name, it.Unit
	return m
}

// refusal is the row of a timeline a replay stopped at, by index, and why.
type refusal struct {
	Row    int
	Reason error
}

// Check replays every item's documents, archived items too, and returns
// everything stored differently from what they give: stock and value, the
// costs of sale, waste and stocktake lines, the refunded and returned counts,
// and the sums of both ledger views. Only live lines are compared. Where the
// replay refuses a line, that line is reported, the costs before it are still
// compared, and the item's later costs and replayed stock are not.
//
// It reads in one transaction, so everything is from one moment, and writes
// nothing. A mismatch is not an error; an error means the check did not
// finish.
func Check(ctx context.Context, d *db.DB) (Report, error) {
	// A read-only transaction takes no write lock, whichever way d was opened.
	tx, err := d.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Report{}, fmt.Errorf("check ledger: %w", err)
	}
	defer tx.Rollback() // nothing was written, so there is nothing to commit

	cur, hasCurrency, err := readCurrency(ctx, tx)
	if err != nil {
		return Report{}, fmt.Errorf("check ledger: %w", err)
	}
	items, err := loadCheckedItems(ctx, tx)
	if err != nil {
		return Report{}, fmt.Errorf("check ledger: %w", err)
	}
	report := Report{ItemsChecked: len(items), Currency: cur, HasCurrency: hasCurrency, Mismatches: []Mismatch{}}
	for _, it := range items {
		found, err := checkItem(ctx, tx, it)
		if err != nil {
			return Report{}, fmt.Errorf("check item %d: %w", it.ID, err)
		}
		report.Mismatches = append(report.Mismatches, found...)
	}
	return report, nil
}

// loadCheckedItems reads every item, by ID.
func loadCheckedItems(ctx context.Context, q db.Querier) ([]checkedItem, error) {
	rows, err := q.QueryContext(ctx, checkItemsSQL)
	if err != nil {
		return nil, fmt.Errorf("read items: %w", err)
	}
	defer rows.Close()
	out := []checkedItem{}
	for rows.Next() {
		var it checkedItem
		if err := rows.Scan(&it.ID, &it.SKU, &it.Name, &it.Unit, &it.Stored.Quantity, &it.Stored.Value); err != nil {
			return nil, fmt.Errorf("read items: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read items: %w", err)
	}
	return out, nil
}

// checkItem returns the item's mismatches, its own first and then its lines'
// in ledger order.
func checkItem(ctx context.Context, q db.Querier, it checkedItem) ([]Mismatch, error) {
	timeline, err := loadTimeline(ctx, q, it.ID)
	if err != nil {
		return nil, err
	}
	replayed, refused, err := replayUntilRefused(it.ID, timeline)
	if err != nil {
		return nil, err
	}

	found := []Mismatch{}
	// A replay that stopped early did not reach the item's stock.
	if refused == nil {
		found = appendDiffering(found, it.mismatch(Mismatch{
			Comparison: ComparisonQuantity, Stored: it.Stored.Quantity, Expected: replayed.Stock.Quantity,
		}))
		found = appendDiffering(found, it.mismatch(Mismatch{
			Comparison: ComparisonValue, Stored: it.Stored.Value, Expected: replayed.Stock.Value,
		}))
	}
	var corrected, recorded int64
	if err := q.QueryRowContext(ctx, checkViewSumsSQL, it.ID).Scan(&corrected, &recorded); err != nil {
		return nil, fmt.Errorf("add up ledger views: %w", err)
	}
	found = appendDiffering(found, it.mismatch(Mismatch{
		Comparison: ComparisonCorrectedSum, Stored: it.Stored.Quantity, Expected: corrected,
	}))
	found = appendDiffering(found, it.mismatch(Mismatch{
		Comparison: ComparisonRecordedSum, Stored: it.Stored.Quantity, Expected: recorded,
	}))

	lines, err := checkLines(ctx, q, it)
	if err != nil {
		return nil, err
	}
	// replayed.Costs holds the costs of the rows before any refused one.
	for i, cost := range replayed.Costs {
		r := timeline[i]
		isCosted := r.Kind == kindSale || r.Kind == kindWaste || r.Kind == kindStocktake
		if !isCosted {
			continue
		}
		lines = appendDiffering(lines, it.mismatch(rowMismatch(r, Mismatch{
			Comparison: ComparisonLineCost, Stored: r.LineCost, Expected: cost,
		})))
	}
	if refused != nil {
		lines = append(lines, it.mismatch(rowMismatch(timeline[refused.Row], Mismatch{
			Comparison: ComparisonRefusedRow, Reason: refused.Reason,
		})))
	}
	slices.SortStableFunc(lines, func(a, b Mismatch) int { return compareTimeline(placeOf(a), placeOf(b)) })
	return append(found, lines...), nil
}

// appendDiffering appends m if what it stores is not what is expected.
func appendDiffering(found []Mismatch, m Mismatch) []Mismatch {
	if m.Stored == m.Expected {
		return found
	}
	return append(found, m)
}

// rowMismatch is m as a mismatch of the timeline row's line.
func rowMismatch(r timelineRow, m Mismatch) Mismatch {
	m.DocumentKind, m.DocumentID, m.LineNo, m.At = r.Kind, r.DocumentID, r.LineNo, time.UnixMilli(r.At)
	return m
}

// placeOf is where the line of m sits in a timeline.
func placeOf(m Mismatch) timelineRow {
	return timelineRow{Kind: m.DocumentKind, DocumentID: m.DocumentID, LineNo: m.LineNo, At: m.At.UnixMilli()}
}

// checkLines returns the item's lines that are stored wrongly in a way no
// replay is needed to tell, in no particular order.
func checkLines(ctx context.Context, q db.Querier, it checkedItem) ([]Mismatch, error) {
	rows, err := q.QueryContext(ctx, checkLinesSQL, it.ID)
	if err != nil {
		return nil, fmt.Errorf("check lines: %w", err)
	}
	defer rows.Close()
	out := []Mismatch{}
	for rows.Next() {
		var r timelineRow
		var m Mismatch
		if err := rows.Scan(&m.Comparison, &r.Kind, &r.DocumentID, &r.LineNo, &r.At, &m.Stored, &m.Expected); err != nil {
			return nil, fmt.Errorf("check lines: %w", err)
		}
		out = append(out, it.mismatch(rowMismatch(r, m)))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("check lines: %w", err)
	}
	return out, nil
}

// replayUntilRefused replays the item's timeline as far as it goes. With no
// refusal the result is that of the whole timeline. Otherwise it is that of
// the rows before the refused one, which the refusal names.
func replayUntilRefused(itemID int64, rows []timelineRow) (costing.Result, *refusal, error) {
	var refused *refusal
	in, err := costingRows(itemID, rows)
	if err != nil {
		// costingRows does not say which row it refused: it is the last of the
		// shortest start of the timeline that it still refuses.
		i := sort.Search(len(rows), func(i int) bool {
			_, err := costingRows(itemID, rows[:i+1])
			return err != nil
		})
		if i >= len(rows) {
			return costing.Result{}, nil, err
		}
		refused = &refusal{Row: i, Reason: costingRowReason(rows[i], err)}
		if in, err = costingRows(itemID, rows[:i]); err != nil {
			return costing.Result{}, nil, err
		}
	}

	res, err := costing.Replay(in)
	if err == nil {
		return res, refused, nil
	}
	// A row before the one costingRows refused may be refused first.
	i, ok := replayRefusedAt(err)
	if !ok || i < 0 || i >= len(in) {
		return costing.Result{}, nil, fmt.Errorf("replay item %d: %w", itemID, err)
	}
	refused = &refusal{Row: i, Reason: replayError(itemID, rows[:len(in)], err)}
	res, err = costing.Replay(in[:i])
	if err != nil {
		return costing.Result{}, nil, fmt.Errorf("replay item %d up to row %d: %w", itemID, i, err)
	}
	return res, refused, nil
}

// costingRowReason is why costingRows refused the row r with err.
func costingRowReason(r timelineRow, err error) error {
	if r.Kind != kindRefund {
		return err
	}
	return fmt.Errorf("%w: line %d of sale %d is not before the refund",
		costing.ErrRefundTarget, r.TargetLineNo, r.TargetDocumentID)
}

// replayRefusedAt is the index of the row a replay refused with err, and false
// when err names none.
func replayRefusedAt(err error) (int, bool) {
	if se, ok := errors.AsType[*costing.ShortError](err); ok {
		return se.Row, true
	}
	if re, ok := errors.AsType[*costing.RowError](err); ok {
		return re.Row, true
	}
	return 0, false
}
