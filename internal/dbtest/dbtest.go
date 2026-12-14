// Package dbtest gives tests a migrated database without migrating one for
// each test, which is slow, above all under the race detector. Only tests
// import it.
package dbtest

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

// migrated holds the bytes of an empty, migrated database, built once in each
// test binary.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "invend-template-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "invend.db")
	d, err := db.Open(context.Background(), path)
	if err != nil {
		return nil, err
	}
	// Closing folds the write-ahead log into the file, so it is the whole database.
	if err := d.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

// Open opens a copy of the migrated database that belongs to t alone, and
// closes it when t ends. A test of migrating itself must call db.Open.
func Open(t testing.TB) *db.DB {
	t.Helper()
	template, err := migrated()
	if err != nil {
		t.Fatalf("build the template database: %v", err)
	}
	path := filepath.Join(t.TempDir(), "invend.db")
	if err := os.WriteFile(path, template, 0o600); err != nil {
		t.Fatalf("copy the template database: %v", err)
	}
	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
