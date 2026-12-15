package ledger

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Breakdown is what one row of a report stands for.
type Breakdown string

// The breakdowns a report can have.
const (
	BreakdownItem     Breakdown = "item"
	BreakdownDay      Breakdown = "day"
	BreakdownCategory Breakdown = "category"
)

// ErrBadBreakdown refuses a breakdown a report does not have.
var ErrBadBreakdown = errors.New("the report cannot be broken down that way")

// noCategory is what a report calls the items that have no category.
const noCategory = "No category"

// bounds are the period's start and end in Unix milliseconds.
func (q ReportPeriod) bounds() (from, to int64) {
	return q.From.UnixMilli(), q.To.UnixMilli()
}

// calendar is the days of the period, as a series names them.
func (q ReportPeriod) calendar() calendar {
	return calendar{group: GroupDay, loc: q.Location}
}

// days are the days of the period, oldest first, each as calendar names it.
func (q ReportPeriod) days() []time.Time {
	c := q.calendar()
	last := c.periodOf(q.To.Add(-time.Millisecond))
	out := []time.Time{}
	for day := c.periodOf(q.From); !day.After(last); day = c.next(day) {
		out = append(out, day)
	}
	return out
}

// readOnly runs read in one read-only transaction, so that what it reads is
// from one moment. what names the report in errors.
func (s *Purchases) readOnly(ctx context.Context, what string, read func(tx *sql.Tx) error) error {
	// A read-only transaction takes no write lock.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("read %s: %w", what, err)
	}
	defer tx.Rollback() // nothing was written, so there is nothing to commit
	if err := read(tx); err != nil {
		return fmt.Errorf("read %s: %w", what, err)
	}
	return nil
}

// categoryArg is the parameter for a category filter, matched exactly as given:
// NULL for none.
func categoryArg(category string) any {
	if c := category; c != "" {
		return c
	}
	return nil
}

// compareNames orders by name ignoring ASCII case, then ID.
func compareNames(nameA string, idA int64, nameB string, idB int64) int {
	if c := strings.Compare(lowerASCII(nameA), lowerASCII(nameB)); c != 0 {
		return c
	}
	return cmp.Compare(idA, idB)
}
