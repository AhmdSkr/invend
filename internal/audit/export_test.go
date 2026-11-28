package audit

import (
	"context"
	"database/sql"

	"github.com/AhmdSkr/invend/internal/db"
)

// countingQuerier counts the statements run through it.
type countingQuerier struct {
	db.Querier
	n *int
}

func (c countingQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	*c.n++
	return c.Querier.QueryContext(ctx, query, args...)
}

func (c countingQuerier) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	*c.n++
	return c.Querier.QueryRowContext(ctx, query, args...)
}

// NewCountingLog returns a Log over d and a pointer to the number of
// statements it has run.
func NewCountingLog(d *db.DB) (*Log, *int) {
	n := new(int)
	return &Log{db: countingQuerier{Querier: d, n: n}}, n
}
