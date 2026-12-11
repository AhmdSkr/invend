// Package db opens Invend's SQLite database, migrates it, checks it, and
// backs it up and restores it.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// The runner reads only the *.sql files at the directory's root.
//
//go:embed migrations
var embedded embed.FS

// Writes serialize anyway, so a larger pool buys nothing but open files.
const maxConns = 8

// Long enough to wait out a backup or a burst of writes, short enough that a
// stuck lock surfaces as an error rather than a hung request.
const busyTimeoutMillis = 5000

// Migrations returns the migrations built into the binary.
func Migrations() fs.FS {
	sub, err := fs.Sub(embedded, "migrations")
	if err != nil {
		panic(err) // the directory is embedded, so this cannot fail
	}
	return sub
}

// DB is the open database. It embeds *sql.DB, so queries work as usual.
type DB struct{ *sql.DB }

// Open opens the database at path, creating it if missing, and applies any
// pending migrations.
func Open(ctx context.Context, path string) (*DB, error) {
	return open(ctx, path, Migrations())
}

func open(ctx context.Context, path string, migrations fs.FS) (*DB, error) {
	// A missing directory usually means a mistyped path or an unmounted
	// volume. Creating it would quietly start an empty inventory there.
	dir := filepath.Dir(path)
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("database directory %s for %s: %w", dir, path, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("database directory %s for %s is not a directory", dir, path)
	}

	// SQLite would create the file with the umask's permissions, which
	// usually lets every local user read the inventory.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case err == nil:
		if err := f.Close(); err != nil {
			return nil, fmt.Errorf("create database %s: %w", path, err)
		}
	case !errors.Is(err, fs.ErrExist):
		return nil, fmt.Errorf("create database %s: %w", path, err)
	}

	db, err := sql.Open("sqlite", dsn(path, readWrite))
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)

	if err := initialize(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	if err := migrate(ctx, db, path, migrations); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate database %s: %w", path, err)
	}
	return &DB{db}, nil
}

// ErrNeedsMigration means the database lacks migrations this binary has.
var ErrNeedsMigration = errors.New("database needs migrating; start the server once first")

// OpenCurrent opens the existing database at path without creating,
// initializing or migrating it, so a command run beside a server never
// changes the schema under it. It fails with ErrNeedsMigration unless every
// built-in migration is applied, and refuses a database from a newer binary.
func OpenCurrent(ctx context.Context, path string) (*DB, error) {
	return openCurrent(ctx, path, Migrations())
}

// OpenCurrentReadOnly is OpenCurrent for a command that only reads. Nothing
// can be written through it, and its transactions take no write lock, so a
// server goes on writing while one is open.
func OpenCurrentReadOnly(ctx context.Context, path string) (*DB, error) {
	return openCurrentReadOnly(ctx, path, Migrations())
}

func openCurrent(ctx context.Context, path string, migrations fs.FS) (*DB, error) {
	return openExisting(ctx, dsn(path, readWrite), path, migrations)
}

func openCurrentReadOnly(ctx context.Context, path string, migrations fs.FS) (*DB, error) {
	return openExisting(ctx, dsn(path, readOnly), path, migrations)
}

// openExisting opens the database at path with the connection string source,
// which must not create it, and fails unless it is up to date.
func openExisting(ctx context.Context, source, path string, migrations fs.FS) (*DB, error) {
	known, err := readMigrations(migrations)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", source)
	if err != nil {
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)

	if err := upToDate(ctx, db, known); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database %s: %w", path, err)
	}
	return &DB{db}, nil
}

// upToDate fails unless db has had exactly the known migrations.
func upToDate(ctx context.Context, db *sql.DB, known []migration) error {
	ok, err := initialized(ctx, db)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNeedsMigration
	}
	applied, err := appliedMigrations(ctx, db)
	if err != nil {
		return err
	}
	todo, err := pending(known, applied)
	if err != nil {
		return err
	}
	if len(todo) > 0 {
		return ErrNeedsMigration
	}
	return nil
}

// Check reads the schema, so it fails when the file is unreadable, locked
// beyond the busy timeout, or not a database. The caller sets the deadline.
func (d *DB) Check(ctx context.Context) error {
	var n int
	if err := d.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n); err != nil {
		return fmt.Errorf("read database schema: %w", err)
	}
	return nil
}

type access int

const (
	readWrite access = iota
	readOnly
	// exclusive takes the file for this connection alone, which fails while
	// anything else has it open. It does not wait: a server holds the file
	// for as long as it runs.
	exclusive
)

// dsn builds the connection string. Pragmas live here rather than in an Exec
// after opening because they are per connection, and the driver reapplies the
// DSN to every connection the pool opens.
func dsn(path string, a access) string {
	q := url.Values{}
	if a != exclusive {
		q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMillis))
	}
	switch a {
	case readWrite:
		// Open creates the file itself, owner-only; SQLite must never
		// create one.
		q.Set("mode", "rw")
		q.Add("_pragma", "foreign_keys(1)")
		// Without it, the rows INSERT OR REPLACE deletes skip delete
		// triggers, so a replace could delete what a trigger protects.
		q.Add("_pragma", "recursive_triggers(1)")
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(FULL)")
		// A deferred transaction that reads and then writes cannot wait for
		// the write lock; it fails with SQLITE_BUSY at once. Taking the lock
		// at BEGIN lets the busy timeout do its job.
		q.Set("_txlock", "immediate")
	case readOnly:
		q.Set("mode", "ro")
	case exclusive:
		q.Set("mode", "rw")
		q.Add("_pragma", "locking_mode(EXCLUSIVE)")
	}
	// Escaped so that #, ? and % stay part of the name instead of starting a
	// fragment, a query or an escape. url.URL{Scheme: "file"} would turn a
	// Windows drive letter into a host.
	return "file:" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() + "?" + q.Encode()
}

// execer is a pool or a single connection.
type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// vacuumInto writes a consistent copy of the database behind conn to target,
// which must not exist. The target is created first so it is owner-only:
// SQLite would use the umask, and accepts an empty existing file.
func vacuumInto(ctx context.Context, conn execer, target string) (err error) {
	f, err := os.OpenFile(target, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", target, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(target)
		return fmt.Errorf("create %s: %w", target, err)
	}
	defer func() {
		if err != nil {
			os.Remove(target)
		}
	}()

	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", target); err != nil {
		return fmt.Errorf("copy database to %s: %w", target, err)
	}
	// VACUUM INTO does not sync its output, and a copy that vanishes in a
	// power cut is no copy. Nor is one whose directory entry does.
	if err := syncFile(target); err != nil {
		return err
	}
	return syncDir(filepath.Dir(target))
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("sync %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("sync %s: %w", path, err)
	}
	return nil
}

// stamp is the UTC time used in snapshot names, sortable and free of
// characters that some filesystems reject.
func stamp() string {
	return time.Now().UTC().Format("20060102T150405Z")
}
