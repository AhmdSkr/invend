package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// withStocktakes gives the site the stocktake store the routes read from, as
// the server's wiring does.
func (s *testSite) withStocktakes() *testSite {
	s.site.stocktakes = ledger.NewStocktakes(s.db)
	return s
}

// newStocktakeSite is a new site with the stocktake routes served.
func newStocktakeSite(t *testing.T) *testSite {
	t.Helper()
	return newSite(t).withStocktakes()
}

// count takes a stocktake straight through the ledger and returns it.
func (s *testSite) count(t *testing.T, note string, lines ...ledger.NewStocktakeLine) ledger.Stocktake {
	t.Helper()
	made, _, err := s.site.stocktakes.Create(t.Context(), s.actor(t), "", ledger.NewStocktake{Note: note, Lines: lines})
	if err != nil {
		t.Fatalf("create stocktake: %v", err)
	}
	return made
}

// stocktakeListed finds the IDs of the stocktakes a list shows, in order.
func stocktakeListed(body string) []string {
	var ids []string
	re := regexp.MustCompile(`<td class="whitespace-nowrap"><div class="flex items-center gap-2"><a href="/stocktakes/(\d+)" class="link`)
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// getStocktakeHTMX asks for the stocktake results as htmx searching or turning
// pages does.
func (s *testSite) getStocktakeHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-stocktakes")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func TestTheStocktakesEntryIsInTheSidebarForEveryone(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	entry := `<li><a href="/stocktakes" class="is-drawer-close:tooltip is-drawer-close:tooltip-right`
	tests := []struct {
		name, token, path string
		wantActive        bool
	}{
		{name: "root on the home page", token: root, path: "/"},
		{name: "a clerk on the home page", token: clerk, path: "/"},
		{name: "root on the stocktake list", token: root, path: stocktakeListPath, wantActive: true},
		{name: "a clerk on the new stocktake form", token: clerk, path: newStocktakePath, wantActive: true},
		{name: "root on the sales list", token: root, path: salesPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.path, nil, tt.token).Body.String()
			_, after, found := strings.Cut(body, entry)
			if !found {
				t.Fatal("the sidebar has no Stocktakes entry")
			}
			link, _, _ := strings.Cut(after, "</a>")
			if got := strings.Contains(link, "menu-active"); got != tt.wantActive {
				t.Errorf("the entry is highlighted = %v, want %v", got, tt.wantActive)
			}
			if !strings.Contains(link, `data-tip="Stocktakes"`) || !strings.Contains(link, ">Stocktakes</span>") {
				t.Errorf("the entry is not named Stocktakes: %s", link)
			}
		})
	}
	t.Run("it follows the Waste entry", func(t *testing.T) {
		body := s.do(t, http.MethodGet, "/", nil, root).Body.String()
		waste, stocktakes := strings.Index(body, `href="/waste"`), strings.Index(body, `href="/stocktakes"`)
		if waste < 0 || stocktakes < waste {
			t.Errorf("Waste is at %d and Stocktakes at %d, want Stocktakes after Waste", waste, stocktakes)
		}
	})
}

func TestTheStocktakeListRenders(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	pen := s.addItem(t, catalog.NewItem{SKU: "PEN", Name: "Blue pen"})
	s.stock(t, lamp, 10)
	s.stock(t, pen, 10)
	s.count(t, "Shelf count\nsecond line", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 10, Counted: 8})
	s.count(t, "Back room", ledger.NewStocktakeLine{ItemID: pen.ID, Expected: 10, Counted: 12, UnitCost: "2.00"},
		ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 8, Counted: 8})
	voided := s.count(t, "Entered twice", ledger.NewStocktakeLine{ItemID: pen.ID, Expected: 12, Counted: 11})
	if _, err := s.site.stocktakes.Void(t.Context(), s.actor(t), voided.ID, voided.Version); err != nil {
		t.Fatalf("void stocktake: %v", err)
	}

	t.Run("a live stocktake shows its number, note and lines and no cost", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, stocktakeListPath, nil, root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d", rec.Code)
		}
		if got, want := strings.Join(stocktakeListed(body), ","), "2,1"; got != want {
			t.Errorf("the list shows stocktakes %s, want %s", got, want)
		}
		for _, want := range []string{
			"Stocktakes · Invend", `>#0001</a>`, `>#0002</a>`, `<bdi dir="auto">Shelf count</bdi>`,
			"title=\"Shelf count\nsecond line\"", `Live`, `<a href="/stocktakes/new" class="btn btn-primary btn-sm max-md:btn-md gap-1.5">`,
			`hx-get="/stocktakes"`, `id="table-stocktakes"`, `<th scope="col" class="whitespace-nowrap">Stocktake</th>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the list is missing %q", want)
			}
		}
		for _, unwanted := range []string{"second line</bdi>", "#0003", "Voided</span>", "Cost", "&nbsp;2.00", "USD"} {
			if strings.Contains(body, unwanted) {
				t.Errorf("the list shows %q", unwanted)
			}
		}
	})
	t.Run("a voided stocktake is listed struck through only when asked for", func(t *testing.T) {
		body := s.do(t, http.MethodGet, stocktakeListPath+"?voided=include", nil, root).Body.String()
		if got, want := strings.Join(stocktakeListed(body), ","), "3,2,1"; got != want {
			t.Errorf("the list shows stocktakes %s, want %s", got, want)
		}
		for _, want := range []string{`link-primary font-semibold line-through">#0003</a>`, "Voided", `checked`, "Remove filter: Voided included"} {
			if !strings.Contains(body, want) {
				t.Errorf("the list is missing %q", want)
			}
		}
	})
	t.Run("filters narrow the list and say so with a badge", func(t *testing.T) {
		tests := []struct {
			name, query, want string
		}{
			{name: "the note", query: "?q=back+room", want: "2"},
			{name: "an item's name", query: "?q=lamp", want: "2,1"},
			{name: "an item by SKU", query: "?item=PEN", want: "2"},
			{name: "no match", query: "?q=nothing-like-it", want: ""},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				body := s.do(t, http.MethodGet, stocktakeListPath+tt.query, nil, root).Body.String()
				if got := strings.Join(stocktakeListed(body), ","); got != tt.want {
					t.Errorf("the list shows stocktakes %q, want %q", got, tt.want)
				}
				if !strings.Contains(body, "Showing:") {
					t.Error("a narrowed list has no filter badges")
				}
				if tt.want == "" && !strings.Contains(body, "No stocktakes match this filter.") {
					t.Error("an empty narrowed list does not say so")
				}
			})
		}
	})
	t.Run("htmx gets the results alone", func(t *testing.T) {
		rec := s.getStocktakeHTMX(t, stocktakeListPath+"?q=back+room", root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") {
			t.Fatalf("got %d with the whole page = %v", rec.Code, strings.Contains(body, "<html"))
		}
		for _, want := range []string{`id="stocktake-badges" hx-swap-oob="innerHTML"`, `>#0002</a>`} {
			if !strings.Contains(body, want) {
				t.Errorf("the results are missing %q", want)
			}
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, stocktakeListPath, nil, ""), "/sign-in")
	})
}

func TestTheStocktakeListSaysWhenThereIsNone(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, stocktakeListPath, nil, root).Body.String()
	for _, want := range []string{"No stocktakes yet.", `<a href="/stocktakes/new" class="btn btn-sm gap-1.5">New stocktake</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the empty list is missing %q", want)
		}
	}
}
