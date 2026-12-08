package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"
)

var (
	//go:embed queries/count_sales.sql
	countSalesSQL string
	//go:embed queries/list_sales.sql
	listSalesSQL string
	//go:embed queries/list_sales_after.sql
	listSalesAfterSQL string
	//go:embed queries/clients.sql
	clientsSQL string
)

// SaleRow is a sale as a list shows it. Total is in minor units and Lines
// counts the lines the sale holds: the live ones, or for a voided sale those
// its void removed. MadeByID is 0 and MadeByName empty
// where the audit has no first action. VoidedAt is the zero time while the
// sale is live. Refunded is in minor units: the refunded units of the lines
// that are not removed at their unit price, a voided sale keeping what it
// held. IsFullyRefunded is true for a live sale with a line and every unit of
// every line refunded.
type SaleRow struct {
	ID              int64
	Client          string
	Reference       string
	Lines           int
	Total           int64
	Refunded        int64
	IsFullyRefunded bool
	MadeByID        int64
	MadeByName      string
	CreatedAt       time.Time
	VoidedAt        time.Time
}

// List returns a page of the sales f picks, newest first by creation time and
// then ID, and how many it picks in all. A search over 200 characters is
// refused with ErrSearchTooLong.
//
// The page and the total come from one statement. Only a page past the end
// has no row to carry the total, and then a second statement counts.
func (s *Sales) List(ctx context.Context, f Filter, offset, limit int) ([]SaleRow, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list sales: offset %d and limit %d are out of range", offset, limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, 0, fmt.Errorf("list sales: %w", err)
	}
	rows, total, err := s.listPage(ctx, listSalesSQL, true, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list sales: %w", err)
	}
	if len(rows) == 0 && offset > 0 {
		if err := s.db.QueryRowContext(ctx, countSalesSQL, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count sales: %w", err)
		}
	}
	return rows, total, nil
}

// ListAfter returns up to limit of the sales f picks that come after the
// cursor, newest first. The zero Cursor starts at the newest. A search over
// 200 characters is refused with ErrSearchTooLong.
func (s *Sales) ListAfter(ctx context.Context, f Filter, after Cursor, limit int) ([]SaleRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list sales: limit %d is out of range", limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, fmt.Errorf("list sales: %w", err)
	}
	createdAt, id := after.CreatedAt.UnixMilli(), after.ID
	if after == (Cursor{}) {
		// Past the newest possible row.
		createdAt, id = 1<<62, 1<<62
	}
	rows, _, err := s.listPage(ctx, listSalesAfterSQL, false, append(args, createdAt, id, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list sales: %w", err)
	}
	return rows, nil
}

// Clients returns the clients of the sales made so far, voided ones included:
// one for each name ignoring ASCII case, spelt as the latest sale that used it
// spelt it, ordered ignoring case, at most 500.
func (s *Sales) Clients(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, clientsSQL)
	if err != nil {
		return nil, fmt.Errorf("list clients: %w", err)
	}
	defer rows.Close()
	clients := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list clients: %w", err)
		}
		clients = append(clients, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list clients: %w", err)
	}
	return clients, nil
}

// listPage runs query, whose columns are list_sales.sql's, the last one only
// if withTotal. The total is 0 for a page with no rows.
func (s *Sales) listPage(ctx context.Context, query string, withTotal bool, args ...any) ([]SaleRow, int, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []SaleRow{}
	var total int
	for rows.Next() {
		var r SaleRow
		var client, reference, madeByName sql.NullString
		var madeByID, voided sql.NullInt64
		var created int64
		dest := []any{&r.ID, &client, &reference, &r.Lines, &r.Total, &r.Refunded, &r.IsFullyRefunded, &madeByID, &madeByName, &created, &voided}
		if withTotal {
			dest = append(dest, &total)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, err
		}
		r.Client, r.Reference, r.MadeByName = client.String, reference.String, madeByName.String
		r.MadeByID = madeByID.Int64
		r.CreatedAt = time.UnixMilli(created)
		if voided.Valid {
			r.VoidedAt = time.UnixMilli(voided.Int64)
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}
