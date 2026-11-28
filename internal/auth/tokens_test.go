package auth

import (
	"bytes"
	"database/sql"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

var tokenSecretPattern = regexp.MustCompile(`^int_[0-9a-f]{64}$`)

const day = 24 * time.Hour

// newAPIToken makes a read token for user that never expires and returns its
// secret and the token.
func newAPIToken(t *testing.T, d *db.DB, user User) (string, Token) {
	t.Helper()
	tok, secret, err := NewTokens(d).Create(t.Context(), actorFor(user.ID, 1), user, "ci", ScopeRead, ExpiryNone)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}
	return secret, tok
}

func TestTokensSchemaChecksScopeLabelHashAndOwner(t *testing.T) {
	d := openDB(t)
	ann, _ := newUser(t, d, "ann")
	insert := "INSERT INTO tokens (user_id, label, scope, hash, created_at) VALUES (?, ?, ?, ?, 0)"
	hash := bytes.Repeat([]byte{1}, 32)
	exec(t, d, insert, ann.ID, "ci", "read", hash)

	tests := []struct {
		name    string
		userID  int64
		label   string
		scope   string
		hash    []byte
		allowed bool
	}{
		{"read-write scope", ann.ID, "ci", "read-write", bytes.Repeat([]byte{2}, 32), true},
		{"unknown scope", ann.ID, "ci", "write", bytes.Repeat([]byte{3}, 32), false},
		{"empty label", ann.ID, "", "read", bytes.Repeat([]byte{4}, 32), false},
		{"64 character label", ann.ID, strings.Repeat("é", 64), "read", bytes.Repeat([]byte{5}, 32), true},
		{"65 character label", ann.ID, strings.Repeat("a", 65), "read", bytes.Repeat([]byte{6}, 32), false},
		{"short hash", ann.ID, "ci", "read", bytes.Repeat([]byte{7}, 31), false},
		{"hash taken", ann.ID, "ci", "read", hash, false},
		{"no such owner", ann.ID + 100, "ci", "read", bytes.Repeat([]byte{8}, 32), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), insert, tt.userID, tt.label, tt.scope, tt.hash)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}

	allowUserDeletes(t, d)
	if _, err := d.ExecContext(t.Context(), "DELETE FROM users WHERE id = ?", ann.ID); err == nil {
		t.Error("deleted a user who has tokens")
	}
}

func TestTokenStatus(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	tests := []struct {
		name string
		tok  Token
		want TokenStatus
	}{
		{"no expiry", Token{}, TokenLive},
		{"before expiry", Token{ExpiresAt: now.Add(time.Millisecond)}, TokenLive},
		{"at expiry", Token{ExpiresAt: now}, TokenExpired},
		{"revoked", Token{RevokedAt: now.Add(-time.Hour)}, TokenRevoked},
		{"revoked and expired", Token{ExpiresAt: now.Add(-time.Hour), RevokedAt: now.Add(-time.Hour)}, TokenRevoked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.tok.Status(now); got != tt.want {
				t.Errorf("Status = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCreateTokenIssuesASecretAndStoresOnlyItsHash(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	tok, first, err := NewTokens(d).Create(
		t.Context(),
		actorFor(root.ID, 1),
		root,
		"Point of sale",
		ScopeReadWrite,
		ExpiryNone,
	)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := newAPIToken(t, d, root)

	if !tokenSecretPattern.MatchString(first) {
		t.Errorf("secret %q is not int_ and 64 lower-case hex characters", first)
	}
	if first == second {
		t.Error("two tokens got the same secret")
	}
	if tok.UserID != root.ID || tok.Label != "Point of sale" || tok.Scope != ScopeReadWrite ||
		tok.CreatedAt.IsZero() || !tok.ExpiresAt.IsZero() || !tok.LastUsedAt.IsZero() || !tok.RevokedAt.IsZero() {
		t.Errorf("token = %+v", tok)
	}
	var stored []byte
	if err := d.QueryRowContext(t.Context(), "SELECT hash FROM tokens WHERE id = ?", tok.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, digest(first)) {
		t.Error("stored hash is not the SHA-256 of the secret")
	}
}

func TestCreateTokenSetsTheChosenExpiry(t *testing.T) {
	tests := []struct {
		name   string
		expiry Expiry
		want   time.Duration
	}{
		{"none", ExpiryNone, 0},
		{"30 days", Expiry30Days, 30 * day},
		{"90 days", Expiry90Days, 90 * day},
		{"365 days", Expiry365Days, 365 * day},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := openDB(t)
				root, _ := newRoot(t, d)
				tok, _, err := NewTokens(d).Create(t.Context(), actorFor(root.ID, 1), root, "ci", ScopeRead, tt.expiry)
				if err != nil {
					t.Fatal(err)
				}
				want := time.Time{}
				if tt.want > 0 {
					want = time.Now().Add(tt.want)
				}
				if !tok.ExpiresAt.Equal(want) {
					t.Errorf("ExpiresAt = %v, want %v", tok.ExpiresAt, want)
				}
				listed, _, err := NewTokens(d).List(t.Context(), root.ID, 0, 1)
				if err != nil || len(listed) != 1 || listed[0] != tok {
					t.Errorf("List = %+v, %v; want %+v", listed, err, tok)
				}
			})
		})
	}
}

func TestCreateTokenRefusesBadInputAndInactiveOwners(t *testing.T) {
	d := openDB(t)
	tokens := NewTokens(d)
	users := NewUsers(d)
	root, _ := newRoot(t, d)
	gone, _ := newUser(t, d, "gone")
	allowUserDeletes(t, d)
	exec(t, d, "DELETE FROM users WHERE id = ?", gone.ID)
	ann, _ := newUser(t, d, "ann")
	if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID)); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		owner   User
		label   string
		scope   Scope
		expiry  Expiry
		wantErr error
	}{
		{"empty label", root, "", ScopeRead, ExpiryNone, ErrInvalidLabel},
		{"long label", root, strings.Repeat("a", 65), ScopeRead, ExpiryNone, ErrInvalidLabel},
		{"no scope", root, "ci", "", ExpiryNone, ErrInvalidScope},
		{"unknown scope", root, "ci", "write", ExpiryNone, ErrInvalidScope},
		{"no expiry chosen", root, "ci", ScopeRead, 0, ErrInvalidExpiry},
		{"unknown expiry", root, "ci", ScopeRead, Expiry365Days + 1, ErrInvalidExpiry},
		{"deactivated owner", ann, "ci", ScopeRead, ExpiryNone, ErrDeactivated},
		{"removed owner", gone, "ci", ScopeRead, ExpiryNone, ErrNoUser},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, secret, err := tokens.Create(
				t.Context(),
				actorFor(tt.owner.ID, 1),
				tt.owner,
				tt.label,
				tt.scope,
				tt.expiry,
			)
			if !errors.Is(err, tt.wantErr) || secret != "" {
				t.Errorf("Create = %q, %v; want no secret and %v", secret, err, tt.wantErr)
			}
		})
	}
	if n := count(t, d, "tokens"); n != 0 {
		t.Errorf("%d tokens stored, want none", n)
	}
}

func TestCreateTokenAllowsFiftyLiveTokens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		tokens := NewTokens(d)
		root, _ := newRoot(t, d)
		ann, _ := newUser(t, d, "ann")
		_, first := newAPIToken(t, d, ann)
		for range 50 - 2 {
			newAPIToken(t, d, ann)
		}
		if _, _, err := tokens.Create(
			t.Context(),
			actorFor(ann.ID, 1),
			ann,
			"short",
			ScopeRead,
			Expiry30Days,
		); err != nil {
			t.Fatalf("token 50: %v", err)
		}

		if _, _, err := tokens.Create(
			t.Context(),
			actorFor(ann.ID, 1),
			ann,
			"ci",
			ScopeRead,
			ExpiryNone,
		); !errors.Is(err, ErrTooManyTokens) {
			t.Fatalf("token 51 = %v, want ErrTooManyTokens", err)
		}
		newAPIToken(t, d, root)

		time.Sleep(30 * day)
		newAPIToken(t, d, ann)
		if _, _, err := tokens.Create(
			t.Context(),
			actorFor(ann.ID, 1),
			ann,
			"ci",
			ScopeRead,
			ExpiryNone,
		); !errors.Is(err, ErrTooManyTokens) {
			t.Fatalf("token 51 after one expired and one replaced it = %v, want ErrTooManyTokens", err)
		}

		if err := tokens.Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, first.ID); err != nil {
			t.Fatal(err)
		}
		newAPIToken(t, d, ann)
	})
}

func TestLookupTokenFindsTheTokenAndItsOwner(t *testing.T) {
	d := openDB(t)
	root, _ := newRoot(t, d)
	ann, _ := newUser(t, d, "ann")
	newAPIToken(t, d, root)
	secret, created := newAPIToken(t, d, ann)

	user, tok, err := NewTokens(d).Lookup(t.Context(), secret)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != ann.ID || user.Name != "ann" {
		t.Errorf("user = %+v, want ann", user)
	}
	created.LastUsedAt = tok.LastUsedAt
	if tok != created {
		t.Errorf("token = %+v, want %+v", tok, created)
	}
}

func TestLookupTokenRefusesEveryBadTokenAlike(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		tokens := NewTokens(d)
		users := NewUsers(d)
		root, rootKey := newRoot(t, d)
		ann, _ := newUser(t, d, "ann")
		bob, _ := newUser(t, d, "bob")

		good, _ := newAPIToken(t, d, root)
		_, expiring, err := tokens.Create(t.Context(), actorFor(root.ID, 1), root, "short", ScopeRead, Expiry30Days)
		if err != nil {
			t.Fatal(err)
		}
		revoked, revokedTok := newAPIToken(t, d, root)
		if err := tokens.Revoke(t.Context(), actorFor(root.ID, 1), root.ID, revokedTok.ID); err != nil {
			t.Fatal(err)
		}
		deactivated, _ := newAPIToken(t, d, ann)
		if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID)); err != nil {
			t.Fatal(err)
		}
		reactivated, _ := newAPIToken(t, d, bob)
		if err := users.Deactivate(t.Context(), rootActor(t, d), bob.ID, versionOf(t, users, bob.ID)); err != nil {
			t.Fatal(err)
		}
		if _, err := users.Reactivate(t.Context(), rootActor(t, d), bob.ID, versionOf(t, users, bob.ID)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * day)

		tests := []struct {
			name   string
			secret string
		}{
			{"empty", ""},
			{"prefix only", "int_"},
			{"no prefix", good[len(tokenPrefix):]},
			{"upper-case hex", tokenPrefix + strings.ToUpper(good[len(tokenPrefix):])},
			{"one character short", good[:len(good)-1]},
			{"one character more", good + "0"},
			{"surrounding space", " " + good},
			{"a user key", rootKey},
			{"unknown", tokenPrefix + strings.Repeat("0", 64)},
			{"expired", expiring},
			{"revoked", revoked},
			{"owner deactivated", deactivated},
			{"owner deactivated and reactivated", reactivated},
		}
		// Subtests cannot run inside a synctest bubble, so each failure names
		// its case.
		for _, tt := range tests {
			user, tok, err := tokens.Lookup(t.Context(), tt.secret)
			// The very same value, not merely one wrapping it, so no refusal
			// can be told from another.
			if err != ErrNoToken || user != (User{}) || tok != (Token{}) {
				t.Errorf("%s: Lookup = %+v, %+v, %v; want nothing and ErrNoToken", tt.name, user, tok, err)
			}
		}
		if _, _, err := tokens.Lookup(t.Context(), good); err != nil {
			t.Errorf("Lookup of the good token: %v", err)
		}
	})
}

func TestLookupTokenRecordsUseAtMostHourly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		tokens := NewTokens(d)
		root, _ := newRoot(t, d)
		secret, _ := newAPIToken(t, d, root)

		time.Sleep(time.Minute)
		first := time.Now()
		_, tok, err := tokens.Lookup(t.Context(), secret)
		if err != nil {
			t.Fatal(err)
		}
		if !tok.LastUsedAt.Equal(first) {
			t.Errorf("first use recorded as %v, want %v", tok.LastUsedAt, first)
		}

		time.Sleep(time.Hour)
		if _, tok, err = tokens.Lookup(t.Context(), secret); err != nil {
			t.Fatal(err)
		}
		if !tok.LastUsedAt.Equal(first) {
			t.Errorf("use within the hour moved last use to %v", tok.LastUsedAt)
		}

		time.Sleep(time.Millisecond)
		now := time.Now()
		if _, tok, err = tokens.Lookup(t.Context(), secret); err != nil {
			t.Fatal(err)
		}
		if !tok.LastUsedAt.Equal(now) {
			t.Errorf("after an hour, last use = %v, want %v", tok.LastUsedAt, now)
		}
		listed, _, err := tokens.List(t.Context(), root.ID, 0, 1)
		if err != nil || len(listed) != 1 || !listed[0].LastUsedAt.Equal(now) {
			t.Errorf("Lookup did not persist the use: %+v, %v", listed, err)
		}
	})
}

func TestListTokensKeepsEndedTokensThirtyDays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		tokens := NewTokens(d)
		root, _ := newRoot(t, d)
		ann, _ := newUser(t, d, "ann")
		create := func(label string, expiry Expiry) Token {
			t.Helper()
			tok, _, err := tokens.Create(t.Context(), actorFor(root.ID, 1), root, label, ScopeRead, expiry)
			if err != nil {
				t.Fatal(err)
			}
			return tok
		}
		create("a", ExpiryNone)
		newAPIToken(t, d, ann)
		create("b", Expiry30Days)
		revoked := create("c", ExpiryNone)
		create("d", ExpiryNone)
		if err := tokens.Revoke(t.Context(), actorFor(root.ID, 1), root.ID, revoked.ID); err != nil {
			t.Fatal(err)
		}

		list := func(offset, limit int) ([]string, int) {
			t.Helper()
			page, total, err := tokens.List(t.Context(), root.ID, offset, limit)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			got := []string{}
			for _, tok := range page {
				got = append(got, tok.Label+" "+tok.Status(time.Now()).String())
			}
			return got, total
		}

		pages := []struct {
			name          string
			offset, limit int
			want          []string
		}{
			{"all", 0, 10, []string{"a live", "b live", "c revoked", "d live"}},
			{"first page", 0, 2, []string{"a live", "b live"}},
			{"second page", 2, 2, []string{"c revoked", "d live"}},
			{"past the end", 4, 2, []string{}},
		}
		// Subtests cannot run inside a synctest bubble, so each failure names
		// its case.
		for _, tt := range pages {
			if got, total := list(tt.offset, tt.limit); !slices.Equal(got, tt.want) || total != 4 {
				t.Errorf("%s: List = %v of %d, want %v of 4", tt.name, got, total, tt.want)
			}
		}

		time.Sleep(30*day - time.Millisecond)
		if got, total := list(0, 10); !slices.Equal(got, []string{"a live", "b live", "c revoked", "d live"}) || total != 4 {
			t.Errorf("just before 30 days, List = %v of %d", got, total)
		}
		time.Sleep(time.Millisecond)
		if got, total := list(0, 10); !slices.Equal(got, []string{"a live", "b expired", "d live"}) || total != 3 {
			t.Errorf("at 30 days, List = %v of %d, want the revoked token gone", got, total)
		}
		time.Sleep(30 * day)
		if got, total := list(0, 10); !slices.Equal(got, []string{"a live", "d live"}) || total != 2 {
			t.Errorf("at 60 days, List = %v of %d, want the expired token gone", got, total)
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
			if _, _, err := tokens.List(t.Context(), root.ID, tt.offset, tt.limit); err == nil {
				t.Errorf("%s: List succeeded, want an error", tt.name)
			}
		}
	})
}

func TestRevokeTokenRevokesOnlyTheUsersOwnToken(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		tokens := NewTokens(d)
		root, _ := newRoot(t, d)
		ann, _ := newUser(t, d, "ann")
		secret, tok := newAPIToken(t, d, ann)

		if err := tokens.Revoke(t.Context(), actorFor(root.ID, 1), root.ID, tok.ID); !errors.Is(err, ErrNoToken) {
			t.Errorf("Revoke of another user's token = %v, want ErrNoToken", err)
		}
		if err := tokens.Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, tok.ID+1); !errors.Is(err, ErrNoToken) {
			t.Errorf("Revoke of no token = %v, want ErrNoToken", err)
		}
		if _, _, err := tokens.Lookup(t.Context(), secret); err != nil {
			t.Fatalf("token stopped working after refused revokes: %v", err)
		}

		revokedAt := time.Now()
		if err := tokens.Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, tok.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := tokens.Lookup(t.Context(), secret); !errors.Is(err, ErrNoToken) {
			t.Errorf("Lookup after revoke = %v, want ErrNoToken", err)
		}
		time.Sleep(time.Hour)
		if err := tokens.Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, tok.ID); err != nil {
			t.Errorf("revoking again: %v", err)
		}
		listed, _, err := tokens.List(t.Context(), ann.ID, 0, 1)
		if err != nil || len(listed) != 1 || !listed[0].RevokedAt.Equal(revokedAt) {
			t.Errorf("List = %+v, %v; want revoked at %v, the first time", listed, err, revokedAt)
		}
	})
}

func TestEndedTokensAreDeletedThirtyDaysLater(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		tokens := NewTokens(d)
		root, _ := newRoot(t, d)
		newAPIToken(t, d, root)
		_, revoked := newAPIToken(t, d, root)
		if err := tokens.Revoke(t.Context(), actorFor(root.ID, 1), root.ID, revoked.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := tokens.Create(
			t.Context(),
			actorFor(root.ID, 1),
			root,
			"short",
			ScopeRead,
			Expiry30Days,
		); err != nil {
			t.Fatal(err)
		}

		time.Sleep(30*day - time.Millisecond)
		newSession(t, d, root)
		if n := count(t, d, "tokens"); n != 3 {
			t.Errorf("just before 30 days, %d tokens stored, want 3", n)
		}
		time.Sleep(time.Millisecond)
		newSession(t, d, root)
		if n := count(t, d, "tokens"); n != 2 {
			t.Errorf("signing in 30 days after a revoke left %d tokens, want 2", n)
		}
		time.Sleep(30 * day)
		newAPIToken(t, d, root)
		if n := count(t, d, "tokens"); n != 2 {
			t.Errorf("making a token 30 days after one expired left %d tokens, want 2", n)
		}
	})
}

func TestDeactivateRevokesTokensAndReactivateLeavesThemRevoked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := openDB(t)
		tokens := NewTokens(d)
		users := NewUsers(d)
		newRoot(t, d)
		ann, _ := newUser(t, d, "ann")
		bob, _ := newUser(t, d, "bob")
		earlier, earlierTok := newAPIToken(t, d, ann)
		live, _ := newAPIToken(t, d, ann)
		bobs, _ := newAPIToken(t, d, bob)
		firstRevoke := time.Now()
		if err := tokens.Revoke(t.Context(), actorFor(ann.ID, 1), ann.ID, earlierTok.ID); err != nil {
			t.Fatal(err)
		}

		time.Sleep(time.Hour)
		deactivatedAt := time.Now()
		if err := users.Deactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID)); err != nil {
			t.Fatal(err)
		}
		if _, err := users.Reactivate(t.Context(), rootActor(t, d), ann.ID, versionOf(t, users, ann.ID)); err != nil {
			t.Fatal(err)
		}

		for _, secret := range []string{earlier, live} {
			if _, _, err := tokens.Lookup(t.Context(), secret); !errors.Is(err, ErrNoToken) {
				t.Errorf("Lookup after deactivate and reactivate = %v, want ErrNoToken", err)
			}
		}
		listed, _, err := tokens.List(t.Context(), ann.ID, 0, 10)
		if err != nil || len(listed) != 2 {
			t.Fatalf("List = %+v, %v", listed, err)
		}
		if !listed[0].RevokedAt.Equal(firstRevoke) || !listed[1].RevokedAt.Equal(deactivatedAt) {
			t.Errorf("revoked at %v and %v, want %v and %v", listed[0].RevokedAt, listed[1].RevokedAt, firstRevoke, deactivatedAt)
		}
		if _, _, err := tokens.Lookup(t.Context(), bobs); err != nil {
			t.Errorf("another user's token stopped working: %v", err)
		}
	})
}

func TestTokenRefsOmitPrunedTokens(t *testing.T) {
	d := openDB(t)
	tokens := NewTokens(d)
	root, _ := newRoot(t, d)
	_, live := newAPIToken(t, d, root)
	_, revoked := newAPIToken(t, d, root)
	if err := tokens.Revoke(t.Context(), actorFor(root.ID, 1), root.ID, revoked.ID); err != nil {
		t.Fatal(err)
	}
	ids := []int64{live.ID, revoked.ID, 999}

	refs, err := tokens.Refs(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	expected := map[int64]TokenRef{
		live.ID:    {Label: "ci", UserID: root.ID},
		revoked.ID: {Label: "ci", UserID: root.ID},
	}
	if !maps.Equal(refs, expected) {
		t.Errorf("before pruning, Refs = %v, want %v", refs, expected)
	}

	later := time.Now().Add(tokenRetention + day).UnixMilli()
	if err := db.InTx(t.Context(), d, func(tx *sql.Tx) error { return pruneTokens(t.Context(), tx, later) }); err != nil {
		t.Fatal(err)
	}
	refs, err = tokens.Refs(t.Context(), ids)
	if err != nil {
		t.Fatal(err)
	}
	delete(expected, revoked.ID)
	if !maps.Equal(refs, expected) {
		t.Errorf("after pruning, Refs = %v, want %v", refs, expected)
	}
}

func TestTokenPrefix(t *testing.T) {
	tests := []struct {
		name string
		sent string
		want string
	}{
		{"empty", "", ""},
		{"short", "int_", "int_"},
		{"token", "int_0123456789abcdef", "int_0123"},
		{"characters not bytes", "héllo wörld", "héllo wö"},
		{"not UTF-8", "\xffabcdefghij", "\uFFFDabcdefg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TokenPrefix(tt.sent); got != tt.want {
				t.Errorf("TokenPrefix(%q) = %q, want %q", tt.sent, got, tt.want)
			}
		})
	}
}

func TestCheckLabel(t *testing.T) {
	tests := []struct {
		name  string
		label string
		valid bool
	}{
		{"one character", "a", true},
		{"64 characters of two bytes", strings.Repeat("é", 64), true},
		{"inner spaces", "Point of sale", true},
		{"empty", "", false},
		{"65 characters", strings.Repeat("a", 65), false},
		{"only spaces", "   ", false},
		{"newline", "a\nb", false},
		{"not UTF-8", "\xff", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckLabel(tt.label)
			if got := err == nil; got != tt.valid || (err != nil && !errors.Is(err, ErrInvalidLabel)) {
				t.Errorf("CheckLabel(%q) = %v, want valid %v", tt.label, err, tt.valid)
			}
		})
	}
}

func TestPruneTokensFindsTokensByIndex(t *testing.T) {
	d := openDB(t)
	rows, err := d.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+pruneTokensSQL, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, "\n")
	for _, index := range []string{"tokens_revoked_at", "tokens_expires_at"} {
		if !strings.Contains(all, "USING INDEX "+index) {
			t.Errorf("plan %q does not use %s", all, index)
		}
	}
	if strings.Contains(all, "SCAN tokens") {
		t.Errorf("plan %q reads every token", all)
	}
}
