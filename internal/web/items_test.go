package web

import (
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// addItem stores in straight through the catalog, with the unit pcs when it
// names none, and returns it.
func (s *testSite) addItem(t *testing.T, in catalog.NewItem) catalog.Item {
	t.Helper()
	if in.Unit == "" {
		in.Unit = "pcs"
	}
	item, err := s.items.Create(t.Context(), s.actor(t), in)
	if err != nil {
		t.Fatalf("create item %q: %v", in.SKU, err)
	}
	return item
}

// actor is who the catalog writes made straight from a test are made as: the
// first user, who is added without a key when nobody has set up yet.
func (s *testSite) actor(t *testing.T) audit.Actor {
	t.Helper()
	var id int64
	err := s.db.QueryRowContext(t.Context(), "SELECT coalesce(min(id), 0) FROM users").Scan(&id)
	if err == nil && id == 0 {
		_, err = s.db.ExecContext(t.Context(),
			"INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('seed', zeroblob(32), 0, 0, 0)")
		if err == nil {
			err = s.db.QueryRowContext(t.Context(), "SELECT min(id) FROM users").Scan(&id)
		}
	}
	if err != nil {
		t.Fatalf("find the actor: %v", err)
	}
	session := int64(1)
	return audit.Actor{UserID: id, Via: audit.ViaSession, SessionID: &session}
}

// signInClerk adds a user who is not root and returns their session token.
func (s *testSite) signInClerk(t *testing.T) string {
	t.Helper()
	_, key, err := s.site.users.Add(t.Context(), s.actor(t), "clerk")
	if err != nil {
		t.Fatal(err)
	}
	return s.signIn(t, "clerk", key)
}

// getItemsHTMX asks for the items results as htmx searching or turning
// pages does.
func (s *testSite) getItemsHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-items")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// wantItemRefused checks rec redirects to the page of item id with the
// refusal cookie and follows it as the session token: the page says message
// in an error toast, once. It returns the page.
func (s *testSite) wantItemRefused(t *testing.T, rec *httptest.ResponseRecorder, token string, id int64, message string) string {
	t.Helper()
	to := itemPath(id)
	c := refusalCookieIn(rec)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != to || c == nil {
		t.Fatalf("got %d to %q with refusal cookie %v, want 303 to %s with one: %s",
			rec.Code, rec.Header().Get("Location"), c, to, rec.Body.String())
	}
	page := s.doWith(t, http.MethodGet, to, nil, session(token), c)
	body := page.Body.String()
	_, toasts, ok := strings.Cut(body, toastStack)
	if page.Code != http.StatusOK || !ok || !strings.Contains(toasts, `role="alert"`) || !strings.Contains(toasts, template.HTMLEscapeString(message)) {
		t.Errorf("want the item page saying %q in a toast, got %d: %s", message, page.Code, body)
	}
	if again := s.doWith(t, http.MethodGet, to, nil, session(token), c); strings.Contains(again.Body.String(), toastStack) {
		t.Error("a reload shows the refusal again")
	}
	return body
}

func TestTheItemsEntryIsInTheSidebarForEveryone(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	entry := `<li><a href="/items" class="is-drawer-close:tooltip is-drawer-close:tooltip-right`
	for name, token := range map[string]string{"root": root, "clerk": clerk} {
		t.Run(name, func(t *testing.T) {
			if body := s.do(t, http.MethodGet, "/", nil, token).Body.String(); !strings.Contains(body, entry+`" data-tip="Items">`) {
				t.Error("home has no inactive Items entry")
			}
			if body := s.do(t, http.MethodGet, "/items", nil, token).Body.String(); !strings.Contains(body, entry+` menu-active" data-tip="Items">`) {
				t.Error("the items page does not mark its entry active")
			}
		})
	}
}

func TestTheItemsListShowsItemsByNameAndPages(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	// SKUs run the other way from names, so ID order is not name order.
	for i := range 22 {
		s.addItem(t, catalog.NewItem{SKU: fmt.Sprintf("SKU-%02d", 21-i), Name: fmt.Sprintf("Item %02d", 21-i)})
	}

	rec := s.do(t, http.MethodGet, "/items", nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /items = %d", rec.Code)
	}
	for _, want := range []string{"Showing 1–20 of 22", `href="/items/new"`, `name="q"`, "Item 19"} {
		if !strings.Contains(body, want) {
			t.Errorf("first page is missing %q", want)
		}
	}
	if first, second := strings.Index(body, "Item 00"), strings.Index(body, "Item 01"); first < 0 || second < first {
		t.Error("the rows are not in name order")
	}
	if strings.Contains(body, "Item 20") {
		t.Error("the first page shows a row of the second")
	}

	t.Run("second page", func(t *testing.T) {
		body := s.do(t, http.MethodGet, "/items?items.page=2", nil, root).Body.String()
		if !strings.Contains(body, "Showing 21–22 of 22") || !strings.Contains(body, "Item 21") || strings.Contains(body, "Item 05") {
			t.Error("the second page shows the wrong rows")
		}
	})
	t.Run("htmx gets only the results", func(t *testing.T) {
		rec := s.getItemsHTMX(t, "/items?q=item+2&items.page=1", root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, `id="table-items"`) || strings.Contains(body, `name="q"`) {
			t.Fatalf("got %d %q, want the results alone, without the search box", rec.Code, body)
		}
		if !strings.Contains(body, "Item 20") || strings.Contains(body, "Item 19") {
			t.Error("the fragment is not the search's results")
		}
		if !strings.Contains(body, `<div id="items-toasts" hx-swap-oob="true">`) {
			t.Error("the fragment does not replace the toasts")
		}
		if vary := rec.Header().Values("Vary"); !strings.Contains(strings.Join(vary, ","), "HX-Request") {
			t.Errorf("Vary = %v, want HX-Request", vary)
		}
	})
}

func TestTheItemsListSearchesAndFilters(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "PCT", Name: "50% off sign", Category: "Signs"})
	s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "500 bulbs", Category: "Lamps"})
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Category: "Lamps"})

	tests := []struct {
		name  string
		query url.Values
		shown []string
		gone  []string
	}{
		{name: "percent matches itself", query: url.Values{"q": {"50%"}}, shown: []string{"50% off sign"}, gone: []string{"500 bulbs", "Desk lamp"}},
		{name: "search ignores case", query: url.Values{"q": {"desk"}}, shown: []string{"Desk lamp"}, gone: []string{"500 bulbs"}},
		{name: "category", query: url.Values{"category": {"Lamps"}}, shown: []string{"500 bulbs", "Desk lamp"}, gone: []string{"50% off sign"}},
		{name: "nothing matches", query: url.Values{"q": {"chair"}}, shown: []string{"No items match this filter."}, gone: []string{"Desk lamp"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, "/items?"+tt.query.Encode(), nil, root).Body.String()
			for _, want := range tt.shown {
				if !strings.Contains(body, want) {
					t.Errorf("the list is missing %q", want)
				}
			}
			for _, unwanted := range tt.gone {
				if strings.Contains(body, unwanted) {
					t.Errorf("the list shows %q", unwanted)
				}
			}
		})
	}
	t.Run("the filter offers the categories", func(t *testing.T) {
		body := s.do(t, http.MethodGet, "/items?category=Lamps", nil, root).Body.String()
		if !strings.Contains(body, `<option value="Lamps" selected>Lamps</option>`) || !strings.Contains(body, `<option value="Signs">Signs</option>`) {
			t.Error("the category select does not offer the categories with the chosen one selected")
		}
	})
}

func TestArchivedItemsAreListedOnlyWhenAskedFor(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp"})
	s.addItem(t, catalog.NewItem{SKU: "NEW", Name: "New lamp"})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}

	if body := s.do(t, http.MethodGet, "/items", nil, root).Body.String(); strings.Contains(body, "Old lamp") || !strings.Contains(body, "New lamp") {
		t.Error("the list shows an archived item, or hides an active one")
	}
	body := s.do(t, http.MethodGet, "/items?archived=include", nil, root).Body.String()
	if !strings.Contains(body, "Old lamp") || !strings.Contains(body, `<td class="max-w-xs truncate text-base-content/70" title="Old lamp">Old lamp</td>`) || !strings.Contains(body, `data-tip="Archived"`) {
		t.Error("asking for archived items does not list them, marked")
	}
	if !strings.Contains(body, `name="archived" value="include" checked`) {
		t.Error("the toggle does not show that archived items are included")
	}
}

// The category filter offers archived items' categories only while they
// are listed, and the results htmx fetches when the toggle changes bring the
// matching choices out of band.
func TestTheFilterOffersArchivedCategoriesWhenTheyAreListed(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Category: "Retired"})
	s.addItem(t, catalog.NewItem{SKU: "NEW", Name: "New lamp", Category: "Lamps"})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	const retired = `<option value="Retired">Retired</option>`
	const lamps = `<option value="Lamps">Lamps</option>`
	const oob = `<select id="items-category" hx-swap-oob="innerHTML">`

	tests := []struct {
		name        string
		body        string
		wantRetired bool
		wantOOB     bool
	}{
		{"page, active only", s.do(t, http.MethodGet, "/items", nil, root).Body.String(), false, false},
		{"page, archived included", s.do(t, http.MethodGet, "/items?archived=include", nil, root).Body.String(), true, false},
		{"fragment, active only", s.getItemsHTMX(t, "/items", root).Body.String(), false, true},
		{"fragment, archived included", s.getItemsHTMX(t, "/items?archived=include", root).Body.String(), true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(tt.body, lamps) {
				t.Error("the filter does not offer an active item's category")
			}
			if got := strings.Contains(tt.body, retired); got != tt.wantRetired {
				t.Errorf("the filter offers an archived item's category = %v, want %v", got, tt.wantRetired)
			}
			if got := strings.Contains(tt.body, oob); got != tt.wantOOB {
				t.Errorf("the choices are sent out of band = %v, want %v", got, tt.wantOOB)
			}
		})
	}
}

// The choices a fragment refills the filter with keep the category the list
// was filtered by selected, "All categories" included, even a category no
// longer offered, which then matches no listed item.
func TestTheRefilledCategoryChoicesKeepThePick(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Category: "Lighting"})
	s.addItem(t, catalog.NewItem{SKU: "NEW", Name: "Tin of paint", Category: "Paint"})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	selected := regexp.MustCompile(`<option value="([^"]*)" selected>`)

	tests := []struct {
		name     string
		target   string
		wantPick string
		shown    string
	}{
		{"archived included, all categories", "/items?archived=include", "", "Old lamp"},
		{"archived included, an archived item's category", "/items?archived=include&category=Lighting", "Lighting", "Old lamp"},
		{"archived hidden, an archived item's category", "/items?category=Lighting", "Lighting", "No items match this filter."},
		{"archived hidden, all categories", "/items", "", "Tin of paint"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.getItemsHTMX(t, tt.target, root)
			body := rec.Body.String()
			_, choices, ok := strings.Cut(body, `<select id="items-category" hx-swap-oob="innerHTML">`)
			if !ok {
				t.Fatal("the fragment does not refill the category choices")
			}
			choices, _, _ = strings.Cut(choices, "</select>")
			picks := selected.FindAllStringSubmatch(choices, -1)
			if len(picks) != 1 || picks[0][1] != tt.wantPick {
				t.Errorf("selected options %q, want only %q", picks, tt.wantPick)
			}
			if !strings.Contains(body, tt.shown) {
				t.Errorf("the list does not show %q", tt.shown)
			}
			if got := rec.Header().Get("HX-Push-Url"); got != "" {
				t.Errorf("HX-Push-Url = %q, want none", got)
			}
		})
	}
}

// The badges row follows a live search: the results htmx fetches put it in
// its place out of band while the list is filtered, and empty it when not.
func TestTheFragmentUpdatesTheItemsBadges(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Category: "Lamps"})
	const open = `<div id="items-badges" hx-swap-oob="innerHTML">`

	tests := []struct {
		name   string
		target string
		want   string
	}{
		{"a category", "/items?category=Lamps", open + "\n  <div class="},
		{"a search", "/items?q=lamp", open + "\n  <div class="},
		{"archived included", "/items?archived=include", open + "\n  <div class="},
		{"no filter", "/items", open + `</div>`},
		{"an empty filter", "/items?q=&category=", open + `</div>`},
		{"a blank filter", "/items?q=%20&category=%20", open + `</div>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.getItemsHTMX(t, tt.target, root).Body.String()
			if !strings.Contains(body, tt.want) {
				t.Errorf("the fragment does not carry %q: %s", tt.want, body)
			}
			if strings.HasSuffix(tt.want, "</div>") == strings.Contains(body, "Showing:") {
				t.Errorf("the fragment's \"Showing:\" does not match the filter: %s", body)
			}
		})
	}
}

// Each badge links to the list without its own filter, keeping the others.
func TestTheItemsBadgesEachDropOnlyTheirFilter(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Category: "Lamps"})

	body := s.do(t, http.MethodGet, "/items?q=lamp&category=Lamps&archived=include", nil, root).Body.String()
	for _, want := range []string{
		"Showing:",
		`<a href="/items?archived=include&amp;category=Lamps" data-filter-control="items-q" class="badge badge-soft badge-neutral h-auto py-1 gap-1.5 hover:bg-base-300" aria-label="Remove filter: Search lamp">`,
		`<a href="/items?archived=include&amp;q=lamp" data-filter-control="items-category-box" class="badge badge-soft badge-neutral h-auto py-1 gap-1.5 hover:bg-base-300" aria-label="Remove filter: Category Lamps">`,
		`<a href="/items?category=Lamps&amp;q=lamp" data-filter-control="items-archived" class="badge badge-soft badge-neutral h-auto py-1 gap-1.5 hover:bg-base-300" aria-label="Remove filter: Archived Included">`,
		`<a href="/items" class="btn btn-ghost btn-sm max-md:btn-md">Clear all</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if got := strings.Count(body, `aria-label="Remove filter:`); got != 3 {
		t.Errorf("%d badges, want 3", got)
	}
	// Alone, a badge links to the plain list.
	body = s.do(t, http.MethodGet, "/items?q=lamp", nil, root).Body.String()
	if !strings.Contains(body, `<a href="/items" data-filter-control="items-q" class="badge badge-soft`) || strings.Count(body, `aria-label="Remove filter:`) != 1 {
		t.Errorf("a lone badge does not link to the plain list: %s", body)
	}
}

// Removing a badge by keyboard puts the focus back on its filter's control,
// which the badge names.
func TestEveryFilterBadgeNamesAControlOnItsList(t *testing.T) {
	t.Parallel()
	s := newSite(t).withStocktakes().withWastes()
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "b", Name: "Bulb"})
	const documents = "?q=a&item=b&made_by=1&from=2026-03-01&to=2026-03-09&voided=include"
	links := regexp.MustCompile(`<a href="[^"#]*" data-filter-control="([^"]*)" class="badge badge-soft[^"]*" aria-label="Remove filter:`)
	for path, badges := range map[string]int{
		"/items?q=a&category=b&archived=include&low_stock=true": 4,
		"/purchases" + documents:                                6,
		"/sales" + documents:                                    6,
		"/waste" + documents:                                    6,
		"/stocktakes" + documents:                               6,
		"/audit?user=1&resource=items":                          2,
		"/audit/1/effects?resource=users":                       1,
	} {
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		found := links.FindAllStringSubmatch(body, -1)
		if len(found) != badges {
			t.Errorf("%s: %d badges, want %d", path, len(found), badges)
		}
		for _, link := range found {
			if control := link[1]; control == "" || !strings.Contains(body, `id="`+control+`"`) {
				t.Errorf("%s: a badge names %q, which is no control on the page", path, control)
			}
		}
	}
}

// An unfiltered list shows no badges row, and the empty holder, which is
// display: contents, leaves no gap or border.
func TestAnUnfilteredItemsListHasNoBadgesRow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, "/items", nil, root).Body.String()
	if !strings.Contains(body, `<div id="items-badges" class="contents"></div>`) || strings.Contains(body, "Showing:") {
		t.Errorf("an unfiltered list has a badges row: %s", body)
	}
}

// The filter bar is the audit's: the same bar, and a label chip on the search.
func TestTheItemsFilterIsTheAuditsBar(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, "/items", nil, root).Body.String()
	for _, want := range []string{
		`role="search" class="flex flex-wrap items-center gap-2 px-4 py-3 border-y border-base-300 bg-base-200/40"`,
		`<label class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-72"><span class="label">Search</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if strings.Contains(body, "items-clear") {
		t.Error("the page still has the old Clear")
	}
}

func TestATooLongSearchIsDroppedWithAToast(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	target := "/items?" + url.Values{"q": {strings.Repeat("a", 201)}}.Encode()

	for _, tt := range []struct {
		name string
		rec  *httptest.ResponseRecorder
	}{
		{name: "page", rec: s.do(t, http.MethodGet, target, nil, root)},
		{name: "htmx", rec: s.getItemsHTMX(t, target, root)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := tt.rec.Body.String()
			_, toasts, ok := strings.Cut(body, toastStack)
			if tt.rec.Code != http.StatusOK || !ok || !strings.Contains(toasts, itemsSearchTooLong) {
				t.Errorf("want a toast saying %q, got %d: %s", itemsSearchTooLong, tt.rec.Code, body)
			}
			if !strings.Contains(body, "Desk lamp") {
				t.Error("the list is not shown unsearched")
			}
		})
	}
	if body := s.do(t, http.MethodGet, "/items?q="+strings.Repeat("a", 200), nil, root).Body.String(); strings.Contains(body, toastStack) {
		t.Error("a search of 200 characters is refused")
	}
}

func TestTheItemPageShowsEveryField(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{
		SKU: "LMP-1", Name: "Desk lamp", Description: "Warm light.\nFits any desk.", Unit: "piece", Category: "Lamps",
		Tags: []string{"office", "light"}, SellingPrice: new("1234.5"),
	})

	rec := s.do(t, http.MethodGet, itemPath(item.ID), nil, clerk)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", itemPath(item.ID), rec.Code)
	}
	for _, want := range []string{
		"<title>Desk lamp · Invend</title>", "LMP-1", "Warm light.\nFits any desk.", "whitespace-pre-line", "piece", "Lamps",
		`badge-neutral h-auto max-w-full py-1 whitespace-normal break-words text-left">light</span>`,
		`badge-neutral h-auto max-w-full py-1 whitespace-normal break-words text-left">office</span>`,
		"<bdi>$</bdi>&nbsp;1,234.50", "Listed price (USD)", "Currently listed price", `href="/items/` + fmt.Sprint(item.ID) + `/edit"`, `<time datetime="`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page is missing %q", want)
		}
	}
	if strings.Contains(body, `href="/currency"`) {
		t.Error("a user who is not root is led to the currency page")
	}
	if list := s.do(t, http.MethodGet, "/items", nil, clerk).Body.String(); !strings.Contains(list, "<bdi>$</bdi>&nbsp;1,234.50") {
		t.Error("the list does not show the price as the item page does")
	}
}

func TestItemPagesThatDoNotExistAreNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for _, target := range []string{"/items/999", "/items/0", "/items/-1", "/items/abc", "/items/0" + fmt.Sprint(item.ID), "/items/+" + fmt.Sprint(item.ID)} {
		t.Run(target, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, http.MethodGet, target, nil, root), root)
		})
	}
	t.Run("archive", func(t *testing.T) {
		wantNotFound(t, s.do(t, http.MethodPost, "/items/999/archive", url.Values{}, root))
	})
}

func TestArchivingAndUnarchivingAnItem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	page := itemPath(item.ID)

	wantRedirect(t, s.do(t, http.MethodPost, page+"/archive", url.Values{}, clerk), page)
	body := s.do(t, http.MethodGet, page, nil, clerk).Body.String()
	if !strings.Contains(body, `action="`+page+`/unarchive"`) || strings.Contains(body, page+"/edit") || strings.Contains(body, page+`/archive"`) {
		t.Error("an archived item's page does not offer only Unarchive")
	}
	s.wantItemRefused(t, s.do(t, http.MethodPost, page+"/archive", url.Values{}, clerk), clerk, item.ID, itemAlreadyArchived)

	wantRedirect(t, s.do(t, http.MethodPost, page+"/unarchive", url.Values{}, clerk), page)
	body = s.wantItemRefused(t, s.do(t, http.MethodPost, page+"/unarchive", url.Values{}, clerk), clerk, item.ID, itemAlreadyActive)
	if !strings.Contains(body, `action="`+page+`/archive"`) {
		t.Error("an active item's page does not offer Archive")
	}
}

func TestItemChangesAreConfirmedInADialog(t *testing.T) {
	t.Parallel()
	active := renderPage(t, itemPage{viewer: viewer{Username: "clerk"}, Item: catalog.Item{
		ID: 7, SKU: "LMP", Name: "Desk lamp", Tags: []string{}, Version: 1, CreatedAt: signedIn, UpdatedAt: signedIn,
	}}).Body.String()
	wantConfirmDialog(t, active, confirmDialog{
		id: "confirm-archive", trigger: "Archive item", title: "Archive item",
		says: "Desk lamp is hidden from the items list", action: "/items/7/archive", confirm: "btn-error",
	})
	archived := renderPage(t, itemPage{viewer: viewer{Username: "clerk"}, Item: catalog.Item{
		ID: 7, SKU: "LMP", Name: "Desk lamp", Tags: []string{}, Version: 2, ArchivedAt: signedIn, CreatedAt: signedIn, UpdatedAt: signedIn,
	}}).Body.String()
	wantConfirmDialog(t, archived, confirmDialog{
		id: "confirm-unarchive", trigger: "Unarchive item", title: "Unarchive item",
		says: "Desk lamp is listed again", action: "/items/7/unarchive", confirm: "btn-primary",
	})
}

func TestRootIsLedToSetTheCurrencyFromTheItemsPages(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	root := s.signIn(t, rootName, key)
	clerk := s.signInClerk(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	const banner = `<a href="/currency" class="link font-semibold">Set the currency</a>`

	for _, target := range []string{"/items", itemPath(item.ID)} {
		t.Run(target, func(t *testing.T) {
			if body := s.do(t, http.MethodGet, target, nil, root).Body.String(); !strings.Contains(body, banner) {
				t.Error("root sees no banner leading to the currency page")
			}
			if body := s.do(t, http.MethodGet, target, nil, clerk).Body.String(); strings.Contains(body, banner) || strings.Contains(body, "No currency is set") {
				t.Error("a user who is not root sees the currency banner")
			}
		})
	}
	t.Run("once a currency is set", func(t *testing.T) {
		if _, err := s.currency.SetCode(t.Context(), s.actor(t), "USD", 0); err != nil {
			t.Fatal(err)
		}
		if body := s.do(t, http.MethodGet, "/items", nil, root).Body.String(); strings.Contains(body, banner) {
			t.Error("the banner stays once a currency is set")
		}
	})
}

func TestItemPageLinksItsHistory(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	active := s.addItem(t, catalog.NewItem{SKU: "HIST-1", Name: "Desk lamp"})
	archived := s.addItem(t, catalog.NewItem{SKU: "HIST-2", Name: "Old lamp"})
	if _, err := s.items.Archive(t.Context(), s.actor(t), archived.ID); err != nil {
		t.Fatal(err)
	}
	for _, item := range []catalog.Item{active, archived} {
		body := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d", item.ID), nil, root).Body.String()
		link := fmt.Sprintf(`<a href="/items/%d/history" class="btn btn-circle`, item.ID)
		if !strings.Contains(body, link) || !strings.Contains(body, `data-tip="History" aria-label="History"`) {
			t.Errorf("item %s's page has no History button", item.SKU)
		}
	}
}

// A name too long for its cell is cut short with an ellipsis, so the cell
// carries the whole name as its title, escaped.
func TestTheItemsListGivesALongNameItsFullTextAsATitle(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	name := `Unbroken <b>"long"</b> & ` + strings.Repeat("name", 40)
	s.addItem(t, catalog.NewItem{SKU: "LN-12", Name: name})

	body := s.do(t, http.MethodGet, "/items", nil, root).Body.String()
	escaped := `Unbroken &lt;b&gt;&#34;long&#34;&lt;/b&gt; &amp; ` + strings.Repeat("name", 40)
	if !strings.Contains(body, `title="`+escaped+`">`+escaped+`</td>`) {
		t.Error("the long name is not the title of its cell, escaped")
	}
	if strings.Contains(body, "<b>") {
		t.Error("the name is not escaped")
	}
}

func TestABlankSearchOrCategoryShowsNoBadgeAndNoClearLink(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Category: "Lamps"})

	for _, target := range []string{"/items?q=%20", "/items?category=%20", "/items?q=%20&category=+%20"} {
		body := s.do(t, http.MethodGet, target, nil, root).Body.String()
		for _, bad := range []string{"Showing:", "Remove filter:", "Clear all"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s shows %q for a blank filter", target, bad)
			}
		}
		if !strings.Contains(body, "Desk lamp") {
			t.Errorf("%s does not list the item", target)
		}
	}
}
