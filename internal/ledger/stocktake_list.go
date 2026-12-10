package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"
)

var (
	//go:embed queries/count_stocktakes.sql
	countStocktakesSQL string
	//go:embed queries/list_stocktakes.sql
	listStocktakesSQL string
	//go:embed queries/list_stocktakes_after.sql
	listStocktakesAfterSQL string
)

// StocktakeRow is a stocktake as a list shows it. Lines counts the lines the
// stocktake holds: the live ones, or for a voided stocktake those its void
// removed. MadeByID is 0 and MadeByName empty where the audit has no first
// action. VoidedAt is the zero time while the stocktake is live. It shows no
// cost.
type StocktakeRow struct {
	ID         int64
	Note       string
	Lines      int
	MadeByID   int64
	MadeByName string
	CreatedAt  time.Time
	VoidedAt   time.Time
}

// List returns a page of the stocktakes f picks, newest first by creation time
// and then ID, and how many it picks in all. A search over 200 characters is
// refused with ErrSearchTooLong.
//
// The page and the total come from one statement. Only a page past the end
// has no row to carry the total, and then a second statement counts.
func (s *Stocktakes) List(ctx context.Context, f Filter, offset, limit int) ([]StocktakeRow, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list stocktakes: offset %d and limit %d are out of range", offset, limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, 0, fmt.Errorf("list stocktakes: %w", err)
	}
	rows, total, err := s.listPage(ctx, listStocktakesSQL, true, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list stocktakes: %w", err)
	}
	if len(rows) == 0 && offset > 0 {
		if err := s.db.QueryRowContext(ctx, countStocktakesSQL, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count stocktakes: %w", err)
		}
	}
	return rows, total, nil
}

// ListAfter returns up to limit of the stocktakes f picks that come after the
// cursor, newest first. The zero Cursor starts at the newest. A search over
// 200 characters is refused with ErrSearchTooLong.
func (s *Stocktakes) ListAfter(ctx context.Context, f Filter, after Cursor, limit int) ([]StocktakeRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list stocktakes: limit %d is out of range", limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, fmt.Errorf("list stocktakes: %w", err)
	}
	createdAt, id := after.CreatedAt.UnixMilli(), after.ID
	if after == (Cursor{}) {
		// Past the newest possible row.
		createdAt, id = 1<<62, 1<<62
	}
	rows, _, err := s.listPage(ctx, listStocktakesAfterSQL, false, append(args, createdAt, id, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list stocktakes: %w", err)
	}
	return rows, nil
}

// listPage runs query, whose columns are list_stocktakes.sql's, the last one only
// if withTotal. The total is 0 for a page with no rows.
func (s *Stocktakes) listPage(ctx context.Context, query string, withTotal bool, args ...any) ([]StocktakeRow, int, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []StocktakeRow{}
	var total int
	for rows.Next() {
		var r StocktakeRow
		var madeByName sql.NullString
		var madeByID, voided sql.NullInt64
		var created int64
		dest := []any{&r.ID, &r.Note, &r.Lines, &madeByID, &madeByName, &created, &voided}
		if withTotal {
			dest = append(dest, &total)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, err
		}
		r.MadeByName = madeByName.String
		r.MadeByID = madeByID.Int64
		r.CreatedAt = time.UnixMilli(created)
		if voided.Valid {
			r.VoidedAt = time.UnixMilli(voided.Int64)
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}
