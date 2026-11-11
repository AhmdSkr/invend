package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

// Queries live in .sql files so they read and check as SQL. Embedding each
// into its own variable means a missing file fails the build.
var (
	//go:embed queries/root_exists.sql
	rootExistsSQL string
	//go:embed queries/insert_root.sql
	insertRootSQL string
	//go:embed queries/user_by_name.sql
	userByNameSQL string
	//go:embed queries/replace_key.sql
	replaceKeySQL string
	//go:embed queries/replace_root_key.sql
	replaceRootKeySQL string
	//go:embed queries/end_other_sessions.sql
	endOtherSessionsSQL string
	//go:embed queries/end_all_sessions.sql
	endAllSessionsSQL string
)

// User is an account. Its key is never held: only the hash is stored.
type User struct {
	ID          int64
	Name        string
	IsRoot      bool
	CreatedAt   time.Time
	KeyIssuedAt time.Time
}

// Users stores accounts.
type Users struct{ db *db.DB }

func NewUsers(d *db.DB) *Users { return &Users{db: d} }

// RootExists reports whether first-run setup is done.
func (u *Users) RootExists(ctx context.Context) (bool, error) {
	var exists bool
	if err := u.db.QueryRowContext(ctx, rootExistsSQL).Scan(&exists); err != nil {
		return false, fmt.Errorf("check for root: %w", err)
	}
	return exists, nil
}

// CreateRoot creates the root account and returns its key, the only time the
// key is ever available.
func (u *Users) CreateRoot(ctx context.Context, name string) (User, string, error) {
	if err := CheckUsername(name); err != nil {
		return User{}, "", err
	}
	key, hash := newKey()
	ms := time.Now().UnixMilli()
	user := User{Name: name, IsRoot: true, CreatedAt: time.UnixMilli(ms), KeyIssuedAt: time.UnixMilli(ms)}

	// Transactions take the write lock at BEGIN, so two setups racing cannot
	// both see no root. The index on is_root backs this up.
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, rootExistsSQL).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrRootExists
		}
		return tx.QueryRowContext(ctx, insertRootSQL, name, hash, ms, ms).Scan(&user.ID)
	})
	if err != nil {
		return User{}, "", fmt.Errorf("create root: %w", err)
	}
	return user, key, nil
}

// unknownUserHash stands in for a stored hash when the name matches no one,
// so an unknown name costs the same comparison as a known one.
var unknownUserHash = make([]byte, 32)

// Authenticate returns the user that name and key identify, or
// ErrBadCredentials whichever of the two is wrong.
func (u *Users) Authenticate(ctx context.Context, name, key string) (User, error) {
	given := digest(key)

	var user User
	var stored []byte
	var created, issued int64
	err := u.db.QueryRowContext(ctx, userByNameSQL, name).Scan(&user.ID, &user.Name, &stored, &user.IsRoot, &created, &issued)
	found := err == nil
	switch {
	case errors.Is(err, sql.ErrNoRows):
		stored = unknownUserHash
	case err != nil:
		return User{}, fmt.Errorf("authenticate: %w", err)
	}

	if subtle.ConstantTimeCompare(given, stored) != 1 || !found {
		return User{}, ErrBadCredentials
	}
	user.CreatedAt, user.KeyIssuedAt = time.UnixMilli(created), time.UnixMilli(issued)
	return user, nil
}

// ReplaceKey gives a user a new key, returned once, and ends every session
// but keepSessionID, so a leaked key stops working everywhere else.
func (u *Users) ReplaceKey(ctx context.Context, userID, keepSessionID int64) (string, error) {
	key, hash := newKey()
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, replaceKeySQL, hash, time.Now().UnixMilli(), userID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrNoUser
		}
		_, err = tx.ExecContext(ctx, endOtherSessionsSQL, userID, keepSessionID)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("replace key: %w", err)
	}
	return key, nil
}

// ResetRootKey gives root a new key, returned once, and ends every root
// session. It is the way back in for whoever holds the server's database.
func (u *Users) ResetRootKey(ctx context.Context) (string, error) {
	key, hash := newKey()
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, replaceRootKeySQL, hash, time.Now().UnixMilli()).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoRoot
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, endAllSessionsSQL, id)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("reset root key: %w", err)
	}
	return key, nil
}

// inTx runs f in a transaction and commits if f succeeds.
func inTx(ctx context.Context, d *db.DB, f func(*sql.Tx) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
