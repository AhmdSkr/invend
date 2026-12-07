package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// editPurchase edits purchase id, read at version, to in, straight through
// the ledger as the first user.
func (s *testSite) editPurchase(t *testing.T, id, version int64, in ledger.NewPurchase) {
	t.Helper()
	if _, err := s.purchases.Edit(t.Context(), s.actor(t), id, ledger.PurchaseEdit{Version: version, Purchase: in}); err != nil {
		t.Fatalf("edit purchase %d: %v", id, err)
	}
}

// fourVersions stores a purchase from Acme of 3 lamps at 10.00 and 2 bulbs at
// 4.00, then edits it to Bolt & Co with the lamps at 12.00, then removes the
// bulbs and adds 5 m of cable at 1.50, then voids it. It returns its ID.
func (s *testSite) fourVersions(t *testing.T) int64 {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	cable := s.addItem(t, catalog.NewItem{SKU: "CBL", Name: "Cable", Unit: "m"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Supplier: "Acme", Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(bulb, 2, "4.00")}})
	s.editPurchase(t, p.ID, 1, ledger.NewPurchase{Supplier: "Bolt & Co", Lines: []ledger.NewLine{line(lamp, 3, "12.00"), line(bulb, 2, "4.00")}})
	s.editPurchase(t, p.ID, 2, ledger.NewPurchase{Supplier: "Bolt & Co", Lines: []ledger.NewLine{line(lamp, 3, "12.00"), line(cable, 5, "1.50")}})
	if _, err := s.purchases.Void(t.Context(), s.actor(t), p.ID, 3); err != nil {
		t.Fatalf("void purchase %d: %v", p.ID, err)
	}
	return p.ID
}

// documentRowOf is the row of version n on a history page, its details
// included.
func documentRowOf(t *testing.T, body string, n int64) string {
	t.Helper()
	_, after, ok := strings.Cut(body, `<li id="v`+strconv.FormatInt(n, 10)+`"`)
	if !ok {
		t.Fatalf("no row for v%d", n)
	}
	row, _, _ := strings.Cut(after, `<li id="v`)
	row, _, _ = strings.Cut(row, "data-feed-day-template")
	return row
}

// getHistoryHTMX asks for a history's versions as htmx turning pages does.
func (s *testSite) getHistoryHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-history")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func TestPurchaseHistoryListsEachVersionWithWhoHowAndWhat(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	id := s.fourVersions(t)
	path := fmt.Sprintf("/purchases/%d/history", id)

	body := s.do(t, http.MethodGet, path, nil, root).Body.String()
	if got := strings.Join(versionAnchors(body), ","); got != "4,3,2,1" {
		t.Fatalf("history lists versions %s, want 4,3,2,1", got)
	}
	for _, want := range []string{
		"History of purchase #0001 · Invend", fmt.Sprintf(`<a href="/purchases/%d">#0001</a>`, id), "4</span> versions",
		`<span class="badge badge-ghost badge-sm font-medium uppercase tracking-wider">Session</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("history is missing %q", want)
		}
	}
	tests := []struct {
		n    int64
		want []string
	}{
		{n: 4, want: []string{"Voided by ", `title="admin"`, "Changes from v3", `<span class="font-medium">Voided</span> <time datetime="`}},
		{n: 3, want: []string{
			"Edited by ", "Changes from v2",
			`<span class="font-medium">Removed</span> <span class="font-mono"><bdi dir="auto">BLB</bdi></span> <bdi dir="auto">Bulb</bdi>`,
			`2&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span> × <bdi>$</bdi>&nbsp;4.00`,
			`<span class="font-medium">Added</span> <span class="font-mono"><bdi dir="auto">CBL</bdi></span> <bdi dir="auto">Cable</bdi>`,
			`5&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">m</bdi></span> × <bdi>$</bdi>&nbsp;1.50`,
		}},
		{n: 2, want: []string{
			"Edited by ", "Changes from v1", `<span class="font-medium">Supplier</span>`, ">Acme</del>", ">Bolt &amp; Co</ins>",
			`<span class="font-medium">Changed</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span>`,
			`<span class="font-medium">Unit cost</span>`, ">$" + noBreakSpace + "10.00</del>", ">$" + noBreakSpace + "12.00</ins>",
		}},
		{n: 1, want: []string{
			"Created by ", "Created with",
			`<span class="font-medium">Added</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span>`,
			`3&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span> × <bdi>$</bdi>&nbsp;10.00`,
		}},
	}
	for _, tt := range tests {
		t.Run("v"+strconv.FormatInt(tt.n, 10), func(t *testing.T) {
			row := documentRowOf(t, body, tt.n)
			for _, want := range tt.want {
				if !strings.Contains(row, want) {
					t.Errorf("v%d is missing %q", tt.n, want)
				}
			}
			view := fmt.Sprintf(`<a href="/purchases/%d/history/%d" class="btn btn-sm gap-1">View version`, id, tt.n)
			if !strings.Contains(row, view) {
				t.Errorf("v%d has no link to its page", tt.n)
			}
		})
	}
	t.Run("a user who is not root sees it too", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path, nil, clerk)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Voided by ") {
			t.Errorf("GET %s as a clerk = %d", path, rec.Code)
		}
	})
}

func TestPurchaseHistoryPagesByTwenty(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 1, "1.00")}})
	for v := range int64(20) {
		s.editPurchase(t, p.ID, v+1, ledger.NewPurchase{Note: "Note " + strconv.FormatInt(v+2, 10), Lines: []ledger.NewLine{line(lamp, 1, "1.00")}})
	}
	path := fmt.Sprintf("/purchases/%d/history", p.ID)

	first := s.do(t, http.MethodGet, path, nil, root).Body.String()
	anchors := versionAnchors(first)
	if len(anchors) != 20 || anchors[0] != "21" || anchors[19] != "2" {
		t.Fatalf("page 1 lists versions %v, want 21 down to 2", anchors)
	}
	for _, want := range []string{"Showing 1–20 of 21", "21</span> versions", `href="` + path + `?history.page=2"`, `hx-target="#table-history"`} {
		if !strings.Contains(first, want) {
			t.Errorf("page 1 is missing %q", want)
		}
	}
	// v2, the page's last row, is compared with v1 from the next page.
	if row := documentRowOf(t, first, 2); !strings.Contains(row, "Changes from v1") || !strings.Contains(row, ">Note 2</ins>") {
		t.Error("v2 does not show the note it set")
	}

	rec := s.getHistoryHTMX(t, path+"?history.page=2", root)
	second := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(second, "<html") {
		t.Fatalf("htmx page 2 = %d, or is a whole page", rec.Code)
	}
	if got := strings.Join(versionAnchors(second), ","); got != "1" {
		t.Errorf("page 2 lists versions %s, want 1", got)
	}
	for _, want := range []string{"Showing 21–21 of 21", "Created with"} {
		if !strings.Contains(second, want) {
			t.Errorf("page 2 is missing %q", want)
		}
	}
}

func TestPurchaseVersionShowsTheReceiptAsItWas(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.fourVersions(t)
	page := func(n int) string { return fmt.Sprintf("/purchases/%d/history/%d", id, n) }
	link := func(n int, rel string) string {
		return fmt.Sprintf(`<a href="/purchases/%d/history/%d" class="btn btn-sm join-item gap-1" rel="%s">`, id, n, rel)
	}
	tests := []struct {
		n      int
		want   []string
		absent []string
	}{
		{n: 2, want: []string{
			"v2 of purchase #0001 · Invend", `<p class="text-sm">Version 2</p>`, "version 2 of 4",
			`<bdi dir="auto">Bolt &amp; Co</bdi>`, `<bdi dir="auto">LMP</bdi>`, `<bdi dir="auto">BLB</bdi>`, "<bdi>$</bdi>&nbsp;12.00",
			"Changes from <span class=\"font-mono\">v1</span>", `<span class="font-medium">Unit cost</span>`, "Edited by ",
			link(1, "prev"), link(3, "next"), fmt.Sprintf(`href="/purchases/%d/history#v2"`, id),
			fmt.Sprintf(`<a href="/purchases/%d" class="btn btn-sm">Go to the current receipt</a>`, id),
			`<link rel="stylesheet" media="print" href="/static/receipt-print.`,
		}, absent: []string{"CBL", "Voided by"}},
		{n: 1, want: []string{"First version", "Previous</button>", `<bdi dir="auto">Acme</bdi>`, "<bdi>$</bdi>&nbsp;10.00"}, absent: []string{`rel="prev"`}},
		{n: 4, want: []string{
			"This is the current version", `<span class="badge badge-error badge-soft">Voided</span>`, "Next<svg", `rel="prev"`, "Voided by ",
		}, absent: []string{`rel="next"`}},
	}
	for _, tt := range tests {
		t.Run("v"+strconv.Itoa(tt.n), func(t *testing.T) {
			rec := s.do(t, http.MethodGet, page(tt.n), nil, root)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d", page(tt.n), rec.Code)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for _, absent := range append(tt.absent, "/edit", "/void", "<dialog", "confirm-void", "dialog-commands.", fmt.Sprintf(`href="/purchases/%d/history" class="btn`, id)) {
				if strings.Contains(body, absent) {
					t.Errorf("page shows %q", absent)
				}
			}
			// The only form is the layout's sign-out.
			for _, form := range formTag.FindAllString(body, -1) {
				if !strings.Contains(form, `action="/sign-out"`) {
					t.Errorf("page has a form %s", form)
				}
			}
		})
	}
}

func TestDocumentHistoryOfAnUnknownDocumentOrVersionIsNotFound(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	for _, path := range []string{
		"/purchases/999/history", fmt.Sprintf("/purchases/0%d/history", p.ID), "/purchases/abc/history", "/purchases/0/history",
		fmt.Sprintf("/purchases/%d/history/2", p.ID), fmt.Sprintf("/purchases/%d/history/0", p.ID),
		fmt.Sprintf("/purchases/%d/history/01", p.ID), fmt.Sprintf("/purchases/%d/history/abc", p.ID), "/purchases/999/history/1",
		"/sales/999/history", fmt.Sprintf("/sales/0%d/history", sale.ID), fmt.Sprintf("/sales/%d/history/2", sale.ID),
		fmt.Sprintf("/sales/%d/history/-1", sale.ID), "/sales/999/history/1",
	} {
		t.Run(path, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, http.MethodGet, path, nil, root), root)
		})
	}
}

func TestReceiptsLinkToTheirHistory(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	for receipt, history := range map[string]string{
		purchasePath(p.ID): purchasePath(p.ID) + "/history", salePath(sale.ID): salePath(sale.ID) + "/history",
	} {
		body := s.do(t, http.MethodGet, receipt, nil, root).Body.String()
		if !strings.Contains(body, `<a href="`+history+`" class="btn btn-sm gap-1.5">`) {
			t.Errorf("%s does not link to %s", receipt, history)
		}
		if rec := s.do(t, http.MethodGet, history, nil, root); rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d", history, rec.Code)
		}
	}
}

func TestASaleRecostedByAnEditSaysSoWithoutItsCost(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, p2, sales := s.workedExample(t)
	s.editPurchase(t, p2.ID, p2.Version, ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "12.00")}})
	cause := fmt.Sprintf(`Re-cost by the edit of <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase %s</a>`,
		p2.ID, p2.Version+1, purchaseNumber(p2.ID))
	// What each sale's goods cost before and after the edit.
	costs := []string{"21.14", "31.72", "22.29", "33.43", "22.28"}
	for _, sale := range sales {
		t.Run(saleNumber(sale.ID), func(t *testing.T) {
			history := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d/history", sale.ID), nil, root).Body.String()
			if got := strings.Join(versionAnchors(history), ","); got != "2,1" {
				t.Fatalf("history lists versions %s, want 2,1", got)
			}
			row := documentRowOf(t, history, 2)
			for _, want := range []string{cause, "Cost re-calculated", `<span class="font-medium">Changed</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span>`} {
				if !strings.Contains(row, want) {
					t.Errorf("the re-cost row is missing %q", want)
				}
			}
			for _, absent := range []string{"admin", ">Session</span>", "Who and how weren't recorded"} {
				if strings.Contains(row, absent) {
					t.Errorf("the re-cost row names a user: it shows %q", absent)
				}
			}
			version := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d/history/2", sale.ID), nil, root).Body.String()
			for _, want := range []string{cause, "Cost re-calculated", `<p class="text-sm">Version 2</p>`, "<bdi>$</bdi>&nbsp;15.00"} {
				if !strings.Contains(version, want) {
					t.Errorf("the version page is missing %q", want)
				}
			}
			for page, body := range map[string]string{"history": history, "version": version} {
				for _, cost := range costs {
					if strings.Contains(body, cost) {
						t.Errorf("the %s page shows the cost %s", page, cost)
					}
				}
			}
		})
	}
}

func TestOnlyAReCostVersionSaysACostWasRecalculated(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, p2, sales := s.workedExample(t)
	if _, err := s.sales.Edit(t.Context(), s.actor(t), sales[0].ID, ledger.SaleEdit{
		Version: sales[0].Version, Sale: ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}},
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("an edit's own version shows the change and no re-cost", func(t *testing.T) {
		history := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d/history", sales[0].ID), nil, root).Body.String()
		row := documentRowOf(t, history, 2)
		if !strings.Contains(row, "Quantity") {
			t.Error("the edit row does not show the quantity change")
		}
		if strings.Contains(row, "Cost re-calculated") {
			t.Error("the edit row says a cost was re-calculated")
		}
		version := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d/history/2", sales[0].ID), nil, root).Body.String()
		if strings.Contains(version, "Cost re-calculated") {
			t.Error("the edit's version page says a cost was re-calculated")
		}
	})
	t.Run("a sale re-costed by a purchase edit says so", func(t *testing.T) {
		s.editPurchase(t, p2.ID, p2.Version, ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "12.00")}})
		history := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d/history", sales[1].ID), nil, root).Body.String()
		if row := documentRowOf(t, history, 2); !strings.Contains(row, "Cost re-calculated") {
			t.Error("the re-cost row does not say a cost was re-calculated")
		}
	})
}

func TestTheWordsForASaleEditAndVoid(t *testing.T) {
	for name, want := range map[string]string{"sale.edit": "Edited", "sale.void": "Voided", "sale.restore": "Restored", "purchase.restore": "Restored"} {
		if got := causeOf(name); got != want {
			t.Errorf("causeOf(%q) = %q, want %q", name, got, want)
		}
	}
	tests := []struct {
		name, action, want string
	}{
		{"an edited sale", "sale.edit", "Re-cost by the edit of "},
		{"a voided sale", "sale.void", "Re-cost by the void of "},
		{"a restored sale", "sale.restore", "Re-cost by the restore of "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			by := ledger.RecostBy{Resource: "sales", ResourceID: 7, Version: 2, Action: catalog.VersionAction{Name: tt.action}}
			parts := recostSentence(document{documentKind: purchaseDocs, ID: 9}, by)
			if len(parts) != 2 || parts[0].Text != tt.want || parts[1].Text != "Sale #0007" || parts[1].Href != "/sales/7/history/2" {
				t.Errorf("recostSentence = %+v, want %q then a link to Sale #0007 at version 2", parts, tt.want)
			}
		})
	}
}

func TestAVoidedThenRestoredDocumentSaysSoInItsHistory(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	voidedPurchase := s.mustVoidPurchase(t, p.ID, p.Version)
	if _, err := s.purchases.Restore(t.Context(), s.actor(t), p.ID, voidedPurchase.Version); err != nil {
		t.Fatal(err)
	}
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	voidedSale := s.mustVoidSale(t, sale.ID, sale.Version)
	if _, err := s.sales.Restore(t.Context(), s.actor(t), sale.ID, voidedSale.Version); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, path string
	}{
		{"a purchase", fmt.Sprintf("/purchases/%d/history", p.ID)},
		{"a sale", fmt.Sprintf("/sales/%d/history", sale.ID)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			history := s.do(t, http.MethodGet, tt.path, nil, root).Body.String()
			if got := strings.Join(versionAnchors(history), ","); got != "3,2,1" {
				t.Fatalf("history lists versions %s, want 3,2,1", got)
			}
			for n, want := range map[int64][]string{
				2: {"Voided by ", `<span class="font-medium">Voided</span> <time datetime="`, "Removed"},
				3: {"Restored by ", `title="admin"`, `<span class="font-medium">Restored</span>`, "Restored</span> <span class=\"font-mono\"><bdi dir=\"auto\">LMP</bdi>", "1 line"},
			} {
				row := documentRowOf(t, history, n)
				for _, w := range append(want, tt.path+"/"+strconv.FormatInt(n, 10)) {
					if !strings.Contains(row, w) {
						t.Errorf("version %d's row is missing %q", n, w)
					}
				}
			}
			if row := documentRowOf(t, history, 3); strings.Contains(row, "Changed") || strings.Contains(row, "Voided") {
				t.Error("the restore row says Changed or Voided")
			}
			version := s.do(t, http.MethodGet, tt.path+"/3", nil, root).Body.String()
			for _, want := range []string{"Restored by ", `<span class="font-medium">Restored</span>`} {
				if !strings.Contains(version, want) {
					t.Errorf("the version page is missing %q", want)
				}
			}
		})
	}
}

func TestASaleRecostedByARestoreSaysSoWithoutItsCost(t *testing.T) {
	// Each case voids a document and restores it, and returns the sale that
	// both re-cost, version 3 of it, and the words that name the restore.
	tests := []struct {
		name  string
		set   func(t *testing.T, s *testSite) (saleID int64, by string)
		costs []string
	}{
		{"by a purchase restore", func(t *testing.T, s *testSite) (int64, string) {
			lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
			s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
			p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "11.00")}})
			sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
			voided := s.mustVoidPurchase(t, p2.ID, p2.Version)
			if _, err := s.purchases.Restore(t.Context(), s.actor(t), p2.ID, voided.Version); err != nil {
				t.Fatal(err)
			}
			return sale.ID, fmt.Sprintf(`Re-cost by the restore of <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase %s</a>`,
				p2.ID, voided.Version+1, purchaseNumber(p2.ID))
		}, []string{"20.00", "21.14"}},
		{"by a sale restore", func(t *testing.T, s *testSite) (int64, string) {
			_, _, sales := s.workedExample(t)
			voided := s.mustVoidSale(t, sales[0].ID, sales[0].Version)
			if _, err := s.sales.Restore(t.Context(), s.actor(t), sales[0].ID, voided.Version); err != nil {
				t.Fatal(err)
			}
			return sales[2].ID, fmt.Sprintf(`Re-cost by the restore of <a href="/sales/%d/history/%d" class="link link-hover font-medium">Sale %s</a>`,
				sales[0].ID, voided.Version+1, saleNumber(sales[0].ID))
		}, []string{"31.71", "31.72", "21.15", "21.14"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			_, root := s.setUp(t)
			id, by := tt.set(t, s)
			history := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d/history", id), nil, root).Body.String()
			version := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d/history/3", id), nil, root).Body.String()
			if row := documentRowOf(t, history, 3); !strings.Contains(row, by) || !strings.Contains(row, "Cost re-calculated") {
				t.Errorf("the re-cost row is missing %q or the re-cost", by)
			}
			if !strings.Contains(version, by) {
				t.Errorf("the version page is missing %q", by)
			}
			for page, body := range map[string]string{"history": history, "version": version} {
				for _, cost := range tt.costs {
					if strings.Contains(body, cost) {
						t.Errorf("the %s page shows the cost %s", page, cost)
					}
				}
				if strings.Contains(body, "a change to") {
					t.Errorf("the %s page says a change to", page)
				}
			}
		})
	}
}
