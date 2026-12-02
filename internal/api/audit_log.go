package api

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/problem"
)

// auditActionBody is one recorded action as root's tokens see it. Text and
// IDs that were not kept are null; effects and subjects are always arrays.
// Effects holds the first 20 effects, and EffectsCount how many there are.
type auditActionBody struct {
	ID           int64         `json:"id"`
	At           string        `json:"at"`
	UserID       int64         `json:"user_id"`
	Via          string        `json:"via"`
	SessionID    *int64        `json:"session_id"`
	TokenID      *int64        `json:"token_id"`
	TokenLabel   *string       `json:"token_label"`
	Address      *string       `json:"address"`
	Action       string        `json:"action"`
	Resource     string        `json:"resource"`
	ResourceID   int64         `json:"resource_id"`
	Version      *int64        `json:"version"`
	Effects      []effectBody  `json:"effects"`
	EffectsCount int           `json:"effects_count"`
	Subjects     []subjectBody `json:"subjects"`
}

// effectBody is one effect of an action. Version is the version of its
// resource it made, or null when it made none.
type effectBody struct {
	Effect     string `json:"effect"`
	Resource   string `json:"resource"`
	ResourceID int64  `json:"resource_id"`
	Version    *int64 `json:"version"`
}

type subjectBody struct {
	UserID int64  `json:"user_id"`
	Note   string `json:"note"`
}

var (
	errAuditFilter = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "user and resource_id must be whole numbers from 1 and resource one the audit records, " +
			"each given once; resource_id needs resource.",
	}
	errEffectFilter = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "resource_id must be a whole number from 1 and resource one the audit records, " +
			"each given once; resource_id needs resource.",
	}
)

// listAudit pages through the recorded actions, newest first, filtered by
// user, resource and resource_id. The cursor is the last action's ID.
func (a *api) listAudit(w http.ResponseWriter, r *http.Request) error {
	p, err := readPage(r)
	if err != nil {
		return err
	}
	f, err := readAuditFilter(r)
	if err != nil {
		return err
	}
	entries, err := a.o.Audit.ListBefore(r.Context(), f, p.after, p.limit+1)
	if err != nil {
		return err
	}
	rows := make([]auditActionBody, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, newAuditActionBody(e))
	}
	return writeJSON(w, newPage(r, p, rows, func(b auditActionBody) int64 { return b.ID }))
}

// listAuditEffects pages through one action's effects, oldest first,
// filtered by resource and resource_id. The cursor is the last effect's ID,
// which the body does not show. An unknown action is 404.
func (a *api) listAuditEffects(w http.ResponseWriter, r *http.Request) error {
	id, ok := canonicalID(r.PathValue("id"))
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	f, err := readEffectFilter(r)
	if err != nil {
		return err
	}
	f.ActionID = id
	effects, err := a.o.Audit.EffectsAfter(r.Context(), f, p.after, p.limit+1)
	if errors.Is(err, audit.ErrNoAction) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	kept := newPage(r, p, effects, func(e audit.Effect) int64 { return e.ID })
	rows := make([]effectBody, 0, len(kept.Items))
	for _, e := range kept.Items {
		rows = append(rows, newEffectBody(e))
	}
	return writeJSON(w, page[effectBody]{Items: rows, Next: kept.Next})
}

func newAuditActionBody(e audit.Entry) auditActionBody {
	body := auditActionBody{
		ID:           e.ID,
		At:           timestamp(e.At),
		UserID:       e.UserID,
		Via:          e.Via,
		SessionID:    e.SessionID,
		TokenID:      e.TokenID,
		TokenLabel:   optionalText(e.TokenLabel),
		Address:      optionalText(e.Address),
		Action:       e.Action,
		Resource:     e.Resource,
		ResourceID:   e.ResourceID,
		Version:      e.Version,
		Effects:      make([]effectBody, 0, len(e.Effects)),
		EffectsCount: e.EffectsCount,
		Subjects:     make([]subjectBody, 0, len(e.Subjects)),
	}
	for _, eff := range e.Effects {
		body.Effects = append(body.Effects, newEffectBody(eff))
	}
	for _, s := range e.Subjects {
		body.Subjects = append(body.Subjects, subjectBody{UserID: s.UserID, Note: s.Note})
	}
	return body
}

func newEffectBody(e audit.Effect) effectBody {
	return effectBody{
		Effect:     e.Name,
		Resource:   e.Resource,
		ResourceID: e.ResourceID,
		Version:    e.Version,
	}
}

// readAuditFilter reads user, resource and resource_id from r's query, each
// at most once. readPage has already refused a query that can't be parsed.
func readAuditFilter(r *http.Request) (audit.Filter, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return audit.Filter{}, errBadQuery
	}
	var f audit.Filter
	if values, ok := q["user"]; ok {
		id, ok := positiveID(values)
		if !ok {
			return audit.Filter{}, errAuditFilter
		}
		f.UserID = id
	}
	resource, resourceID, ok := readResource(q)
	if !ok {
		return audit.Filter{}, errAuditFilter
	}
	f.Resource = resource
	f.ResourceID = resourceID
	return f, nil
}

// readEffectFilter reads resource and resource_id from r's query as
// readAuditFilter does. The action is the caller's to set.
func readEffectFilter(r *http.Request) (audit.EffectFilter, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return audit.EffectFilter{}, errBadQuery
	}
	resource, resourceID, ok := readResource(q)
	if !ok {
		return audit.EffectFilter{}, errEffectFilter
	}
	return audit.EffectFilter{Resource: resource, ResourceID: resourceID}, nil
}

// readResource reads resource and resource_id from q, each at most once:
// resource one the audit records, and resource_id a whole number from 1 that
// needs resource. Either may be left out.
func readResource(q url.Values) (resource string, resourceID *int64, ok bool) {
	if values, found := q["resource"]; found {
		if len(values) != 1 || !slices.Contains(audit.Resources(), values[0]) {
			return "", nil, false
		}
		resource = values[0]
	}
	if values, found := q["resource_id"]; found {
		id, isID := positiveID(values)
		if !isID || resource == "" {
			return "", nil, false
		}
		resourceID = &id
	}
	return resource, resourceID, true
}

// positiveID reads values as one whole number from 1, written as this API
// writes IDs.
func positiveID(values []string) (int64, bool) {
	if len(values) != 1 {
		return 0, false
	}
	return canonicalID(values[0])
}

// canonicalID reads raw as a whole number from 1 with no sign, leading zero
// or other form this API would not write.
func canonicalID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		return 0, false
	}
	return id, true
}
