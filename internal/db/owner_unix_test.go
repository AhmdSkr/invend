//go:build unix

package db

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func TestRestoreKeepsTheReplacedDatabasesOwner(t *testing.T) {
	uid, gid := os.Getuid(), -1
	if uid == 0 {
		uid, gid = 4242, 4243
	} else {
		// Without root, only the group can change, to another of our own.
		groups, err := os.Getgroups()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(groups, func(g int) bool { return g != os.Getgid() })
		if i < 0 {
			t.Skip("needs root or a second group to tell owners apart")
		}
		gid = groups[i]
	}
	path := filepath.Join(t.TempDir(), "invend.db")
	seeded(t, path, noMigrations, "old")
	if err := os.Chown(path, uid, gid); err != nil {
		t.Fatal(err)
	}
	backup := backupOf(t, noMigrations, "new")

	if err := Restore(t.Context(), path, backup, noMigrations); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no owner in %T", info.Sys())
	}
	if int(st.Uid) != uid || int(st.Gid) != gid {
		t.Errorf("restored file is %d:%d, want %d:%d", st.Uid, st.Gid, uid, gid)
	}
}
