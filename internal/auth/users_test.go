package auth

import (
	"bytes"
	"errors"
	"regexp"
	"testing"
)

var keyPattern = regexp.MustCompile(`^inu_[0-9a-f]{64}$`)

func TestUsersSchemaHoldsOneRootAndNamesUniqueIgnoringCase(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	insert := "INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES (?, randomblob(32), ?, 0, 0)"

	if _, err := d.ExecContext(t.Context(), insert, "other", 1); err == nil {
		t.Error("a second root was stored")
	}
	if _, err := d.ExecContext(t.Context(), insert, "ROOT", 0); err == nil {
		t.Error("a name differing only in case was stored")
	}
	if _, err := d.ExecContext(t.Context(), insert, "", 0); err == nil {
		t.Error("an empty name was stored")
	}

	newSession(t, d, root.ID)
	exec(t, d, "DELETE FROM users WHERE id = ?", root.ID)
	if n := count(t, d, "sessions"); n != 0 {
		t.Errorf("deleting the user left %d sessions", n)
	}
}

func TestCreateRootStoresOnlyTheKeyHashAndRefusesASecond(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	if exists, err := users.RootExists(t.Context()); err != nil || exists {
		t.Fatalf("RootExists before setup = %v, %v; want false, nil", exists, err)
	}

	user, key, err := users.CreateRoot(t.Context(), "Ann")
	if err != nil {
		t.Fatalf("CreateRoot: %v", err)
	}
	if !keyPattern.MatchString(key) {
		t.Errorf("key %q is not inu_ and 64 lower-case hex", key)
	}
	if user.Name != "Ann" || !user.IsRoot || user.ID == 0 {
		t.Errorf("user = %+v, want root named Ann with an ID", user)
	}
	var stored []byte
	if err := d.QueryRowContext(t.Context(), "SELECT key_hash FROM users WHERE id = ?", user.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, digest(key)) {
		t.Error("stored hash is not the SHA-256 of the key")
	}
	if exists, err := users.RootExists(t.Context()); err != nil || !exists {
		t.Errorf("RootExists after setup = %v, %v; want true, nil", exists, err)
	}

	if _, _, err := users.CreateRoot(t.Context(), "Bob"); !errors.Is(err, ErrRootExists) {
		t.Errorf("second CreateRoot = %v, want ErrRootExists", err)
	}
	if n := count(t, d, "users"); n != 1 {
		t.Errorf("%d users stored, want 1", n)
	}
}

func TestCreateRootRefusesAnInvalidName(t *testing.T) {
	d := openDB(t)
	if _, _, err := NewUsers(d).CreateRoot(t.Context(), "ann b"); !errors.Is(err, ErrInvalidUsername) {
		t.Errorf("CreateRoot = %v, want ErrInvalidUsername", err)
	}
	if n := count(t, d, "users"); n != 0 {
		t.Errorf("%d users stored, want 0", n)
	}
}

func TestAuthenticate(t *testing.T) {
	d := openDB(t)
	root, key := newRoot(t, d)
	otherKey, _ := newKey()

	tests := []struct {
		name    string
		user    string
		key     string
		wantErr error
	}{
		{"right name and key", "root", key, nil},
		{"name in another case", "ROOT", key, nil},
		{"wrong key", "root", otherKey, ErrBadCredentials},
		{"unknown name", "nobody", key, ErrBadCredentials},
		{"empty key", "root", "", ErrBadCredentials},
		{"empty name", "", key, ErrBadCredentials},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user, err := NewUsers(d).Authenticate(t.Context(), tt.user, tt.key)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Authenticate = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && (user.ID != root.ID || user.Name != "root" || !user.IsRoot) {
				t.Errorf("user = %+v, want root", user)
			}
			if tt.wantErr != nil && err.Error() != ErrBadCredentials.Error() {
				t.Errorf("error %q says more than %q", err, ErrBadCredentials)
			}
		})
	}
}

func TestReplaceKeyEndsEveryOtherSession(t *testing.T) {
	d := openDB(t)
	users, sessions := NewUsers(d), NewSessions(d)
	root, oldKey := newRoot(t, d)
	keepToken, keep := newSession(t, d, root.ID)
	otherToken, _ := newSession(t, d, root.ID)

	fresh, err := users.ReplaceKey(t.Context(), root.ID, keep.ID)
	if err != nil {
		t.Fatalf("ReplaceKey: %v", err)
	}
	if !keyPattern.MatchString(fresh) || fresh == oldKey {
		t.Errorf("new key %q is malformed or unchanged", fresh)
	}
	if _, err := users.Authenticate(t.Context(), "root", oldKey); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("old key: %v, want ErrBadCredentials", err)
	}
	if _, err := users.Authenticate(t.Context(), "root", fresh); err != nil {
		t.Errorf("new key: %v", err)
	}
	if _, _, err := sessions.Lookup(t.Context(), keepToken); err != nil {
		t.Errorf("kept session: %v", err)
	}
	if _, _, err := sessions.Lookup(t.Context(), otherToken); !errors.Is(err, ErrNoSession) {
		t.Errorf("other session: %v, want ErrNoSession", err)
	}

	if _, err := users.ReplaceKey(t.Context(), root.ID+1, 0); !errors.Is(err, ErrNoUser) {
		t.Errorf("ReplaceKey for an unknown user = %v, want ErrNoUser", err)
	}
}

func TestResetRootKeyEndsEveryRootSession(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	if _, err := users.ResetRootKey(t.Context()); !errors.Is(err, ErrNoRoot) {
		t.Fatalf("ResetRootKey without root = %v, want ErrNoRoot", err)
	}

	root, oldKey := newRoot(t, d)
	newSession(t, d, root.ID)
	newSession(t, d, root.ID)

	key, err := users.ResetRootKey(t.Context())
	if err != nil {
		t.Fatalf("ResetRootKey: %v", err)
	}
	if !keyPattern.MatchString(key) || key == oldKey {
		t.Errorf("new key %q is malformed or unchanged", key)
	}
	if _, err := users.Authenticate(t.Context(), "root", key); err != nil {
		t.Errorf("new key: %v", err)
	}
	if _, err := users.Authenticate(t.Context(), "root", oldKey); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("old key: %v, want ErrBadCredentials", err)
	}
	if n := count(t, d, "sessions"); n != 0 {
		t.Errorf("%d sessions left, want 0", n)
	}
}
