// Package audit records who did what. It takes plain values and the caller's
// transaction, so a record is kept or dropped together with the change it
// describes. It holds only IDs: there is nowhere to put a key, token, hash,
// setup code or cookie.
package audit

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

var (
	//go:embed queries/insert_action.sql
	insertActionSQL string
	//go:embed queries/insert_effect.sql
	insertEffectSQL string
	//go:embed queries/insert_subject.sql
	insertSubjectSQL string
)

// How an action reached the system.
const (
	ViaSession = "session"
	ViaToken   = "token"
	ViaCLI     = "cli"
	ViaSetup   = "setup"
)

const (
	maxTokenLabel = 64
	maxEffect     = 40
	maxNote       = 80
)

var (
	ErrInvalidActor    = errors.New("audit: invalid actor")
	ErrUnknownAction   = errors.New("audit: unknown action")
	ErrWrongResource   = errors.New("audit: action does not act on that resource")
	ErrInvalidEffect   = errors.New("audit: effect must be 1 to 40 characters")
	ErrInvalidNote     = errors.New("audit: note must be 1 to 80 characters")
	ErrActorAsSubject  = errors.New("audit: the actor cannot be a subject of its own action")
	ErrInvalidVersion  = errors.New("audit: version must be at least 1")
	ErrInvalidResource = errors.New("audit: resource must not be empty")
)

// actionResources is every action there is, with the one resource it acts on.
var actionResources = map[string]string{
	"setup": "users",

	"session.sign_in":    "sessions",
	"session.sign_out":   "sessions",
	"session.end":        "sessions",
	"session.end_others": "sessions",
	"token.create":       "tokens",
	"token.revoke":       "tokens",
	"user.add":           "users",
	"user.rename":        "users",
	"user.deactivate":    "users",
	"user.reactivate":    "users",
	"user.new_key":       "users",
	"user.replace_key":   "users",
	"user.reset_key":     "users",
	"item.create":        "items",
	"purchase.create":    "purchases",
	"purchase.edit":      "purchases",
	"purchase.void":      "purchases",
	"purchase.restore":   "purchases",
	"sale.create":        "sales",
	"sale.edit":          "sales",
	"sale.void":          "sales",
	"sale.restore":       "sales",
	"refund.create":      "refunds",
	"refund.edit":        "refunds",
	"refund.void":        "refunds",
	"return.create":      "returns",
	"return.edit":        "returns",
	"return.void":        "returns",
	"waste.create":       "waste",
	"waste.edit":         "waste",
	"waste.void":         "waste",
	"waste.restore":      "waste",
	"stocktake.create":   "stocktakes",
	"stocktake.edit":     "stocktakes",
	"stocktake.void":     "stocktakes",
	"stocktake.restore":  "stocktakes",
	"item.edit":          "items",
	"item.archive":       "items",
	"item.unarchive":     "items",
	"item.set_image":     "items",
	"item.remove_image":  "items",
	"currency.update":    "currency",
}

// Actor is who acted and how they got in. SessionID is the session used, or
// for a setup the one it opened; TokenID and TokenLabel name the token used,
// the label as it was then. Address is empty when unknown, and must be for
// the command line.
type Actor struct {
	UserID     int64
	Via        string
	SessionID  *int64
	TokenID    *int64
	TokenLabel string
	Address    string
}

// Action is what was done and to which resource. Version is the version it
// raised, or nil when it raised none.
type Action struct {
	Name       string
	Resource   string
	ResourceID int64
	Version    *int64
}

// Recorded is an action that has been written, so effects and subjects can be
// attached to it.
type Recorded struct {
	id    int64
	actor int64
}

// ID is the action's ID.
func (r *Recorded) ID() int64 { return r.id }

func (a Actor) validate() error {
	if a.UserID <= 0 {
		return fmt.Errorf("%w: no user", ErrInvalidActor)
	}
	hasLabel := a.TokenLabel != ""
	if hasLabel && utf8.RuneCountInString(a.TokenLabel) > maxTokenLabel {
		return fmt.Errorf("%w: token label is too long", ErrInvalidActor)
	}
	switch a.Via {
	case ViaSession, ViaSetup:
		if a.SessionID == nil || a.TokenID != nil || hasLabel {
			return fmt.Errorf("%w: %s needs a session and no token", ErrInvalidActor, a.Via)
		}
	case ViaToken:
		if a.TokenID == nil || !hasLabel || a.SessionID != nil {
			return fmt.Errorf("%w: token needs a token and its label and no session", ErrInvalidActor)
		}
	case ViaCLI:
		if a.SessionID != nil || a.TokenID != nil || hasLabel || a.Address != "" {
			return fmt.Errorf("%w: cli has no session, token or address", ErrInvalidActor)
		}
	default:
		return fmt.Errorf("%w: unknown way in %q", ErrInvalidActor, a.Via)
	}
	return nil
}

func (a Action) validate() error {
	want, ok := actionResources[a.Name]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownAction, a.Name)
	}
	if a.Resource != want {
		return fmt.Errorf("%w: %q acts on %q, not %q", ErrWrongResource, a.Name, want, a.Resource)
	}
	if a.Version != nil && *a.Version < 1 {
		return ErrInvalidVersion
	}
	return nil
}

// Record writes the action inside tx. It refuses an actor or action that
// breaks the rules before touching the database.
func Record(ctx context.Context, tx *sql.Tx, who Actor, a Action) (*Recorded, error) {
	if err := who.validate(); err != nil {
		return nil, err
	}
	if err := a.validate(); err != nil {
		return nil, err
	}

	var tokenLabel, address *string
	if who.TokenLabel != "" {
		tokenLabel = &who.TokenLabel
	}
	if who.Address != "" {
		address = &who.Address
	}
	res, err := tx.ExecContext(ctx, insertActionSQL,
		time.Now().UnixMilli(), who.UserID, who.Via, who.SessionID, who.TokenID, tokenLabel, address,
		a.Name, a.Resource, a.ResourceID, a.Version,
	)
	if err != nil {
		return nil, fmt.Errorf("recording action %s: %w", a.Name, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("reading the ID of action %s: %w", a.Name, err)
	}
	return &Recorded{id: id, actor: who.UserID}, nil
}

// VersionedEffect is an effect that made a new version of its resource, with
// that version.
type VersionedEffect struct {
	Effect     string
	Resource   string
	ResourceID int64
	Version    int64
}

// Effect records something the system did because of the action. The effect
// is a short name such as token.revoked.
func (r *Recorded) Effect(ctx context.Context, tx *sql.Tx, effect, resource string, resourceID int64) error {
	return r.insertEffect(ctx, tx, VersionedEffect{Effect: effect, Resource: resource, ResourceID: resourceID}, nil)
}

// VersionedEffect records something the system did because of the action that
// made a new version of its resource, with that version.
func (r *Recorded) VersionedEffect(ctx context.Context, tx *sql.Tx, e VersionedEffect) error {
	if e.Version < 1 {
		return ErrInvalidVersion
	}
	return r.insertEffect(ctx, tx, e, &e.Version)
}

// insertEffect writes e with version, which is nil when the effect made none;
// e.Version is not read.
func (r *Recorded) insertEffect(ctx context.Context, tx *sql.Tx, e VersionedEffect, version *int64) error {
	if n := utf8.RuneCountInString(e.Effect); n < 1 || n > maxEffect {
		return ErrInvalidEffect
	}
	if e.Resource == "" {
		return ErrInvalidResource
	}
	_, err := tx.ExecContext(ctx, insertEffectSQL,
		r.id, time.Now().UnixMilli(), e.Effect, e.Resource, e.ResourceID, version)
	if err != nil {
		return fmt.Errorf("recording effect %s of action %d: %w", e.Effect, r.id, err)
	}
	return nil
}

// Subject records another user the action was about, with a short note. The
// actor cannot be a subject, and a user is one at most once per action.
func (r *Recorded) Subject(ctx context.Context, tx *sql.Tx, userID int64, note string) error {
	if userID == r.actor {
		return ErrActorAsSubject
	}
	if n := utf8.RuneCountInString(note); n < 1 || n > maxNote {
		return ErrInvalidNote
	}
	_, err := tx.ExecContext(ctx, insertSubjectSQL,
		r.id, userID, note)
	if err != nil {
		return fmt.Errorf("recording subject %d of action %d: %w", userID, r.id, err)
	}
	return nil
}
