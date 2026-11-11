package db

import (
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
