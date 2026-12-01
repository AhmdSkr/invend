package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
)

// initSQL prepares a database for migrations. It lives outside the migration
// set because the migration record cannot record its own creation.
//
//go:embed init.sql
var initSQL string

type migration struct {
	name     string
	sql      string
	checksum string
}

// initialize creates what migrations need, and leaves a prepared database as
// it was.
func initialize(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, initSQL); err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	return nil
}

// readMigrations returns the *.sql files at the root of fsys in name order.
func readMigrations(fsys fs.FS) ([]migration, error) {
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, fmt.Errorf("list migrations: %w", err)
	}
	slices.Sort(names)

	out := make([]migration, 0, len(names))
	for _, name := range names {
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", name, err)
		}
		sum := sha256.Sum256(body)
		out = append(out, migration{name: name, sql: string(body), checksum: hex.EncodeToString(sum[:])})
	}
	return out, nil
}

// initialized reports whether db holds the migration record, which every
// database Invend has opened does.
func initialized(ctx context.Context, db *sql.DB) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx,
		"SELECT count(*) > 0 FROM sqlite_schema WHERE type = 'table' AND name = 'schema_migrations'").Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("read migration record: %w", err)
	}
	return ok, nil
}

type querier interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// appliedMigrations returns name to checksum for every migration recorded in
// an initialized database.
func appliedMigrations(ctx context.Context, q querier) (map[string]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT name, checksum FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	defer rows.Close()

	applied := map[string]string{}
	for rows.Next() {
		var name, checksum string
		if err := rows.Scan(&name, &checksum); err != nil {
			return nil, fmt.Errorf("read applied migrations: %w", err)
		}
		applied[name] = checksum
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	return applied, nil
}

// pending returns the known migrations not yet applied, in order. It fails,
// naming every offender, if the database holds a migration known lacks, which
// means a newer binary wrote it, or one whose file changed after it was
// applied, whose edit would then run on fresh installs but never here.
func pending(known []migration, applied map[string]string) ([]migration, error) {
	var todo []migration
	var errs []error
	for _, m := range known {
		checksum, ok := applied[m.name]
		switch {
		case !ok:
			todo = append(todo, m)
		case checksum != m.checksum:
			errs = append(errs, fmt.Errorf("migration %s changed after it was applied", m.name))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(applied)) {
		if !slices.ContainsFunc(known, func(m migration) bool { return m.name == name }) {
			errs = append(errs, fmt.Errorf("database holds migration %s, which this binary does not have", name))
		}
	}
	return todo, errors.Join(errs...)
}

// migrate applies the migrations in fsys that the initialized database lacks,
// each in its own transaction. Migrations only run forward: there is no way
// down.
func migrate(ctx context.Context, db *sql.DB, dbPath string, fsys fs.FS) error {
	known, err := readMigrations(fsys)
	if err != nil {
		return err
	}
	applied, err := appliedMigrations(ctx, db)
	if err != nil {
		return err
	}
	todo, err := pending(known, applied)
	if err != nil || len(todo) == 0 {
		return err
	}

	// A migration that goes wrong on real data leaves nothing to roll back
	// to, so keep the data as it was. A new database has nothing to keep.
	if len(applied) > 0 {
		snapshot := dbPath + ".before-" + strings.TrimSuffix(todo[0].name, ".sql") + "-" + stamp()
		if err := vacuumInto(ctx, db, snapshot); err != nil {
			return fmt.Errorf("snapshot before migrating: %w", err)
		}
	}

	for _, m := range todo {
		if err := apply(ctx, db, m); err != nil {
			return err
		}
	}
	return nil
}

// apply runs m on a connection of its own with foreign keys off, so that m
// can rebuild a table others reference, and checks them before it commits,
// so that m cannot leave one broken. SQLite ignores the pragma inside a
// transaction, so it is set around it.
func apply(ctx context.Context, db *sql.DB, m migration) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("connect for migration %s: %w", m.name, err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("release connection after migration %s: %w", m.name, closeErr))
		}
	}()

	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return fmt.Errorf("turn foreign keys off for migration %s: %w", m.name, err)
	}
	// The connection goes back to the pool, which expects foreign keys on,
	// even when ctx is done.
	defer func() {
		if _, onErr := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA foreign_keys = ON"); onErr != nil {
			err = errors.Join(err, fmt.Errorf("turn foreign keys on after migration %s: %w", m.name, onErr))
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration %s: %w", m.name, err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return fmt.Errorf("apply migration %s: %w", m.name, err)
	}
	if err := checkForeignKeys(ctx, tx); err != nil {
		return fmt.Errorf("migration %s: %w", m.name, err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO schema_migrations (name, checksum) VALUES (?, ?)", m.name, m.checksum); err != nil {
		return fmt.Errorf("record migration %s: %w", m.name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration %s: %w", m.name, err)
	}
	return nil
}

// checkForeignKeys fails, naming the first offender, if any row's foreign key
// finds no parent.
func checkForeignKeys(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("check foreign keys: %w", err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("check foreign keys: %w", err)
		}
		return nil
	}
	var table, parent string
	var rowID sql.NullInt64
	var fkID int64
	if err := rows.Scan(&table, &rowID, &parent, &fkID); err != nil {
		return fmt.Errorf("check foreign keys: %w", err)
	}
	return fmt.Errorf("%s row %d refers to a missing row of %s", table, rowID.Int64, parent)
}
