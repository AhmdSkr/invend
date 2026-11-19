package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
)

type tokenBody struct {
	ID        int64   `json:"id"`
	Scope     string  `json:"scope"`
	ExpiresAt *string `json:"expires_at"`
}

type meBody struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	IsRoot    bool      `json:"is_root"`
	CreatedAt string    `json:"created_at"`
	Token     tokenBody `json:"token"`
}

type userBody struct {
	ID            int64   `json:"id"`
	Name          string  `json:"name"`
	IsRoot        bool    `json:"is_root"`
	CreatedAt     string  `json:"created_at"`
	DeactivatedAt *string `json:"deactivated_at"`
	Version       int64   `json:"version"`
}

// me answers who the caller is and which token it used.
func (a *api) me(w http.ResponseWriter, r *http.Request) error {
	c := callerFrom(r.Context())
	return writeJSON(w, meBody{
		ID:        c.user.ID,
		Name:      c.user.Name,
		IsRoot:    c.user.IsRoot,
		CreatedAt: timestamp(c.user.CreatedAt),
		Token: tokenBody{
			ID:        c.token.ID,
			Scope:     string(c.token.Scope),
			ExpiresAt: optionalTimestamp(c.token.ExpiresAt),
		},
	})
}

// listUsers pages through every user by ID, deactivated ones included. It is
// root-only, which the route enforces.
func (a *api) listUsers(w http.ResponseWriter, r *http.Request) error {
	p, err := readPage(r)
	if err != nil {
		return err
	}
	users, err := a.o.Users.ListAfter(r.Context(), p.after, p.limit+1)
	if err != nil {
		return err
	}
	rows := make([]userBody, 0, len(users))
	for _, u := range users {
		rows = append(rows, newUserBody(u))
	}
	return writeJSON(w, newPage(r, p, rows, func(u userBody) int64 { return u.ID }))
}

// getUser answers one user. It is root-only, which the route enforces. An ID
// that isn't a user's, or isn't written as this API writes IDs, is answered
// as an unknown path.
func (a *api) getUser(w http.ResponseWriter, r *http.Request) error {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		return errNotFound
	}
	user, err := a.o.Users.Get(r.Context(), id)
	if errors.Is(err, auth.ErrNoUser) {
		return errNotFound
	}
	if err != nil {
		return fmt.Errorf("get user %d: %w", id, err)
	}
	w.Header().Set("ETag", etag(user.Version))
	return writeJSON(w, newUserBody(user))
}

func newUserBody(u auth.User) userBody {
	return userBody{
		ID:            u.ID,
		Name:          u.Name,
		IsRoot:        u.IsRoot,
		CreatedAt:     timestamp(u.CreatedAt),
		DeactivatedAt: optionalTimestamp(u.DeactivatedAt),
		Version:       u.Version,
	}
}

// timestamp writes t in RFC 3339, in UTC, to the second.
func timestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// optionalTimestamp is nil, sent as null, for the zero time.
func optionalTimestamp(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	s := timestamp(t)
	return &s
}
