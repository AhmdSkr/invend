package auth

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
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

// rootActor is root acting through a session, as the users page does. It
// creates root when there is none. The session ID need not name a stored
// session: the audit keeps it as a plain number.
func rootActor(t *testing.T, d *db.DB) audit.Actor {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(), "SELECT id FROM users WHERE is_root").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		root, _ := newRoot(t, d)
		id = root.ID
	} else if err != nil {
		t.Fatalf("find root: %v", err)
	}
	session := int64(1)
	return audit.Actor{UserID: id, Via: audit.ViaSession, SessionID: &session, Address: "203.0.113.5"}
}

// newUser adds a user who is not root and returns it with its key.
func newUser(t *testing.T, d *db.DB, name string) (User, string) {
	t.Helper()
	user, key, err := NewUsers(d).Add(t.Context(), rootActor(t, d), name)
	if err != nil {
		t.Fatalf("add user: %v", err)
	}
	return user, key
}

// newSession signs user in and returns the token and session.
func newSession(t *testing.T, d *db.DB, user User) (string, Session) {
	t.Helper()
	token, sess, err := NewSessions(d).Create(t.Context(), actorFor(user.ID, 1), user, "Firefox on Linux")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return token, sess
}

// allowUserDeletes drops the trigger that forbids deleting users. The schema
// never lets a user go, so tests that need one gone to exercise a foreign key
// or a cascade remove the trigger from their own database first.
func allowUserDeletes(t *testing.T, d *db.DB) {
	t.Helper()
	exec(t, d, "DROP TRIGGER users_never_deleted")
	// The audit names the users it was about, so it goes too.
	for _, name := range []string{"action_audit_subjects", "system_audit", "action_audit"} {
		exec(t, d, "DROP TRIGGER "+name+"_never_deleted")
		exec(t, d, "DELETE FROM "+name)
	}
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

// actorFor is userID acting through the session sessionID, as the account
// page does.
func actorFor(userID, sessionID int64) audit.Actor {
	return audit.Actor{UserID: userID, Via: audit.ViaSession, SessionID: &sessionID, Address: "203.0.113.5"}
}
