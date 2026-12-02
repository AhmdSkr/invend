package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// historyTable is the name of the paged history on the account page and on
// an item's history page.
const historyTable = "history"

// accountHistory reads the page r asks for of the viewer's own history: the
// actions they took and the ones about them. viewerID is always the
// session's user, never one named in the request.
func (s *site) accountHistory(r *http.Request, viewerID int64) (rows feedList, pg pager, latest string, err error) {
	ctx := r.Context()
	// The first page is read straight away, as for the tokens table: its
	// count places the pager, and its first row is the latest action.
	entries, total, err := s.audit.Account(ctx, viewerID, 0, tablePageSize)
	if err != nil {
		return feedList{}, pager{}, "", err
	}
	if len(entries) > 0 {
		latest = sinceText(time.Now(), entries[0].At)
	}
	pg = newPager(r, historyTable, total)
	if pg.Offset() > 0 {
		if entries, _, err = s.audit.Account(ctx, viewerID, pg.Offset(), pg.Limit()); err != nil {
			return feedList{}, pager{}, "", err
		}
	}
	data, err := s.loadFeedData(ctx, entries, viewerOf(ctx).IsRoot)
	if err != nil {
		return feedList{}, pager{}, "", err
	}
	rows = feedList{Label: "Your account history, newest first", Rows: accountRows(entries, viewerID, data)}
	return rows, pg, latest, nil
}

// itemHistory shows a page of an item's versions, newest first, to any
// signed-in user. Each page reads one version more than it shows, so its
// last row is compared with the version before it. htmx turning pages gets
// the list alone.
func (s *site) itemHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	// The first page is read straight away: its count places the pager, and
	// its first row is the item as it is now.
	versions, total, err := s.items.Versions(ctx, id, 0, tablePageSize+1)
	if errors.Is(err, catalog.ErrNoItem) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	current := versions[0]
	p := itemHistoryPage{
		viewer:      viewerOf(ctx),
		ItemID:      id,
		Name:        current.Item.Name,
		SKU:         current.Item.SKU,
		Latest:      current.Item.Version,
		LastChanged: sinceText(time.Now(), versionAt(current)),
		Pager:       newPager(r, historyTable, total),
	}
	if p.Pager.Offset() > 0 {
		if versions, _, err = s.items.Versions(ctx, id, p.Pager.Offset(), p.Pager.Limit()+1); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	var older *catalog.ItemVersion
	if len(versions) > tablePageSize {
		older = &versions[tablePageSize]
		versions = versions[:tablePageSize]
	}
	data, err := s.loadVersionData(ctx, versions, p.IsRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Feed = feedList{Label: "Versions, newest first", Rows: itemHistoryRows(versions, older, id, data.Money, data)}
	s.showTables(w, r, http.StatusOK, p, historyTable)
}

// itemVersion shows version n of an item, read-only, to any signed-in user.
// An unknown item, or a version not recorded, is not found.
func (s *site) itemVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	n, ok := s.versionNumber(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	cur, prev, latest, err := s.items.Version(ctx, id, n)
	if errors.Is(err, catalog.ErrNoItem) || errors.Is(err, catalog.ErrNoVersion) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data, err := s.loadVersionData(ctx, []catalog.ItemVersion{cur}, viewerOf(ctx).IsRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var prevItem *catalog.Item
	if prev != nil {
		prevItem = &prev.Item
	}
	p := itemVersionPage{
		viewer:      viewerOf(ctx),
		prices:      data.Money,
		Item:        cur.Item,
		Number:      n,
		Latest:      latest,
		Row:         versionRow(cur, prevItem, id, data.Money, data),
		HistoryHref: versionInHistory(id, n, latest),
	}
	if prev != nil {
		p.PrevHref = itemVersionHref(id, n-1)
	}
	if n < latest {
		p.NextHref = itemVersionHref(id, n+1)
	}
	s.show(w, r, http.StatusOK, p)
}

// versionNumber reads the version number in the path, answering 404 for one
// that cannot name a version. Only the canonical form names one, as for
// itemID.
func (s *site) versionNumber(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("n")
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 || strconv.FormatInt(n, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return n, true
}

// versionInHistory is the history page that lists version n of item id,
// whose current version is latest, at that version's row. Recorded
// versions run unbroken up to the current one, so n's place is latest-n.
func versionInHistory(id, n, latest int64) string { return historyAt(itemPath(id), n, latest) }

// historyAt is the history page of the item or document at path that lists
// version n, whose current version is latest, at that version's row.
func historyAt(path string, n, latest int64) string {
	u := url.URL{Path: path + "/history", Fragment: "v" + strconv.FormatInt(n, 10)}
	if page := (latest-n)/tablePageSize + 1; page > 1 {
		u.RawQuery = url.Values{pageParam(historyTable): {strconv.FormatInt(page, 10)}}.Encode()
	}
	return u.String()
}

// versionAt is when v was made: its action's time, or the item's own when
// none was recorded.
func versionAt(v catalog.ItemVersion) time.Time {
	if v.Action != nil {
		return v.Action.At
	}
	return v.Item.UpdatedAt
}

// loadVersionData reads what rows of versions name, for a viewer who is root
// or not: the names of the users who made them, and the stored currency for
// their prices.
func (s *site) loadVersionData(ctx context.Context, versions []catalog.ItemVersion, root bool) (feedData, error) {
	userIDs := []int64{}
	for _, v := range versions {
		if v.Action != nil {
			userIDs = append(userIDs, v.Action.UserID)
		}
	}
	return s.loadMakerData(ctx, userIDs, root)
}

// loadMakerData reads what rows made by the users userIDs name, for a viewer
// who is root or not: those users' names, and the stored currency for the
// rows' money.
func (s *site) loadMakerData(ctx context.Context, userIDs []int64, root bool) (feedData, error) {
	data := feedData{Root: root}
	var err error
	if data.Money, _, err = s.readPrices(ctx); err != nil {
		return feedData{}, err
	}
	if data.UserNames, err = s.users.Names(ctx, distinct(userIDs)); err != nil {
		return feedData{}, err
	}
	return data, nil
}
