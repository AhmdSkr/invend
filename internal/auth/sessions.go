package auth

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/prune_sessions.sql
	pruneSessionsSQL string
	//go:embed queries/insert_session.sql
	insertSessionSQL string
	//go:embed queries/lookup_session.sql
	lookupSessionSQL string
	//go:embed queries/touch_session.sql
	touchSessionSQL string
	//go:embed queries/list_sessions.sql
	listSessionsSQL string
	//go:embed queries/end_session.sql
	endSessionSQL string
	//go:embed queries/end_token.sql
	endTokenSQL string
)

const (
	// idleLimit is how long a session lasts without use.
	idleLimit = 7 * 24 * time.Hour
	// MaxSessionAge is how long a session lasts from sign-in, however it is
	// used. A session cookie lives no longer.
	MaxSessionAge = 30 * 24 * time.Hour
	// touchInterval spaces out the writes that record use, so reading a page
	// does not write to the database every time.
	touchInterval = time.Hour
)

// Session is one signed-in device. Its token is never held: only the hash is
// stored. LastUsedAt is kept to within touchInterval.
type Session struct {
	ID         int64
	UserID     int64
	Device     string
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time
}

// Sessions stores sign-in sessions.
type Sessions struct{ db *db.DB }

func NewSessions(d *db.DB) *Sessions { return &Sessions{db: d} }

// Create starts a session for user and returns its token, the only time the
// token is ever available. user is as Authenticate returned it: if the user
// has since been deactivated or removed Create returns ErrNoUser, and if
// their key has changed, ErrKeyChanged. Either way no session is stored.
// device is a name from DeviceName.
//
// who is the user signing in and the address they came from, with no session:
// the one opened here is the session the sign-in is recorded under, in the
// same transaction.
//
// Expired sessions, and API tokens past tokenRetention, are deleted here:
// signing in is rare and already writes, and nothing else would shrink the
// tables.
func (s *Sessions) Create(
	ctx context.Context, who audit.Actor, user User, device string,
) (string, Session, error) {
	var token string
	var sess Session
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		var err error
		token, sess, err = createSession(ctx, tx, user, device)
		if err != nil {
			return err
		}
		who.SessionID = &sess.ID
		_, err = recordSession(ctx, tx, who, "session.sign_in", "sessions", sess.ID)
		return err
	})
	if err != nil {
		return "", Session{}, fmt.Errorf("create session: %w", err)
	}
	return token, sess, nil
}

// createSession is Create inside the caller's transaction.
func createSession(ctx context.Context, tx *sql.Tx, user User, device string) (string, Session, error) {
	token, hash := newToken()
	now := time.Now()
	ms := now.UnixMilli()
	sess := Session{
		UserID:     user.ID,
		Device:     device,
		CreatedAt:  time.UnixMilli(ms),
		LastUsedAt: time.UnixMilli(ms),
		ExpiresAt:  time.UnixMilli(now.Add(idleLimit).UnixMilli()),
	}
	if _, err := tx.ExecContext(ctx, pruneSessionsSQL, ms); err != nil {
		return "", Session{}, err
	}
	if err := pruneTokens(ctx, tx, ms); err != nil {
		return "", Session{}, err
	}
	err := tx.QueryRowContext(
		ctx,
		insertSessionSQL,
		hash,
		device,
		ms,
		ms,
		sess.ExpiresAt.UnixMilli(),
		user.ID,
		user.KeyVersion,
	).Scan(&sess.ID)
	if errors.Is(err, sql.ErrNoRows) {
		err = whyRefused(ctx, tx, user)
	}
	if err != nil {
		return "", Session{}, err
	}
	return token, sess, nil
}

// whyRefused says why no session was stored for user.
func whyRefused(ctx context.Context, tx *sql.Tx, user User) error {
	current, err := getUser(ctx, tx, user.ID)
	if err != nil {
		return err
	}
	if !current.Active() {
		return ErrNoUser
	}
	return ErrKeyChanged
}

// Lookup returns the session token belongs to and its user, or ErrNoSession.
// A session begun with an older key, or whose user is deactivated, is
// refused too. Use pushes the expiry back, at most once per touchInterval.
//
// The token is found by its hash, so how long the search takes says nothing
// useful about the token.
func (s *Sessions) Lookup(ctx context.Context, token string) (User, Session, error) {
	var sess Session
	var created, lastUsed, expires int64
	user, err := scanUser(
		s.db.QueryRowContext(ctx, lookupSessionSQL, digest(token)),
		&sess.ID,
		&sess.Device,
		&created,
		&lastUsed,
		&expires,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, Session{}, ErrNoSession
	}
	if err != nil {
		return User{}, Session{}, fmt.Errorf("look up session: %w", err)
	}
	now := time.Now().UnixMilli()
	if now >= expires {
		return User{}, Session{}, ErrNoSession
	}

	if now-lastUsed > touchInterval.Milliseconds() {
		lastUsed = now
		expires = min(now+idleLimit.Milliseconds(), created+MaxSessionAge.Milliseconds())
		if _, err := s.db.ExecContext(ctx, touchSessionSQL, lastUsed, expires, sess.ID); err != nil {
			return User{}, Session{}, fmt.Errorf("record session use: %w", err)
		}
	}

	sess.UserID = user.ID
	sess.CreatedAt, sess.LastUsedAt, sess.ExpiresAt = time.UnixMilli(created), time.UnixMilli(lastUsed), time.UnixMilli(expires)
	return user, sess, nil
}

// List returns userID's live sessions, most recently used first.
func (s *Sessions) List(ctx context.Context, userID int64) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, listSessionsSQL, userID, time.Now().UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()

	var out []Session
	for rows.Next() {
		var sess Session
		var created, lastUsed, expires int64
		if err := rows.Scan(&sess.ID, &sess.UserID, &sess.Device, &created, &lastUsed, &expires); err != nil {
			return nil, fmt.Errorf("list sessions: %w", err)
		}
		sess.CreatedAt, sess.LastUsedAt, sess.ExpiresAt = time.UnixMilli(created), time.UnixMilli(lastUsed), time.UnixMilli(expires)
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return out, nil
}

// End ends one of userID's sessions. It returns ErrNoSession if userID has no
// such session, so one user cannot end another's; nothing is recorded then.
func (s *Sessions) End(ctx context.Context, who audit.Actor, sessionID, userID int64) error {
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, endSessionSQL, sessionID, userID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNoSession
		}
		_, err = recordSession(ctx, tx, who, "session.end", "sessions", sessionID)
		return err
	})
	if err != nil {
		return fmt.Errorf("end session: %w", err)
	}
	return nil
}

// EndOthers ends every session of userID except keepSessionID. It records
// one action, on the kept session, with an effect for each session ended, and
// nothing when there was none.
func (s *Sessions) EndOthers(ctx context.Context, who audit.Actor, userID, keepSessionID int64) error {
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		ended, err := takeIDs(ctx, tx, endOtherSessionsSQL, userID, keepSessionID)
		if err != nil {
			return err
		}
		if len(ended) == 0 {
			return nil
		}
		rec, err := recordSession(ctx, tx, who, "session.end_others", "sessions", keepSessionID)
		if err != nil {
			return err
		}
		return recordEffects(ctx, tx, rec, "session.ended", "sessions", ended)
	})
	if err != nil {
		return fmt.Errorf("end other sessions: %w", err)
	}
	return nil
}

// EndToken ends the session token belongs to, for signing out. A token that
// matches nothing is not an error: the session is ended either way, and
// nothing is recorded.
func (s *Sessions) EndToken(ctx context.Context, who audit.Actor, token string) error {
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		ended, err := takeIDs(ctx, tx, endTokenSQL, digest(token))
		if err != nil {
			return err
		}
		for _, id := range ended {
			if _, err := recordSession(ctx, tx, who, "session.sign_out", "sessions", id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("end session: %w", err)
	}
	return nil
}
