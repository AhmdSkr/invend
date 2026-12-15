package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
	"unicode/utf8"
)

//go:embed queries/report_movement.sql
var reportMovementSQL string

// StockMovementQuery says which report to read. Category is matched exactly
// and Search is looked for in the SKU and name, ignoring ASCII case, % _ and
// \ matching themselves; each is ignored when empty.
type StockMovementQuery struct {
	ReportPeriod
	Category string
	Search   string
}

// StockMovementRow is how one item's stock moved over the period. Opening is
// the quantity at its start and Closing the quantity at its end. Bought is
// purchases less returns, Sold sales less refunds as a negative number, and
// Other the waste and stocktake changes, signed. Opening + Bought + Sold +
// Other is Closing.
type StockMovementRow struct {
	ItemID    int64
	SKU, Name string
	Opening   int64
	Bought    int64
	Sold      int64
	Other     int64
	Closing   int64
}

// StockMovementReport is a row for each item that held stock at the start
// of the period or moved in it, and the sum of each column.
type StockMovementReport struct {
	Rows   []StockMovementRow
	Totals StockMovementRow
}

// StockMovement returns how the stock of every item moved over the period,
// from the corrected ledger, each document counted on its own date, by name
// ignoring ASCII case, then ID. Items with no movement and nothing at the
// start are left out. It reads in one read-only transaction. A search
// over 200 characters is refused.
func (s *Purchases) StockMovement(ctx context.Context, q StockMovementQuery) (StockMovementReport, error) {
	if err := q.check(); err != nil {
		return StockMovementReport{}, fmt.Errorf("read stock movement: %w", err)
	}
	var pattern any
	if text := strings.TrimSpace(q.Search); text != "" {
		if utf8.RuneCountInString(text) > maxReportSearchLen {
			return StockMovementReport{}, fmt.Errorf("read stock movement: the search is at most %d characters", maxReportSearchLen)
		}
		pattern = "%" + likeEscaper.Replace(lowerASCII(text)) + "%"
	}
	from, to := q.bounds()
	out := StockMovementReport{Rows: []StockMovementRow{}}
	err := s.readOnly(ctx, "stock movement", func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, reportMovementSQL, from, to, categoryArg(q.Category), pattern)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r StockMovementRow
			if err := rows.Scan(&r.ItemID, &r.SKU, &r.Name, &r.Opening, &r.Bought, &r.Sold, &r.Other, &r.Closing); err != nil {
				return err
			}
			out.Rows = append(out.Rows, r)
		}
		return rows.Err()
	})
	if err != nil {
		return StockMovementReport{}, err
	}
	for _, r := range out.Rows {
		out.Totals.Opening += r.Opening
		out.Totals.Bought += r.Bought
		out.Totals.Sold += r.Sold
		out.Totals.Other += r.Other
		out.Totals.Closing += r.Closing
	}
	return out, nil
}

// maxReportSearchLen is the longest search of a report, in code points, as
// the items list has it.
const maxReportSearchLen = 200
