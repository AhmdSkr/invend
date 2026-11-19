package auth

import (
	"bytes"
	"database/sql"
	"errors"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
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
	allowUserDeletes(t, d)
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

	user, key, err := users.Add(t.Context(), rootActor(t, d), "Ann")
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
			if _, _, err := users.Add(t.Context(), rootActor(t, d), tt.user); !errors.Is(err, tt.wantErr) {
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
	if err := users.Deactivate(t.Context(), rootActor(t, d), bob.ID, versionOf(t, users, bob.ID)); err != nil {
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

	if err := users.Rename(t.Context(), rootActor(t, d), ann.ID, "Anna", versionOf(t, users, ann.ID)); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	got, err := users.Authenticate(t.Context(), "anna", key)
	if err != nil || got.ID != ann.ID || got.Name != "Anna" {
		t.Errorf("Authenticate as Anna = %+v, %v; want ann's ID under the new name", got, err)
	}
	if _, _, err := sessions.Lookup(t.Context(), token); err != nil {
		t.Errorf("session after rename: %v", err)
	}
	if err := users.Rename(t.Context(), rootActor(t, d), ann.ID, "ANNA", versionOf(t, users, ann.ID)); err != nil {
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
			if err := users.Rename(t.Context(), rootActor(t, d), tt.id, tt.newName, versionOf(t, users, tt.id)); !errors.Is(err, tt.wantErr) {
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

		if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID)); err != nil {
			t.Fatalf("Deactivate: %v", err)
		}
		first := time.Now()
		time.Sleep(time.Hour)
		if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID)); err != nil {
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

		if err := users.Deactivate(t.Context(), rootActor(t, d), root.ID, versionOf(t, users, root.ID)); !errors.Is(err, ErrIsRoot) {
			t.Errorf("Deactivate root = %v, want ErrIsRoot", err)
		}
		if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID+1, versionOf(t, users, ann.ID+1)); !errors.Is(err, ErrNoUser) {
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
			if _, err := users.Reactivate(t.Context(), rootActor(t, d), tt.id, versionOf(t, users, tt.id)); !errors.Is(err, tt.wantErr) {
				t.Errorf("Reactivate = %v, want %v", err, tt.wantErr)
			}
		})
	}

	if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID)); err != nil {
		t.Fatal(err)
	}
	key, err := users.Reactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID))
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
	_, annSecret, err := tokens.Create(t.Context(), actorFor(ann.ID, 1), ann, "sync", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}
	_, rootSecret, err := tokens.Create(t.Context(), actorFor(root.ID, 1), root, "sync", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}

	key, err := users.IssueKey(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID))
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

	if err := users.Deactivate(t.Context(), rootActor(t, d), bob.ID, versionOf(t, users, bob.ID)); err != nil {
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
			if _, err := users.IssueKey(t.Context(), rootActor(t, d), tt.id, versionOf(t, users, tt.id)); !errors.Is(err, tt.wantErr) {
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
	if err := NewUsers(d).Deactivate(t.Context(), rootActor(t, d), gone.ID, versionOf(t, NewUsers(d), gone.ID)); err != nil {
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

	_, secret, err := NewTokens(d).Create(t.Context(), actorFor(root.ID, 1), root, "sync", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatal(err)
	}

	fresh, err := users.ReplaceKey(t.Context(), actorFor(root.ID, keep.ID), root.ID, keep.ID, versionOf(t, users, root.ID))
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
	if err := users.Deactivate(t.Context(), rootActor(t, d), gone.ID, versionOf(t, users, gone.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := users.ReplaceKey(
		t.Context(),
		actorFor(gone.ID, 0),
		gone.ID,
		0,
		versionOf(t, users, gone.ID),
	); !errors.Is(err, ErrDeactivated) {
		t.Errorf("ReplaceKey for a deactivated user = %v, want ErrDeactivated", err)
	}
	if _, err := users.ReplaceKey(
		t.Context(),
		actorFor(gone.ID+1, 0),
		gone.ID+1,
		0,
		versionOf(t, users, gone.ID+1),
	); !errors.Is(err, ErrNoUser) {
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
	won, err := users.ReplaceKey(
		t.Context(),
		actorFor(root.ID, second.ID),
		root.ID,
		second.ID,
		versionOf(t, users, root.ID),
	)
	if err != nil {
		t.Fatalf("ReplaceKey: %v", err)
	}
	if _, err := users.ReplaceKey(
		t.Context(),
		actorFor(root.ID, first.ID),
		root.ID,
		first.ID,
		versionOf(t, users, root.ID),
	); !errors.Is(err, ErrNoSession) {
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

// versionOf is the version users holds id at now, or 1 for no such user, so
// a change made at it is never stale.
func versionOf(t *testing.T, users *Users, id int64) int64 {
	t.Helper()
	user, err := users.Get(t.Context(), id)
	if errors.Is(err, ErrNoUser) {
		return 1
	}
	if err != nil {
		t.Fatal(err)
	}
	return user.Version
}

// userRow is a user's row as stored, for checking what a change wrote.
type userRow struct {
	Name          string
	IsRoot        bool
	CreatedAt     int64
	KeyIssuedAt   int64
	DeactivatedAt sql.NullInt64
	KeyVersion    int64
	Version       int64
	UpdatedAt     int64
}

func storedRow(t *testing.T, d *db.DB, id int64) userRow {
	t.Helper()
	var r userRow
	err := d.QueryRowContext(t.Context(), `SELECT name, is_root, created_at, key_issued_at, deactivated_at,
		key_version, version, updated_at FROM users WHERE id = ?`, id).Scan(
		&r.Name, &r.IsRoot, &r.CreatedAt, &r.KeyIssuedAt, &r.DeactivatedAt, &r.KeyVersion, &r.Version, &r.UpdatedAt)
	if err != nil {
		t.Fatalf("read user %d: %v", id, err)
	}
	return r
}

// historyRow is the row users_history keeps for version of id.
func historyRow(t *testing.T, d *db.DB, id, version int64) (userRow, bool) {
	t.Helper()
	var r userRow
	err := d.QueryRowContext(t.Context(), `SELECT name, is_root, created_at, key_issued_at, deactivated_at,
		key_version, version, updated_at FROM users_history WHERE id = ? AND version = ?`, id, version).Scan(
		&r.Name, &r.IsRoot, &r.CreatedAt, &r.KeyIssuedAt, &r.DeactivatedAt, &r.KeyVersion, &r.Version, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return userRow{}, false
	}
	if err != nil {
		t.Fatalf("read history of user %d: %v", id, err)
	}
	return r, true
}

func historyCount(t *testing.T, d *db.DB, id int64) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM users_history WHERE id = ?", id).Scan(&n); err != nil {
		t.Fatalf("count history of user %d: %v", id, err)
	}
	return n
}

func TestANewUserStartsAtVersionOneWithNoHistory(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	ann, _ := newUser(t, d, "ann")

	for _, u := range []User{root, ann} {
		row := storedRow(t, d, u.ID)
		if u.Version != 1 || row.Version != 1 {
			t.Errorf("%s: version = %d returned and %d stored, want 1", u.Name, u.Version, row.Version)
		}
		if row.UpdatedAt != row.CreatedAt || row.CreatedAt != u.CreatedAt.UnixMilli() {
			t.Errorf("%s: updated_at = %d, created_at = %d, want both the time it was made", u.Name, row.UpdatedAt, row.CreatedAt)
		}
	}
	if n := count(t, d, "users_history"); n != 0 {
		t.Errorf("%d history rows, want none", n)
	}
}

// Every way a user is changed is one update of the row, so one version: the
// version goes up by exactly one and the row it replaced is kept whole.
func TestEveryUserChangeRaisesTheVersionByOneAndKeepsTheOldRow(t *testing.T) {
	tests := []struct {
		name string
		// deactivated deactivates the user before the change.
		deactivated bool
		// onRoot makes the change to root rather than to ann.
		onRoot bool
		change func(t *testing.T, d *db.DB, users *Users, u User) error
	}{
		{name: "rename", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			return users.Rename(t.Context(), rootActor(t, d), u.ID, "anna", u.Version)
		}},
		{name: "deactivate", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			return users.Deactivate(t.Context(), rootActor(t, d), u.ID, u.Version)
		}},
		{name: "reactivate", deactivated: true, change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, err := users.Reactivate(t.Context(), rootActor(t, d), u.ID, u.Version)
			return err
		}},
		{name: "issue a key", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, err := users.IssueKey(t.Context(), rootActor(t, d), u.ID, u.Version)
			return err
		}},
		{name: "replace the own key", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, sess := newSession(t, d, u)
			_, err := users.ReplaceKey(t.Context(), actorFor(u.ID, sess.ID), u.ID, sess.ID, u.Version)
			return err
		}},
		{name: "replace root's key at its own page", onRoot: true, change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, sess := newSession(t, d, u)
			_, err := users.ReplaceKey(t.Context(), actorFor(u.ID, sess.ID), u.ID, sess.ID, u.Version)
			return err
		}},
		{name: "reset root's key", onRoot: true, change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, err := users.ResetRootKey(t.Context())
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := openDB(t)
				users := NewUsers(d)
				root, _ := newRoot(t, d)
				ann, _ := newUser(t, d, "ann")
				target := ann
				if tt.onRoot {
					target = root
				}
				if tt.deactivated {
					if err := users.Deactivate(t.Context(), rootActor(t, d), target.ID, target.Version); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(time.Minute)
				before := storedRow(t, d, target.ID)
				historyBefore := historyCount(t, d, target.ID)
				current, err := users.Get(t.Context(), target.ID)
				if err != nil {
					t.Fatal(err)
				}

				if err := tt.change(t, d, users, current); err != nil {
					t.Fatalf("change: %v", err)
				}

				after := storedRow(t, d, target.ID)
				if after.Version != before.Version+1 {
					t.Errorf("version = %d, want %d", after.Version, before.Version+1)
				}
				if after.UpdatedAt <= before.UpdatedAt {
					t.Errorf("updated_at = %d, want it after %d", after.UpdatedAt, before.UpdatedAt)
				}
				if n := historyCount(t, d, target.ID); n != historyBefore+1 {
					t.Errorf("%d history rows, want %d", n, historyBefore+1)
				}
				old, ok := historyRow(t, d, target.ID, before.Version)
				if !ok || old != before {
					t.Errorf("history of version %d = %+v (kept %v), want the old row %+v", before.Version, old, ok, before)
				}
				if got := storedRow(t, d, root.ID).Version; !tt.onRoot && got != 1 {
					t.Errorf("root's version = %d, want it untouched", got)
				}
			})
		})
	}
}

func TestAChangeThatChangesNothingWritesNothing(t *testing.T) {
	tests := []struct {
		name string
		// deactivated deactivates ann first.
		deactivated bool
		change      func(t *testing.T, users *Users, u User) error
		wantErr     error
	}{
		{name: "rename to the same name", change: func(t *testing.T, users *Users, u User) error {
			return users.Rename(t.Context(), rootActor(t, users.db), u.ID, "ann", u.Version)
		}},
		{name: "deactivate a deactivated user", deactivated: true, change: func(t *testing.T, users *Users, u User) error {
			return users.Deactivate(t.Context(), rootActor(t, users.db), u.ID, u.Version)
		}},
		{name: "reactivate an active user", change: func(t *testing.T, users *Users, u User) error {
			_, err := users.Reactivate(t.Context(), rootActor(t, users.db), u.ID, u.Version)
			return err
		}, wantErr: ErrActive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := openDB(t)
				users := NewUsers(d)
				ann, _ := newUser(t, d, "ann")
				if tt.deactivated {
					if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, ann.Version); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(time.Minute)
				before := storedRow(t, d, ann.ID)
				historyBefore := historyCount(t, d, ann.ID)
				current, err := users.Get(t.Context(), ann.ID)
				if err != nil {
					t.Fatal(err)
				}

				if err := tt.change(t, users, current); !errors.Is(err, tt.wantErr) {
					t.Fatalf("change = %v, want %v", err, tt.wantErr)
				}

				if after := storedRow(t, d, ann.ID); after != before {
					t.Errorf("row = %+v, want it as it was, %+v", after, before)
				}
				if n := historyCount(t, d, ann.ID); n != historyBefore {
					t.Errorf("%d history rows, want %d", n, historyBefore)
				}
			})
		})
	}
}

// A change made at a version that is no longer the user's is refused, whatever
// else is wrong, and changes nothing.
func TestAStaleUserChangeIsRefusedAndChangesNothing(t *testing.T) {
	tests := []struct {
		name   string
		change func(t *testing.T, d *db.DB, users *Users, u User) error
	}{
		{name: "rename", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			return users.Rename(t.Context(), rootActor(t, d), u.ID, "anna", u.Version-1)
		}},
		{name: "deactivate", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			return users.Deactivate(t.Context(), rootActor(t, d), u.ID, u.Version-1)
		}},
		{name: "reactivate", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, err := users.Reactivate(t.Context(), rootActor(t, d), u.ID, u.Version-1)
			return err
		}},
		{name: "issue a key", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, err := users.IssueKey(t.Context(), rootActor(t, d), u.ID, u.Version-1)
			return err
		}},
		{name: "replace the own key", change: func(t *testing.T, d *db.DB, users *Users, u User) error {
			_, sess := newSession(t, d, u)
			_, err := users.ReplaceKey(t.Context(), actorFor(u.ID, sess.ID), u.ID, sess.ID, u.Version-1)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			users := NewUsers(d)
			ann, key := newUser(t, d, "ann")
			// Someone else changes ann, so the version the caller read is old.
			if err := users.Rename(t.Context(), rootActor(t, d), ann.ID, "ann2", ann.Version); err != nil {
				t.Fatal(err)
			}
			current, err := users.Get(t.Context(), ann.ID)
			if err != nil {
				t.Fatal(err)
			}
			before := storedRow(t, d, ann.ID)
			historyBefore := historyCount(t, d, ann.ID)

			if err := tt.change(t, d, users, current); !errors.Is(err, ErrStale) {
				t.Fatalf("change = %v, want ErrStale", err)
			}

			if after := storedRow(t, d, ann.ID); after != before {
				t.Errorf("row = %+v, want it as it was, %+v", after, before)
			}
			if n := historyCount(t, d, ann.ID); n != historyBefore {
				t.Errorf("%d history rows, want %d", n, historyBefore)
			}
			if _, err := users.Authenticate(t.Context(), "ann2", key); err != nil {
				t.Errorf("the key stopped working: %v", err)
			}
		})
	}
}

func TestStaleComesBeforeTheOtherRefusals(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	root, _ := newRoot(t, d)

	if err := users.Rename(t.Context(), rootActor(t, d), root.ID, "boss", root.Version+1); !errors.Is(err, ErrStale) {
		t.Errorf("Rename of root at a stale version = %v, want ErrStale, not ErrIsRoot", err)
	}
	if err := users.Rename(t.Context(), rootActor(t, d), root.ID, "boss", root.Version); !errors.Is(err, ErrIsRoot) {
		t.Errorf("Rename of root = %v, want ErrIsRoot", err)
	}
}

// The database raises the version, so a write that goes round the Go code
// still keeps the row it replaces.
func TestAnUpdateOutsideGoStillRaisesTheVersionAndKeepsHistory(t *testing.T) {
	d := openDB(t)
	ann, _ := newUser(t, d, "ann")

	exec(t, d, "UPDATE users SET name = 'anna' WHERE id = ?", ann.ID)
	exec(t, d, "UPDATE users SET name = 'ann' WHERE id = ?", ann.ID)

	if got := storedRow(t, d, ann.ID).Version; got != 3 {
		t.Errorf("version = %d, want 3", got)
	}
	if n := historyCount(t, d, ann.ID); n != 2 {
		t.Errorf("%d history rows, want 2", n)
	}
	if first, ok := historyRow(t, d, ann.ID, 1); !ok || first.Name != "ann" {
		t.Errorf("version 1 = %+v (kept %v), want name ann", first, ok)
	}
	if second, ok := historyRow(t, d, ann.ID, 2); !ok || second.Name != "anna" {
		t.Errorf("version 2 = %+v (kept %v), want name anna", second, ok)
	}
}

func TestUserHistoryNeverHoldsAKeyHash(t *testing.T) {
	d := openDB(t)
	ann, _ := newUser(t, d, "ann")
	exec(t, d, "UPDATE users SET name = 'anna' WHERE id = ?", ann.ID)

	rows, err := d.QueryContext(t.Context(), "SELECT name FROM pragma_table_info('users_history')")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(columns, "key_hash") {
		t.Errorf("users_history columns = %v, want no key_hash", columns)
	}
	for _, want := range []string{"id", "name", "is_root", "created_at", "key_issued_at", "deactivated_at", "key_version", "version", "updated_at"} {
		if !slices.Contains(columns, want) {
			t.Errorf("users_history columns = %v, want %s", columns, want)
		}
	}
}

func TestUserHistoryRefusesUpdateAndDelete(t *testing.T) {
	d := openDB(t)
	ann, _ := newUser(t, d, "ann")
	exec(t, d, "UPDATE users SET name = 'anna' WHERE id = ?", ann.ID)

	for _, stmt := range []string{"UPDATE users_history SET name = 'x'", "DELETE FROM users_history"} {
		t.Run(stmt, func(t *testing.T) {
			if _, err := d.ExecContext(t.Context(), stmt); err == nil {
				t.Error("the statement was allowed")
			}
		})
	}
	if n := historyCount(t, d, ann.ID); n != 1 {
		t.Errorf("%d history rows, want the 1 kept", n)
	}
}

func TestRootStaysFixedWithVersionsToo(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	ann, _ := newUser(t, d, "ann")

	for _, stmt := range []string{
		"UPDATE users SET is_root = 0 WHERE is_root = 1",
		"UPDATE users SET is_root = 1 WHERE name = 'ann'",
	} {
		if _, err := d.ExecContext(t.Context(), stmt); err == nil {
			t.Errorf("%s was allowed", stmt)
		}
	}
	if storedRow(t, d, root.ID).Version != 1 || storedRow(t, d, ann.ID).Version != 1 || count(t, d, "users_history") != 0 {
		t.Error("a refused update raised a version or wrote history")
	}
}

func TestUserVersionPairsNeverHoldAKeyHash(t *testing.T) {
	// A User has nowhere to hold a hash, so adding a field makes this fail
	// and asks whether it could carry key material.
	var fields []string
	for f := range reflect.TypeFor[User]().Fields() {
		fields = append(fields, f.Name)
	}
	expected := []string{"ID", "Name", "IsRoot", "CreatedAt", "KeyIssuedAt", "KeyVersion", "DeactivatedAt", "Version"}
	if !slices.Equal(fields, expected) {
		t.Errorf("User fields = %v, want %v", fields, expected)
	}
	for name, query := range map[string]string{
		"user_version_pairs": userVersionPairsSQL,
		"user_names":         userNamesSQL,
		"all_users":          allUsersSQL,
	} {
		if strings.Contains(strings.ToLower(query), "key_hash") {
			t.Errorf("%s mentions key_hash", name)
		}
	}
}

func TestUserVersionPairsReadBothSidesOfAChange(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	ann, _ := newUser(t, d, "ann")
	if err := users.Rename(t.Context(), rootActor(t, d), ann.ID, "anna", versionOf(t, users, ann.ID)); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		ref      VersionRef
		prevName string // empty for a version not recorded
		curName  string
	}{
		{"the change", VersionRef{ID: ann.ID, Version: 2}, "ann", "anna"},
		{"the first version", VersionRef{ID: ann.ID, Version: 1}, "", "ann"},
		{"a version not reached", VersionRef{ID: ann.ID, Version: 9}, "", ""},
		{"an unknown user", VersionRef{ID: 999, Version: 1}, "", ""},
	}
	refs := []VersionRef{}
	for _, tt := range tests {
		refs = append(refs, tt.ref)
	}
	pairs, err := users.VersionPairs(t.Context(), refs)
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != len(tests) {
		t.Errorf("got %d pairs, want %d", len(pairs), len(tests))
	}
	nameOf := func(u *User) string {
		if u == nil {
			return ""
		}
		return u.Name
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pair, ok := pairs[tt.ref]
			if !ok {
				t.Fatalf("no pair for %+v", tt.ref)
			}
			if got := nameOf(pair[0]); got != tt.prevName {
				t.Errorf("before: name %q, want %q", got, tt.prevName)
			}
			if got := nameOf(pair[1]); got != tt.curName {
				t.Errorf("at: name %q, want %q", got, tt.curName)
			}
			if pair[1] != nil && (pair[1].ID != tt.ref.ID || pair[1].Version != tt.ref.Version) {
				t.Errorf("at: user %d v%d, want %d v%d", pair[1].ID, pair[1].Version, tt.ref.ID, tt.ref.Version)
			}
		})
	}
}

func TestUserNamesIncludeDeactivatedUsers(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	root, _ := newRoot(t, d)
	bob, _ := newUser(t, d, "bob")
	if err := users.Deactivate(t.Context(), rootActor(t, d), bob.ID, versionOf(t, users, bob.ID)); err != nil {
		t.Fatal(err)
	}

	names, err := users.Names(t.Context(), []int64{root.ID, bob.ID, 999})
	if err != nil {
		t.Fatal(err)
	}
	expected := map[int64]string{root.ID: "root", bob.ID: "bob"}
	if !maps.Equal(names, expected) {
		t.Errorf("Names = %v, want %v", names, expected)
	}
}

func TestUsersAllIncludesDeactivatedUsers(t *testing.T) {
	d := openDB(t)
	users := NewUsers(d)
	newRoot(t, d)
	newUser(t, d, "Bob")
	alice, _ := newUser(t, d, "alice")
	if err := users.Deactivate(t.Context(), rootActor(t, d), alice.ID, versionOf(t, users, alice.ID)); err != nil {
		t.Fatal(err)
	}

	all, err := users.All(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, u := range all {
		names = append(names, u.Name)
	}
	if expected := []string{"alice", "Bob", "root"}; !slices.Equal(names, expected) {
		t.Fatalf("All names = %v, want %v", names, expected)
	}
	if all[0].Active() {
		t.Error("alice is listed as active after being deactivated")
	}
}
