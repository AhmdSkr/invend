package idempotency

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	for _, name := range []string{"first", "second"} {
		_, err = d.ExecContext(t.Context(),
			"INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES (?, randomblob(32), 0, 0, 0)", name)
		if err != nil {
			t.Fatalf("add user: %v", err)
		}
	}
	return d
}

// run calls Do in a transaction of its own and commits unless Do fails.
func run(ctx context.Context, d *db.DB, userID int64, key, resource string, hash []byte, create func() (int64, error)) (id int64, replayed bool, err error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	id, replayed, err = Do(ctx, tx, userID, key, resource, hash, create)
	if err != nil {
		return 0, false, err
	}
	return id, replayed, tx.Commit()
}

// creator returns a create that answers id and counts its calls.
func creator(id int64, calls *int) func() (int64, error) {
	return func() (int64, error) {
		*calls++
		return id, nil
	}
}

func keyCount(t *testing.T, d *db.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM idempotency").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var (
	hashA = NewHash("buy").String("a").Sum()
	hashB = NewHash("buy").String("b").Sum()
)

func TestSeen(t *testing.T) {
	tests := []struct {
		name     string
		userID   int64
		key      string
		resource string
		hash     []byte
		wantID   int64
		wantErr  error
	}{
		{"same request", 1, "k1", "purchases", hashA, 42, nil},
		{"key not used", 1, "k2", "purchases", hashA, 0, nil},
		{"key of another user", 2, "k1", "purchases", hashA, 0, nil},
		{"no key", 1, "", "purchases", hashA, 0, nil},
		{"different hash", 1, "k1", "purchases", hashB, 0, ErrKeyReused},
		{"different resource", 1, "k1", "sales", hashA, 0, ErrKeyReused},
		{"bad key", 1, "a b", "purchases", hashA, 0, ErrBadKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			var calls int
			if _, _, err := run(t.Context(), d, 1, "k1", "purchases", hashA, creator(42, &calls)); err != nil {
				t.Fatal(err)
			}
			id, found, err := Seen(t.Context(), d, tt.userID, tt.key, tt.resource, tt.hash)
			if !errors.Is(err, tt.wantErr) || id != tt.wantID || found != (tt.wantID != 0) {
				t.Errorf("Seen = %d, %t, %v; want %d, %t, %v", id, found, err, tt.wantID, tt.wantID != 0, tt.wantErr)
			}
			if n := keyCount(t, d); n != 1 {
				t.Errorf("%d keys stored, want 1: Seen writes nothing", n)
			}
		})
	}
}

func TestReplayReturnsStoredIDWithoutCreating(t *testing.T) {
	d := openDB(t)
	var calls int
	id, replayed, err := run(t.Context(), d, 1, "k1", "purchases", hashA, creator(42, &calls))
	if err != nil || id != 42 || replayed || calls != 1 {
		t.Fatalf("first = %d, %v, %v after %d calls; want 42, false, nil, 1", id, replayed, err, calls)
	}
	id, replayed, err = run(t.Context(), d, 1, "k1", "purchases", hashA, creator(99, &calls))
	if err != nil || id != 42 || !replayed || calls != 1 {
		t.Errorf("replay = %d, %v, %v after %d calls; want 42, true, nil, 1", id, replayed, err, calls)
	}
	if n := keyCount(t, d); n != 1 {
		t.Errorf("%d keys stored, want 1", n)
	}
}

func TestKeyReused(t *testing.T) {
	tests := []struct {
		name     string
		resource string
		hash     []byte
	}{
		{"different hash", "purchases", hashB},
		{"different resource", "sales", hashA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			var calls int
			if _, _, err := run(t.Context(), d, 1, "k1", "purchases", hashA, creator(42, &calls)); err != nil {
				t.Fatal(err)
			}
			_, replayed, err := run(t.Context(), d, 1, "k1", tt.resource, tt.hash, creator(43, &calls))
			if !errors.Is(err, ErrKeyReused) || replayed {
				t.Errorf("err = %v, replayed = %v; want ErrKeyReused, false", err, replayed)
			}
			if calls != 1 {
				t.Errorf("create ran %d times, want 1", calls)
			}
			var id int64
			var resource string
			if err := d.QueryRowContext(t.Context(), "SELECT resource, resource_id FROM idempotency").Scan(&resource, &id); err != nil {
				t.Fatal(err)
			}
			if resource != "purchases" || id != 42 || keyCount(t, d) != 1 {
				t.Errorf("stored %q %d, want the first key untouched", resource, id)
			}
		})
	}
}

func TestFailedCreateKeepsNoKey(t *testing.T) {
	d := openDB(t)
	refused := errors.New("refused")
	_, _, err := run(t.Context(), d, 1, "k1", "purchases", hashA, func() (int64, error) { return 0, refused })
	if !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the create's error", err)
	}
	if n := keyCount(t, d); n != 0 {
		t.Fatalf("%d keys stored, want 0", n)
	}
	var calls int
	id, replayed, err := run(t.Context(), d, 1, "k1", "purchases", hashA, creator(7, &calls))
	if err != nil || id != 7 || replayed || calls != 1 {
		t.Errorf("retry = %d, %v, %v after %d calls; want 7, false, nil, 1", id, replayed, err, calls)
	}
}

func TestEmptyKeyStoresNothing(t *testing.T) {
	d := openDB(t)
	var calls int
	for range 2 {
		id, replayed, err := run(t.Context(), d, 1, "", "purchases", hashA, creator(5, &calls))
		if err != nil || id != 5 || replayed {
			t.Fatalf("= %d, %v, %v; want 5, false, nil", id, replayed, err)
		}
	}
	if calls != 2 || keyCount(t, d) != 0 {
		t.Errorf("%d calls, %d keys; want 2 calls, 0 keys", calls, keyCount(t, d))
	}
}

func TestEmptyKeyReturnsCreateError(t *testing.T) {
	refused := errors.New("refused")
	_, _, err := run(t.Context(), openDB(t), 1, "", "purchases", hashA, func() (int64, error) { return 0, refused })
	if !errors.Is(err, refused) {
		t.Errorf("err = %v, want the create's error", err)
	}
}

func TestBadKeyIsRefusedBeforeAnything(t *testing.T) {
	tests := []struct {
		name string
		key  string
	}{
		{"65 characters", strings.Repeat("a", 65)},
		{"space", "a b"},
		{"leading space", " ab"},
		{"non-ASCII", "café"},
		{"control character", "a\x01b"},
		{"newline", "a\nb"},
		{"delete", "a\x7fb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			var calls int
			_, _, err := run(t.Context(), d, 1, tt.key, "purchases", hashA, creator(1, &calls))
			if !errors.Is(err, ErrBadKey) || calls != 0 || keyCount(t, d) != 0 {
				t.Errorf("err = %v, %d calls, %d keys; want ErrBadKey, 0, 0", err, calls, keyCount(t, d))
			}
		})
	}
}

func TestCheckKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
		bad  bool
	}{
		{"empty", "", true},
		{"one character", "a", false},
		{"all visible ASCII", "!~Az09-_.:/", false},
		{"64 characters", strings.Repeat("a", 64), false},
		{"65 characters", strings.Repeat("a", 65), true},
		{"space", "a b", true},
		{"non-ASCII", "é", true},
		{"control character", "\t", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckKey(tt.key)
			if tt.bad && !errors.Is(err, ErrBadKey) || !tt.bad && err != nil {
				t.Errorf("CheckKey(%q) = %v, bad want %v", tt.key, err, tt.bad)
			}
		})
	}
}

func TestInvalidHashOrResourceIsRefused(t *testing.T) {
	tests := []struct {
		name     string
		resource string
		hash     []byte
	}{
		{"short hash", "purchases", hashA[:31]},
		{"no hash", "purchases", nil},
		{"no resource", "", hashA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			var calls int
			_, _, err := run(t.Context(), d, 1, "k1", tt.resource, tt.hash, creator(1, &calls))
			if err == nil || errors.Is(err, ErrBadKey) || calls != 0 || keyCount(t, d) != 0 {
				t.Errorf("err = %v, %d calls, %d keys; want a plain error, 0, 0", err, calls, keyCount(t, d))
			}
		})
	}
}

func TestKeysArePerUser(t *testing.T) {
	d := openDB(t)
	var calls int
	for user, want := range map[int64]int64{1: 10, 2: 20} {
		id, replayed, err := run(t.Context(), d, user, "same", "purchases", hashA, creator(want, &calls))
		if err != nil || id != want || replayed {
			t.Errorf("user %d = %d, %v, %v; want %d, false, nil", user, id, replayed, err, want)
		}
	}
	if calls != 2 || keyCount(t, d) != 2 {
		t.Errorf("%d calls, %d keys; want 2 and 2", calls, keyCount(t, d))
	}
}

func TestKeyKeptOnlyIfTheCallerCommits(t *testing.T) {
	d := openDB(t)
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	if _, _, err := Do(t.Context(), tx, 1, "k1", "purchases", hashA, creator(1, &calls)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if n := keyCount(t, d); n != 0 {
		t.Errorf("%d keys after rollback, want 0", n)
	}
}

func TestInsertConflictIsAnError(t *testing.T) {
	d := openDB(t)
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	_, _, err = Do(t.Context(), tx, 1, "k1", "purchases", hashA, func() (int64, error) {
		// The same key lands between the lookup and the insert.
		_, err := tx.ExecContext(t.Context(),
			"INSERT INTO idempotency (user_id, key, request_hash, resource, resource_id) VALUES (1, 'k1', ?, 'purchases', 1)", hashA)
		return 2, err
	})
	if err == nil || errors.Is(err, ErrKeyReused) {
		t.Errorf("err = %v, want a plain error", err)
	}
}

func TestConcurrentRequestsWithOneKeyCreateOnce(t *testing.T) {
	d := openDB(t)
	var (
		mu      sync.Mutex
		calls   int
		ids     [2]int64
		replays [2]bool
		errs    [2]error
		wg      sync.WaitGroup
	)
	create := func() (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return int64(calls), nil
	}
	for i := range 2 {
		wg.Go(func() {
			ids[i], replays[i], errs[i] = run(t.Context(), d, 1, "k1", "purchases", hashA, create)
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	if calls != 1 || ids[0] != ids[1] || replays[0] == replays[1] || keyCount(t, d) != 1 {
		t.Errorf("%d calls, ids %v, replays %v, %d keys; want 1 call, one ID, one replay, 1 key",
			calls, ids, replays, keyCount(t, d))
	}
}
