package audit

import (
	"context"
	"database/sql"

	"github.com/AhmdSkr/invend/internal/db"
)

// countingQuerier counts the statements run through it.
type countingQuerier struct {
	querier
	n *int
}

func (c countingQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	*c.n++
	return c.querier.QueryContext(ctx, query, args...)
}

func (c countingQuerier) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	*c.n++
	return c.querier.QueryRowContext(ctx, query, args...)
}

// NewCountingLog returns a Log over d and a pointer to the number of
// statements it has run.
func NewCountingLog(d *db.DB) (*Log, *int) {
	n := new(int)
	return &Log{db: countingQuerier{querier: d, n: n}}, n
}
