package db_test

import (
	"crypto/sha256"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/db"
)

// builtIn returns the named built-in migrations only.
func builtIn(t *testing.T, names ...string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, name := range names {
		body, err := fs.ReadFile(db.Migrations(), name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: body}
	}
	return fsys
}

func TestUsersMigrationKeepsAccountsSessionsWorking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, builtIn(t, "0001_accounts.sql"))
	if err != nil {
		t.Fatal(err)
	}
	const token = "a-session-token"
	hash := sha256.Sum256([]byte(token))
	now := time.Now().UnixMilli()
	_, err = old.ExecContext(t.Context(), `
		INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', randomblob(32), 1, 0, 0);
		INSERT INTO sessions (token_hash, user_id, device, created_at, last_used_at, expires_at) VALUES (?, 1, 'Firefox on Linux', ?, ?, ?);`,
		hash[:], now, now, now+time.Hour.Milliseconds())
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer d.Close()
	user, _, err := auth.NewSessions(d).Lookup(t.Context(), token)
	if err != nil {
		t.Fatalf("session from before the migration: %v", err)
	}
	if user.ID != 1 || user.KeyVersion != 1 || !user.Active() {
		t.Errorf("user = %+v, want active root at key version 1", user)
	}
}

func TestUsersMigrationChecksDeactivationAndKeyVersion(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = d.ExecContext(t.Context(), `
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('root', randomblob(32), 1, 0, 0);
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('ann', randomblob(32), 0, 0, 0);`)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		update  string
		allowed bool
	}{
		{"deactivate a user", "UPDATE users SET deactivated_at = 1 WHERE name = 'ann'", true},
		{"deactivate root", "UPDATE users SET deactivated_at = 1 WHERE name = 'root'", false},
		{"key version zero", "UPDATE users SET key_version = 0 WHERE name = 'ann'", false},
		{"key version two", "UPDATE users SET key_version = 2 WHERE name = 'ann'", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), tt.update)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
}

func TestNoUserBecomesRootOrStopsBeingRoot(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = d.ExecContext(t.Context(), `
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('root', randomblob(32), 1, 0, 0);
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('ann', randomblob(32), 0, 0, 0);`)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		update  string
		allowed bool
	}{
		{"a user becomes root", "UPDATE users SET is_root = 1 WHERE name = 'ann'", false},
		{"root stops being root", "UPDATE users SET is_root = 0 WHERE name = 'root'", false},
		{"root swaps with a user", "UPDATE users SET is_root = 1 - is_root", false},
		{"is_root set to what it is", "UPDATE users SET is_root = is_root", true},
		{"another column", "UPDATE users SET name = 'ann2' WHERE name = 'ann'", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), tt.update)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
	var roots []string
	rows, err := d.QueryContext(t.Context(), "SELECT name FROM users WHERE is_root = 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0] != "root" {
		t.Errorf("roots = %v, want only root", roots)
	}
}
