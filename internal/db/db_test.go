package db

import (
	"database/sql"
	"errors"
	"io/fs"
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

func TestOpenCurrentOpensOnlyAFullyMigratedDatabase(t *testing.T) {
	older := migrations(map[string]string{"0001_a.sql": createT})
	newer := migrations(map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB})

	tests := []struct {
		name    string
		setup   func(t *testing.T, path string)
		wantErr error
		want    string
	}{
		{
			name:  "a current database opens",
			setup: func(t *testing.T, path string) { openT(t, path, newer).Close() },
		},
		{
			name:    "a pending migration is refused",
			setup:   func(t *testing.T, path string) { openT(t, path, older).Close() },
			wantErr: ErrNeedsMigration,
		},
		{
			name: "a database never opened by Invend is refused",
			setup: func(t *testing.T, path string) {
				other, err := sql.Open("sqlite", path)
				if err != nil {
					t.Fatal(err)
				}
				defer other.Close()
				exec(t, other, "CREATE TABLE t (v TEXT)")
			},
			wantErr: ErrNeedsMigration,
		},
		{
			name: "a database from a newer binary is refused",
			setup: func(t *testing.T, path string) {
				openT(t, path, migrations(map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB, "0003_c.sql": "SELECT 1;"})).Close()
			},
			want: "0003_c.sql",
		},
		{
			name:  "a missing database is not created",
			setup: func(t *testing.T, path string) {},
			want:  "invend.db",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invend.db")
			tt.setup(t, path)
			before := snapshots(t, path)
			var schema []string
			if _, err := os.Stat(path); err == nil {
				schema = schemaOf(t, path)
			}

			db, err := openCurrent(t.Context(), path, newer)
			if err == nil {
				db.Close()
			}

			switch {
			case tt.wantErr == nil && tt.want == "":
				if err != nil {
					t.Fatalf("got %v, want it to open", err)
				}
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("got %v, want %v", err, tt.wantErr)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("got %v, want an error containing %q", err, tt.want)
				}
			}
			if _, err := os.Stat(path); schema == nil {
				if !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("a missing database was created: %v", err)
				}
				return
			}
			if got := schemaOf(t, path); !slices.Equal(got, schema) {
				t.Errorf("schema went from %v to %v; it must not migrate", schema, got)
			}
			if got := snapshots(t, path); !slices.Equal(got, before) {
				t.Errorf("snapshots went from %v to %v; it must not migrate", before, got)
			}
		})
	}
}

func TestOpenCurrentReadOnlyRefusesWhatOpenCurrentRefuses(t *testing.T) {
	t.Parallel()
	older := migrations(map[string]string{"0001_a.sql": createT})
	newer := migrations(map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB})
	newest := migrations(map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB, "0003_c.sql": "SELECT 1;"})

	tests := []struct {
		name    string
		setup   func(t *testing.T, path string)
		wantErr error
		want    string
	}{
		{
			name:  "a current database opens",
			setup: func(t *testing.T, path string) { openT(t, path, newer).Close() },
		},
		{
			name:    "a pending migration is refused",
			setup:   func(t *testing.T, path string) { openT(t, path, older).Close() },
			wantErr: ErrNeedsMigration,
		},
		{
			name:  "a database from a newer binary is refused",
			setup: func(t *testing.T, path string) { openT(t, path, newest).Close() },
			want:  "0003_c.sql",
		},
		{
			name:  "a missing database is not created",
			setup: func(t *testing.T, path string) {},
			want:  "invend.db",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invend.db")
			tt.setup(t, path)
			_, statErr := os.Stat(path)
			isMissing := errors.Is(statErr, fs.ErrNotExist)
			var schema []string
			if !isMissing {
				schema = schemaOf(t, path)
			}

			db, err := openCurrentReadOnly(t.Context(), path, newer)
			if err == nil {
				db.Close()
			}

			switch {
			case tt.wantErr == nil && tt.want == "":
				if err != nil {
					t.Fatalf("got %v, want it to open", err)
				}
			case tt.wantErr != nil:
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("got %v, want %v", err, tt.wantErr)
				}
			default:
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("got %v, want an error containing %q", err, tt.want)
				}
			}
			if isMissing {
				if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("a missing database was created: %v", err)
				}
				return
			}
			if got := schemaOf(t, path); !slices.Equal(got, schema) {
				t.Errorf("schema went from %v to %v; it must not migrate", schema, got)
			}
		})
	}
}

func TestOpenCurrentReadOnlyLetsAnotherConnectionWriteDuringARead(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "invend.db")
	writer, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { writer.Close() })
	exec(t, writer, "CREATE TABLE t (v TEXT)")
	exec(t, writer, "INSERT INTO t VALUES ('before')")
	reader, err := OpenCurrentReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	tx, err := reader.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	rowsIn := func() int {
		var n int
		if err := tx.QueryRowContext(t.Context(), "SELECT count(*) FROM t").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := rowsIn(); n != 1 {
		t.Fatalf("the read sees %d rows, want 1", n)
	}

	// A write transaction takes the write lock at BEGIN, so this commits only
	// if the open read holds none.
	err = InTx(t.Context(), writer, func(w *sql.Tx) error {
		_, err := w.ExecContext(t.Context(), "INSERT INTO t VALUES ('during')")
		return err
	})
	if err != nil {
		t.Fatalf("write during the read: %v", err)
	}

	if n := rowsIn(); n != 1 {
		t.Errorf("the read sees %d rows after the write, want the 1 of its own moment", n)
	}
	if _, err := reader.ExecContext(t.Context(), "INSERT INTO t VALUES ('refused')"); err == nil {
		t.Error("a write through the read-only database was accepted")
	}
}

// schemaOf lists the tables in the database at path, then the migrations it
// records, read-only.
func schemaOf(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", dsn(path, readOnly))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	out := []string{}
	for _, query := range []string{
		"SELECT name FROM sqlite_schema WHERE type = 'table' ORDER BY name",
		"SELECT 'migration ' || name FROM schema_migrations ORDER BY name",
	} {
		rows, err := db.QueryContext(t.Context(), query)
		if err != nil {
			continue // no migration record
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			out = append(out, name)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	return out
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
	// SQLite's own tables, such as sqlite_sequence for AUTOINCREMENT, aren't
	// the schema's.
	rows, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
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
	if want := []string{"action_audit", "action_audit_subjects", "currency", "currency_history", "idempotency", "images", "item_stock", "item_tags", "items", "items_history", "purchase_lines", "purchase_lines_history", "purchase_return_lines", "purchase_return_lines_history", "purchase_returns", "purchase_returns_history", "purchases", "purchases_history", "refund_lines", "refund_lines_history", "refunds", "refunds_history", "sale_lines", "sale_lines_history", "sales", "sales_history", "schema_migrations", "sessions", "stocktake_lines", "stocktake_lines_history", "stocktakes", "stocktakes_history", "system_audit", "tokens", "users", "users_history", "waste_lines", "waste_lines_history", "wastes", "wastes_history"}; !slices.Equal(tables, want) {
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
