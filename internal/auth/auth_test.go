package auth

import (
	"path/filepath"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

// openDB opens a fresh, migrated database that closes when the test ends.
// Inside a synctest bubble it must be called within the bubble.
func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// newRoot creates root named "root" and returns it with its key.
func newRoot(t *testing.T, d *db.DB) (User, string) {
	t.Helper()
	user, key, err := NewUsers(d).CreateRoot(t.Context(), "root")
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	return user, key
}

// newUser adds a user who is not root and returns it with its key.
func newUser(t *testing.T, d *db.DB, name string) (User, string) {
	t.Helper()
	user, key, err := NewUsers(d).Add(t.Context(), name)
	if err != nil {
		t.Fatalf("add user: %v", err)
	}
	return user, key
}

// newSession signs user in and returns the token and session.
func newSession(t *testing.T, d *db.DB, user User) (string, Session) {
	t.Helper()
	token, sess, err := NewSessions(d).Create(t.Context(), user, "Firefox on Linux")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return token, sess
}

func exec(t *testing.T, d *db.DB, query string, args ...any) {
	t.Helper()
	if _, err := d.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func count(t *testing.T, d *db.DB, table string) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}
