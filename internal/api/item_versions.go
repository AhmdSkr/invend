package api

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

// itemVersionBody is an item as one version held it, with the action that
// made that version. It holds no address, session or token.
type itemVersionBody struct {
	itemBody
	Version int64              `json:"version"`
	Action  *versionActionBody `json:"action"`
}

// versionActionBody is who made a version, how they were signed in, what
// they did and when.
type versionActionBody struct {
	UserID int64  `json:"user_id"`
	Via    string `json:"via"`
	At     string `json:"at"`
	Action string `json:"action"`
}

// listItemVersions pages through an item's versions, newest first. The
// cursor is the last version seen, and a page holds the versions below it,
// so versions recorded meanwhile shift nothing.
func (a *api) listItemVersions(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	versions, err := a.o.Items.VersionsBefore(r.Context(), id, p.after, p.limit+1)
	if err != nil {
		return itemProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	rows := make([]itemVersionBody, 0, len(versions))
	for _, v := range versions {
		body, err := newItemVersionBody(v, cur)
		if err != nil {
			return err
		}
		rows = append(rows, body)
	}
	return writeJSON(w, newPage(r, p, rows, func(b itemVersionBody) int64 { return b.Version }))
}

// getItemVersion answers one version of an item. An unknown item, a version
// not recorded, or one not written as this API writes numbers, is 404.
func (a *api) getItemVersion(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	n, ok := canonicalID(r.PathValue("n"))
	if !ok {
		return errNotFound
	}
	v, _, _, err := a.o.Items.Version(r.Context(), id, n)
	if errors.Is(err, catalog.ErrNoVersion) {
		return errNotFound
	}
	if err != nil {
		return itemProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body, err := newItemVersionBody(v, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, body)
}

func newItemVersionBody(v catalog.ItemVersion, cur *currency.Currency) (itemVersionBody, error) {
	item, err := newItemBody(v.Item, cur)
	if err != nil {
		return itemVersionBody{}, err
	}
	body := itemVersionBody{itemBody: item, Version: v.Item.Version}
	if v.Action != nil {
		body.Action = &versionActionBody{
			UserID: v.Action.UserID,
			Via:    v.Action.Via,
			At:     timestamp(v.Action.At),
			Action: v.Action.Name,
		}
	}
	return body, nil
}
