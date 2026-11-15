package auth

import (
	"bytes"
	"errors"
	"regexp"
	"slices"
	"testing"
	"testing/synctest"
	"time"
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

	newSession(t, d, root)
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

func TestAddCreatesAUserWhoIsNotRoot(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	newRoot(t, d)

	user, key, err := users.Add(t.Context(), "Ann")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if !keyPattern.MatchString(key) {
		t.Errorf("key %q is not inu_ and 64 lower-case hex", key)
	}
	if user.ID == 0 || user.Name != "Ann" || user.IsRoot || user.KeyVersion != 1 || !user.Active() {
		t.Errorf("user = %+v, want active non-root Ann at key version 1", user)
	}
	if got, err := users.Authenticate(t.Context(), "ann", key); err != nil || got != user {
		t.Errorf("Authenticate = %+v, %v; want %+v", got, err, user)
	}

	tests := []struct {
		name    string
		user    string
		wantErr error
	}{
		{"name taken in another case", "ANN", ErrNameTaken},
		{"root's name", "Root", ErrNameTaken},
		{"invalid name", "ann b", ErrInvalidUsername},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := users.Add(t.Context(), tt.user); !errors.Is(err, tt.wantErr) {
				t.Errorf("Add(%q) = %v, want %v", tt.user, err, tt.wantErr)
			}
		})
	}
	if n := count(t, d, "users"); n != 2 {
		t.Errorf("%d users stored, want 2", n)
	}
}

func TestGetReturnsOneUser(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	root, _ := newRoot(t, d)
	ann, _ := newUser(t, d, "ann")

	for _, want := range []User{root, ann} {
		if got, err := users.Get(t.Context(), want.ID); err != nil || got != want {
			t.Errorf("Get(%d) = %+v, %v; want %+v", want.ID, got, err, want)
		}
	}
	if _, err := users.Get(t.Context(), ann.ID+1); !errors.Is(err, ErrNoUser) {
		t.Errorf("Get of an unknown ID = %v, want ErrNoUser", err)
	}
}

func TestListOrdersUsersByID(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	newRoot(t, d)
	for _, name := range []string{"carol", "Bob", "alice", "Dave"} {
		newUser(t, d, name)
	}

	tests := []struct {
		name   string
		offset int
		limit  int
		want   []string
	}{
		{"everyone", 0, 10, []string{"root", "carol", "Bob", "alice", "Dave"}},
		{"first page", 0, 2, []string{"root", "carol"}},
		{"second page", 2, 2, []string{"Bob", "alice"}},
		{"past the end", 5, 2, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, total, err := users.List(t.Context(), tt.offset, tt.limit)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			got := []string{}
			for _, u := range page {
				got = append(got, u.Name)
			}
			if !slices.Equal(got, tt.want) || total != 5 {
				t.Errorf("List = %v of %d, want %v of 5", got, total, tt.want)
			}
		})
	}

	bad := []struct {
		name          string
		offset, limit int
	}{
		{"negative offset", -1, 10},
		{"zero limit", 0, 0},
		{"negative limit", 0, -1},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := users.List(t.Context(), tt.offset, tt.limit); err == nil {
				t.Error("List succeeded, want an error")
			}
		})
	}
}

func TestListAfterPagesByIDIncludingDeactivatedUsers(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	root, _ := newRoot(t, d)
	carol, _ := newUser(t, d, "carol")
	bob, _ := newUser(t, d, "bob")
	newUser(t, d, "alice")
	if err := users.Deactivate(t.Context(), bob.ID); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}

	tests := []struct {
		name    string
		afterID int64
		limit   int
		want    []string
	}{
		{"from the start", 0, 10, []string{"root", "carol", "bob", "alice"}},
		{"first page", 0, 2, []string{"root", "carol"}},
		{"after root", root.ID, 2, []string{"carol", "bob"}},
		{"after carol", carol.ID, 10, []string{"bob", "alice"}},
		{"past the end", carol.ID + 100, 2, []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := users.ListAfter(t.Context(), tt.afterID, tt.limit)
			if err != nil {
				t.Fatalf("ListAfter: %v", err)
			}
			got := []string{}
			for _, u := range page {
				got = append(got, u.Name)
				if u.Name == "bob" && u.Active() {
					t.Error("bob is listed as active, want deactivated")
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("ListAfter = %v, want %v", got, tt.want)
			}
		})
	}

	bad := []struct {
		name    string
		afterID int64
		limit   int
	}{
		{"negative after", -1, 10},
		{"zero limit", 0, 0},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := users.ListAfter(t.Context(), tt.afterID, tt.limit); err == nil {
				t.Error("ListAfter succeeded, want an error")
			}
		})
	}
}

func TestRenameKeepsTheUsersIDSessionsAndKey(t *testing.T) {
	d := openDB(t)
	users, sessions := NewUsers(d), NewSessions(d)
	root, _ := newRoot(t, d)
	ann, key := newUser(t, d, "ann")
	newUser(t, d, "bob")
	token, _ := newSession(t, d, ann)

	if err := users.Rename(t.Context(), ann.ID, "Anna"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	got, err := users.Authenticate(t.Context(), "anna", key)
	if err != nil || got.ID != ann.ID || got.Name != "Anna" {
		t.Errorf("Authenticate as Anna = %+v, %v; want ann's ID under the new name", got, err)
	}
	if _, _, err := sessions.Lookup(t.Context(), token); err != nil {
		t.Errorf("session after rename: %v", err)
	}
	if err := users.Rename(t.Context(), ann.ID, "ANNA"); err != nil {
		t.Errorf("changing only the case of the own name = %v, want nil", err)
	}

	tests := []struct {
		name    string
		id      int64
		newName string
		wantErr error
	}{
		{"root", root.ID, "boss", ErrIsRoot},
		{"name taken in another case", ann.ID, "BOB", ErrNameTaken},
		{"root's name", ann.ID, "root", ErrNameTaken},
		{"invalid name", ann.ID, "ann b", ErrInvalidUsername},
		{"unknown user", ann.ID + 10, "zed", ErrNoUser},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := users.Rename(t.Context(), tt.id, tt.newName); !errors.Is(err, tt.wantErr) {
				t.Errorf("Rename = %v, want %v", err, tt.wantErr)
			}
		})
	}
	if got, err := users.Get(t.Context(), ann.ID); err != nil || got.Name != "ANNA" {
		t.Errorf("after refused renames, user = %+v, %v; want ANNA", got, err)
	}
}

func TestDeactivateStopsSignInAndKeepsTheFirstTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		users := NewUsers(d)
		root, _ := newRoot(t, d)
		ann, key := newUser(t, d, "ann")
		newSession(t, d, ann)
		newSession(t, d, ann)
		newSession(t, d, root)

		if err := users.Deactivate(t.Context(), ann.ID); err != nil {
			t.Fatalf("Deactivate: %v", err)
		}
		first := time.Now()
		time.Sleep(time.Hour)
		if err := users.Deactivate(t.Context(), ann.ID); err != nil {
			t.Errorf("second Deactivate = %v, want nil", err)
		}
		got, err := users.Get(t.Context(), ann.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Active() || !got.DeactivatedAt.Equal(first) {
			t.Errorf("deactivated at %v, want the first time, %v", got.DeactivatedAt, first)
		}
		if n := count(t, d, "sessions"); n != 1 {
			t.Errorf("%d sessions left, want only root's", n)
		}
		if _, err := users.Authenticate(t.Context(), "ann", key); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("Authenticate = %v, want ErrBadCredentials", err)
		}

		if err := users.Deactivate(t.Context(), root.ID); !errors.Is(err, ErrIsRoot) {
			t.Errorf("Deactivate root = %v, want ErrIsRoot", err)
		}
		if err := users.Deactivate(t.Context(), ann.ID+1); !errors.Is(err, ErrNoUser) {
			t.Errorf("Deactivate an unknown user = %v, want ErrNoUser", err)
		}
	})
}

func TestReactivateIssuesANewKey(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	root, _ := newRoot(t, d)
	ann, oldKey := newUser(t, d, "ann")

	refused := []struct {
		name    string
		id      int64
		wantErr error
	}{
		{"active user", ann.ID, ErrActive},
		{"root", root.ID, ErrIsRoot},
		{"unknown user", ann.ID + 1, ErrNoUser},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := users.Reactivate(t.Context(), tt.id); !errors.Is(err, tt.wantErr) {
				t.Errorf("Reactivate = %v, want %v", err, tt.wantErr)
			}
		})
	}

	if err := users.Deactivate(t.Context(), ann.ID); err != nil {
		t.Fatal(err)
	}
	key, err := users.Reactivate(t.Context(), ann.ID)
	if err != nil {
		t.Fatalf("Reactivate: %v", err)
	}
	if !keyPattern.MatchString(key) || key == oldKey {
		t.Errorf("new key %q is malformed or unchanged", key)
	}
	got, err := users.Authenticate(t.Context(), "ann", key)
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	if !got.Active() || got.KeyVersion != ann.KeyVersion+1 {
		t.Errorf("user = %+v, want active at key version %d", got, ann.KeyVersion+1)
	}
	if _, err := users.Authenticate(t.Context(), "ann", oldKey); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("old key: %v, want ErrBadCredentials", err)
	}
}

func TestIssueKeyReplacesAnotherUsersKeyAndEndsTheirSessions(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	root, _ := newRoot(t, d)
	ann, oldKey := newUser(t, d, "ann")
	bob, _ := newUser(t, d, "bob")
	newSession(t, d, ann)
	newSession(t, d, ann)
	newSession(t, d, root)
	tokens := NewTokens(d)
	_, annSecret, err := tokens.Create(t.Context(), ann, "sync", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}
	_, rootSecret, err := tokens.Create(t.Context(), root, "sync", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}

	key, err := users.IssueKey(t.Context(), ann.ID)
	if err != nil {
		t.Fatalf("IssueKey: %v", err)
	}
	if !keyPattern.MatchString(key) || key == oldKey {
		t.Errorf("new key %q is malformed or unchanged", key)
	}
	got, err := users.Authenticate(t.Context(), "ann", key)
	if err != nil || got.KeyVersion != ann.KeyVersion+1 {
		t.Errorf("new key = %+v, %v; want key version %d", got, err, ann.KeyVersion+1)
	}
	if _, err := users.Authenticate(t.Context(), "ann", oldKey); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("old key: %v, want ErrBadCredentials", err)
	}
	if n := count(t, d, "sessions"); n != 1 {
		t.Errorf("%d sessions left, want only root's", n)
	}
	if _, _, err := tokens.Lookup(t.Context(), annSecret); !errors.Is(err, ErrNoToken) {
		t.Errorf("the user's token: %v, want ErrNoToken", err)
	}
	if _, _, err := tokens.Lookup(t.Context(), rootSecret); err != nil {
		t.Errorf("root's token: %v, want it still working", err)
	}

	if err := users.Deactivate(t.Context(), bob.ID); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		id      int64
		wantErr error
	}{
		{"root", root.ID, ErrIsRoot},
		{"deactivated user", bob.ID, ErrDeactivated},
		{"unknown user", bob.ID + 1, ErrNoUser},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := users.IssueKey(t.Context(), tt.id); !errors.Is(err, tt.wantErr) {
				t.Errorf("IssueKey = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestAuthenticate(t *testing.T) {
	d := openDB(t)
	root, key := newRoot(t, d)
	otherKey, _ := newKey()
	gone, goneKey := newUser(t, d, "gone")
	if err := NewUsers(d).Deactivate(t.Context(), gone.ID); err != nil {
		t.Fatal(err)
	}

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
		{"deactivated user with the right key", "gone", goneKey, ErrBadCredentials},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user, err := NewUsers(d).Authenticate(t.Context(), tt.user, tt.key)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Authenticate = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == nil && user != root {
				t.Errorf("user = %+v, want %+v", user, root)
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
	keepToken, keep := newSession(t, d, root)
	otherToken, _ := newSession(t, d, root)

	_, secret, err := NewTokens(d).Create(t.Context(), root, "sync", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}

	fresh, err := users.ReplaceKey(t.Context(), root.ID, keep.ID)
	if err != nil {
		t.Fatalf("ReplaceKey: %v", err)
	}
	if _, _, err := NewTokens(d).Lookup(t.Context(), secret); err != nil {
		t.Errorf("token after replacing the key: %v, want it still working", err)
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
	if user, _, err := sessions.Lookup(t.Context(), keepToken); err != nil || user.KeyVersion != root.KeyVersion+1 {
		t.Errorf("kept session = %+v, %v; want it moved to key version %d", user, err, root.KeyVersion+1)
	}
	if _, _, err := sessions.Lookup(t.Context(), otherToken); !errors.Is(err, ErrNoSession) {
		t.Errorf("other session: %v, want ErrNoSession", err)
	}
	if n := count(t, d, "sessions"); n != 1 {
		t.Errorf("%d sessions left, want only the kept one", n)
	}

	gone, _ := newUser(t, d, "gone")
	if err := users.Deactivate(t.Context(), gone.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := users.ReplaceKey(t.Context(), gone.ID, 0); !errors.Is(err, ErrDeactivated) {
		t.Errorf("ReplaceKey for a deactivated user = %v, want ErrDeactivated", err)
	}
	if _, err := users.ReplaceKey(t.Context(), gone.ID+1, 0); !errors.Is(err, ErrNoUser) {
		t.Errorf("ReplaceKey for an unknown user = %v, want ErrNoUser", err)
	}
}

func TestReplaceKeyRefusesASessionAnotherChangeEnded(t *testing.T) {
	d := openDB(t)
	users, sessions := NewUsers(d), NewSessions(d)
	root, _ := newRoot(t, d)
	_, first := newSession(t, d, root)
	secondToken, second := newSession(t, d, root)

	// The second device replaces the key first, which ends the first session.
	won, err := users.ReplaceKey(t.Context(), root.ID, second.ID)
	if err != nil {
		t.Fatalf("ReplaceKey: %v", err)
	}
	if _, err := users.ReplaceKey(t.Context(), root.ID, first.ID); !errors.Is(err, ErrNoSession) {
		t.Fatalf("ReplaceKey keeping an ended session = %v, want ErrNoSession", err)
	}
	if _, err := users.Authenticate(t.Context(), "root", won); err != nil {
		t.Errorf("the key that won: %v, want it still working", err)
	}
	if _, _, err := sessions.Lookup(t.Context(), secondToken); err != nil {
		t.Errorf("the session that won: %v, want it still signed in", err)
	}
}

func TestResetRootKeyEndsEveryRootSession(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	if _, err := users.ResetRootKey(t.Context()); !errors.Is(err, ErrNoRoot) {
		t.Fatalf("ResetRootKey without root = %v, want ErrNoRoot", err)
	}

	root, oldKey := newRoot(t, d)
	newSession(t, d, root)
	newSession(t, d, root)

	key, err := users.ResetRootKey(t.Context())
	if err != nil {
		t.Fatalf("ResetRootKey: %v", err)
	}
	if !keyPattern.MatchString(key) || key == oldKey {
		t.Errorf("new key %q is malformed or unchanged", key)
	}
	if got, err := users.Authenticate(t.Context(), "root", key); err != nil || got.KeyVersion != root.KeyVersion+1 {
		t.Errorf("new key = %+v, %v; want key version %d", got, err, root.KeyVersion+1)
	}
	if _, err := users.Authenticate(t.Context(), "root", oldKey); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("old key: %v, want ErrBadCredentials", err)
	}
	if n := count(t, d, "sessions"); n != 0 {
		t.Errorf("%d sessions left, want 0", n)
	}
}
