package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// noMigrations leaves a database holding only the migration record.
var noMigrations = fstest.MapFS{}

func openT(t *testing.T, path string, migrations fstest.MapFS) *DB {
	t.Helper()
	db, err := open(t.Context(), path, migrations)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func exec(t *testing.T, db execer, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// values reads column v of table t, opening the file read-only so the
// reader changes nothing.
func values(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(path, readOnly))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), "SELECT v FROM t ORDER BY rowid")
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertOwnerOnly(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return // Windows has no Unix modes to check
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("%s has mode %o, want 600", path, got)
	}
}

func TestOpenKeepsHashPercentSpaceAndQuestionMarkInThePath(t *testing.T) {
	names := []string{"hash#tag.db", "per%20cent.db", "with space.db", "dir #%20 x/inner.db"}
	if runtime.GOOS != "windows" {
		names = append(names, "question?mark.db")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}

			db := openT(t, path, noMigrations)
			exec(t, db, "CREATE TABLE t (v TEXT)")
			exec(t, db, "INSERT INTO t VALUES ('kept')")
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			if got := values(t, path); !slices.Equal(got, []string{"kept"}) {
				t.Errorf("read back %v, want [kept]", got)
			}
			entries, err := os.ReadDir(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if !strings.HasPrefix(e.Name(), filepath.Base(path)) {
					t.Errorf("stray file %q beside %q", e.Name(), filepath.Base(path))
				}
			}
		})
	}
}

func TestOpenRefusesAMissingParentDirectoryWithoutCreatingIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	path := filepath.Join(dir, "invend.db")

	_, err := open(t.Context(), path, noMigrations)
	if err == nil {
		t.Fatal("open succeeded")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q does not name %s", err, path)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("directory was created or is unreadable: %v", err)
	}
}

func TestOpenCreatesTheFileForItsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix modes to check")
	}
	path := filepath.Join(t.TempDir(), "invend.db")
	openT(t, path, noMigrations)
	assertOwnerOnly(t, path)
}

func TestOpenSetsEveryPragmaOnEveryPooledConnection(t *testing.T) {
	db := openT(t, filepath.Join(t.TempDir(), "invend.db"), noMigrations)
	if got := db.Stats().MaxOpenConnections; got != 8 {
		t.Errorf("pool holds %d connections, want 8", got)
	}

	// Holding every connection at once forces the pool to open all of them.
	var conns []*sql.Conn
	for range 8 {
		c, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conns = append(conns, c)
	}
	want := map[string]string{
		"foreign_keys": "1",
		"busy_timeout": "5000",
		"journal_mode": "wal",
		"synchronous":  "2", // FULL
	}
	for i, c := range conns {
		for pragma, w := range want {
			var got string
			if err := c.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != w {
				t.Errorf("connection %d: %s = %s, want %s", i, pragma, got, w)
			}
		}
	}
}

func TestOpenTransactionsTakeTheWriteLockAtBegin(t *testing.T) {
	db := openT(t, filepath.Join(t.TempDir(), "invend.db"), noMigrations)

	first, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback()

	second, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if _, err := second.ExecContext(t.Context(), "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatal(err)
	}
	defer second.ExecContext(t.Context(), "PRAGMA busy_timeout = 5000")

	// A deferred BEGIN would succeed here, since neither has written yet.
	tx, err := second.BeginTx(t.Context(), nil)
	if err == nil {
		tx.Rollback()
		t.Fatal("second transaction began while the first held the write lock")
	}
	if !isBusy(err) {
		t.Errorf("got %v, want SQLITE_BUSY", err)
	}
}

func TestCheckPassesOnAnOpenDatabaseAndFailsOnAClosedOne(t *testing.T) {
	db := openT(t, filepath.Join(t.TempDir(), "invend.db"), noMigrations)
	if err := db.Check(t.Context()); err != nil {
		t.Errorf("healthy database failed: %v", err)
	}
	db.Close()
	if err := db.Check(t.Context()); err == nil {
		t.Error("closed database passed")
	}
}

func TestOpenAppliesEveryBuiltInMigration(t *testing.T) {
	known, err := readMigrations(Migrations())
	if err != nil {
		t.Fatal(err)
	}
	if len(known) == 0 {
		t.Fatal("binary ships no migrations")
	}

	db, err := Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tables []string
	rows, err := db.QueryContext(t.Context(), "SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if want := []string{"schema_migrations", "sessions", "users"}; !slices.Equal(tables, want) {
		t.Errorf("tables %v, want %v", tables, want)
	}
	applied, err := appliedMigrations(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != len(known) {
		t.Errorf("applied %d migrations, want %d", len(applied), len(known))
	}
}
