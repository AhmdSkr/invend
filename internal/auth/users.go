package auth

import (
	"context"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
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
	//go:embed queries/root_user.sql
	rootUserSQL string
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
	//go:embed queries/user_version_pairs.sql
	userVersionPairsSQL string
	//go:embed queries/user_names.sql
	userNamesSQL string
	//go:embed queries/all_users.sql
	allUsersSQL string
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
	// Version goes up by one with every change, which the database does. A
	// change must carry the version it was read at.
	Version int64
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
	var user User
	var key string
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		var err error
		user, key, err = createRoot(ctx, tx, name)
		return err
	})
	if err != nil {
		return User{}, "", fmt.Errorf("create root: %w", err)
	}
	return user, key, nil
}

// createRoot inserts the root account in tx, or returns ErrRootExists.
// Transactions take the write lock at BEGIN, so two setups racing cannot
// both see no root. The index on is_root backs this up.
func createRoot(ctx context.Context, tx *sql.Tx, name string) (User, string, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, rootExistsSQL).Scan(&exists); err != nil {
		return User{}, "", err
	}
	if exists {
		return User{}, "", ErrRootExists
	}
	key, hash := newKey()
	user, err := insertUser(ctx, tx, name, hash, true)
	if err != nil {
		return User{}, "", err
	}
	return user, key, nil
}

// Setup is what first-run setup stores.
type Setup struct {
	Name string
	// Device names the session setup opens, as DeviceName gives it.
	Device string
	// Address is the client's address as the throttle sees it, or empty.
	Address      string
	CurrencyCode string
}

// SetupResult is what setup made. Key and Token are shown once and never
// available again.
type SetupResult struct {
	User    User
	Key     string
	Token   string
	Session Session
}

// RunSetup creates the root account, the session that signs root in and the
// currency, and records the setup in the audit, all in one transaction: if
// any of it fails, none is kept. It returns ErrRootExists when root is
// already there. The currency code is one currency.Lookup knows.
func (u *Users) RunSetup(ctx context.Context, in Setup) (SetupResult, error) {
	if err := CheckUsername(in.Name); err != nil {
		return SetupResult{}, err
	}
	var res SetupResult
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		var err error
		if res.User, res.Key, err = createRoot(ctx, tx, in.Name); err != nil {
			return err
		}
		if res.Token, res.Session, err = createSession(ctx, tx, res.User, in.Device); err != nil {
			return err
		}
		if _, err = catalog.InsertCurrency(ctx, tx, in.CurrencyCode); err != nil {
			return err
		}
		who := audit.Actor{
			UserID:    res.User.ID,
			Via:       audit.ViaSetup,
			SessionID: &res.Session.ID,
			Address:   in.Address,
		}
		rec, err := recordUserChange(ctx, tx, who, "setup", res.User, "")
		if err != nil {
			return err
		}
		return rec.Effect(ctx, tx, "currency.set", "currency", catalog.CurrencyID)
	})
	if err != nil {
		return SetupResult{}, fmt.Errorf("set up: %w", err)
	}
	return res, nil
}

// Add creates a user who is not root on behalf of who, and returns the
// user's key, the only time the key is ever available. A name taken ignoring
// case is refused with ErrNameTaken. The addition is recorded in the audit
// with the change, or neither is kept.
func (u *Users) Add(ctx context.Context, who audit.Actor, name string) (User, string, error) {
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
		if user, err = insertUser(ctx, tx, name, hash, false); err != nil {
			return err
		}
		_, err = recordUserChange(ctx, tx, who, "user.add", user, NoteUserAdded)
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

// VersionRef names one version of one user.
type VersionRef struct{ ID, Version int64 }

// VersionPairs returns, for each ref, the user as they were at the version
// before it and at it, in that order, read in one query. Either is nil where
// that version is not recorded. Every ref given is in the map.
func (u *Users) VersionPairs(ctx context.Context, refs []VersionRef) (map[VersionRef][2]*User, error) {
	pairs := make(map[VersionRef][2]*User, len(refs))
	if len(refs) == 0 {
		return pairs, nil
	}
	want := make([][2]int64, 0, len(refs))
	for _, ref := range refs {
		want = append(want, [2]int64{ref.ID, ref.Version})
	}
	arg, err := json.Marshal(want)
	if err != nil {
		return nil, fmt.Errorf("read user versions: %w", err)
	}
	rows, err := u.db.QueryContext(ctx, userVersionPairsSQL, string(arg))
	if err != nil {
		return nil, fmt.Errorf("read user versions: %w", err)
	}
	defer rows.Close()
	found := map[VersionRef]*User{}
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("read user versions: %w", err)
		}
		found[VersionRef{ID: user.ID, Version: user.Version}] = &user
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read user versions: %w", err)
	}
	for _, ref := range refs {
		prev := VersionRef{ID: ref.ID, Version: ref.Version - 1}
		pairs[ref] = [2]*User{found[prev], found[ref]}
	}
	return pairs, nil
}

// Names returns the current name of each user in ids, deactivated users
// included, read in one query. An ID that names no user is not in the map.
func (u *Users) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	names := make(map[int64]string, len(ids))
	if len(ids) == 0 {
		return names, nil
	}
	arg, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("read user names: %w", err)
	}
	rows, err := u.db.QueryContext(ctx, userNamesSQL, string(arg))
	if err != nil {
		return nil, fmt.Errorf("read user names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("read user names: %w", err)
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read user names: %w", err)
	}
	return names, nil
}

// All returns every user, deactivated ones included, by name ignoring case.
func (u *Users) All(ctx context.Context) ([]User, error) {
	rows, err := u.db.QueryContext(ctx, allUsersSQL)
	if err != nil {
		return nil, fmt.Errorf("read all users: %w", err)
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, fmt.Errorf("read all users: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read all users: %w", err)
	}
	return users, nil
}

// Rename changes a user's name, keeping their ID, sessions and key. Root is
// refused with ErrIsRoot, and a name another user has, ignoring case, with
// ErrNameTaken. Changing only the case of the user's own name is allowed. A
// new name changes the user, so version is the version the caller read: one
// that no longer matches is refused with ErrStale, before anything else but
// a missing user, and changes nothing. Renaming to the name the user already
// has writes nothing and records nothing. A rename is recorded in the audit
// as done by who, with the change, or neither is kept.
func (u *Users) Rename(ctx context.Context, who audit.Actor, id int64, name string, version int64) error {
	if err := CheckUsername(name); err != nil {
		return err
	}
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.Version != version {
			return ErrStale
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		if err := checkNameFree(ctx, tx, name, id); err != nil {
			return err
		}
		if user.Name == name {
			return nil
		}
		res, err := tx.ExecContext(ctx, renameUserSQL, name, time.Now().UnixMilli(), id, version)
		if err != nil {
			return err
		}
		if err := wantOneRow(res); err != nil {
			return err
		}
		changed, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		_, err = recordUserChange(ctx, tx, who, "user.rename", changed, NoteUserRenamed)
		return err
	})
	if err != nil {
		return fmt.Errorf("rename user: %w", err)
	}
	return nil
}

// Deactivate stops a user from signing in, ends all their sessions and
// revokes all their API tokens. Reactivating does not restore the tokens.
// Root is refused with ErrIsRoot. version is the version the caller read: one
// that no longer matches is refused with ErrStale and changes nothing.
// Deactivating again succeeds and changes and records nothing. The change,
// each session it ends and each token it revokes are recorded in the audit as
// done by who, with the change, or none of it is kept.
func (u *Users) Deactivate(ctx context.Context, who audit.Actor, id int64, version int64) error {
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.Version != version {
			return ErrStale
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		if !user.Active() {
			return nil
		}
		now := time.Now().UnixMilli()
		res, err := tx.ExecContext(ctx, deactivateUserSQL, now, now, id, version)
		if err != nil {
			return err
		}
		if err := wantOneRow(res); err != nil {
			return err
		}
		changed, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		rec, err := recordUserChange(ctx, tx, who, "user.deactivate", changed, NoteUserDeactivated)
		if err != nil {
			return err
		}
		if err := revokeTokens(ctx, tx, rec, id, now); err != nil {
			return err
		}
		return endSessions(ctx, tx, rec, id)
	})
	if err != nil {
		return fmt.Errorf("deactivate user: %w", err)
	}
	return nil
}

// Reactivate lets a deactivated user sign in again with a new key, returned
// once: whoever held the old one may be why the user was deactivated. It
// returns ErrActive for a user who is not deactivated and ErrIsRoot for root.
// version is the version the caller read: one that no longer matches is
// refused with ErrStale, ahead of those, and changes nothing. The change is
// recorded in the audit as one action done by who, with the change, or
// neither is kept.
func (u *Users) Reactivate(ctx context.Context, who audit.Actor, id int64, version int64) (string, error) {
	key, hash := newKey()
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.Version != version {
			return ErrStale
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		if user.Active() {
			return ErrActive
		}
		now := time.Now().UnixMilli()
		res, err := tx.ExecContext(ctx, reactivateUserSQL, hash, now, now, id, version)
		if err != nil {
			return err
		}
		if err := wantOneRow(res); err != nil {
			return err
		}
		changed, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		rec, err := recordUserChange(ctx, tx, who, "user.reactivate", changed, NoteUserReactivated)
		if err != nil {
			return err
		}
		return endSessions(ctx, tx, rec, id)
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
// version is the version the caller read: one that no longer matches is
// refused with ErrStale, ahead of those, and changes nothing. The new key and
// each session and token it ends are recorded in the audit as done by who,
// with the change, or none of it is kept.
func (u *Users) IssueKey(ctx context.Context, who audit.Actor, id int64, version int64) (string, error) {
	var key string
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if user.Version != version {
			return ErrStale
		}
		if user.IsRoot {
			return ErrIsRoot
		}
		if !user.Active() {
			return ErrDeactivated
		}
		var changed User
		if key, changed, err = replaceKey(ctx, tx, user); err != nil {
			return err
		}
		rec, err := recordUserChange(ctx, tx, who, "user.new_key", changed, NoteKeyIssued)
		if err != nil {
			return err
		}
		if err := revokeTokens(ctx, tx, rec, id, time.Now().UnixMilli()); err != nil {
			return err
		}
		return endSessions(ctx, tx, rec, id)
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
// version is the version of the user the caller read: one that no longer
// matches is refused with ErrStale, ahead of ErrDeactivated, and changes
// nothing. The new key and each session it ends are recorded in the audit as
// done by who, with the change, or none of it is kept.
func (u *Users) ReplaceKey(
	ctx context.Context, who audit.Actor, userID, keepSessionID, version int64,
) (string, error) {
	var key string
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		user, err := getUser(ctx, tx, userID)
		if err != nil {
			return err
		}
		if user.Version != version {
			return ErrStale
		}
		if !user.Active() {
			return ErrDeactivated
		}
		var changed User
		if key, changed, err = replaceKey(ctx, tx, user); err != nil {
			return err
		}
		ended, err := takeIDs(ctx, tx, endOtherSessionsSQL, userID, keepSessionID)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, moveSessionKeyVersionSQL, changed.KeyVersion, keepSessionID, userID, user.KeyVersion)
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
		rec, err := recordUserChange(ctx, tx, who, "user.replace_key", changed, "")
		if err != nil {
			return err
		}
		return recordEffects(ctx, tx, rec, "session.ended", "sessions", ended)
	})
	if err != nil {
		return "", fmt.Errorf("replace key: %w", err)
	}
	return key, nil
}

// ResetRootKey gives root a new key, returned once, and ends every root
// session. It is the way back in for whoever holds the server's database. The
// reset and each session it ends are recorded in the audit as done from the
// command line by root, with the change, or none of it is kept.
func (u *Users) ResetRootKey(ctx context.Context) (string, error) {
	key, hash := newKey()
	err := inTx(ctx, u.db, func(tx *sql.Tx) error {
		root, err := scanUser(tx.QueryRowContext(ctx, rootUserSQL))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoRoot
		}
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if _, err := tx.ExecContext(ctx, replaceRootKeySQL, hash, now, now, root.ID); err != nil {
			return err
		}
		changed, err := getUser(ctx, tx, root.ID)
		if err != nil {
			return err
		}
		who := audit.Actor{UserID: root.ID, Via: audit.ViaCLI}
		rec, err := recordUserChange(ctx, tx, who, "user.reset_key", changed, "")
		if err != nil {
			return err
		}
		return endSessions(ctx, tx, rec, root.ID)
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
// id, name, is_root, created_at, key_issued_at, key_version, deactivated_at,
// version.
// Any columns after them go into extra.
func scanUser(row rowScanner, extra ...any) (User, error) {
	var user User
	var created, issued int64
	var deactivated sql.NullInt64
	dest := append([]any{&user.ID, &user.Name, &user.IsRoot, &created, &issued, &user.KeyVersion, &deactivated, &user.Version}, extra...)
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
	err := tx.QueryRowContext(ctx, insertUserSQL, name, hash, isRoot, ms, ms, ms).Scan(&user.ID, &user.KeyVersion, &user.Version)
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

// replaceKey stores a new key for user, at the version the caller read, and
// returns it with the user as the change left them. A version that no longer
// matches is ErrStale.
func replaceKey(ctx context.Context, tx *sql.Tx, user User) (string, User, error) {
	key, hash := newKey()
	now := time.Now().UnixMilli()
	res, err := tx.ExecContext(ctx, replaceKeySQL, hash, now, now, user.ID, user.Version)
	if err != nil {
		return "", User{}, err
	}
	if err := wantOneRow(res); err != nil {
		return "", User{}, err
	}
	// The row is read back: the database raised its version after the update.
	changed, err := getUser(ctx, tx, user.ID)
	if err != nil {
		return "", User{}, err
	}
	return key, changed, nil
}

// wantOneRow returns ErrStale unless res changed exactly one row.
func wantOneRow(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	return nil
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
