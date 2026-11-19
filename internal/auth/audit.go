package auth

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/AhmdSkr/invend/internal/audit"
)

// The note each root action on another user leaves with its subject row. They
// are fixed text: no name, count, key or other detail goes in one.
const (
	NoteUserAdded       = "Account added by root"
	NoteUserRenamed     = "Account renamed by root"
	NoteUserDeactivated = "Account deactivated by root"
	NoteUserReactivated = "Account reactivated by root"
	NoteKeyIssued       = "New key issued by root"
	NoteTokenRevoked    = "Token revoked by root"
)

// recordUserChange records the action that produced user's current version,
// in the transaction that wrote it, with user as its one subject. The
// recorder refuses the actor as a subject, so a user acting on themself gets
// none.
func recordUserChange(
	ctx context.Context, tx *sql.Tx, who audit.Actor, name string, user User, note string,
) (*audit.Recorded, error) {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       name,
		Resource:   "users",
		ResourceID: user.ID,
		Version:    &user.Version,
	})
	if err != nil {
		return nil, err
	}
	if user.ID != who.UserID {
		if err := rec.Subject(ctx, tx, user.ID, note); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

// endSessions ends every session of userID and records each one actually
// ended as an effect of rec.
func endSessions(ctx context.Context, tx *sql.Tx, rec *audit.Recorded, userID int64) error {
	ids, err := takeIDs(ctx, tx, endAllSessionsSQL, userID)
	if err != nil {
		return err
	}
	return recordEffects(ctx, tx, rec, "session.ended", "sessions", ids)
}

// revokeTokens revokes every live token of userID at now and records each one
// actually revoked as an effect of rec.
func revokeTokens(ctx context.Context, tx *sql.Tx, rec *audit.Recorded, userID, now int64) error {
	ids, err := takeIDs(ctx, tx, revokeAllTokensSQL, now, userID)
	if err != nil {
		return err
	}
	return recordEffects(ctx, tx, rec, "token.revoked", "tokens", ids)
}

func recordEffects(
	ctx context.Context, tx *sql.Tx, rec *audit.Recorded, effect, resource string, ids []int64,
) error {
	for _, id := range ids {
		if err := rec.Effect(ctx, tx, effect, resource, id); err != nil {
			return err
		}
	}
	return nil
}

// takeIDs runs a statement that returns an id column and collects the IDs.
// The rows are read to the end first, as the transaction holds one
// connection and cannot run another statement while they are open.
func takeIDs(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read returned ID: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// recordSession records an action on one session or token, which have no
// version.
func recordSession(
	ctx context.Context, tx *sql.Tx, who audit.Actor, name, resource string, id int64,
) (*audit.Recorded, error) {
	return audit.Record(ctx, tx, who, audit.Action{Name: name, Resource: resource, ResourceID: id})
}
