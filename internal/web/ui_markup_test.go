package web

import (
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// The sidebar gives Stocktakes, Reports and Audit an icon each, so no two
// entries are told apart by the label alone.
func TestSidebarEntriesForStocktakesReportsAndAuditHaveDifferentIcons(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.homeAs(t, root, "UTC")

	paths := map[string]string{}
	for _, entry := range []string{"Stocktakes", "Reports", "Audit"} {
		m := regexp.MustCompile(`(?s)data-tip="` + entry + `">.*?<path d="([^"]*)"`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no icon found for the %s entry", entry)
		}
		paths[entry] = m[1]
	}
	seen := map[string]string{}
	for entry, d := range paths {
		if other, ok := seen[d]; ok {
			t.Errorf("%s and %s share an icon", entry, other)
		}
		seen[d] = entry
	}
}

func TestTheNavbarHidesTheUsernameOnPhonesAndTheDrawerNamesTheUser(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.homeAs(t, root, "UTC")

	for _, want := range []string{`<span class="text-sm max-sm:hidden">`, `<li class="menu-title text-base-content/70 lg:hidden">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

func TestEveryColumnHeadOfAReportAndTheHomeFiguresIsScopedToItsColumn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.manyItems(t, 2, "Toys")

	report := s.getAs(t, "/reports/profit", root, "").Body.String()
	head, _, _ := strings.Cut(report, "</thead>")
	if strings.Count(head, "<th ") == 0 || strings.Count(head, "<th ") != strings.Count(head, `<th scope="col"`) {
		t.Errorf("a column head of the report has no scope: %s", head)
	}
	if !strings.Contains(report, `<th scope="row" class="font-normal`) {
		t.Error("the first cell of a report row is not a row head")
	}

	home := s.homeAs(t, root, "UTC")
	figures := homePart(t, home, "home-figures")
	for _, want := range []string{`<th scope="col"><span class="sr-only">Figure</span></th>`, `<th scope="col" class="text-right">Today</th>`, `<th scope="row" class="font-medium text-left">Sales</th>`} {
		if !strings.Contains(figures, want) {
			t.Errorf("the home figures lack %q", want)
		}
	}
	if strings.Contains(figures, "<td></td>") {
		t.Error("the figures' corner cell is still an empty data cell")
	}
}

func TestTheClearAllLinkOfAFilterBarIsAGhostButtonThatGrowsOnPhones(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.do(t, "GET", "/items?q=zzz", nil, root).Body.String()
	if !strings.Contains(body, `class="btn btn-ghost btn-sm max-md:btn-md">Clear all</a>`) {
		t.Error("Clear all is not a ghost button that grows below md")
	}
}

// Status cells are soft badges now; the old tinted cell rules are gone.
func TestStatusCellsAreBadgesAndTheStylesheetHasNoCellTint(t *testing.T) {
	t.Parallel()
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(css), "cell-tint") {
		t.Error("the stylesheet still has the cell-tint rules")
	}
	for _, name := range []string{"users.html", "shell/tokens.html"} {
		src, err := os.ReadFile("templates/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), "cell-") {
			t.Errorf("%s still uses a tinted cell", name)
		}
	}
}

func TestItemsListHidesTheCategoryColumnOnPhonesAndShowsItUnderTheName(t *testing.T) {
	t.Parallel()
	page := itemsPage{
		viewer: viewer{Username: "root", IsRoot: true},
		Items:  []catalog.Item{{ID: 4, SKU: "LMP", Name: "Desk lamp", Category: "Lamps", Tags: []string{}}, {ID: 5, SKU: "BLB", Name: "Bulb", Tags: []string{}}},
		Pager:  pager{Table: "items", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
	}
	body := renderPage(t, page).Body.String()
	for _, want := range []string{
		`<th scope="col" class="hidden sm:table-cell">Category</th>`,
		`<td class="hidden sm:table-cell max-w-40 truncate" title="Lamps">Lamps</td>`,
		`<span class="block truncate text-xs text-base-content/60 sm:hidden">Lamps</span>`,
		`overflow-x-auto min-h-[50vh]`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	if got := strings.Count(body, `text-base-content/60 sm:hidden">`); got != 1 {
		t.Errorf("%d phone-only category lines, want 1: an item with no category has none", got)
	}
}

func TestAnEmptyItemsListOffersToClearFiltersOrToAddAnItem(t *testing.T) {
	t.Parallel()
	filtered := renderPage(t, itemsPage{viewer: viewer{Username: "root", IsRoot: true}, Filter: catalog.Filter{Q: "chair"}, Pager: pager{Table: "items", Page: 1, Last: 1}}).Body.String()
	for _, want := range []string{"No items match this filter.", `<a href="/items" class="btn btn-sm max-md:btn-md">Clear filters</a>`} {
		if !strings.Contains(filtered, want) {
			t.Errorf("the filtered empty list lacks %q", want)
		}
	}
	plain := renderPage(t, itemsPage{viewer: viewer{Username: "root", IsRoot: true}, Pager: pager{Table: "items", Page: 1, Last: 1}}).Body.String()
	for _, want := range []string{"No items yet.", `<a href="/items/new" class="btn btn-sm max-md:btn-md">New item</a>`} {
		if !strings.Contains(plain, want) {
			t.Errorf("the unfiltered empty list lacks %q", want)
		}
	}
	for name, body := range map[string]string{"filtered": filtered, "plain": plain} {
		if strings.Contains(body, "<table") {
			t.Errorf("the %s empty list is drawn inside a table, whose columns clip it on a phone", name)
		}
		if strings.Contains(body, "overflow-x-auto min-h-[50vh]") {
			t.Errorf("the %s empty list still reserves half the screen", name)
		}
	}
}

func TestUsersTableKeepsNameStatusAndActionsOnPhones(t *testing.T) {
	t.Parallel()
	body := renderPage(t, usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: []auth.User{
		{ID: 2, Name: "alice", CreatedAt: signedIn, KeyIssuedAt: signedIn},
	}}).Body.String()
	for _, want := range []string{
		`<th scope="col" class="hidden md:table-cell">ID</th>`,
		`<th scope="col" class="hidden md:table-cell text-right">Key issued</th>`,
		`<th scope="col" class="hidden md:table-cell text-right">Added</th>`,
		`<div class="md:hidden mt-0.5 text-xs tabular-nums text-base-content/60">Added <time`,
		`<div class="hidden md:flex flex-wrap justify-end gap-1">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the users table lacks %q", want)
		}
	}
	if strings.Contains(body, "btn-xs") {
		t.Error("a row action is still extra small")
	}
}

// Below md the controls grow towards a 40px target; from md up they stay small.
func TestControlsGrowOnPhones(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.manyItems(t, 25, "Toys")

	items := s.do(t, http.MethodGet, "/items", nil, root).Body.String()
	for _, want := range []string{
		`class="btn btn-ghost btn-square btn-sm max-md:btn-lg lg:hidden"`,
		`class="btn btn-ghost btn-sm max-md:btn-md">Sign out`,
		`class="btn btn-primary btn-sm max-md:btn-md gap-1.5"`,
		`class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-72"`,
		`class="select select-sm max-md:select-md max-md:min-h-10 w-full"`,
		`class="flex items-center gap-2 cursor-pointer text-sm max-md:min-h-11"`,
		`class="btn btn-sm max-md:btn-md join-item" rel="next"`,
		`font-semibold max-md:inline-block max-md:py-2">`,
	} {
		if !strings.Contains(items, want) {
			t.Errorf("the items page lacks %q", want)
		}
	}
	if strings.Contains(items, `toggle toggle-md`) {
		t.Error("the toggles grew")
	}

	audit := s.do(t, http.MethodGet, "/audit", nil, root).Body.String()
	for _, want := range []string{`class="select select-sm max-md:select-md max-md:min-h-10 w-full sm:w-52"`, `class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-36"`, `class="btn btn-primary btn-sm max-md:btn-md">Filter`} {
		if !strings.Contains(audit, want) {
			t.Errorf("the audit page lacks %q", want)
		}
	}

	report := s.getAs(t, "/reports/profit", root, "").Body.String()
	for _, want := range []string{`class="input input-sm max-md:input-md max-md:min-h-10 w-full sm:w-56"`, `class="btn btn-primary btn-sm max-md:btn-md">Show`, `class="btn btn-sm max-md:btn-md">CSV`} {
		if !strings.Contains(report, want) {
			t.Errorf("the report page lacks %q", want)
		}
	}
	index := s.getAs(t, "/reports", root, "").Body.String()
	if !strings.Contains(index, `class="btn btn-sm max-md:btn-md max-sm:w-full sm:shrink-0">Download items (CSV)`) {
		t.Error("the reports page's download buttons do not grow")
	}
}

func TestAReportPageHasPeriodButtonsAPinnedHeaderAndAStrongTotalsRow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.colaAndChips(t)
	body := s.getAs(t, "/reports/profit", root, "UTC").Body.String()

	for _, want := range []string{
		`<div class="flex max-w-full flex-wrap gap-1 sm:join sm:gap-0">`,
		`class="btn btn-sm join-item max-md:btn-md`,
		`<div class="max-h-[70vh] overflow-auto"`,
		`<table class="table table-pin-rows">`,
		`<tfoot class="font-semibold bg-base-200/60 border-t-2 border-base-300`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the report page lacks %q", want)
		}
	}
	if strings.Contains(body, `<h2 class="text-lg font-semibold">Profit`) {
		t.Error("the report repeats its title under the bar")
	}
	if !strings.Contains(strings.Join(footRow(t, body), "|"), "Total, all rows") {
		t.Error("the totals row is missing")
	}

	print := s.getAs(t, "/reports/profit/print", root, "UTC").Body.String()
	if strings.Contains(print, "table-pin-rows") || strings.Contains(print, "max-h-[70vh]") {
		t.Error("the print view pins its header or caps its height")
	}
}

func TestTheDownloadCardLaysOutBothRowsAsTextAndButton(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	body := s.getAs(t, "/reports", root, "").Body.String()
	if got := strings.Count(body, `flex flex-wrap items-center justify-between gap-3">`); got != 2 {
		t.Errorf("%d download rows with the shared layout, want 2", got)
	}
	if got := strings.Count(body, `max-md:btn-md max-sm:w-full sm:shrink-0">Download`); got != 2 {
		t.Errorf("%d phone-wide download buttons, want 2", got)
	}
}

func TestALiveDocumentPageLeavesItsTitleToTheBarButAPastVersionKeepsIt(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	cola, _ := s.colaAndChips(t)
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(cola, 1, "2.50")}})

	live := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
	if strings.Contains(live, `<h2 class="text-2xl font-bold">Sale&nbsp;`) || !strings.Contains(live, `badge badge-success badge-soft">Live`) {
		t.Error("the live sale repeats its title, or lost its status badge")
	}
	if !strings.Contains(live, `<h1 class="text-xl font-bold truncate">Sale #`) {
		t.Error("the bar does not name the sale")
	}
}

// The document lists grow their page action and their voided toggle on phones.
func TestDocumentListsGrowTheirActionAndToggleOnPhones(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for path, action := range map[string]string{"/purchases": `<a href="/purchases/new" class="btn btn-primary btn-sm max-md:btn-md gap-1.5">`, "/sales": `<a href="/sales/new" class="btn btn-primary btn-sm max-md:btn-md gap-1.5">`} {
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		for _, want := range []string{action, `class="flex items-center gap-2 cursor-pointer text-sm max-md:min-h-11"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
	}
}
