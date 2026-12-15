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

// withWastes gives the site the waste store the routes read from, as the
// server's wiring does.
func (s *testSite) withWastes() *testSite {
	s.site.wastes = ledger.NewWastes(s.db)
	return s
}

// newWasteSite is a new site with the waste routes served.
func newWasteSite(t *testing.T) *testSite {
	t.Helper()
	return newSite(t).withWastes()
}

// writeOff makes a waste straight through the ledger and returns it.
func (s *testSite) writeOff(t *testing.T, note string, lines ...ledger.NewWasteLine) ledger.Waste {
	t.Helper()
	made, _, err := s.site.wastes.Create(t.Context(), s.actor(t), "", ledger.NewWaste{Note: note, Lines: lines})
	if err != nil {
		t.Fatalf("create waste: %v", err)
	}
	return made
}

// wasteListed finds the IDs of the wastes a list shows, in order.
func wasteListed(body string) []string {
	var ids []string
	re := regexp.MustCompile(`<td class="whitespace-nowrap"><div class="flex items-center gap-2"><a href="/waste/(\d+)" class="link`)
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// getWasteHTMX asks for the waste results as htmx searching or turning pages
// does.
func (s *testSite) getWasteHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-waste")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func TestTheWasteEntryIsInTheSidebarForEveryone(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	entry := `<li><a href="/waste" class="is-drawer-close:tooltip is-drawer-close:tooltip-right`
	tests := []struct {
		name, token, path string
		wantActive        bool
	}{
		{name: "root on the home page", token: root, path: "/"},
		{name: "a clerk on the home page", token: clerk, path: "/"},
		{name: "root on the waste list", token: root, path: wasteListPath, wantActive: true},
		{name: "a clerk on the new waste form", token: clerk, path: newWastePath, wantActive: true},
		{name: "root on the sales list", token: root, path: salesPath},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.path, nil, tt.token).Body.String()
			_, after, found := strings.Cut(body, entry)
			if !found {
				t.Fatal("the sidebar has no Waste entry")
			}
			link, _, _ := strings.Cut(after, "</a>")
			if got := strings.Contains(link, "menu-active"); got != tt.wantActive {
				t.Errorf("the entry is highlighted = %v, want %v", got, tt.wantActive)
			}
			if !strings.Contains(link, `data-tip="Waste"`) || !strings.Contains(link, ">Waste</span>") {
				t.Errorf("the entry is not named Waste: %s", link)
			}
		})
	}
}

func TestTheWasteListRenders(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	pen := s.addItem(t, catalog.NewItem{SKU: "PEN", Name: "Blue pen"})
	s.stock(t, lamp, 10)
	s.stock(t, pen, 10)
	s.writeOff(t, "Cracked in transit\nsecond line", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 2})
	s.writeOff(t, "Expired", ledger.NewWasteLine{ItemID: pen.ID, Quantity: 1}, ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 2})
	voided := s.writeOff(t, "Entered twice", ledger.NewWasteLine{ItemID: pen.ID, Quantity: 3})
	if _, err := s.site.wastes.Void(t.Context(), s.actor(t), voided.ID, voided.Version); err != nil {
		t.Fatalf("void waste: %v", err)
	}

	t.Run("a live waste shows its number, note, lines and cost", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, wasteListPath, nil, root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d", rec.Code)
		}
		if got, want := strings.Join(wasteListed(body), ","), "2,1"; got != want {
			t.Errorf("the list shows wastes %s, want %s", got, want)
		}
		for _, want := range []string{
			"Waste · Invend", `>#0001</a>`, `>#0002</a>`, `Cost (USD)`, `&nbsp;2.00`, `&nbsp;3.00`, `<bdi dir="auto">Cracked in transit</bdi>`,
			"title=\"Cracked in transit\nsecond line\"", `Live`, `<a href="/waste/new" class="btn btn-primary btn-sm max-md:btn-md gap-1.5">`,
			`hx-get="/waste"`, `id="table-waste"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the list is missing %q", want)
			}
		}
		for _, unwanted := range []string{"second line</bdi>", "#0003", "Voided</span>"} {
			if strings.Contains(body, unwanted) {
				t.Errorf("the list shows %q", unwanted)
			}
		}
	})
	t.Run("a voided waste is listed struck through only when asked for", func(t *testing.T) {
		body := s.do(t, http.MethodGet, wasteListPath+"?voided=include", nil, root).Body.String()
		if got, want := strings.Join(wasteListed(body), ","), "3,2,1"; got != want {
			t.Errorf("the list shows wastes %s, want %s", got, want)
		}
		for _, want := range []string{`link-primary font-semibold line-through">#0003</a>`, "Voided", `class="line-through"`, `checked`} {
			if !strings.Contains(body, want) {
				t.Errorf("the list is missing %q", want)
			}
		}
		if !strings.Contains(body, "Remove filter: Voided included") {
			t.Error("the list has no badge for the voided filter")
		}
	})
	t.Run("filters narrow the list and say so with a badge", func(t *testing.T) {
		tests := []struct {
			name, query, want string
		}{
			{name: "the note", query: "?q=expired", want: "2"},
			{name: "an item's name", query: "?q=lamp", want: "2,1"},
			{name: "an item by SKU", query: "?item=PEN", want: "2"},
			{name: "no match", query: "?q=nothing-like-it", want: ""},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				body := s.do(t, http.MethodGet, wasteListPath+tt.query, nil, root).Body.String()
				if got := strings.Join(wasteListed(body), ","); got != tt.want {
					t.Errorf("the list shows wastes %q, want %q", got, tt.want)
				}
				if !strings.Contains(body, "Showing:") {
					t.Error("a narrowed list has no filter badges")
				}
				if tt.want == "" && !strings.Contains(body, "No waste matches this filter.") {
					t.Error("an empty narrowed list does not say so")
				}
			})
		}
	})
	t.Run("htmx gets the results alone", func(t *testing.T) {
		rec := s.getWasteHTMX(t, wasteListPath+"?q=expired", root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") {
			t.Fatalf("got %d with the whole page = %v", rec.Code, strings.Contains(body, "<html"))
		}
		for _, want := range []string{`id="waste-badges" hx-swap-oob="innerHTML"`, `>#0002</a>`} {
			if !strings.Contains(body, want) {
				t.Errorf("the results are missing %q", want)
			}
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, wasteListPath, nil, ""), "/sign-in")
	})
}

func TestTheWasteListSaysWhenThereIsNone(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	body := s.do(t, http.MethodGet, wasteListPath, nil, root).Body.String()
	for _, want := range []string{"No waste yet.", `<a href="/waste/new" class="btn btn-sm gap-1.5">New waste</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the empty list is missing %q", want)
		}
	}
}
