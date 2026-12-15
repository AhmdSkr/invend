package web

import (
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// wantThreshold checks the stored threshold of item id: want, or none when
// want is nil.
func (s *testSite) wantThreshold(t *testing.T, id int64, want *int64) {
	t.Helper()
	got := s.storedItem(t, id).LowStockThreshold
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		t.Errorf("stored threshold %q, want %q, empty for none", thresholdText(got), thresholdText(want))
	}
}

func TestTheItemFormsSetAndClearTheLowStockThreshold(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)

	body := s.do(t, http.MethodGet, newItemPath, nil, root).Body.String()
	if !strings.Contains(body, ">Low-stock threshold</label>") || !strings.Contains(body, `name="low_stock_threshold" value=""`) {
		t.Error("the new form does not offer an empty threshold")
	}

	tests := []struct {
		sku, typed string
		want       *int64
	}{
		{"NONE", "", nil},
		{"ZERO", "0", new(int64(0))},
		{"FIVE", " 5 ", new(int64(5))},
		{"MOST", "1000000000", new(int64(1_000_000_000))},
	}
	for i, tt := range tests {
		id := int64(i + 1)
		rec := s.postNewItem(t, url.Values{"sku": {tt.sku}, "name": {tt.sku}, "low_stock_threshold": {tt.typed}}, nil, root)
		wantRedirect(t, rec, itemPath(id))
		s.wantThreshold(t, id, tt.want)
	}

	if body = s.do(t, http.MethodGet, itemEditPath(2), nil, root).Body.String(); !strings.Contains(body, `name="low_stock_threshold" value="0"`) {
		t.Error("the edit form does not fill in a threshold of 0")
	}
	edit := func(version int64, typed string) {
		t.Helper()
		form := url.Values{"sku": {"NONE"}, "name": {"NONE"}, "low_stock_threshold": {typed}}
		wantRedirect(t, s.editItem(t, 1, version, form, root), itemPath(1))
	}
	edit(1, "7")
	s.wantThreshold(t, 1, new(int64(7)))
	edit(2, "")
	s.wantThreshold(t, 1, nil)
}

func TestARefusedLowStockThresholdComesBackAsTyped(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", LowStockThreshold: new(int64(4))})
	const reason = `<p id="low_stock_threshold-error" class="text-xs text-error">a low-stock threshold is a whole number from 0 to 1000000000</p>`

	for _, typed := range []string{"abc", "1.5", "-1", "+5", "1000000001", "99999999999999999999", " 2 boxes "} {
		t.Run(typed, func(t *testing.T) {
			created := s.postNewItem(t, url.Values{"sku": {"NEW"}, "name": {"New"}, "low_stock_threshold": {typed}}, nil, root)
			edited := s.editItem(t, item.ID, item.Version, url.Values{"sku": {"LMP"}, "name": {"Desk lamp"}, "low_stock_threshold": {typed}}, root)
			// The page's template writes a plus in an attribute as a reference.
			escaped := strings.ReplaceAll(template.HTMLEscapeString(typed), "+", "&#43;")
			for form, rec := range map[string]struct {
				code int
				body string
			}{"new": {created.Code, created.Body.String()}, "edit": {edited.Code, edited.Body.String()}} {
				if rec.code != http.StatusUnprocessableEntity || !inErrorToast(rec.body, itemFormRefused) {
					t.Fatalf("%s: got %d, want 422 with a toast", form, rec.code)
				}
				for _, want := range []string{
					`name="low_stock_threshold" value="` + escaped + `" inputmode="numeric" autofocus`,
					`aria-describedby="low_stock_threshold-hint low_stock_threshold-error" aria-invalid="true"`, reason,
				} {
					if !strings.Contains(rec.body, want) {
						t.Errorf("%s: the form is missing %q", form, want)
					}
				}
			}
		})
	}
	if n := s.itemCount(t); n != 1 {
		t.Errorf("%d items stored, want the one there was", n)
	}
	s.wantThreshold(t, item.ID, new(int64(4)))
}

func TestTheItemPageShowsTheThresholdAndSaysWhenTheItemIsLowOrOut(t *testing.T) {
	t.Parallel()
	const (
		low = `>Low stock</span>`
		out = `>Out of stock</span>`
	)
	tests := []struct {
		name      string
		threshold *int64
		onHand    int64
		archived  bool
		shown     string
		says      string
	}{
		{"no threshold and no stock", nil, 0, false, "—", ""},
		{"above the threshold", new(int64(3)), 4, false, "3", ""},
		{"at the threshold", new(int64(3)), 3, false, "3", low},
		{"below the threshold", new(int64(3)), 1, false, "3", low},
		{"none left", new(int64(3)), 0, false, "3", out},
		{"a threshold of 0 and none left", new(int64(0)), 0, false, "0", out},
		{"a threshold of 0 and some left", new(int64(0)), 1, false, "0", ""},
		{"archived", new(int64(3)), 0, true, "3", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			_, root := s.setUp(t)
			item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", LowStockThreshold: tt.threshold})
			if tt.onHand > 0 {
				s.stock(t, item, tt.onHand)
			}
			if tt.archived {
				if _, err := s.items.Archive(t.Context(), s.actor(t), item.ID); err != nil {
					t.Fatal(err)
				}
			}
			body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
			want := `>Low-stock threshold</dt>` + "\n" + `            <dd class="tabular-nums">` + tt.shown + `</dd>`
			if !strings.Contains(body, want) {
				t.Errorf("the page does not show the threshold as %q", tt.shown)
			}
			for _, badge := range []string{low, out} {
				if got := strings.Contains(body, badge); got != (badge == tt.says) {
					t.Errorf("says %q: %v, want %v", badge, got, badge == tt.says)
				}
			}
		})
	}
}

func TestTheItemsListCanShowOnlyTheLowItems(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	add := func(sku, category string, threshold *int64, onHand int64) catalog.Item {
		t.Helper()
		item := s.addItem(t, catalog.NewItem{SKU: sku, Name: sku + " item", Category: category, LowStockThreshold: threshold})
		if onHand > 0 {
			s.stock(t, item, onHand)
		}
		return item
	}
	add("LOW", "Lamps", new(int64(3)), 3)
	add("OUT", "Signs", new(int64(3)), 0)
	add("PLENTY", "Lamps", new(int64(3)), 4)
	add("BARE", "Lamps", nil, 0)
	gone := add("GONE", "Lamps", new(int64(3)), 0)
	if _, err := s.items.Archive(t.Context(), s.actor(t), gone.ID); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		query string
		shown []string
	}{
		{"", []string{"BARE", "LOW", "OUT", "PLENTY"}},
		{"?low_stock=true", []string{"LOW", "OUT"}},
		{"?low_stock=true&category=Lamps", []string{"LOW"}},
		{"?low_stock=true&q=out", []string{"OUT"}},
		{"?low_stock=true&archived=include", []string{"LOW", "OUT"}},
	}
	for _, tt := range tests {
		for way, body := range map[string]string{
			"page":     s.do(t, http.MethodGet, "/items"+tt.query, nil, root).Body.String(),
			"fragment": s.getItemsHTMX(t, "/items"+tt.query, root).Body.String(),
		} {
			for _, sku := range []string{"BARE", "GONE", "LOW", "OUT", "PLENTY"} {
				want := slices.Contains(tt.shown, sku)
				if got := strings.Contains(body, `title="`+sku+` item"`); got != want {
					t.Errorf("%s %q lists %s: %v, want %v", way, tt.query, sku, got, want)
				}
			}
		}
	}
}

func TestTheItemsListSaysWhichItemsAreLowOrOut(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	const (
		low = `<span class="badge badge-warning badge-soft text-base-content badge-sm shrink-0">Low stock</span>`
		out = `<span class="badge badge-error badge-soft badge-sm shrink-0">Out of stock</span>`
	)
	tests := []struct {
		sku       string
		threshold *int64
		onHand    int64
		archived  bool
		says      string
	}{
		{"LOW", new(int64(3)), 3, false, low},
		{"OUT", new(int64(3)), 0, false, out},
		{"PLENTY", new(int64(3)), 4, false, ""},
		{"BARE", nil, 0, false, ""},
		{"GONE", new(int64(3)), 0, true, ""},
	}
	for _, tt := range tests {
		item := s.addItem(t, catalog.NewItem{SKU: tt.sku, Name: tt.sku + " item", LowStockThreshold: tt.threshold})
		if tt.onHand > 0 {
			s.stock(t, item, tt.onHand)
		}
		if tt.archived {
			if _, err := s.items.Archive(t.Context(), s.actor(t), item.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	for way, body := range map[string]string{
		"page":     s.do(t, http.MethodGet, "/items?archived=include", nil, root).Body.String(),
		"fragment": s.getItemsHTMX(t, "/items?archived=include", root).Body.String(),
	} {
		for _, tt := range tests {
			_, row, found := strings.Cut(body, `title="`+tt.sku+` item">`)
			if !found {
				t.Fatalf("%s: %s is not listed", way, tt.sku)
			}
			row, _, _ = strings.Cut(row, "</tr>")
			for _, badge := range []string{low, out} {
				if got := strings.Contains(row, badge); got != (badge == tt.says) {
					t.Errorf("%s: %s says %q: %v, want %v", way, tt.sku, badge, got, badge == tt.says)
				}
			}
		}
	}
}

func TestTheLowStockFilterHasAToggleAndABadge(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	const toggle = `<input type="checkbox" id="items-low-stock" name="low_stock" value="true"`
	const badge = `aria-label="Remove filter: Low stock"><span class="text-base-content/70">Low stock</span><svg`

	body := s.do(t, http.MethodGet, "/items", nil, root).Body.String()
	if !strings.Contains(body, toggle+` class="toggle toggle-sm">`) || !strings.Contains(body, "change from:#items-low-stock") || strings.Contains(body, badge) {
		t.Error("an unfiltered list has no unchecked toggle that htmx follows, or has a badge")
	}
	body = s.do(t, http.MethodGet, "/items?q=lamp&low_stock=true", nil, root).Body.String()
	for _, want := range []string{
		toggle + ` checked class="toggle toggle-sm">`,
		`<a href="/items?q=lamp" data-filter-control="items-low-stock" class="badge badge-soft badge-neutral h-auto py-1 gap-1.5 hover:bg-base-300" ` + badge,
		`<a href="/items?low_stock=true" data-filter-control="items-q" class="badge badge-soft`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if fragment := s.getItemsHTMX(t, "/items?low_stock=true", root).Body.String(); !strings.Contains(fragment, badge) {
		t.Error("the fragment does not carry the badge")
	}
}

func TestThePagerKeepsTheLowStockFilter(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for i := range tablePageSize + 1 {
		s.addItem(t, catalog.NewItem{SKU: "LOW-" + strconv.Itoa(i), Name: "Low", LowStockThreshold: new(int64(0))})
	}
	body := s.do(t, http.MethodGet, "/items?low_stock=true", nil, root).Body.String()
	if !strings.Contains(body, `href="/items?`+pageParam(itemsTable)+`=2&amp;low_stock=true"`) {
		t.Error("the pager's links drop the low-stock filter")
	}
}

func TestTheThresholdShowsInAnItemsHistoryAndVersions(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", LowStockThreshold: new(int64(0))})
	history := itemPath(item.ID) + "/history"
	body := s.do(t, http.MethodGet, history, nil, root).Body.String()
	if !strings.Contains(body, `>Low-stock threshold</dt><dd class="min-w-0"><span class="tabular-nums">0</span></dd>`) {
		t.Error("the history of an item never changed does not hold its threshold")
	}

	for i, typed := range []string{"8", ""} {
		form := url.Values{"sku": {"LMP"}, "name": {"Desk lamp"}, "low_stock_threshold": {typed}}
		wantRedirect(t, s.editItem(t, item.ID, int64(i+1), form, root), itemPath(item.ID))
	}
	body = s.do(t, http.MethodGet, history, nil, root).Body.String()
	if got := strings.Count(body, "changed low-stock threshold"); got < 2 {
		t.Errorf("%d versions say the threshold changed, want 2", got)
	}
	for _, tt := range []struct{ version, shown, was, now string }{
		{"2", "8", ">0</del>", ">8</ins>"},
		{"3", "—", ">8</del>", `<span class="text-base-content/60">(empty)</span></li>`},
	} {
		body = s.do(t, http.MethodGet, history+"/"+tt.version, nil, root).Body.String()
		for _, want := range []string{
			`>Low-stock threshold</dt>` + "\n" + `            <dd class="tabular-nums">` + tt.shown + `</dd>`,
			`<span class="font-medium">Low-stock threshold</span>`, tt.was, tt.now,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("version %s is missing %q", tt.version, want)
			}
		}
	}
}
