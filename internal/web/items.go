package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// itemsTable is the name of the paged items table.
const itemsTable = "items"

// itemsPath is the items list.
const itemsPath = "/items"

// Each refusal on the items pages is worded here, never by the error's own
// text, which carries the wrapping of the layers below.
const (
	itemsSearchTooLong  = "A search is at most 200 characters. The list is not searched."
	itemAlreadyArchived = "This item is already archived."
	itemAlreadyActive   = "This item is already active."
)

// listItems shows a page of the items the query picks: q searches SKU and
// name, category narrows to one category, and archived=include lists
// archived items too. htmx searching or turning pages gets the results
// alone. A search too long to run is dropped, and a toast says so.
func (s *site) listItems(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	p := itemsPage{
		viewer: viewerOf(r.Context()),
		Filter: catalog.Filter{
			Q:               query.Get("q"),
			Category:        query.Get("category"),
			IncludeArchived: query.Get("archived") == "include",
		},
		IsFragment: wantsTable(r, itemsTable),
	}
	var err error
	if p.prices, p.NeedsCurrency, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	// The filter offers archived items' categories only while they are
	// listed. A fragment carries the choices too, as the toggle that changes
	// them only fetches the results.
	categories := s.items.Categories
	if p.Filter.IncludeArchived {
		categories = s.items.AllCategories
	}
	if p.Categories, err = categories(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	f := p.Filter
	// The first page is read straight away, as on the users page: its count
	// places the pager for any other.
	items, total, err := s.items.List(r.Context(), f, 0, tablePageSize)
	if errors.Is(err, catalog.ErrSearchTooLong) {
		p.Toasts = []toast{{Text: itemsSearchTooLong, IsError: true}}
		f.Q = ""
		items, total, err = s.items.List(r.Context(), f, 0, tablePageSize)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Pager = newPager(r, itemsTable, total)
	if p.Pager.Offset() > 0 {
		if items, _, err = s.items.List(r.Context(), f, p.Pager.Offset(), p.Pager.Limit()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	p.Items = items
	s.showTables(w, r, http.StatusOK, p, itemsTable)
}

// showItem shows one item, with why a change to it was refused in a toast
// when one waits to be shown.
func (s *site) showItem(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	item, err := s.items.Get(r.Context(), id)
	if errors.Is(err, catalog.ErrNoItem) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := itemPage{viewer: viewerOf(r.Context()), Item: item}
	if p.prices, p.NeedsCurrency, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(itemPath(id))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

func (s *site) archiveItem(w http.ResponseWriter, r *http.Request) {
	s.setItemArchived(w, r, s.items.Archive, itemAlreadyArchived)
}

func (s *site) unarchiveItem(w http.ResponseWriter, r *http.Request) {
	s.setItemArchived(w, r, s.items.Unarchive, itemAlreadyActive)
}

// setItemArchived archives or unarchives the item in the path with change
// and returns to its page. wrongState says why an item already in that
// state is refused.
func (s *site) setItemArchived(
	w http.ResponseWriter,
	r *http.Request,
	change func(ctx context.Context, who audit.Actor, id int64) (catalog.Item, error),
	wrongState string,
) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	if _, err := change(r.Context(), s.actorOf(r), id); err != nil {
		var message string
		if errors.Is(err, catalog.ErrWrongState) {
			message = wrongState
		}
		s.refuseItemChange(w, r, id, err, message)
		return
	}
	http.Redirect(w, r, itemPath(id), http.StatusSeeOther)
}

// refuseItemChange answers a change to item id that was refused: the error
// page for an item that does not exist, otherwise a redirect to the item's
// page, which then says message once in a toast. An error with no message
// is a failure.
func (s *site) refuseItemChange(w http.ResponseWriter, r *http.Request, id int64, err error, message string) {
	switch {
	case errors.Is(err, catalog.ErrNoItem):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
	case message == "":
		s.fail(w, r, err)
	default:
		s.refuse(w, r, &url.URL{Path: itemPath(id)}, message, "", nil)
	}
}

// readPrices reads the stored currency, for the prices a page shows.
// needsCurrency says root should be led to set one: no price can be entered
// until then.
func (s *site) readPrices(ctx context.Context) (p prices, needsCurrency bool, err error) {
	setting, err := s.currency.Get(ctx)
	switch {
	case errors.Is(err, catalog.ErrNoCurrency):
		return prices{}, viewerOf(ctx).IsRoot, nil
	case err != nil:
		return prices{}, false, err
	}
	return prices{setting: &setting}, false, nil
}

// itemID reads the item ID in the path, answering 404 for one that cannot
// name an item. Only the canonical form names one, so /items/007 is not
// another address of item 7.
func (s *site) itemID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}

// itemPath is the page of item id.
func itemPath(id int64) string {
	return itemsPath + "/" + strconv.FormatInt(id, 10)
}
