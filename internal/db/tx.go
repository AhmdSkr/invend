package db

import (
	"context"
	"database/sql"
	"errors"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Querier is what a read needs, whether it runs on the pool or in a
// transaction. *DB, *sql.DB and *sql.Tx all satisfy it.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// InTx runs f in a transaction and commits if f succeeds. Transactions take
// the write lock at BEGIN, so what f reads stays true until it commits.
func InTx(ctx context.Context, d *DB, f func(*sql.Tx) error) error {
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

// IsTriggerRefusal reports whether err is a trigger's RAISE(ABORT).
func IsTriggerRefusal(err error) bool {
	se, ok := errors.AsType[*sqlite.Error](err)
	return ok && se.Code() == sqlite3.SQLITE_CONSTRAINT_TRIGGER
}

// IsUniqueViolation reports whether err is a UNIQUE constraint failure.
func IsUniqueViolation(err error) bool {
	se, ok := errors.AsType[*sqlite.Error](err)
	return ok && se.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}
