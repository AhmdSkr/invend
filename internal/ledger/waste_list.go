package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"
)

var (
	//go:embed queries/count_wastes.sql
	countWastesSQL string
	//go:embed queries/list_wastes.sql
	listWastesSQL string
	//go:embed queries/list_wastes_after.sql
	listWastesAfterSQL string
)

// WasteRow is a waste as a list shows it. TotalCost is in minor units and
// Lines counts the lines the waste holds: the live ones, or for a voided
// waste those its void removed. MadeByID is 0 and MadeByName empty where the
// audit has no first action. VoidedAt is the zero time while the waste is
// live.
type WasteRow struct {
	ID         int64
	Note       string
	Lines      int
	TotalCost  int64
	MadeByID   int64
	MadeByName string
	CreatedAt  time.Time
	VoidedAt   time.Time
}

// List returns a page of the wastes f picks, newest first by creation time
// and then ID, and how many it picks in all. A search over 200 characters is
// refused with ErrSearchTooLong.
//
// The page and the total come from one statement. Only a page past the end
// has no row to carry the total, and then a second statement counts.
func (s *Wastes) List(ctx context.Context, f Filter, offset, limit int) ([]WasteRow, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list wastes: offset %d and limit %d are out of range", offset, limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, 0, fmt.Errorf("list wastes: %w", err)
	}
	rows, total, err := s.listPage(ctx, listWastesSQL, true, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list wastes: %w", err)
	}
	if len(rows) == 0 && offset > 0 {
		if err := s.db.QueryRowContext(ctx, countWastesSQL, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count wastes: %w", err)
		}
	}
	return rows, total, nil
}

// ListAfter returns up to limit of the wastes f picks that come after the
// cursor, newest first. The zero Cursor starts at the newest. A search over
// 200 characters is refused with ErrSearchTooLong.
func (s *Wastes) ListAfter(ctx context.Context, f Filter, after Cursor, limit int) ([]WasteRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list wastes: limit %d is out of range", limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, fmt.Errorf("list wastes: %w", err)
	}
	createdAt, id := after.CreatedAt.UnixMilli(), after.ID
	if after == (Cursor{}) {
		// Past the newest possible row.
		createdAt, id = 1<<62, 1<<62
	}
	rows, _, err := s.listPage(ctx, listWastesAfterSQL, false, append(args, createdAt, id, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list wastes: %w", err)
	}
	return rows, nil
}

// listPage runs query, whose columns are list_wastes.sql's, the last one only
// if withTotal. The total is 0 for a page with no rows.
func (s *Wastes) listPage(ctx context.Context, query string, withTotal bool, args ...any) ([]WasteRow, int, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []WasteRow{}
	var total int
	for rows.Next() {
		var r WasteRow
		var madeByName sql.NullString
		var madeByID, voided sql.NullInt64
		var created int64
		dest := []any{&r.ID, &r.Note, &r.Lines, &r.TotalCost, &madeByID, &madeByName, &created, &voided}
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
