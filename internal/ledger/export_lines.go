package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"
)

//go:embed queries/export_lines.sql
var exportLinesSQL string

// maxExportLines is the most lines one export holds. Only tests change it.
var maxExportLines = 100000

// ErrTooManyRows means more lines match than an export holds.
var ErrTooManyRows = errors.New("too many lines to export; choose a shorter period")

// ExportLinesQuery picks the documents dated from From, the first instant of
// the first day, up to but not including To, the first instant after the last.
type ExportLinesQuery struct {
	From, To time.Time
}

// ExportLine is one line of a document. Kind is "purchase", "return", "sale",
// "refund", "waste" or "stocktake". Quantity is the counted quantity of a
// stocktake line, whose Expected is the count the books held and nil on other
// kinds. UnitAmount is a purchase line's unit cost, a sale line's unit price,
// a refund's unit price of the sale line it names or a return's unit cost of
// the purchase line it names, and nil for a waste or stocktake line. Total is
// quantity times unit amount, a waste line's cost, or a stocktake line's cost
// difference, positive when more was counted than expected. Voided says the
// document is voided. Money is in minor units.
type ExportLine struct {
	Kind       string
	DocumentID int64
	LineNo     int64
	Date       time.Time
	ItemID     int64
	SKU        string
	Name       string
	Quantity   int64
	Expected   *int64
	UnitAmount *int64
	Total      int64
	Voided     bool
}

// ExportLines are lines in ledger order: by date, then kind (purchase,
// stocktake, sale, refund, return, waste), document and line number.
type ExportLines []ExportLine

// ExportLines returns every line of the documents in q's period, voided
// documents' lines included and marked, in one read-only transaction. More
// than 100000 lines are refused with ErrTooManyRows.
func (s *Purchases) ExportLines(ctx context.Context, q ExportLinesQuery) (ExportLines, error) {
	// A read-only transaction takes no write lock.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("export lines: %w", err)
	}
	defer tx.Rollback() // nothing was written, so there is nothing to commit

	rows, err := tx.QueryContext(ctx, exportLinesSQL, q.From.UnixMilli(), q.To.UnixMilli(), maxExportLines+1)
	if err != nil {
		return nil, fmt.Errorf("export lines: %w", err)
	}
	defer rows.Close()
	out := ExportLines{}
	for rows.Next() {
		var l ExportLine
		var at int64
		var expected, unit sql.NullInt64
		if err := rows.Scan(&l.Kind, &l.DocumentID, &l.LineNo, &at, &l.Voided, &l.ItemID, &l.SKU, &l.Name,
			&l.Quantity, &expected, &unit, &l.Total); err != nil {
			return nil, fmt.Errorf("export lines: %w", err)
		}
		l.Date = time.UnixMilli(at)
		if expected.Valid {
			l.Expected = &expected.Int64
		}
		if unit.Valid {
			l.UnitAmount = &unit.Int64
		}
		if len(out) == maxExportLines {
			return nil, ErrTooManyRows
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("export lines: %w", err)
	}
	return out, nil
}
