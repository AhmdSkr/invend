package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/audit"
)

// effectsTable is the name of the paged list of an action's effects.
const effectsTable = "effects"

// auditEffectsPath is root's page of the effects of action id.
func auditEffectsPath(id int64) string {
	return auditPath + "/" + strconv.FormatInt(id, 10) + "/effects"
}

// effectLine is one effect as the effects table shows it. Other marks an
// effect the feed has no words for, whose Label is its name. Href links its
// ID, empty for a plain one; Version is 0 when it made none.
type effectLine struct {
	Label    string
	Other    bool
	Resource string
	ID       int64
	Href     string
	Version  int64
}

// auditEffectsPage is root's page of one action's effects, oldest first, a
// page at a time, narrowed by Filter. Action is the action's own row, as
// /audit shows it. Resources is what the filter offers; Badges are the
// filters in use. Toasts say why a filter that could not be read was dropped.
type auditEffectsPage struct {
	viewer
	ActionID  int64
	Action    feedList
	Rows      []effectLine
	Pager     pager
	Filter    auditFilter
	Resources []choice
	Badges    []filterBadge
	Toasts    []toast
}

func (auditEffectsPage) templateName() string { return "audit-effects" }
func (p auditEffectsPage) Title() string {
	return "Effects of action #" + strconv.FormatInt(p.ActionID, 10)
}
func (auditEffectsPage) Section() string { return "audit" }

// Path is the page itself, unfiltered.
func (p auditEffectsPage) Path() string { return auditEffectsPath(p.ActionID) }

// BadgeRow is the filters in use, as the shared badges row shows them.
func (p auditEffectsPage) BadgeRow() filterBadges {
	return filterBadges{Badges: p.Badges, ClearHref: p.Path()}
}

// showAuditEffects shows root a page of one action's effects, oldest first,
// under the action's own row. htmx turning pages gets the table alone. An
// unknown action is not found. The resource and ID filters are read as on
// /audit: one that can't be read is dropped, a toast says so, and the
// pager's links leave it out.
func (s *site) showAuditEffects(w http.ResponseWriter, r *http.Request) {
	id, ok := s.actionID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	query := r.URL.Query()
	f, toasts := readAuditFilter(url.Values{"resource": query["resource"], "resource_id": query["resource_id"]})
	// The pager's links are built from the filter as read, so a dropped
	// value is not carried to the next page.
	clean := f.query()
	if n := query.Get(pageParam(effectsTable)); n != "" {
		clean.Set(pageParam(effectsTable), n)
	}
	cleanReq := r.WithContext(ctx)
	cleanURL := *r.URL
	cleanURL.RawQuery = clean.Encode()
	cleanReq.URL = &cleanURL

	filter := effectFilter(id, f)
	// The first page is read straight away: its count places the pager, and
	// it says whether the action exists.
	effects, total, err := s.audit.Effects(ctx, filter, 0, tablePageSize)
	if errors.Is(err, audit.ErrNoAction) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The action is the newest at or below its own ID.
	entries, err := s.audit.ListBefore(ctx, audit.Filter{}, id+1, 1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(entries) == 0 || entries[0].ID != id {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	p := auditEffectsPage{viewer: viewerOf(ctx), ActionID: id, Filter: f, Toasts: toasts}
	p.Pager = newPager(cleanReq, effectsTable, total)
	if p.Pager.Offset() > 0 {
		if effects, _, err = s.audit.Effects(ctx, filter, p.Pager.Offset(), p.Pager.Limit()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	data, err := s.loadFeedData(ctx, entries, p.IsRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rows := auditRows(entries, data)
	// This page is where the row's link to all its effects leads.
	for i := range rows {
		rows[i].EffectsHref = ""
	}
	p.Action = feedList{Label: "The action", Rows: rows}
	p.Rows = effectLines(sentenceCtx{entry: entries[0], page: feedAuditPage, data: data}, effects)
	p.Resources = resourceChoices()
	p.Badges = effectBadges(id, f)
	s.showTables(w, r, http.StatusOK, p, effectsTable)
}

// actionID reads the action ID in the path, answering 404 for one that
// cannot name an action. Only the canonical form names one, as for itemID.
func (s *site) actionID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("action")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}

// effectFilter is f as the audit log reads it for the effects of action id.
func effectFilter(id int64, f auditFilter) audit.EffectFilter {
	log := f.log()
	return audit.EffectFilter{ActionID: id, Resource: log.Resource, ResourceID: log.ResourceID}
}

// effectBadges are the filters in use, as on /audit: the ID goes with its
// resource, and dropping the one drops both.
func effectBadges(id int64, f auditFilter) []filterBadge {
	out := []filterBadge{}
	if f.Resource == "" {
		return out
	}
	value := f.Resource
	if f.ResourceID != 0 {
		value += " #" + strconv.FormatInt(f.ResourceID, 10)
	}
	return append(out, filterBadge{Label: "Resource", Value: value, Href: auditEffectsPath(id), Mono: true, Control: "effects-resource"})
}

// effectLines are effects as the table shows them, each named as the feed
// names its group, or by its own name where the feed has no words for it.
func effectLines(c sentenceCtx, effects []audit.Effect) []effectLine {
	out := make([]effectLine, 0, len(effects))
	for _, ef := range effects {
		g := newEffectGroup(c, ef)
		line := effectLine{
			Label:    g.Label,
			Other:    g.Other,
			Resource: ef.Resource,
			ID:       ef.ResourceID,
			Href:     effectHref(c, ef),
			Version:  deref(ef.Version),
		}
		switch {
		case g.Other:
			line.Label = ef.Name
		case g.Value != "":
			line.Label += " " + g.Value
		}
		out = append(out, line)
	}
	return out
}

// effectHref is where the feed leads for an effect's resource, or empty when
// it leads nowhere.
func effectHref(c sentenceCtx, ef audit.Effect) string {
	if ef.Name == recostedEffect {
		return recostedHref(ef)
	}
	switch ef.Resource {
	case "tokens":
		return effectTokensHref(c)
	case "currency":
		return "/currency"
	case "items":
		return itemHref(ef.ResourceID)
	case "purchases":
		return purchasePath(ef.ResourceID)
	case "sales":
		return salePath(ef.ResourceID)
	}
	return ""
}
