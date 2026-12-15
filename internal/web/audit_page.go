package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// auditTable is the name of the paged audit list.
const auditTable = "audit"

// auditPath is root's audit page.
const auditPath = "/audit"

// Why a filter on the audit page was dropped, each said in a toast.
const (
	auditUserUnreadable  = "The user filter is not a user's ID, so it was dropped."
	auditResourceUnknown = "The resource filter names nothing the audit records, so it was dropped."
	auditIDUnreadable    = "The ID filter is not an ID, so it was dropped."
	auditIDNeedsResource = "An ID filter needs a resource, so it was dropped."
)

// auditFilter is what the audit page is narrowed by. A zero field is any.
type auditFilter struct {
	UserID     int64
	Resource   string
	ResourceID int64
}

// readAuditFilter reads the filter in q. A value that can't be read is
// dropped, and a toast says why; an empty one is no filter.
func readAuditFilter(q url.Values) (auditFilter, []toast) {
	var f auditFilter
	toasts := []toast{}
	drop := func(why string) { toasts = append(toasts, toast{Text: why, IsError: true}) }
	if raw := q.Get("user"); raw != "" {
		if id, ok := positiveID(raw); ok {
			f.UserID = id
		} else {
			drop(auditUserUnreadable)
		}
	}
	if raw := q.Get("resource"); raw != "" {
		if slices.Contains(audit.Resources(), raw) {
			f.Resource = raw
		} else {
			drop(auditResourceUnknown)
		}
	}
	if raw := q.Get("resource_id"); raw != "" {
		id, ok := positiveID(raw)
		switch {
		case !ok:
			drop(auditIDUnreadable)
		case f.Resource == "":
			drop(auditIDNeedsResource)
		default:
			f.ResourceID = id
		}
	}
	return f, toasts
}

func positiveID(raw string) (int64, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	return id, err == nil && id > 0
}

// log is the filter as the audit log reads it.
func (f auditFilter) log() audit.Filter {
	out := audit.Filter{UserID: f.UserID, Resource: f.Resource}
	if f.ResourceID != 0 {
		id := f.ResourceID
		out.ResourceID = &id
	}
	return out
}

// query is the filter as the page's address carries it.
func (f auditFilter) query() url.Values {
	q := url.Values{}
	if f.UserID != 0 {
		q.Set("user", strconv.FormatInt(f.UserID, 10))
	}
	if f.Resource != "" {
		q.Set("resource", f.Resource)
	}
	if f.ResourceID != 0 {
		q.Set("resource_id", strconv.FormatInt(f.ResourceID, 10))
	}
	return q
}

// href is the audit page narrowed by f.
func (f auditFilter) href() string {
	if q := f.query(); len(q) > 0 {
		return auditPath + "?" + q.Encode()
	}
	return auditPath
}

// UserValue is the user filter as the form's select holds it.
func (f auditFilter) UserValue() string {
	if f.UserID == 0 {
		return ""
	}
	return strconv.FormatInt(f.UserID, 10)
}

// ResourceIDValue is the ID filter as the form's box holds it.
func (f auditFilter) ResourceIDValue() string {
	if f.ResourceID == 0 {
		return ""
	}
	return strconv.FormatInt(f.ResourceID, 10)
}

// showAudit shows root a page of the recorded actions the filter picks,
// newest first. htmx turning pages gets the list alone. A filter that can't
// be read is dropped, a toast says so, and the pager's links leave it out.
func (s *site) showAudit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()
	f, toasts := readAuditFilter(query)
	// The pager's links are built from the filter as read, so a dropped
	// value is not carried to the next page.
	clean := f.query()
	if n := query.Get(pageParam(auditTable)); n != "" {
		clean.Set(pageParam(auditTable), n)
	}
	cleanReq := r.WithContext(ctx)
	cleanURL := *r.URL
	cleanURL.RawQuery = clean.Encode()
	cleanReq.URL = &cleanURL

	// The first page is read straight away, as on the items list: its count
	// places the pager, and its first row is the latest action.
	entries, total, err := s.audit.List(ctx, f.log(), 0, tablePageSize)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := auditPage{viewer: viewerOf(ctx), Filter: f, Toasts: toasts}
	if len(entries) > 0 {
		p.Latest = sinceText(time.Now(), entries[0].At)
	}
	p.Pager = newPager(cleanReq, auditTable, total)
	if p.Pager.Offset() > 0 {
		if entries, _, err = s.audit.List(ctx, f.log(), p.Pager.Offset(), p.Pager.Limit()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	data, err := s.loadFeedData(ctx, entries, p.IsRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Feed = feedList{Label: "Actions, newest first", Rows: auditRows(entries, data)}
	users, err := s.users.All(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Users = userChoices(users, f.UserID)
	p.Resources = resourceChoices()
	p.Badges = auditBadges(f, users)
	s.showTables(w, r, http.StatusOK, p, auditTable)
}

// userChoices are the users the filter offers, with the one asked for even
// when no user has that ID, so the select shows what the list is narrowed by.
func userChoices(users []auth.User, picked int64) []choice {
	out := []choice{{Value: "", Label: "Anyone"}}
	found := picked == 0
	for _, u := range users {
		out = append(out, choice{Value: strconv.FormatInt(u.ID, 10), Label: u.Name})
		found = found || u.ID == picked
	}
	if !found {
		out = append(out, choice{Value: strconv.FormatInt(picked, 10), Label: "user #" + strconv.FormatInt(picked, 10)})
	}
	return out
}

// resourceChoices are the resources the filter offers.
func resourceChoices() []choice {
	out := []choice{{Value: "", Label: "Anything"}}
	for _, r := range audit.Resources() {
		out = append(out, choice{Value: r, Label: strings.ToUpper(r[:1]) + r[1:]})
	}
	return out
}

// auditBadges are the filters in use, each with the link that drops it. The
// ID goes with its resource, as it means nothing alone.
func auditBadges(f auditFilter, users []auth.User) []filterBadge {
	out := []filterBadge{}
	if f.UserID != 0 {
		name := "user #" + strconv.FormatInt(f.UserID, 10)
		if i := slices.IndexFunc(users, func(u auth.User) bool { return u.ID == f.UserID }); i >= 0 {
			name = users[i].Name
		}
		rest := f
		rest.UserID = 0
		out = append(out, filterBadge{Label: "User", Value: name, Href: rest.href(), Control: "audit-user"})
	}
	if f.Resource != "" {
		value := f.Resource
		if f.ResourceID != 0 {
			value += " #" + strconv.FormatInt(f.ResourceID, 10)
		}
		rest := auditFilter{UserID: f.UserID}
		out = append(out, filterBadge{Label: "Resource", Value: value, Href: rest.href(), Mono: true, Control: "audit-resource"})
	}
	return out
}

// loadFeedData reads what the rows of entries name, for a viewer who is root
// or not: users' and items' names, tokens' labels and owners, and the two
// sides of each version an action made. Each kind is one query, whatever the
// entries hold. A setup, which set the first currency, reads that version.
func (s *site) loadFeedData(ctx context.Context, entries []audit.Entry, root bool) (feedData, error) {
	var (
		userIDs, itemIDs, tokenIDs, currencyVersions []int64
		itemRefs                                     []catalog.VersionRef
		userRefs                                     []auth.VersionRef
	)
	for _, e := range entries {
		userIDs = append(userIDs, e.UserID)
		for _, sub := range e.Subjects {
			userIDs = append(userIDs, sub.UserID)
		}
		if e.TokenID != nil {
			tokenIDs = append(tokenIDs, *e.TokenID)
		}
		if e.Action == "setup" || slices.ContainsFunc(e.Effects, func(ef audit.Effect) bool { return ef.Name == "currency.set" }) {
			currencyVersions = append(currencyVersions, 1)
		}
		switch e.Resource {
		case "users":
			userIDs = append(userIDs, e.ResourceID)
			if e.Version != nil {
				userRefs = append(userRefs, auth.VersionRef{ID: e.ResourceID, Version: *e.Version})
			}
		case "items":
			itemIDs = append(itemIDs, e.ResourceID)
			if e.Version != nil {
				itemRefs = append(itemRefs, catalog.VersionRef{ID: e.ResourceID, Version: *e.Version})
			}
		case "tokens":
			tokenIDs = append(tokenIDs, e.ResourceID)
		case "currency":
			if e.Version != nil {
				currencyVersions = append(currencyVersions, *e.Version)
			}
		}
	}
	data := feedData{Root: root}
	var err error
	if data.Money, _, err = s.readPrices(ctx); err != nil {
		return feedData{}, err
	}
	if data.UserNames, err = s.users.Names(ctx, distinct(userIDs)); err != nil {
		return feedData{}, err
	}
	if data.ItemNames, err = s.items.Names(ctx, distinct(itemIDs)); err != nil {
		return feedData{}, err
	}
	if data.Tokens, err = s.tokens.Refs(ctx, distinct(tokenIDs)); err != nil {
		return feedData{}, err
	}
	if data.ItemPairs, err = s.items.VersionPairs(ctx, distinct(itemRefs)); err != nil {
		return feedData{}, err
	}
	if data.UserPairs, err = s.users.VersionPairs(ctx, distinct(userRefs)); err != nil {
		return feedData{}, err
	}
	if data.CurrencyPairs, err = s.currency.VersionPairs(ctx, distinct(currencyVersions)); err != nil {
		return feedData{}, err
	}
	return data, nil
}

// distinct is values without repeats, in the order first seen, never nil.
func distinct[T comparable](values []T) []T {
	seen := make(map[T]bool, len(values))
	out := make([]T, 0, len(values))
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}
