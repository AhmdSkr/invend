package web

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// stocktakeHistoryFixture is a stocktake with six versions: v1 counts 12
// lamps with a typed cost, 8 bulbs and 3 pens, v2 is the clerk's edit to 13
// lamps with a new note and no pens, v3 only changes the lamps' typed cost, v4
// re-costs the bulbs when the purchase they came from is edited, v5 voids it
// and v6 restores it.
type stocktakeHistoryFixture struct {
	site     *testSite
	root     string
	id       int64
	purchase ledger.Purchase
}

func newStocktakeHistoryFixture(t *testing.T) stocktakeHistoryFixture {
	t.Helper()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	pen := s.addItem(t, catalog.NewItem{SKU: "PEN", Name: "Blue pen"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{
		Lines: []ledger.NewLine{line(lamp, 10, "10.00"), line(bulb, 10, "0.50"), line(pen, 4, "1.00")},
	})
	clerk := s.userActor(t, "clerk")
	lines := func(lampCounted int64, lampCost string, withPen bool) []ledger.NewStocktakeLine {
		out := []ledger.NewStocktakeLine{
			{ItemID: lamp.ID, Expected: 10, Counted: lampCounted, UnitCost: lampCost},
			{ItemID: bulb.ID, Expected: 10, Counted: 8},
		}
		if withPen {
			out = append(out, ledger.NewStocktakeLine{ItemID: pen.ID, Expected: 4, Counted: 3})
		}
		return out
	}
	st, _, err := s.site.stocktakes.Create(t.Context(), clerk, "", ledger.NewStocktake{
		Note: "Shelf check", Lines: lines(12, "7.77", true),
	})
	if err != nil {
		t.Fatalf("create stocktake: %v", err)
	}
	st, err = s.site.stocktakes.Edit(t.Context(), clerk, st.ID, ledger.StocktakeEdit{
		Version: st.Version, Note: "Shelf check twice", Lines: lines(13, "7.77", false),
	})
	if err != nil {
		t.Fatalf("edit stocktake: %v", err)
	}
	st, err = s.site.stocktakes.Edit(t.Context(), clerk, st.ID, ledger.StocktakeEdit{
		Version: st.Version, Note: "Shelf check twice", Lines: lines(13, "8.88", false),
	})
	if err != nil {
		t.Fatalf("edit stocktake cost: %v", err)
	}
	s.editPurchase(t, p.ID, p.Version, ledger.NewPurchase{
		Lines: []ledger.NewLine{line(lamp, 10, "10.00"), line(bulb, 10, "0.60"), line(pen, 4, "1.00")},
	})
	cur, err := s.site.stocktakes.Get(t.Context(), st.ID)
	if err != nil {
		t.Fatalf("get stocktake: %v", err)
	}
	if cur, err = s.site.stocktakes.Void(t.Context(), clerk, st.ID, cur.Version); err != nil {
		t.Fatalf("void stocktake: %v", err)
	}
	if _, err = s.site.stocktakes.Restore(t.Context(), clerk, st.ID, cur.Version); err != nil {
		t.Fatalf("restore stocktake: %v", err)
	}
	return stocktakeHistoryFixture{site: s, root: root, id: st.ID, purchase: p}
}

// noTypedFigures are the figures the fixture typed or stored: none may show.
var noTypedFigures = []string{"7.77", "8.88", "0.50", "0.60", "<bdi>$</bdi>", "at a cost of"}

func TestStocktakeHistoryListsEachVersionWithItsWording(t *testing.T) {
	t.Parallel()
	f := newStocktakeHistoryFixture(t)
	history := f.site.do(t, http.MethodGet, fmt.Sprintf("/stocktakes/%d/history", f.id), nil, f.root).Body.String()
	if got := strings.Join(versionAnchors(history), ","); got != "6,5,4,3,2,1" {
		t.Fatalf("history lists versions %s, want 6,5,4,3,2,1", got)
	}
	recost := fmt.Sprintf(`<span class="font-semibold">Re-cost</span> by the edit of <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase %s</a>`,
		f.purchase.ID, f.purchase.Version+1, purchaseNumber(f.purchase.ID))
	tests := []struct {
		name    string
		version int64
		want    []string
		absent  []string
	}{
		{"created", 1, []string{
			`<span class="font-semibold">Created</span> by `, "Created with", "LMP", "BLB", "PEN", "Shelf check",
			"Expected 10 pcs, counted 12 pcs, change &#43;2", "Expected 10 box, counted 8 box, change -2",
			"Expected 4 pcs, counted 3 pcs, change -1",
		}, []string{"Changes from"}},
		{"edited", 2, []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from v1", "Shelf check twice", "Shelf check",
			`<span class="font-medium">Removed</span>`, `<span class="font-medium">Changed</span>`, "Counted", "12 pcs", "13 pcs",
			"Expected 10 pcs", "Expected 4 pcs, counted 3 pcs, change -1",
		}, []string{"Cost re-calculated", "Unit cost changed"}},
		{"only the typed cost changed", 3, []string{
			`<span class="font-semibold">Edited</span> by `, `<span class="font-medium">Changed</span>`, "Unit cost changed",
		}, []string{"Counted", "Cost re-calculated"}},
		{"re-cost by a purchase edit", 4, []string{recost, "Changes from v3", "Cost re-calculated"},
			[]string{"Who and how weren't recorded", `<span class="font-medium">Changed</span>`, "Unit cost changed"}},
		{"voided", 5, []string{`<span class="font-semibold">Voided</span> by `, `<span class="font-medium">Voided</span> <time`}, nil},
		{"restored", 6, []string{`<span class="font-semibold">Restored</span> by `, `<span class="font-medium">Restored</span>`}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row := strings.ReplaceAll(documentRowOf(t, history, tt.version), noBreakSpace, " ")
			for _, want := range tt.want {
				if !strings.Contains(row, want) {
					t.Errorf("row v%d is missing %q:\n%s", tt.version, want, row)
				}
			}
			for _, absent := range append(tt.absent, noTypedFigures...) {
				if strings.Contains(row, absent) {
					t.Errorf("row v%d shows %q", tt.version, absent)
				}
			}
		})
	}
	for _, want := range []string{
		"History of stocktake", fmt.Sprintf(`<li><a href="/stocktakes">Stocktakes</a></li><li><a href="/stocktakes/%d">Stocktake %s</a></li><li>History</li>`,
			f.id, stocktakeNumber(f.id)),
		fmt.Sprintf(`href="/stocktakes/%d/history/2"`, f.id), `tabular-nums">6</span> versions`,
	} {
		if !strings.Contains(history, want) {
			t.Errorf("the history page is missing %q", want)
		}
	}
}

func TestStocktakeVersionPageShowsTheStocktakeAsItWasRead(t *testing.T) {
	t.Parallel()
	f := newStocktakeHistoryFixture(t)
	tests := []struct {
		name    string
		version int64
		want    []string
		absent  []string
	}{
		{"the first", 1, []string{
			`<p class="text-sm">Version 1</p>`, "First version", "Shelf check", "Bulb", "Blue pen", `rel="next"`, "version 1 of 6",
		}, []string{"Shelf check twice", `rel="prev"`}},
		{"the edit", 2, []string{"Shelf check twice", `rel="prev"`, `rel="next"`, "Changes from"}, []string{"Blue pen</div>"}},
		{"the re-cost", 4, []string{"Cost re-calculated", "by the edit of"}, nil},
		{"the void shows the lines it held", 5, []string{
			`<span class="badge badge-error badge-soft">Voided</span>`, "Desk lamp", "Bulb", "&#43;3",
		}, nil},
		{"the current one", 6, []string{"This is the current version", "Open the receipt", `rel="prev"`}, []string{`rel="next"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.site.do(t, http.MethodGet, fmt.Sprintf("/stocktakes/%d/history/%d", f.id, tt.version), nil, f.root)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET version %d = %d", tt.version, rec.Code)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("version %d is missing %q", tt.version, want)
				}
			}
			for _, absent := range append(tt.absent, noTypedFigures...) {
				if strings.Contains(body, absent) {
					t.Errorf("version %d shows %q", tt.version, absent)
				}
			}
			for _, control := range []string{">Edit</a>", ">Void</button>", ">Restore</button>"} {
				if strings.Contains(body, control) {
					t.Errorf("version %d offers %q, but a past version is read-only", tt.version, control)
				}
			}
		})
	}
}

func TestStocktakeHistoryOfAnUnknownStocktakeOrVersionIsNotFound(t *testing.T) {
	t.Parallel()
	f := newStocktakeHistoryFixture(t)
	for _, path := range []string{
		"/stocktakes/999/history", fmt.Sprintf("/stocktakes/0%d/history", f.id), "/stocktakes/abc/history", "/stocktakes/0/history",
		fmt.Sprintf("/stocktakes/%d/history/7", f.id), fmt.Sprintf("/stocktakes/%d/history/0", f.id),
		fmt.Sprintf("/stocktakes/%d/history/01", f.id), fmt.Sprintf("/stocktakes/%d/history/abc", f.id), "/stocktakes/999/history/1",
	} {
		t.Run(path, func(t *testing.T) {
			f.site.wantUnknownPage(t, f.site.do(t, http.MethodGet, path, nil, f.root), f.root)
		})
	}
}

func TestStocktakeHistoryPagesByTwenty(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 100, "1")}})
	st := s.count(t, "n0", ledger.NewStocktakeLine{ItemID: item.ID, Expected: 100, Counted: 99})
	for i := 1; i <= 24; i++ {
		var err error
		st, err = s.site.stocktakes.Edit(t.Context(), s.actor(t), st.ID, ledger.StocktakeEdit{
			Version: st.Version, Note: fmt.Sprintf("n%d", i),
			Lines: []ledger.NewStocktakeLine{{ItemID: item.ID, Expected: 100, Counted: 99}},
		})
		if err != nil {
			t.Fatalf("edit stocktake: %v", err)
		}
	}
	path := fmt.Sprintf("/stocktakes/%d/history", st.ID)
	tests := []struct {
		name   string
		target string
		first  string
		count  int
	}{
		{"the first page", path, "25", tablePageSize},
		{"the second page", path + "?history.page=2", "5", 25 - tablePageSize},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := versionAnchors(s.do(t, http.MethodGet, tt.target, nil, root).Body.String())
			if len(got) != tt.count || got[0] != tt.first {
				t.Errorf("lists %d versions from v%s, want %d from v%s", len(got), got[0], tt.count, tt.first)
			}
		})
	}
}

func TestTheWordsForAStocktakeAndWhatRecostIt(t *testing.T) {
	t.Parallel()
	t.Run("actions", func(t *testing.T) {
		for name, want := range map[string]string{
			"stocktake.create": "Created", "stocktake.edit": "Edited", "stocktake.void": "Voided", "stocktake.restore": "Restored",
		} {
			if got := causeOf(name); got != want {
				t.Errorf("causeOf(%q) = %q, want %q", name, got, want)
			}
		}
	})
	owner := document{documentKind: stocktakeDocs, ID: 7}
	tests := []struct {
		name string
		by   ledger.RecostBy
		text string
		href string
	}{
		{"a purchase edit", ledger.RecostBy{Resource: "purchases", ResourceID: 3, Version: 2, IsCascade: true,
			Action: catalog.VersionAction{Name: "purchase.edit"}}, "Re-cost by the edit of Purchase #0003", "/purchases/3/history/2"},
		{"an earlier stocktake's void", ledger.RecostBy{Resource: "stocktakes", ResourceID: 4, Version: 3, IsCascade: true,
			Action: catalog.VersionAction{Name: "stocktake.void"}}, "Re-cost by the void of Stocktake #0004", "/stocktakes/4/history/3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var text, href string
			for _, part := range recostSentence(owner, tt.by) {
				text += part.Text
				if part.Href != "" {
					href = part.Href
				}
			}
			if text != tt.text || href != tt.href {
				t.Errorf("sentence = %q linking %q, want %q linking %q", text, href, tt.text, tt.href)
			}
		})
	}
}
