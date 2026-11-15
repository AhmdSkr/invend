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
	//go:embed queries/insert_user.sql
	insertUserSQL string
	//go:embed queries/user_by_name.sql
	userByNameSQL string
	//go:embed queries/user_by_id.sql
	userByIDSQL string
	//go:embed queries/name_taken.sql
	nameTakenSQL string
	//go:embed queries/rename_user.sql
	renameUserSQL string
	//go:embed queries/deactivate_user.sql
	deactivateUserSQL string
	//go:embed queries/reactivate_user.sql
	reactivateUserSQL string
	//go:embed queries/count_users.sql
	countUsersSQL string
	//go:embed queries/list_users.sql
	listUsersSQL string
	//go:embed queries/list_users_after.sql
	listUsersAfterSQL string
	//go:embed queries/replace_key.sql
	replaceKeySQL string
	//go:embed queries/replace_root_key.sql
	replaceRootKeySQL string
	//go:embed queries/move_session_key_version.sql
	moveSessionKeyVersionSQL string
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
	// KeyVersion goes up by one with every new key. A session works only
	// while it carries its user's current version.
	KeyVersion int64
	// DeactivatedAt is zero while the user is active.
	DeactivatedAt time.Time
}

// Active reports whether the user may sign in.
func (u User) Active() bool { return u.DeactivatedAt.IsZero() }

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

	// Transactions take the write lock at BEGIN, so two setups racing cannot
	// both see no root. The index on is_root backs this up.
	var user User
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, rootExistsSQL).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrRootExists
		}
		var err error
		user, err = insertUser(ctx, tx, name, hash, true)
		return err
	})
	if err != nil {
		return User{}, "", fmt.Errorf("create root: %w", err)
	}
	return user, key, nil
}

// Add creates a user who is not root and returns the user's key, the only
// time the key is ever available. A name taken ignoring case is refused with
// ErrNameTaken.
func (u *Users) Add(ctx context.Context, name string) (User, string, error) {
	if err := CheckUsername(name); err != nil {
		return User{}, "", err
	}
	key, hash := newKey()
	var user User
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		if err := checkNameFree(ctx, tx, name, 0); err != nil {
			return err
		}
		var err error
		user, err = insertUser(ctx, tx, name, hash, false)
		return err
	})
	if err != nil {
		return User{}, "", fmt.Errorf("add user: %w", err)
	}
	return user, key, nil
}

// Get returns one user, or ErrNoUser.
func (u *Users) Get(ctx context.Context, id int64) (User, error) {
	user, err := getUser(ctx, u.db, id)
	if err != nil {
		return User{}, fmt.Errorf("get user: %w", err)
	}
	return user, nil
}

// List returns a page of users in the order they were added, by ID, and how
// many users there are in all.
//
// The count and the page are separate reads, not one transaction, because
// transactions here take the write lock at BEGIN. A user added between the
// two can make them disagree by one; the next page shows it.
func (u *Users) List(ctx context.Context, offset, limit int) ([]User, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list users: offset %d and limit %d are out of range", offset, limit)
	}
	var total int
	if err := u.db.QueryRowContext(ctx, countUsersSQL).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}

	rows, err := u.db.QueryContext(ctx, listUsersSQL, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("list users: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	return users, total, nil
}

// ListAfter returns up to limit users whose ID is above afterID, by ID. It
// pages by the last ID seen rather than by offset, so a user added or removed
// between pages neither repeats nor skips anyone. An afterID of 0 starts at
// the first user.
func (u *Users) ListAfter(ctx context.Context, afterID int64, limit int) ([]User, error) {
	if afterID < 0 || limit < 1 {
		return nil, fmt.Errorf("list users: after %d and limit %d are out of range", afterID, limit)
	}
	rows, err := u.db.QueryContext(ctx, listUsersAfterSQL, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("list users: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	return users, nil
}

// Rename changes a user's name, keeping their ID, sessions and key. Root is
// refused with ErrIsRoot, and a name another user has, ignoring case, with
// ErrNameTaken. Changing only the case of the user's own name is allowed.
func (u *Users) Rename(ctx context.Context, id int64, name string) error {
	if err := CheckUsername(name); err != nil {
		return err
	}
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		if err := checkNameFree(ctx, tx, name, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, renameUserSQL, name, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("rename user: %w", err)
	}
	return nil
}

// Deactivate stops a user from signing in, ends all their sessions and
// revokes all their API tokens. Reactivating does not restore the tokens.
// Root is refused with ErrIsRoot. Deactivating again succeeds and keeps the
// time of the first.
func (u *Users) Deactivate(ctx context.Context, id int64) error {
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		now := time.Now().UnixMilli()
		if _, err := tx.ExecContext(ctx, deactivateUserSQL, now, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, revokeAllTokensSQL, now, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, endAllSessionsSQL, id)
		return err
	})
	if err != nil {
		return fmt.Errorf("deactivate user: %w", err)
	}
	return nil
}

// Reactivate lets a deactivated user sign in again with a new key, returned
// once: whoever held the old one may be why the user was deactivated. It
// returns ErrActive for a user who is not deactivated and ErrIsRoot for root.
func (u *Users) Reactivate(ctx context.Context, id int64) (string, error) {
	var key string
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		if user.Active() {
			return ErrActive
		}
		if _, err := tx.ExecContext(ctx, reactivateUserSQL, id); err != nil {
			return err
		}
		if key, _, err = replaceKey(ctx, tx, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, endAllSessionsSQL, id)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("reactivate user: %w", err)
	}
	return key, nil
}

// IssueKey gives another user a new key, returned once, ends all their
// sessions and revokes all their API tokens: whoever held the old key may
// have made some. It returns ErrIsRoot for root, whose key only root or the
// reset-key command replaces, and ErrDeactivated for a deactivated user.
func (u *Users) IssueKey(ctx context.Context, id int64) (string, error) {
	var key string
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		if !user.Active() {
			return ErrDeactivated
		}
		if key, _, err = replaceKey(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, revokeAllTokensSQL, time.Now().UnixMilli(), id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, endAllSessionsSQL, id)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("issue key: %w", err)
	}
	return key, nil
}

// unknownUserHash stands in for a stored hash when the name matches no one,
// so an unknown name costs the same comparison as a known one.
var unknownUserHash = make([]byte, 32)

// Authenticate returns the user that name and key identify, including the
// key version it checked. A wrong name, a wrong key and a deactivated user
// all get ErrBadCredentials.
func (u *Users) Authenticate(ctx context.Context, name, key string) (User, error) {
	given := digest(key)

	var stored []byte
	user, err := scanUser(u.db.QueryRowContext(ctx, userByNameSQL, name), &stored)
	found := err == nil
	switch {
	case errors.Is(err, sql.ErrNoRows):
		stored = unknownUserHash
	case err != nil:
		return User{}, fmt.Errorf("authenticate: %w", err)
	}

	// The comparison runs whatever else is wrong, so the time taken does not
	// tell a deactivated or unknown user from a wrong key.
	matches := subtle.ConstantTimeCompare(given, stored) == 1
	if !matches || !found || !user.Active() {
		return User{}, ErrBadCredentials
	}
	return user, nil
}

// ReplaceKey gives a user a new key, returned once, and ends every session
// but keepSessionID, so a leaked key stops working everywhere else. The kept
// session moves to the new key. The user's API tokens keep working. A
// deactivated user gets ErrDeactivated. If
// the kept session has ended, or no longer carries the key being replaced
// because another change got there first, nothing changes and the answer is
// ErrNoSession: the new key would be tied to a session that cannot see it.
func (u *Users) ReplaceKey(ctx context.Context, userID, keepSessionID int64) (string, error) {
	var key string
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !user.Active() {
			return ErrDeactivated
		}
		var version int64
		if key, version, err = replaceKey(ctx, tx, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, endOtherSessionsSQL, userID, keepSessionID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, moveSessionKeyVersionSQL, version, keepSessionID, userID, user.KeyVersion)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrNoSession
		}
		return nil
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

// rowQuerier is the pool or a transaction.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// rowScanner is a *sql.Row or *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanUser reads the user columns every user query selects first, in order:
// id, name, is_root, created_at, key_issued_at, key_version, deactivated_at.
// Any columns after them go into extra.
func scanUser(row rowScanner, extra ...any) (User, error) {
	var user User
	var created, issued int64
	var deactivated sql.NullInt64
	dest := append([]any{&user.ID, &user.Name, &user.IsRoot, &created, &issued, &user.KeyVersion, &deactivated}, extra...)
	if err := row.Scan(dest...); err != nil {
		return User{}, err
	}
	user.CreatedAt, user.KeyIssuedAt = time.UnixMilli(created), time.UnixMilli(issued)
	if deactivated.Valid {
		user.DeactivatedAt = time.UnixMilli(deactivated.Int64)
	}
	return user, nil
}

// getUser returns the user with id, or ErrNoUser.
func getUser(ctx context.Context, q rowQuerier, id int64) (User, error) {
	user, err := scanUser(q.QueryRowContext(ctx, userByIDSQL, id))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNoUser
	}
	return user, err
}

func insertUser(ctx context.Context, tx *sql.Tx, name string, hash []byte, isRoot bool) (User, error) {
	ms := time.Now().UnixMilli()
	user := User{Name: name, IsRoot: isRoot, CreatedAt: time.UnixMilli(ms), KeyIssuedAt: time.UnixMilli(ms)}
	err := tx.QueryRowContext(ctx, insertUserSQL, name, hash, isRoot, ms, ms).Scan(&user.ID, &user.KeyVersion)
	return user, err
}

// checkNameFree returns ErrNameTaken if a user other than exceptID has name,
// ignoring case.
func checkNameFree(ctx context.Context, tx *sql.Tx, name string, exceptID int64) error {
	var taken bool
	if err := tx.QueryRowContext(ctx, nameTakenSQL, name, exceptID).Scan(&taken); err != nil {
		return err
	}
	if taken {
		return ErrNameTaken
	}
	return nil
}

// replaceKey stores a new key for id and returns it with its key version.
func replaceKey(ctx context.Context, tx *sql.Tx, id int64) (string, int64, error) {
	key, hash := newKey()
	var version int64
	err := tx.QueryRowContext(ctx, replaceKeySQL, hash, time.Now().UnixMilli(), id).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNoUser
	}
	if err != nil {
		return "", 0, err
	}
	return key, version, nil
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
