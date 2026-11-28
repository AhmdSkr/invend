package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/count_live_tokens.sql
	countLiveTokensSQL string
	//go:embed queries/insert_token.sql
	insertTokenSQL string
	//go:embed queries/lookup_token.sql
	lookupTokenSQL string
	//go:embed queries/touch_token.sql
	touchTokenSQL string
	//go:embed queries/count_tokens.sql
	countTokensSQL string
	//go:embed queries/list_tokens.sql
	listTokensSQL string
	//go:embed queries/revoke_token.sql
	revokeTokenSQL string
	//go:embed queries/token_exists.sql
	tokenExistsSQL string
	//go:embed queries/revoke_all_tokens.sql
	revokeAllTokensSQL string
	//go:embed queries/prune_tokens.sql
	pruneTokensSQL string
	//go:embed queries/token_refs.sql
	tokenRefsSQL string
)

// tokenPrefix marks a string as an Invend API token, so one that leaks is
// recognisable.
const tokenPrefix = "int_"

// tokenLen is the prefix and 32 bytes in hex.
const tokenLen = len(tokenPrefix) + 64

const maxLabelLen = 64

// MaxLiveTokens is how many tokens a user may have that are neither revoked
// nor expired.
const MaxLiveTokens = 50

// tokenRetention is how long a revoked or expired token stays listed before
// it is deleted.
const tokenRetention = 30 * 24 * time.Hour

// logPrefixLen is how much of a refused token is logged: a real token's
// prefix and 4 hex characters, enough to tell a client's tokens apart and
// far too little to use.
const logPrefixLen = 8

// Scope is what a token may do.
type Scope string

const (
	ScopeRead      Scope = "read"
	ScopeReadWrite Scope = "read-write"
)

// Valid reports whether s is one of the scopes.
func (s Scope) Valid() bool { return s == ScopeRead || s == ScopeReadWrite }

// Expiry is how long a new token lasts. The zero Expiry is not a choice, so
// a caller that forgets to pick one is refused rather than given a token
// that never expires.
type Expiry int

const (
	_ Expiry = iota
	ExpiryNone
	Expiry30Days
	Expiry90Days
	Expiry365Days
)

// lifetime returns how long a token made with e lasts, zero for no expiry,
// and false if e is not one of the choices.
func (e Expiry) lifetime() (time.Duration, bool) {
	const day = 24 * time.Hour
	switch e {
	case ExpiryNone:
		return 0, true
	case Expiry30Days:
		return 30 * day, true
	case Expiry90Days:
		return 90 * day, true
	case Expiry365Days:
		return 365 * day, true
	}
	return 0, false
}

// TokenStatus is whether a token still works, and if not, why.
type TokenStatus int

const (
	_ TokenStatus = iota
	TokenLive
	TokenExpired
	TokenRevoked
)

func (s TokenStatus) String() string {
	switch s {
	case TokenLive:
		return "live"
	case TokenExpired:
		return "expired"
	case TokenRevoked:
		return "revoked"
	}
	return fmt.Sprintf("TokenStatus(%d)", int(s))
}

// Token is an API token. Its secret is never held: only the hash is stored.
type Token struct {
	ID        int64
	UserID    int64
	Label     string
	Scope     Scope
	CreatedAt time.Time
	// ExpiresAt is zero for a token that never expires.
	ExpiresAt time.Time
	// LastUsedAt is zero until the token is first used, and is kept to within
	// touchInterval.
	LastUsedAt time.Time
	// RevokedAt is zero until the token is revoked.
	RevokedAt time.Time
}

// Status says whether the token works at now. A token both revoked and
// expired counts as revoked.
func (t Token) Status(now time.Time) TokenStatus {
	switch {
	case !t.RevokedAt.IsZero():
		return TokenRevoked
	case !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt):
		return TokenExpired
	}
	return TokenLive
}

// Tokens stores API tokens.
type Tokens struct{ db *db.DB }

func NewTokens(d *db.DB) *Tokens { return &Tokens{db: d} }

// Create makes a token for owner and returns it with its secret, the only
// time the secret is ever available. owner is read again inside the
// transaction: a deactivated owner gets ErrDeactivated and a removed one
// ErrNoUser. An owner who already has MaxLiveTokens live tokens gets
// ErrTooManyTokens; the count and the insert share a transaction, so two
// requests at once cannot both take the last place.
//
// Tokens revoked or expired long enough ago are deleted here too.
func (t *Tokens) Create(
	ctx context.Context, who audit.Actor, owner User, label string, scope Scope, expiry Expiry,
) (Token, string, error) {
	if err := CheckLabel(label); err != nil {
		return Token{}, "", err
	}
	if !scope.Valid() {
		return Token{}, "", ErrInvalidScope
	}
	lifetime, ok := expiry.lifetime()
	if !ok {
		return Token{}, "", ErrInvalidExpiry
	}

	secret, hash := newTokenSecret()
	ms := time.Now().UnixMilli()
	tok := Token{UserID: owner.ID, Label: label, Scope: scope, CreatedAt: time.UnixMilli(ms)}
	var expires sql.NullInt64
	if lifetime > 0 {
		expires = sql.NullInt64{Int64: ms + lifetime.Milliseconds(), Valid: true}
		tok.ExpiresAt = time.UnixMilli(expires.Int64)
	}

	err := db.InTx(ctx, t.db, func(tx *sql.Tx) error {
		if err := pruneTokens(ctx, tx, ms); err != nil {
			return err
		}
		user, err := getUser(ctx, tx, owner.ID)
		if err != nil {
			return err
		}
		if !user.Active() {
			return ErrDeactivated
		}
		var live int
		if err := tx.QueryRowContext(ctx, countLiveTokensSQL, owner.ID, ms).Scan(&live); err != nil {
			return err
		}
		if live >= MaxLiveTokens {
			return ErrTooManyTokens
		}
		err = tx.QueryRowContext(ctx, insertTokenSQL, owner.ID, label, string(scope), hash, ms, expires).Scan(&tok.ID)
		if err != nil {
			return err
		}
		_, err = recordSession(ctx, tx, who, "token.create", "tokens", tok.ID)
		return err
	})
	if err != nil {
		return Token{}, "", fmt.Errorf("create token: %w", err)
	}
	return tok, secret, nil
}

// Lookup returns the token secret belongs to and its owner, read from the
// database every time so a revoke or a deactivation counts at once. A
// malformed, unknown, expired or revoked secret, or one whose owner is
// deactivated, gets ErrNoToken, with nothing to tell them apart. Use is
// recorded at most once per touchInterval; failing to record it fails the
// lookup, as for sessions.
//
// The token is found by its hash, so how long the search takes says nothing
// useful about the secret.
func (t *Tokens) Lookup(ctx context.Context, secret string) (User, Token, error) {
	if !wellFormedToken(secret) {
		return User{}, Token{}, ErrNoToken
	}
	now := time.Now().UnixMilli()
	var tok Token
	var scope string
	var created int64
	var expires, lastUsed sql.NullInt64
	user, err := scanUser(
		t.db.QueryRowContext(ctx, lookupTokenSQL, digest(secret), now),
		&tok.ID,
		&tok.Label,
		&scope,
		&created,
		&expires,
		&lastUsed,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, Token{}, ErrNoToken
	}
	if err != nil {
		return User{}, Token{}, fmt.Errorf("look up token: %w", err)
	}

	if !lastUsed.Valid || now-lastUsed.Int64 > touchInterval.Milliseconds() {
		if _, err := t.db.ExecContext(ctx, touchTokenSQL, now, tok.ID, now-touchInterval.Milliseconds()); err != nil {
			return User{}, Token{}, fmt.Errorf("record token use: %w", err)
		}
		lastUsed = sql.NullInt64{Int64: now, Valid: true}
	}

	tok.UserID, tok.Scope, tok.CreatedAt = user.ID, Scope(scope), time.UnixMilli(created)
	tok.ExpiresAt, tok.LastUsedAt = nullTime(expires), nullTime(lastUsed)
	return user, tok, nil
}

// List returns a page of userID's tokens in the order they were made, by ID,
// and how many there are in all. Revoked and expired tokens are included
// until tokenRetention after that time.
//
// The count and the page are separate reads, as for Users.List.
func (t *Tokens) List(ctx context.Context, userID int64, offset, limit int) ([]Token, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list tokens: offset %d and limit %d are out of range", offset, limit)
	}
	cutoff := time.Now().Add(-tokenRetention).UnixMilli()
	var total int
	if err := t.db.QueryRowContext(ctx, countTokensSQL, userID, cutoff, cutoff).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count tokens: %w", err)
	}

	rows, err := t.db.QueryContext(ctx, listTokensSQL, userID, cutoff, cutoff, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list tokens: %w", err)
	}
	defer rows.Close()
	tokens := []Token{}
	for rows.Next() {
		var tok Token
		var scope string
		var created int64
		var expires, lastUsed, revoked sql.NullInt64
		if err := rows.Scan(&tok.ID, &tok.UserID, &tok.Label, &scope, &created, &expires, &lastUsed, &revoked); err != nil {
			return nil, 0, fmt.Errorf("list tokens: %w", err)
		}
		tok.Scope, tok.CreatedAt = Scope(scope), time.UnixMilli(created)
		tok.ExpiresAt, tok.LastUsedAt, tok.RevokedAt = nullTime(expires), nullTime(lastUsed), nullTime(revoked)
		tokens = append(tokens, tok)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list tokens: %w", err)
	}
	return tokens, total, nil
}

// Revoke revokes one of userID's tokens; it is refused from then on. It
// returns ErrNoToken if userID has no such token, so one user cannot revoke
// another's. Revoking again succeeds, keeps the time of the first and records
// nothing. When userID is not the actor, the action also names userID as its
// subject.
func (t *Tokens) Revoke(ctx context.Context, who audit.Actor, userID, tokenID int64) error {
	err := db.InTx(ctx, t.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, revokeTokenSQL, time.Now().UnixMilli(), tokenID, userID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var exists bool
			if err := tx.QueryRowContext(ctx, tokenExistsSQL, tokenID, userID).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return ErrNoToken
			}
			return nil
		}
		rec, err := recordSession(ctx, tx, who, "token.revoke", "tokens", tokenID)
		if err != nil {
			return err
		}
		// The recorder refuses the actor as a subject, so a user revoking
		// their own token gets no subject row.
		if userID != who.UserID {
			return rec.Subject(ctx, tx, userID, NoteTokenRevoked)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	return nil
}

// TokenRef is what names a token where it is mentioned: its label and owner.
type TokenRef struct {
	Label  string
	UserID int64
}

// Refs returns the label and owner of each token in ids, read in one query.
// A token pruned since, or never made, is not in the map.
func (t *Tokens) Refs(ctx context.Context, ids []int64) (map[int64]TokenRef, error) {
	refs := make(map[int64]TokenRef, len(ids))
	if len(ids) == 0 {
		return refs, nil
	}
	arg, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("read token refs: %w", err)
	}
	rows, err := t.db.QueryContext(ctx, tokenRefsSQL, string(arg))
	if err != nil {
		return nil, fmt.Errorf("read token refs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ref TokenRef
		if err := rows.Scan(&id, &ref.Label, &ref.UserID); err != nil {
			return nil, fmt.Errorf("read token refs: %w", err)
		}
		refs[id] = ref
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read token refs: %w", err)
	}
	return refs, nil
}

// pruneTokens deletes tokens revoked or expired more than tokenRetention
// before now, in Unix milliseconds.
func pruneTokens(ctx context.Context, tx *sql.Tx, now int64) error {
	cutoff := now - tokenRetention.Milliseconds()
	_, err := tx.ExecContext(ctx, pruneTokensSQL, cutoff, cutoff)
	return err
}

// newTokenSecret returns a fresh API token and the hash to store for it.
func newTokenSecret() (secret string, hash []byte) {
	b := make([]byte, 32)
	rand.Read(b)
	secret = tokenPrefix + hex.EncodeToString(b)
	return secret, digest(secret)
}

// wellFormedToken reports whether secret has the shape newTokenSecret gives,
// so anything else is refused without a query.
func wellFormedToken(secret string) bool {
	if len(secret) != tokenLen || !strings.HasPrefix(secret, tokenPrefix) {
		return false
	}
	for _, c := range []byte(secret[len(tokenPrefix):]) {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// TokenPrefix returns the first 8 characters of a token as sent, for logging
// a refused one. Anything shorter comes back whole, and bytes that are not
// UTF-8 are replaced.
func TokenPrefix(sent string) string {
	n := 0
	for i := range sent {
		if n == logPrefixLen {
			sent = sent[:i]
			break
		}
		n++
	}
	return strings.ToValidUTF8(sent, "\uFFFD")
}

// CheckLabel returns ErrInvalidLabel unless label is 1 to 64 characters of
// UTF-8, not all spaces, with no control characters.
func CheckLabel(label string) error {
	n := utf8.RuneCountInString(label)
	if !utf8.ValidString(label) || n < 1 || n > maxLabelLen || strings.TrimSpace(label) == "" {
		return ErrInvalidLabel
	}
	for _, r := range label {
		if unicode.IsControl(r) {
			return ErrInvalidLabel
		}
	}
	return nil
}

// nullTime is zero for NULL and the time otherwise.
func nullTime(ms sql.NullInt64) time.Time {
	if !ms.Valid {
		return time.Time{}
	}
	return time.UnixMilli(ms.Int64)
}
