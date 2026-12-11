package web

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// wasteHistoryFixture is a waste with five versions: v1 writes off 3 lamps
// and 5 bulbs, v2 is the clerk's edit to 4 lamps with a new note and no bulbs,
// v3 re-costs the lamps when the purchase they came from is edited to 12.00,
// v4 voids it and v5 restores it.
type wasteHistoryFixture struct {
	site     *testSite
	root     string
	id       int64
	purchase ledger.Purchase
}

func newWasteHistoryFixture(t *testing.T) wasteHistoryFixture {
	t.Helper()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00"), line(bulb, 10, "0.50")}})
	clerk := s.userActor(t, "clerk")
	w, _, err := s.site.wastes.Create(t.Context(), clerk, "", ledger.NewWaste{
		Note:  "Dropped",
		Lines: []ledger.NewWasteLine{{ItemID: lamp.ID, Quantity: 3}, {ItemID: bulb.ID, Quantity: 5}},
	})
	if err != nil {
		t.Fatalf("create waste: %v", err)
	}
	w, err = s.site.wastes.Edit(t.Context(), clerk, w.ID, ledger.WasteEdit{
		Version: w.Version, Note: "Dropped twice", Lines: []ledger.NewWasteLine{{ItemID: lamp.ID, Quantity: 4}},
	})
	if err != nil {
		t.Fatalf("edit waste: %v", err)
	}
	s.editPurchase(t, p.ID, p.Version, ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "12.00"), line(bulb, 10, "0.50")}})
	cur, err := s.site.wastes.Get(t.Context(), w.ID)
	if err != nil {
		t.Fatalf("get waste: %v", err)
	}
	if cur, err = s.site.wastes.Void(t.Context(), clerk, w.ID, cur.Version); err != nil {
		t.Fatalf("void waste: %v", err)
	}
	if _, err = s.site.wastes.Restore(t.Context(), clerk, w.ID, cur.Version); err != nil {
		t.Fatalf("restore waste: %v", err)
	}
	return wasteHistoryFixture{site: s, root: root, id: w.ID, purchase: p}
}

func TestWasteHistoryListsEachVersionWithItsWording(t *testing.T) {
	t.Parallel()
	f := newWasteHistoryFixture(t)
	history := f.site.do(t, http.MethodGet, fmt.Sprintf("/waste/%d/history", f.id), nil, f.root).Body.String()
	if got := strings.Join(versionAnchors(history), ","); got != "5,4,3,2,1" {
		t.Fatalf("history lists versions %s, want 5,4,3,2,1", got)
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
			`<span class="font-semibold">Created</span> by `, "Created with", "LMP", "BLB",
			"3&nbsp;<span", "at a cost of <bdi>$</bdi>&nbsp;30.00", "5&nbsp;<span", "at a cost of <bdi>$</bdi>&nbsp;2.50",
		}, []string{"Changes from"}},
		{"edited", 2, []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from v1", "Dropped twice", "Dropped",
			`<span class="font-medium">Removed</span>`, `<span class="font-medium">Changed</span>`, "Quantity", "Cost",
			"3 pcs", "4 pcs", "$ 30.00", "$ 40.00",
		}, []string{"Cost re-calculated"}},
		{"re-cost by a purchase edit", 3, []string{
			recost, "Changes from v2", "Cost re-calculated", "Cost", "$ 40.00", "$ 48.00",
		}, []string{"Who and how weren't recorded"}},
		{"voided", 4, []string{`<span class="font-semibold">Voided</span> by `, `<span class="font-medium">Voided</span> <time`}, nil},
		{"restored", 5, []string{`<span class="font-semibold">Restored</span> by `, `<span class="font-medium">Restored</span>`}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row := documentRowOf(t, history, tt.version)
			for _, want := range tt.want {
				if !strings.Contains(row, want) {
					t.Errorf("row v%d is missing %q:\n%s", tt.version, want, row)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(row, absent) {
					t.Errorf("row v%d shows %q", tt.version, absent)
				}
			}
		})
	}
	for _, want := range []string{
		"History of Waste", fmt.Sprintf(`<li><a href="/waste">Waste</a></li><li><a href="/waste/%d">Waste %s</a></li><li>History</li>`,
			f.id, wasteNumber(f.id)),
		fmt.Sprintf(`href="/waste/%d/history/2"`, f.id), `tabular-nums">5</span> versions`,
	} {
		if !strings.Contains(history, want) {
			t.Errorf("the history page is missing %q", want)
		}
	}
}

func TestWasteVersionPageShowsTheWasteAsItWasRead(t *testing.T) {
	t.Parallel()
	f := newWasteHistoryFixture(t)
	tests := []struct {
		name    string
		version int64
		want    []string
		absent  []string
	}{
		{"the first", 1, []string{
			`<p class="text-sm">Version 1</p>`, "First version", "Dropped", "<bdi>$</bdi>&nbsp;30.00", "<bdi>$</bdi>&nbsp;2.50",
			"<bdi>$</bdi>&nbsp;32.50", "Bulb", `rel="next"`, "version 1 of 5",
		}, []string{"Dropped twice", `rel="prev"`}},
		{"the edit", 2, []string{
			"Dropped twice", "<bdi>$</bdi>&nbsp;40.00", `rel="prev"`, `rel="next"`, "Changes from",
		}, []string{"32.50"}},
		{"the re-cost", 3, []string{"Cost re-calculated", "<bdi>$</bdi>&nbsp;48.00", "by the edit of"}, nil},
		{"the void shows the lines it held", 4, []string{
			`<span class="badge badge-error badge-soft">Voided</span>`, "Desk lamp", "<bdi>$</bdi>&nbsp;48.00",
		}, nil},
		{"the current one", 5, []string{"This is the current version", "Open the receipt", `rel="prev"`}, []string{`rel="next"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := f.site.do(t, http.MethodGet, fmt.Sprintf("/waste/%d/history/%d", f.id, tt.version), nil, f.root)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET version %d = %d", tt.version, rec.Code)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("version %d is missing %q", tt.version, want)
				}
			}
			for _, absent := range tt.absent {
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

func TestWasteHistoryOfAnUnknownWasteOrVersionIsNotFound(t *testing.T) {
	t.Parallel()
	f := newWasteHistoryFixture(t)
	for _, path := range []string{
		"/waste/999/history", fmt.Sprintf("/waste/0%d/history", f.id), "/waste/abc/history", "/waste/0/history",
		fmt.Sprintf("/waste/%d/history/6", f.id), fmt.Sprintf("/waste/%d/history/0", f.id),
		fmt.Sprintf("/waste/%d/history/01", f.id), fmt.Sprintf("/waste/%d/history/abc", f.id), "/waste/999/history/1",
	} {
		t.Run(path, func(t *testing.T) {
			f.site.wantUnknownPage(t, f.site.do(t, http.MethodGet, path, nil, f.root), f.root)
		})
	}
}

func TestWasteHistoryPagesByTwenty(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 100, "1")}})
	w := s.writeOff(t, "n0", ledger.NewWasteLine{ItemID: item.ID, Quantity: 1})
	for i := 1; i <= 24; i++ {
		var err error
		w, err = s.site.wastes.Edit(t.Context(), s.actor(t), w.ID, ledger.WasteEdit{
			Version: w.Version, Note: fmt.Sprintf("n%d", i), Lines: []ledger.NewWasteLine{{ItemID: item.ID, Quantity: 1}},
		})
		if err != nil {
			t.Fatalf("edit waste: %v", err)
		}
	}
	path := fmt.Sprintf("/waste/%d/history", w.ID)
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

func TestTheWordsForAWasteAndWhatRecostIt(t *testing.T) {
	t.Parallel()
	t.Run("actions", func(t *testing.T) {
		for name, want := range map[string]string{
			"waste.create": "Created", "waste.edit": "Edited", "waste.void": "Voided", "waste.restore": "Restored",
		} {
			if got := causeOf(name); got != want {
				t.Errorf("causeOf(%q) = %q, want %q", name, got, want)
			}
		}
	})
	owner := document{documentKind: wasteDocs, ID: 7}
	tests := []struct {
		name string
		by   ledger.RecostBy
		text string
		href string
	}{
		{"a purchase edit", ledger.RecostBy{Resource: "purchases", ResourceID: 3, Version: 2, IsCascade: true,
			Action: catalog.VersionAction{Name: "purchase.edit"}}, "Re-cost by the edit of Purchase #0003", "/purchases/3/history/2"},
		{"an earlier waste's void", ledger.RecostBy{Resource: "waste", ResourceID: 4, Version: 3, IsCascade: true,
			Action: catalog.VersionAction{Name: "waste.void"}}, "Re-cost by the void of Waste #0004", "/waste/4/history/3"},
		{"a sale's restore", ledger.RecostBy{Resource: "sales", ResourceID: 5, Version: 4, IsCascade: true,
			Action: catalog.VersionAction{Name: "sale.restore"}}, "Re-cost by the restore of Sale #0005", "/sales/5/history/4"},
		{"a return, whose purchase is not known", ledger.RecostBy{Resource: "returns", ResourceID: 6, Version: 1, IsCascade: true,
			Action: catalog.VersionAction{Name: "return.create"}}, "Re-cost by the creation of Return #0006", ""},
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

func TestWasteHistoryShowsTheNoteOnItsCreatedVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		note string
		want []string
	}{
		{
			name: "a note",
			note: "Dropped",
			want: []string{`<dt class="text-base-content/60">Note</dt>`, `<dd class="min-w-0 wrap-anywhere">Dropped</dd>`},
		},
		{
			name: "a note with line breaks",
			note: "Dropped\nfrom the shelf",
			want: []string{`<dt class="text-base-content/60">Note</dt>`, "Dropped", "<br>", "from the shelf"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newWasteSite(t)
			_, root := s.setUp(t)
			lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
			s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
			made := s.writeOff(t, tt.note, ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 3})

			body := s.do(t, http.MethodGet, fmt.Sprintf("/waste/%d/history", made.ID), nil, root).Body.String()
			row := documentRowOf(t, body, 1)
			for _, want := range tt.want {
				if !strings.Contains(row, want) {
					t.Errorf("the created version is missing %q: %s", want, row)
				}
			}
		})
	}
}

// Every time a waste page shows is a <time> element, written in UTC for a
// page that runs no script and turned into the viewer's own zone by
// local-time.js, so the waste pages, its history and its versions load that
// script and leave no time outside such an element.
func TestWastePagesShowTheirTimesInTheViewersZone(t *testing.T) {
	t.Parallel()
	f := newWasteHistoryFixture(t)
	script := mustURL(t, "local-time.js")
	paths := []string{
		"/waste", fmt.Sprintf("/waste/%d", f.id), fmt.Sprintf("/waste/%d/history", f.id),
		fmt.Sprintf("/waste/%d/history/3", f.id), fmt.Sprintf("/waste/%d/history/4", f.id),
	}
	bare := regexp.MustCompile(`(?s)<time datetime="[^"]+"[^>]*>[^<]*</time>`)
	utcTime := regexp.MustCompile(`d{1,2}:d{2} UTC`)
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			body := f.site.do(t, http.MethodGet, path, nil, f.root).Body.String()
			if !strings.Contains(body, `<script src="`+script+`" defer></script>`) {
				t.Errorf("the page does not load local-time.js")
			}
			if !strings.Contains(body, "<time datetime=") {
				t.Errorf("the page has no <time> element")
			}
			text := bare.ReplaceAllString(body, "")
			text = regexp.MustCompile(`title="[^"]*"`).ReplaceAllString(text, "")
			if utcTime.MatchString(text) {
				t.Errorf("the page writes a time of day in UTC outside a <time> element")
			}
		})
	}
}
