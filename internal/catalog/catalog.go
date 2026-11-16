// Package catalog stores what Invend sells: items, with their tags and
// listed prices, and the deployment's currency those prices are in.
package catalog

import (
	"context"
	"database/sql"
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/AhmdSkr/invend/internal/db"
)

// ErrStale means what the caller read has changed since, so the write was
// refused and nothing changed.
var ErrStale = errors.New("this changed since it was loaded; reload and try again")

// inTx runs f in a transaction and commits if f succeeds. Transactions take
// the write lock at BEGIN, so what f reads stays true until it commits.
func inTx(ctx context.Context, d *db.DB, f func(*sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // a no-op after Commit; otherwise f's error is the one to report
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// isTriggerRefusal reports whether err is a trigger's RAISE(ABORT).
func isTriggerRefusal(err error) bool {
	se, ok := errors.AsType[*sqlite.Error](err)
	return ok && se.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER
}

// isUniqueViolation reports whether err is a UNIQUE constraint failure.
func isUniqueViolation(err error) bool {
	se, ok := errors.AsType[*sqlite.Error](err)
	return ok && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}
