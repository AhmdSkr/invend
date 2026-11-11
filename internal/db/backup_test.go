package db

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
)

// seeded creates a database at path whose table t holds vals, and closes it.
func seeded(t *testing.T, path string, fsys fstest.MapFS, vals ...string) {
	t.Helper()
	db := openT(t, path, fsys)
	exec(t, db, "CREATE TABLE IF NOT EXISTS t (v TEXT)")
	for _, v := range vals {
		exec(t, db, "INSERT INTO t VALUES (?)", v)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// backupOf makes a backup holding vals and returns its path.
func backupOf(t *testing.T, fsys fstest.MapFS, vals ...string) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	seeded(t, src, fsys, vals...)
	target := filepath.Join(dir, "backup.db")
	if err := Backup(t.Context(), src, target); err != nil {
		t.Fatal(err)
	}
	return target
}

func TestBackupCopiesWhileAnotherConnectionWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invend.db")
	db := openT(t, path, noMigrations)
	exec(t, db, "CREATE TABLE t (v TEXT)")
	exec(t, db, "INSERT INTO t VALUES ('before')")

	ctx, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() {
		for ctx.Err() == nil {
			db.ExecContext(ctx, "INSERT INTO t VALUES ('during')")
		}
	})

	target := filepath.Join(dir, "backup.db")
	err := Backup(t.Context(), path, target)
	stop()
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}

	if err := integrityCheck(t.Context(), target); err != nil {
		t.Error(err)
	}
	if got := values(t, target); len(got) == 0 || got[0] != "before" {
		t.Errorf("backup starts with %v, want [before ...]", got)
	}
	assertOwnerOnly(t, target)
}

func TestBackupWorksWhenNothingHasTheDatabaseOpen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invend.db")
	seeded(t, path, noMigrations, "kept")

	target := filepath.Join(dir, "backup #1.db")
	if err := Backup(t.Context(), path, target); err != nil {
		t.Fatal(err)
	}
	if got := values(t, target); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("backup holds %v, want [kept]", got)
	}
}

func TestBackupRefusesAnExistingTarget(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invend.db")
	seeded(t, path, noMigrations, "kept")
	target := filepath.Join(dir, "backup.db")
	if err := os.WriteFile(target, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := Backup(t.Context(), path, target)
	if err == nil || !strings.Contains(err.Error(), target) {
		t.Fatalf("got %v, want an error naming %s", err, target)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep me" {
		t.Errorf("target was overwritten with %q", got)
	}
}

func TestBackupRefusesAMissingDatabaseWithoutCreatingIt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invend.db")
	target := filepath.Join(dir, "backup.db")

	if err := Backup(t.Context(), path, target); err == nil {
		t.Fatal("backup of a missing database succeeded")
	}
	for _, p := range []string{path, target} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s exists after a failed backup", p)
		}
	}
}

// withWAL makes path a database holding vals whose writes are still only in
// its -wal, as a server killed mid-run leaves it.
func withWAL(t *testing.T, path string, vals ...string) {
	t.Helper()
	live := filepath.Join(t.TempDir(), "live.db")
	db := openT(t, live, noMigrations)
	exec(t, db, "CREATE TABLE t (v TEXT)")
	for _, v := range vals {
		exec(t, db, "INSERT INTO t VALUES (?)", v)
	}
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(live + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+suffix, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(path + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("no -wal to test with: %v", err)
	}
}

func TestRestoreReplacesTheDatabaseAndKeepsASnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend #1.db")
	withWAL(t, path, "old")
	backup := backupOf(t, noMigrations, "new")
	if err := os.WriteFile(path+"-shm", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Restore(t.Context(), path, backup, noMigrations); err != nil {
		t.Fatal(err)
	}

	// Closing the snapshot's connection deletes the -wal, so only the -shm
	// proves Restore moves them; the empty-place test covers the -wal.
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
			t.Errorf("%s survived the restore", path+suffix)
		}
	}
	snaps := snapshots(t, path)
	if len(snaps) != 1 {
		t.Fatalf("snapshots %v, want one", snaps)
	}
	pattern := regexp.QuoteMeta(path+".before-restore-") + `\d{8}T\d{6}Z$`
	if !regexp.MustCompile(pattern).MatchString(snaps[0]) {
		t.Errorf("snapshot %s does not match %s", snaps[0], pattern)
	}
	if got := values(t, snaps[0]); !slices.Equal(got, []string{"old"}) {
		t.Errorf("snapshot holds %v, want [old], which was only in the -wal", got)
	}
	if got, err := os.ReadFile(snaps[0] + ".replaced-shm"); string(got) != "stale" {
		t.Errorf("old -shm was not moved beside the snapshot: %q, %v", got, err)
	}
	assertOwnerOnly(t, snaps[0])
	assertOwnerOnly(t, path)
	assertNoStagedFiles(t, path)

	if err := integrityCheck(t.Context(), path); err != nil {
		t.Error(err)
	}
	db := openT(t, path, noMigrations)
	if err := db.Check(t.Context()); err != nil {
		t.Error(err)
	}
	if got := values(t, path); !slices.Equal(got, []string{"new"}) {
		t.Errorf("restored database holds %v, want [new]", got)
	}
}

func TestRestoreIntoAnEmptyPlaceTakesNoSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	backup := backupOf(t, noMigrations, "new")
	// With no database to open, nothing but Restore can clear away a WAL left
	// behind, which SQLite would replay into the new file.
	withWAL(t, path, "stale")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}

	if err := Restore(t.Context(), path, backup, noMigrations); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + "-wal"); !os.IsNotExist(err) {
		t.Errorf("%s survived the restore", path+"-wal")
	}
	moved, err := filepath.Glob(path + ".before-restore-*.replaced-wal")
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 1 {
		t.Fatalf("moved-aside WALs %v, want one", moved)
	}
	if got, _ := os.ReadFile(moved[0]); !bytes.Equal(got, wal) {
		t.Error("the moved-aside WAL is not the old one byte for byte")
	}
	if got := values(t, path); !slices.Equal(got, []string{"new"}) {
		t.Errorf("restored database holds %v, want [new]", got)
	}
	if got := snapshots(t, path); len(got) != 0 {
		t.Errorf("snapshots %v of a database that did not exist", got)
	}
}

func TestRestoredOlderBackupMigratesOnNextOpen(t *testing.T) {
	older := migrations(map[string]string{"0001_a.sql": createT})
	newer := migrations(map[string]string{"0001_a.sql": createT, "0002_b.sql": insertB})
	path := filepath.Join(t.TempDir(), "invend.db")
	openT(t, path, newer).Close()
	backup := backupOf(t, older)

	if err := Restore(t.Context(), path, backup, newer); err != nil {
		t.Fatal(err)
	}
	openT(t, path, newer).Close()
	if got := values(t, path); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("t holds %v, want [a b]", got)
	}
}

func TestRestoreRefusesAndLeavesTheOldDatabase(t *testing.T) {
	newer := migrations(map[string]string{"0001_a.sql": createT})

	tests := []struct {
		name string
		// setup returns the backup to restore, after making whatever change
		// should make the restore fail.
		setup func(t *testing.T, path string) string
		want  string
		// unblock undoes a setup that would otherwise stop the old
		// database from being read back.
		unblock func(t *testing.T, path string)
		// binary is the migration set doing the restore, none if unset.
		binary fstest.MapFS
	}{
		{
			name: "while the database is open",
			setup: func(t *testing.T, path string) string {
				openT(t, path, noMigrations)
				return backupOf(t, noMigrations, "new")
			},
			want: "in use",
		},
		{
			name: "a backup that is not a database",
			setup: func(t *testing.T, path string) string {
				backup := filepath.Join(t.TempDir(), "backup.db")
				if err := os.WriteFile(backup, bytes.Repeat([]byte("junk"), 2048), 0o600); err != nil {
					t.Fatal(err)
				}
				return backup
			},
			want: "backup.db",
		},
		{
			name: "a damaged backup",
			setup: func(t *testing.T, path string) string {
				backup := backupOf(t, noMigrations, slices.Repeat([]string{strings.Repeat("x", 500)}, 200)...)
				data, err := os.ReadFile(backup)
				if err != nil {
					t.Fatal(err)
				}
				// Overwrite the middle of the table's pages, leaving the header.
				copy(data[len(data)/2:], bytes.Repeat([]byte{0xff}, 8192))
				if err := os.WriteFile(backup, data, 0o600); err != nil {
					t.Fatal(err)
				}
				return backup
			},
			want: "integrity check failed",
		},
		{
			name: "a backup with a -wal beside it",
			setup: func(t *testing.T, path string) string {
				backup := backupOf(t, noMigrations, "new")
				withWAL(t, backup, "new", "only in the wal")
				return backup
			},
			want: "backup.db-wal beside it",
		},
		{
			name: "a backup with a -shm beside it",
			setup: func(t *testing.T, path string) string {
				backup := backupOf(t, noMigrations, "new")
				if err := os.WriteFile(backup+"-shm", nil, 0o600); err != nil {
					t.Fatal(err)
				}
				return backup
			},
			want: "backup.db-shm beside it",
		},
		{
			name: "a backup from a newer binary",
			setup: func(t *testing.T, path string) string {
				return backupOf(t, newer)
			},
			want: "0001_a.sql",
		},
		{
			name: "a backup holding an edited migration",
			setup: func(t *testing.T, path string) string {
				return backupOf(t, migrations(map[string]string{"0001_a.sql": createT + " -- edited"}))
			},
			binary: migrations(map[string]string{"0001_a.sql": createT}),
			want:   "0001_a.sql changed",
		},
		{
			name: "a database that is not from Invend",
			setup: func(t *testing.T, path string) string {
				backup := filepath.Join(t.TempDir(), "backup.db")
				other, err := sql.Open("sqlite", backup)
				if err != nil {
					t.Fatal(err)
				}
				exec(t, other, "CREATE TABLE t (v TEXT)")
				if err := other.Close(); err != nil {
					t.Fatal(err)
				}
				return backup
			},
			want: "not an Invend database",
		},
		{
			name: "when a stale file cannot be moved aside",
			setup: func(t *testing.T, path string) string {
				// Exclusive locking never touches -shm, so this fails only
				// after the snapshot and staging have been done.
				if err := os.MkdirAll(filepath.Join(path+"-shm", "blocker"), 0o700); err != nil {
					t.Fatal(err)
				}
				return backupOf(t, noMigrations, "new")
			},
			want: "-shm",
			unblock: func(t *testing.T, path string) {
				if err := os.RemoveAll(path + "-shm"); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invend.db")
			seeded(t, path, noMigrations, "old")
			backup := tt.setup(t, path)

			binary := tt.binary
			if binary == nil {
				binary = noMigrations
			}
			err := Restore(t.Context(), path, backup, binary)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want an error containing %q", err, tt.want)
			}
			if tt.unblock != nil {
				tt.unblock(t, path)
			}
			if got := values(t, path); !slices.Equal(got, []string{"old"}) {
				t.Errorf("database holds %v after a failed restore, want [old]", got)
			}
			assertNoStagedFiles(t, path)
		})
	}
}

func assertNoStagedFiles(t *testing.T, path string) {
	t.Helper()
	staged, err := filepath.Glob(path + ".restore-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(staged) != 0 {
		t.Errorf("staged files left behind: %v", staged)
	}
}

func TestRestoreReplacesADatabaseTooDamagedToRead(t *testing.T) {
	tests := []struct {
		name   string
		damage func(t *testing.T, path string)
	}{
		{
			name: "not a database",
			damage: func(t *testing.T, path string) {
				if err := os.WriteFile(path, bytes.Repeat([]byte("not a database "), 512), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "pages overwritten",
			damage: func(t *testing.T, path string) {
				seeded(t, path, noMigrations, strings.Repeat("x", 3000), strings.Repeat("y", 3000))
				body, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				// Keep the header page, wreck everything after it.
				copy(body[4096:], bytes.Repeat([]byte{0xff}, len(body)-4096))
				if err := os.WriteFile(path, body, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "invend.db")
			tt.damage(t, path)
			for _, suffix := range []string{"-wal", "-shm"} {
				if err := os.WriteFile(path+suffix, []byte("damaged"+suffix), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			damaged := map[string][]byte{}
			for _, suffix := range []string{"", "-wal", "-shm"} {
				data, err := os.ReadFile(path + suffix)
				if err != nil {
					t.Fatal(err)
				}
				damaged[suffix] = data
			}
			backup := backupOf(t, noMigrations, "new")

			if err := Restore(t.Context(), path, backup, noMigrations); err != nil {
				t.Fatal(err)
			}

			snaps := snapshots(t, path)
			if len(snaps) != 1 {
				t.Fatalf("snapshots %v, want one", snaps)
			}
			for suffix, want := range damaged {
				kept, err := os.ReadFile(snaps[0] + suffix)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(kept, want) {
					t.Errorf("the snapshot%s is not the damaged file byte for byte", suffix)
				}
				assertOwnerOnly(t, snaps[0]+suffix)
			}
			for _, suffix := range []string{"-wal", "-shm"} {
				if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
					t.Errorf("%s survived the restore", path+suffix)
				}
			}
			if got := values(t, path); !slices.Equal(got, []string{"new"}) {
				t.Errorf("restored database holds %v, want [new]", got)
			}
		})
	}
}

// A failed rename puts the old database's -wal and -shm back, so it loses
// nothing.
func TestMoveAsidePutsTheFilesBack(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "invend.db")
	aside := filepath.Join(dir, "aside")
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.WriteFile(path+suffix, []byte(suffix), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	undo, err := moveAside(path, aside)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if got, _ := os.ReadFile(aside + suffix); string(got) != suffix {
			t.Errorf("%s holds %q, want %q", aside+suffix, got, suffix)
		}
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if got, _ := os.ReadFile(path + suffix); string(got) != suffix {
			t.Errorf("%s holds %q after undo, want %q", path+suffix, got, suffix)
		}
	}
}
