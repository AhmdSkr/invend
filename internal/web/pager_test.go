package web

import (
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func TestRequestedPage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target string
		want   int
	}{
		{name: "missing", target: "/list", want: 1},
		{name: "empty", target: "/list?fruit.page=", want: 1},
		{name: "not a number", target: "/list?fruit.page=two", want: 1},
		{name: "zero", target: "/list?fruit.page=0", want: 1},
		{name: "negative", target: "/list?fruit.page=-3", want: 1},
		{name: "too large to read", target: "/list?fruit.page=99999999999999999999999", want: 1},
		{name: "a page", target: "/list?fruit.page=4", want: 4},
		{name: "another table's page", target: "/list?veg.page=4", want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if got := requestedPage(r, "fruit"); got != tt.want {
				t.Errorf("requestedPage(%q) = %d, want %d", tt.target, got, tt.want)
			}
		})
	}
}

func TestNewPager(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		target      string
		total       int
		wantPage    int
		wantLast    int
		wantFrom    int
		wantTo      int
		wantOffset  int
		wantPrev    bool
		wantNext    bool
		wantNumbers bool
	}{
		{name: "an empty table", target: "/list", total: 0, wantPage: 1, wantLast: 1},
		{name: "an empty table asked for a later page", target: "/list?fruit.page=3", total: 0, wantPage: 1, wantLast: 1},
		{name: "one row", target: "/list", total: 1, wantPage: 1, wantLast: 1, wantFrom: 1, wantTo: 1},
		{name: "exactly one page", target: "/list", total: 20, wantPage: 1, wantLast: 1, wantFrom: 1, wantTo: 20},
		{name: "first of two", target: "/list", total: 21, wantPage: 1, wantLast: 2, wantFrom: 1, wantTo: 20, wantNext: true, wantNumbers: true},
		{name: "second of two", target: "/list?fruit.page=2", total: 21, wantPage: 2, wantLast: 2, wantFrom: 21, wantTo: 21, wantOffset: 20, wantPrev: true, wantNumbers: true},
		{name: "a middle page", target: "/list?fruit.page=2", total: 45, wantPage: 2, wantLast: 3, wantFrom: 21, wantTo: 40, wantOffset: 20, wantPrev: true, wantNext: true, wantNumbers: true},
		{name: "beyond the last", target: "/list?fruit.page=99", total: 45, wantPage: 3, wantLast: 3, wantFrom: 41, wantTo: 45, wantOffset: 40, wantPrev: true, wantNumbers: true},
		{name: "below the first", target: "/list?fruit.page=-1", total: 45, wantPage: 1, wantLast: 3, wantFrom: 1, wantTo: 20, wantNext: true, wantNumbers: true},
		{name: "a negative total", target: "/list", total: -5, wantPage: 1, wantLast: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newPager(httptest.NewRequest(http.MethodGet, tt.target, nil), "fruit", tt.total)

			if p.Page != tt.wantPage || p.Last != tt.wantLast {
				t.Errorf("page %d of %d, want %d of %d", p.Page, p.Last, tt.wantPage, tt.wantLast)
			}
			if p.From != tt.wantFrom || p.To != tt.wantTo {
				t.Errorf("rows %d–%d, want %d–%d", p.From, p.To, tt.wantFrom, tt.wantTo)
			}
			if p.Offset() != tt.wantOffset || p.Limit() != tablePageSize {
				t.Errorf("offset %d limit %d, want %d and %d", p.Offset(), p.Limit(), tt.wantOffset, tablePageSize)
			}
			if (p.PrevURL != "") != tt.wantPrev || (p.NextURL != "") != tt.wantNext {
				t.Errorf("prev %q next %q, want prev %v next %v", p.PrevURL, p.NextURL, tt.wantPrev, tt.wantNext)
			}
			if (len(p.Pages) > 0) != tt.wantNumbers {
				t.Errorf("numbered pages %v, want some: %v", p.Pages, tt.wantNumbers)
			}
		})
	}
}

func TestPageWindow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		current int
		last    int
		want    []int // 0 is a gap
	}{
		{name: "one page", current: 1, last: 1, want: []int{1}},
		{name: "two pages", current: 1, last: 2, want: []int{1, 2}},
		{name: "few enough for no gap", current: 4, last: 7, want: []int{1, 2, 3, 4, 5, 6, 7}},
		{name: "at the start", current: 1, last: 10, want: []int{1, 2, 3, 0, 10}},
		{name: "near the start", current: 4, last: 10, want: []int{1, 2, 3, 4, 5, 6, 0, 10}},
		{name: "in the middle", current: 5, last: 10, want: []int{1, 0, 3, 4, 5, 6, 7, 0, 10}},
		{name: "at the end", current: 10, last: 10, want: []int{1, 0, 8, 9, 10}},
		{name: "one page skipped is still a gap", current: 5, last: 7, want: []int{1, 0, 3, 4, 5, 6, 7}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pageWindow(tt.current, tt.last); !slices.Equal(got, tt.want) {
				t.Errorf("pageWindow(%d, %d) = %v, want %v", tt.current, tt.last, got, tt.want)
			}
		})
	}
}

func TestPageURLKeepsOtherParameters(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		target string
		page   int
		want   string
	}{
		{name: "sets its own page", target: "/list?q=apple&veg.page=3", page: 2, want: "/list?fruit.page=2&q=apple&veg.page=3"},
		{name: "replaces its own page", target: "/list?fruit.page=5&veg.page=3", page: 4, want: "/list?fruit.page=4&veg.page=3"},
		{name: "drops page 1", target: "/list?fruit.page=5&veg.page=3", page: 1, want: "/list?veg.page=3"},
		{name: "drops page 1 to the bare path", target: "/list?fruit.page=5", page: 1, want: "/list"},
		{name: "keeps an encoded value", target: "/list?q=a%26b", page: 2, want: "/list?fruit.page=2&q=a%26b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if got := pageURL(r, "fruit", tt.page); got != tt.want {
				t.Errorf("pageURL(%q, %d) = %q, want %q", tt.target, tt.page, got, tt.want)
			}
		})
	}
}

// twoTablesPage is the test-only page in testdata: two paged tables, so the
// tests can show that each turns its own pages.
type twoTablesPage struct {
	viewer
	Fruit      []string
	Veg        []string
	FruitPager pager
	VegPager   pager
}

func (twoTablesPage) templateName() string { return "two-tables" }
func (twoTablesPage) Title() string        { return "Two tables" }
func (twoTablesPage) Section() string      { return "" }

// newTwoTablesPage builds the page r asks for, from tables of the given sizes.
func newTwoTablesPage(r *http.Request, fruitRows, vegRows int) twoTablesPage {
	p := twoTablesPage{
		viewer:     viewer{Username: "root"},
		FruitPager: newPager(r, "fruit", fruitRows),
		VegPager:   newPager(r, "veg", vegRows),
	}
	p.Fruit = rowsOf("fruit", p.FruitPager)
	p.Veg = rowsOf("veg", p.VegPager)
	return p
}

// rowsOf is what a query for pg's page would return: "<table> <n>" per row.
func rowsOf(table string, pg pager) []string {
	rows := []string{}
	for n := pg.From; n > 0 && n <= pg.To; n++ {
		rows = append(rows, table+" "+strconv.Itoa(n))
	}
	return rows
}

// twoTablesRenderer parses the test page with the real shell templates, the
// way the site parses its own pages.
func twoTablesRenderer(t *testing.T) *renderer {
	t.Helper()
	fsys := fstest.MapFS{}
	shells, err := fs.Glob(embeddedTemplates, "templates/shell/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range shells {
		b, err := fs.ReadFile(embeddedTemplates, name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: b}
	}
	page, err := os.ReadFile("testdata/two-tables.html")
	if err != nil {
		t.Fatal(err)
	}
	fsys["templates/two-tables.html"] = &fstest.MapFile{Data: page}
	r, err := newRenderer(fsys, siteStatic)
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	return r
}

// renderTwoTables answers target as a page with both tables would, with htmx
// headers when hxTarget is not empty.
func renderTwoTables(t *testing.T, target, hxTarget string, fruitRows, vegRows int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if hxTarget != "" {
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Target", hxTarget)
	}
	rec := httptest.NewRecorder()
	p := newTwoTablesPage(req, fruitRows, vegRows)
	if err := twoTablesRenderer(t).renderTables(rec, req, http.StatusOK, p, "fruit", "veg"); err != nil {
		t.Fatalf("renderTables: %v", err)
	}
	return rec
}

func TestRenderTablesChoosesFragmentOrPage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		hxRequest string
		hxTarget  string
		wantFull  bool
		wantTable string
	}{
		{name: "an ordinary request", wantFull: true},
		{name: "htmx for the fruit table", hxRequest: "true", hxTarget: "table-fruit", wantTable: "fruit"},
		{name: "htmx for the veg table", hxRequest: "true", hxTarget: "table-veg", wantTable: "veg"},
		{name: "htmx for another element", hxRequest: "true", hxTarget: "main", wantFull: true},
		{name: "htmx with no target", hxRequest: "true", wantFull: true},
		{name: "a target without htmx", hxTarget: "table-fruit", wantFull: true},
		{name: "htmx header not true", hxRequest: "1", hxTarget: "table-fruit", wantFull: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/list", nil)
			if tt.hxRequest != "" {
				req.Header.Set("HX-Request", tt.hxRequest)
			}
			if tt.hxTarget != "" {
				req.Header.Set("HX-Target", tt.hxTarget)
			}
			rec := httptest.NewRecorder()
			p := newTwoTablesPage(req, 30, 30)
			if err := twoTablesRenderer(t).renderTables(rec, req, http.StatusOK, p, "fruit", "veg"); err != nil {
				t.Fatalf("renderTables: %v", err)
			}
			body := rec.Body.String()

			if got := rec.Header().Values("Vary"); !slices.Contains(got, "HX-Request") || !slices.Contains(got, "HX-Target") {
				t.Errorf("Vary = %q, want HX-Request and HX-Target", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			isFull := strings.Contains(body, "<html")
			if isFull != tt.wantFull {
				t.Fatalf("full page = %v, want %v", isFull, tt.wantFull)
			}
			if tt.wantFull {
				for _, id := range []string{`id="table-fruit"`, `id="table-veg"`} {
					if !strings.Contains(body, id) {
						t.Errorf("page is missing %s", id)
					}
				}
				return
			}
			// The fragment is the container's contents: its rows and its
			// pager, and nothing of the other table or the container itself.
			other := "veg"
			if tt.wantTable == "veg" {
				other = "fruit"
			}
			if !strings.HasPrefix(body, "<table") {
				t.Errorf("fragment starts %.40q, want the table", body)
			}
			if !strings.Contains(body, tt.wantTable+" 1<") || strings.Contains(body, other+" 1<") {
				t.Errorf("fragment holds the wrong rows: %s", body)
			}
			if strings.Contains(body, `id="table-fruit"`) || strings.Contains(body, `id="table-veg"`) {
				t.Error("fragment repeats its container")
			}
			if !strings.Contains(body, `hx-target="#table-`+tt.wantTable+`"`) {
				t.Error("fragment's pager does not target its own table")
			}
		})
	}
}

var (
	pagerNav      = regexp.MustCompile(`(?s)<nav [^>]*aria-label="Pagination".*?</nav>`)
	disabledBtn   = regexp.MustCompile(`<button type="button"(?: id="[^"]*")? class="btn btn-sm max-md:btn-md join-item" disabled>`)
	numberedLink  = regexp.MustCompile(`<a href="[^"]*"(?: id="[^"]*")? class="btn btn-sm max-md:btn-md join-item[^"]*"(?: aria-current="page")?>(\d+)</a>`)
	currentNumber = regexp.MustCompile(`aria-current="page">(\d+)</a>`)
)

// fruitPager renders target and returns the fruit table's pager, or "".
func fruitPager(t *testing.T, target string, fruitRows int) string {
	t.Helper()
	body := renderTwoTables(t, target, "table-fruit", fruitRows, 0).Body.String()
	return pagerNav.FindString(body)
}

func TestPagerOnAnEmptyTable(t *testing.T) {
	t.Parallel()
	body := renderTwoTables(t, "/list", "", 0, 0).Body.String()
	if strings.Contains(body, `aria-label="Pagination"`) {
		t.Error("an empty table has a pager")
	}
}

func TestPagerOnOnePage(t *testing.T) {
	t.Parallel()
	nav := fruitPager(t, "/list", 5)
	if nav == "" {
		t.Fatal("a table with rows has no pager")
	}
	if n := len(disabledBtn.FindAllString(nav, -1)); n != 2 {
		t.Errorf("%d disabled buttons, want 2: previous and next", n)
	}
	if strings.Contains(nav, "<a ") {
		t.Errorf("a one-page pager has links: %s", nav)
	}
	if numberedLink.MatchString(nav) {
		t.Errorf("a one-page pager has numbers: %s", nav)
	}
	if !strings.Contains(nav, "Showing 1–5 of 5") {
		t.Errorf("pager does not say what it shows: %s", nav)
	}
}

func TestPagerOnManyPages(t *testing.T) {
	t.Parallel()
	// 200 rows is 10 pages; page 5 shows 1 … 3 4 5 6 7 … 10.
	nav := fruitPager(t, "/list?fruit.page=5&veg.page=2&q=x", 200)
	if nav == "" {
		t.Fatal("no pager")
	}
	for _, want := range []string{
		`hx-boost="true"`,
		`hx-target="#table-fruit"`,
		`hx-swap="innerHTML show:top"`,
		`hx-push-url="true"`,
		`href="` + html.EscapeString("/list?fruit.page=4&q=x&veg.page=2") + `" id="table-fruit-prev" class="btn btn-sm max-md:btn-md join-item" rel="prev"`,
		`href="` + html.EscapeString("/list?fruit.page=6&q=x&veg.page=2") + `" id="table-fruit-next" class="btn btn-sm max-md:btn-md join-item" rel="next"`,
		`href="` + html.EscapeString("/list?q=x&veg.page=2") + `" id="table-fruit-page-1" class="btn btn-sm max-md:btn-md join-item">1</a>`,
		`id="table-fruit-page-5" class="btn btn-sm max-md:btn-md join-item btn-primary" aria-current="page">5</a>`,
		"Showing 81–100 of 200",
	} {
		if !strings.Contains(nav, want) {
			t.Errorf("pager is missing %s", want)
		}
	}
	var numbers []string
	for _, m := range numberedLink.FindAllStringSubmatch(nav, -1) {
		numbers = append(numbers, m[1])
	}
	if want := []string{"1", "3", "4", "5", "6", "7", "10"}; !slices.Equal(numbers, want) {
		t.Errorf("numbered pages %v, want %v", numbers, want)
	}
	if n := len(disabledBtn.FindAllString(nav, -1)); n != 2 {
		t.Errorf("%d disabled buttons, want 2 gaps", n)
	}
}

func TestPagerAtTheEnds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		target      string
		wantCurrent string
		wantRel     string
		missingRel  string
	}{
		{name: "the first page", target: "/list", wantCurrent: "1", wantRel: `rel="next"`, missingRel: `rel="prev"`},
		{name: "past the last page", target: "/list?fruit.page=9", wantCurrent: "3", wantRel: `rel="prev"`, missingRel: `rel="next"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nav := fruitPager(t, tt.target, 45)
			if m := currentNumber.FindStringSubmatch(nav); m == nil || m[1] != tt.wantCurrent {
				t.Errorf("current page %v, want %s", m, tt.wantCurrent)
			}
			if !strings.Contains(nav, tt.wantRel) || strings.Contains(nav, tt.missingRel) {
				t.Errorf("want %s and no %s link: %s", tt.wantRel, tt.missingRel, nav)
			}
			if n := len(disabledBtn.FindAllString(nav, -1)); n != 1 {
				t.Errorf("%d disabled buttons, want 1", n)
			}
		})
	}
}

// Each table's links turn only that table: the veg pager on a page showing
// fruit page 2 keeps fruit on page 2.
func TestEachTableTurnsItsOwnPages(t *testing.T) {
	t.Parallel()
	body := renderTwoTables(t, "/list?fruit.page=2", "", 45, 45).Body.String()
	navs := pagerNav.FindAllString(body, -1)
	if len(navs) != 2 {
		t.Fatalf("%d pagers, want 2", len(navs))
	}
	fruit, veg := navs[0], navs[1]
	if !strings.Contains(fruit, `aria-current="page">2<`) || !strings.Contains(veg, `aria-current="page">1<`) {
		t.Error("the tables are not on their own pages")
	}
	if !strings.Contains(veg, `href="`+html.EscapeString("/list?fruit.page=2&veg.page=2")+`"`) {
		t.Errorf("veg's next page loses fruit's: %s", veg)
	}
	if !strings.Contains(body, "fruit 21<") || !strings.Contains(body, "veg 1<") {
		t.Error("the tables show the wrong rows")
	}
}

// pagerIDs lists the ids in a pager, in order.
var pagerID = regexp.MustCompile(` id="([^"]+)"`)

func pagerIDs(nav string) []string {
	var ids []string
	for _, m := range pagerID.FindAllStringSubmatch(nav, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// Every control but a gap has an id of its own table's that a page turn
// keeps, so htmx can put focus back on the control that was pressed.
func TestPagerControlsKeepTheirIDs(t *testing.T) {
	t.Parallel()
	five := pagerIDs(fruitPager(t, "/list?fruit.page=5", 200))
	want := []string{
		"table-fruit-prev", "table-fruit-page-1", "table-fruit-page-3", "table-fruit-page-4", "table-fruit-page-5",
		"table-fruit-page-6", "table-fruit-page-7", "table-fruit-page-10", "table-fruit-next",
	}
	if !slices.Equal(five, want) {
		t.Errorf("ids on page 5 %v, want %v", five, want)
	}
	// The ends keep previous and next as disabled buttons with the same ids.
	first := pagerIDs(fruitPager(t, "/list", 5))
	if want := []string{"table-fruit-prev", "table-fruit-next"}; !slices.Equal(first, want) {
		t.Errorf("ids on a one-page table %v, want %v", first, want)
	}
	// Two tables on a page never share an id.
	body := renderTwoTables(t, "/list?fruit.page=2", "", 45, 45).Body.String()
	seen := map[string]bool{}
	for _, nav := range pagerNav.FindAllString(body, -1) {
		for _, id := range pagerIDs(nav) {
			if seen[id] {
				t.Errorf("id %q appears twice", id)
			}
			seen[id] = true
		}
	}
	if !seen["table-veg-next"] || !seen["table-fruit-page-2"] {
		t.Errorf("ids %v miss a table's controls", seen)
	}
}

func TestPagerButtonsWrapOnPhonesAndJoinFromSmUp(t *testing.T) {
	t.Parallel()
	nav := fruitPager(t, "/list?fruit.page=5", 200)
	if !strings.Contains(nav, `class="flex flex-wrap justify-center gap-1 sm:join sm:flex-nowrap sm:gap-0"`) {
		t.Errorf("the page buttons do not wrap on a phone: %s", nav)
	}
}
