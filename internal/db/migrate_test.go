package db

import (
	"database/sql"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func migrations(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

const (
	createT = "CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('a');"
	insertB = "INSERT INTO t VALUES ('b');"
)

func snapshots(t *testing.T, path string) []string {
	t.Helper()
	found, err := filepath.Glob(path + ".before-*")
	if err != nil {
		t.Fatal(err)
	}
	// A snapshot's -wal and -shm are part of it, not snapshots of their own.
	return slices.DeleteFunc(found, func(name string) bool {
		return strings.HasSuffix(name, "-wal") || strings.HasSuffix(name, "-shm")
	})
}

func TestMigrateAppliesSQLFilesInNameOrderAndRecordsThem(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	fsys := migrations(map[string]string{
		"0002_b.sql": insertB,
		"0001_a.sql": createT,
		"notes.txt":  "not a migration",
	})
	db := openT(t, path, fsys)

	if got := values(t, path); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("t holds %v, want [a b]", got)
	}

	known, err := readMigrations(fsys)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := appliedMigrations(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, m := range known {
		want[m.name] = m.checksum
	}
	if !maps.Equal(applied, want) {
		t.Errorf("recorded %v, want %v", applied, want)
	}
}

func TestMigrateKeepsEarlierMigrationsWhenALaterOneFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	fsys := migrations(map[string]string{
		"0001_a.sql": createT,
		"0002_b.sql": "CREATE TABLE half (x); INSERT INTO missing VALUES (1);",
	})

	_, err := open(t.Context(), path, fsys)
	if err == nil || !strings.Contains(err.Error(), "0002_b.sql") {
		t.Fatalf("got %v, want an error naming 0002_b.sql", err)
	}

	delete(fsys, "0002_b.sql")
	db := openT(t, path, fsys)
	var half int
	if err := db.QueryRowContext(t.Context(),
		"SELECT count(*) FROM sqlite_schema WHERE name = 'half'").Scan(&half); err != nil {
		t.Fatal(err)
	}
	if half != 0 {
		t.Error("the failed migration's first statement was kept")
	}
	if got := values(t, path); !slices.Equal(got, []string{"a"}) {
		t.Errorf("t holds %v, want [a]", got)
	}
}

func TestMigrateRefuses(t *testing.T) {
	tests := []struct {
		name  string
		first map[string]string
		then  map[string]string
		named []string
	}{
		{
			name:  "a migration changed after it was applied",
			first: map[string]string{"0001_a.sql": createT},
			then:  map[string]string{"0001_a.sql": createT + " -- edited"},
			named: []string{"0001_a.sql"},
		},
		{
			name:  "a database holding a migration the binary lacks",
			first: map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB},
			then:  map[string]string{"0001_a.sql": createT},
			named: []string{"0002_b.sql"},
		},
		{
			name:  "every unknown and changed migration at once",
			first: map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB, "0003_c.sql": "SELECT 1", "0004_d.sql": "SELECT 1"},
			then:  map[string]string{"0001_a.sql": createT + " -- edited", "0002_b.sql": insertB + " -- edited"},
			named: []string{"0001_a.sql", "0002_b.sql", "0003_c.sql", "0004_d.sql"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invend.db")
			openT(t, path, migrations(tt.first)).Close()

			_, err := open(t.Context(), path, migrations(tt.then))
			if err == nil {
				t.Fatalf("opened, want an error naming %v", tt.named)
			}
			for _, name := range tt.named {
				if !strings.Contains(err.Error(), name) {
					t.Errorf("error %q does not name %s", err, name)
				}
			}
			if len(snapshots(t, path)) != 0 {
				t.Error("a refused start took a snapshot")
			}
		})
	}
}

func TestMigrateSnapshotsOnlyWhenTheDatabaseAlreadyHadMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")

	// A database migrated by a binary with none, then one with the first.
	openT(t, path, noMigrations).Close()
	openT(t, path, migrations(map[string]string{"0001_a.sql": createT})).Close()
	if got := snapshots(t, path); len(got) != 0 {
		t.Fatalf("snapshots %v before any migration had been applied", got)
	}

	openT(t, path, migrations(map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB})).Close()
	got := snapshots(t, path)
	if len(got) != 1 {
		t.Fatalf("snapshots %v, want one", got)
	}
	pattern := regexp.QuoteMeta(path+".before-0002_b-") + `\d{8}T\d{6}Z$`
	if !regexp.MustCompile(pattern).MatchString(got[0]) {
		t.Errorf("snapshot %s does not match %s", got[0], pattern)
	}
	if vals := values(t, got[0]); !slices.Equal(vals, []string{"a"}) {
		t.Errorf("snapshot holds %v, want the data before 0002: [a]", vals)
	}
	assertOwnerOnly(t, got[0])

	openT(t, path, migrations(map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB})).Close()
	if got := snapshots(t, path); len(got) != 1 {
		t.Errorf("snapshots %v after a start with nothing to apply, want still one", got)
	}
}

const (
	createParentAndChild = `CREATE TABLE parent (id INTEGER PRIMARY KEY);
		CREATE TABLE child (id INTEGER PRIMARY KEY, parent_id INTEGER NOT NULL REFERENCES parent (id) ON DELETE RESTRICT);
		INSERT INTO parent VALUES (1), (2);
		INSERT INTO child VALUES (1, 1), (2, 2);`
	// rebuildParent is SQLite's way to change a table: dropping parent would
	// fail with foreign keys on, as child refers to it.
	rebuildParent = `CREATE TABLE parent_new (id INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT 'none');
		INSERT INTO parent_new (id) SELECT id FROM parent;
		DROP TABLE parent;
		ALTER TABLE parent_new RENAME TO parent;`
)

func TestMigrateRefusesABrokenForeignKeyAndCommitsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	fsys := migrations(map[string]string{
		"0001_a.sql": createParentAndChild,
		"0002_b.sql": "CREATE TABLE half (x); INSERT INTO child VALUES (3, 9);",
	})

	_, err := open(t.Context(), path, fsys)
	if err == nil {
		t.Fatal("opened, want an error naming the migration and the broken row")
	}
	for _, want := range []string{"0002_b.sql", "child row 3", "parent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}

	delete(fsys, "0002_b.sql")
	db := openT(t, path, fsys)
	var half, children int
	if err := db.QueryRowContext(t.Context(),
		"SELECT (SELECT count(*) FROM sqlite_schema WHERE name = 'half'), (SELECT count(*) FROM child)").Scan(&half, &children); err != nil {
		t.Fatal(err)
	}
	if half != 0 || children != 2 {
		t.Errorf("half tables %d and %d children, want none and 2: the failed migration was kept", half, children)
	}
	applied, err := appliedMigrations(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(applied)); !slices.Equal(got, []string{"0001_a.sql"}) {
		t.Errorf("recorded %v, want only 0001_a.sql", got)
	}
}

func TestMigrateRebuildsATableOthersReferAndKeepsTheirRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	db := openT(t, path, migrations(map[string]string{
		"0001_a.sql": createParentAndChild,
		"0002_b.sql": rebuildParent,
	}))

	rows, err := db.QueryContext(t.Context(),
		"SELECT c.id || ':' || p.name FROM child AS c JOIN parent AS p ON p.id = c.parent_id ORDER BY c.id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"1:none", "2:none"}; !slices.Equal(got, want) {
		t.Errorf("children %v, want %v", got, want)
	}
	if _, err := db.ExecContext(t.Context(), "INSERT INTO child VALUES (3, 9)"); err == nil {
		t.Error("a child of a missing parent was stored: the rebuilt table holds no reference")
	}
}

func TestMigrateLeavesForeignKeysOnInEveryPooledConnection(t *testing.T) {
	db := openT(t, filepath.Join(t.TempDir(), "invend.db"), migrations(map[string]string{
		"0001_a.sql": createParentAndChild,
		"0002_b.sql": rebuildParent,
	}))

	// Holding every connection at once reaches the one the migrations used.
	var conns []*sql.Conn
	for range maxConns {
		c, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		conns = append(conns, c)
	}
	for i, c := range conns {
		var on int
		if err := c.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&on); err != nil {
			t.Fatal(err)
		}
		if on != 1 {
			t.Errorf("connection %d: foreign_keys = %d, want 1", i, on)
		}
	}
}
