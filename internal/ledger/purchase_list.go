package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	//go:embed queries/count_purchases.sql
	countPurchasesSQL string
	//go:embed queries/list_purchases.sql
	listPurchasesSQL string
	//go:embed queries/list_purchases_after.sql
	listPurchasesAfterSQL string
	//go:embed queries/suppliers.sql
	suppliersSQL string
)

// maxSearchLen is the longest search, in code points.
const maxSearchLen = 200

// ErrSearchTooLong refuses a search over 200 characters.
var ErrSearchTooLong = errors.New("a search is at most 200 characters")

// Filter picks the purchases or sales a list shows. Its zero value is every
// one that is not voided.
type Filter struct {
	// Q is searched for in the note, the supplier or client, and the
	// reference, and in the SKU and name of the items on the live lines,
	// ignoring ASCII case, after trimming; % _ and \ match themselves. Empty
	// is no search.
	Q string
	// ItemID keeps those with a live line of this item; 0 is any.
	ItemID int64
	// From and To keep those made from the UTC calendar day of From to that
	// of To, both days included. A zero time is no bound.
	From, To time.Time
	// MadeBy keeps those whose first action was this user's; 0 is any. One
	// with no first action in the audit is never kept.
	MadeBy int64
	// IncludeVoided lists voided ones too.
	IncludeVoided bool
}

// args are the filter's parameters ?1 to ?6 of the list queries.
func (f Filter) args() ([]any, error) {
	q := strings.TrimSpace(f.Q)
	if utf8.RuneCountInString(q) > maxSearchLen {
		return nil, ErrSearchTooLong
	}
	var pattern, item, from, to, madeBy any
	if q != "" {
		pattern = "%" + likeEscaper.Replace(lowerASCII(q)) + "%"
	}
	if f.ItemID != 0 {
		item = f.ItemID
	}
	if !f.From.IsZero() {
		from = dayStart(f.From).UnixMilli()
	}
	if !f.To.IsZero() {
		to = dayStart(f.To).AddDate(0, 0, 1).UnixMilli()
	}
	if f.MadeBy != 0 {
		madeBy = f.MadeBy
	}
	return []any{pattern, item, from, to, madeBy, f.IncludeVoided}, nil
}

// dayStart is midnight UTC of t's UTC calendar day.
func dayStart(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Cursor is the position of a row in the newest-first list: the row's
// creation time and ID. A list after the zero Cursor starts at the newest.
type Cursor struct {
	CreatedAt time.Time
	ID        int64
}

// PurchaseRow is a purchase as a list shows it. Total is in minor units and
// Lines counts the lines the purchase holds: the live ones, or for a voided
// purchase those its void removed. MadeByID is 0 and MadeByName
// empty where the audit has no first action. VoidedAt is the zero time while
// the purchase is live. Returned is in minor units: the returned units of the
// lines that are not removed at their unit cost, a voided purchase keeping what
// it held. IsFullyReturned is true for a live purchase with a line and every
// unit of every line returned.
type PurchaseRow struct {
	ID              int64
	Supplier        string
	Reference       string
	Lines           int
	Total           int64
	Returned        int64
	IsFullyReturned bool
	MadeByID        int64
	MadeByName      string
	CreatedAt       time.Time
	VoidedAt        time.Time
}

// List returns a page of the purchases f picks, newest first by creation time
// and then ID, and how many it picks in all. A search over 200 characters is
// refused with ErrSearchTooLong.
//
// The page and the total come from one statement. Only a page past the end
// has no row to carry the total, and then a second statement counts.
func (s *Purchases) List(ctx context.Context, f Filter, offset, limit int) ([]PurchaseRow, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list purchases: offset %d and limit %d are out of range", offset, limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, 0, fmt.Errorf("list purchases: %w", err)
	}
	rows, total, err := s.listPage(ctx, listPurchasesSQL, true, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list purchases: %w", err)
	}
	if len(rows) == 0 && offset > 0 {
		if err := s.db.QueryRowContext(ctx, countPurchasesSQL, args...).Scan(&total); err != nil {
			return nil, 0, fmt.Errorf("count purchases: %w", err)
		}
	}
	return rows, total, nil
}

// ListAfter returns up to limit of the purchases f picks that come after
// the cursor, newest first. The zero Cursor starts at the newest. A search
// over 200 characters is refused with ErrSearchTooLong.
func (s *Purchases) ListAfter(ctx context.Context, f Filter, after Cursor, limit int) ([]PurchaseRow, error) {
	if limit < 1 {
		return nil, fmt.Errorf("list purchases: limit %d is out of range", limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, fmt.Errorf("list purchases: %w", err)
	}
	createdAt, id := after.CreatedAt.UnixMilli(), after.ID
	if after == (Cursor{}) {
		// Past the newest possible row.
		createdAt, id = 1<<62, 1<<62
	}
	rows, _, err := s.listPage(ctx, listPurchasesAfterSQL, false, append(args, createdAt, id, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list purchases: %w", err)
	}
	return rows, nil
}

// Suppliers returns the suppliers of the purchases made so far, voided ones
// included: one for each name ignoring ASCII case, spelt as the latest
// purchase that used it spelt it, ordered ignoring case, at most 500.
func (s *Purchases) Suppliers(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, suppliersSQL)
	if err != nil {
		return nil, fmt.Errorf("list suppliers: %w", err)
	}
	defer rows.Close()
	suppliers := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("list suppliers: %w", err)
		}
		suppliers = append(suppliers, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list suppliers: %w", err)
	}
	return suppliers, nil
}

// listPage runs query, whose columns are list_purchases.sql's, the last one
// only if withTotal. The total is 0 for a page with no rows.
func (s *Purchases) listPage(ctx context.Context, query string, withTotal bool, args ...any) ([]PurchaseRow, int, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []PurchaseRow{}
	var total int
	for rows.Next() {
		var r PurchaseRow
		var supplier, reference, madeByName sql.NullString
		var madeByID, voided sql.NullInt64
		var created int64
		dest := []any{&r.ID, &supplier, &reference, &r.Lines, &r.Total, &r.Returned, &r.IsFullyReturned, &madeByID, &madeByName, &created, &voided}
		if withTotal {
			dest = append(dest, &total)
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, 0, err
		}
		r.Supplier, r.Reference, r.MadeByName = supplier.String, reference.String, madeByName.String
		r.MadeByID = madeByID.Int64
		r.CreatedAt = time.UnixMilli(created)
		if voided.Valid {
			r.VoidedAt = time.UnixMilli(voided.Int64)
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// likeEscaper makes text match itself in a LIKE pattern with ESCAPE '\'.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// lowerASCII folds A to Z only, as SQLite's lower() does.
func lowerASCII(s string) string {
	return strings.Map(func(c rune) rune {
		if 'A' <= c && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}, s)
}
