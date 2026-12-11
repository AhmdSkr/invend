package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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
	row, _, _ = strings.Cut(row, "data-feed-more-template")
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
	t.Parallel()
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
		"History of purchase #0001 · Invend", fmt.Sprintf(`<li><a href="/purchases/%d">Purchase #0001</a></li>`, id), "4</span> versions",
		`<li>History</li>`, `History of Purchase&nbsp;<span class="tabular-nums">#0001</span>`, `Back to Purchase&nbsp;#0001`, `<span class="sr-only">Version </span>v4`, `<del dir="auto"`,
		`<span class="whitespace-nowrap">Session</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("history is missing %q", want)
		}
	}
	tests := []struct {
		n    int64
		want []string
	}{
		{n: 4, want: []string{`<span class="font-semibold">Voided</span> by `, `title="admin"`, "Changes from v3", `<span class="font-medium">Voided</span> <time datetime="`}},
		{n: 3, want: []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from v2",
			`<span class="font-medium">Removed</span> <span class="font-mono"><bdi dir="auto">BLB</bdi></span> <bdi dir="auto">Bulb</bdi>`,
			`2&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span> × <bdi>$</bdi>&nbsp;4.00`,
			`<span class="font-medium">Added</span> <span class="font-mono"><bdi dir="auto">CBL</bdi></span> <bdi dir="auto">Cable</bdi>`,
			`5&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">m</bdi></span> × <bdi>$</bdi>&nbsp;1.50`,
		}},
		{n: 2, want: []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from v1", `<dt class="text-base-content/60">Supplier</dt>`, "</span>Acme</del>", "</span>Bolt &amp; Co</ins>",
			`<span class="font-medium">Changed</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span>`,
			`<dt class="text-base-content/60">Unit cost</dt>`, "</span>$" + noBreakSpace + "10.00</del>", "</span>$" + noBreakSpace + "12.00</ins>",
		}},
		{n: 1, want: []string{
			`<span class="font-semibold">Created</span> by `, "Created with",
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
			view := fmt.Sprintf(`<a href="/purchases/%d/history/%d" class="link link-hover shrink-0 whitespace-nowrap text-sm">View version`, id, tt.n)
			if !strings.Contains(row, view) {
				t.Errorf("v%d has no link to its page", tt.n)
			}
		})
	}
	t.Run("a user who is not root sees it too", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path, nil, clerk)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<span class="font-semibold">Voided</span> by `) {
			t.Errorf("GET %s as a clerk = %d", path, rec.Code)
		}
	})
}

func TestPurchaseHistoryPagesByTwenty(t *testing.T) {
	t.Parallel()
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
	if row := documentRowOf(t, first, 2); !strings.Contains(row, "Changes from v1") || !strings.Contains(row, "</span>Note 2</ins>") {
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
	t.Parallel()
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
			"Changes from <span class=\"font-mono\">v1</span>", `<dt class="text-base-content/60">Unit cost</dt>`, `<span class="font-semibold">Edited</span> by `,
			link(1, "prev"), link(3, "next"), fmt.Sprintf(`href="/purchases/%d/history#v2"`, id),
			fmt.Sprintf(`<a href="/purchases/%d" class="btn btn-sm">Go to the current receipt</a>`, id),
			`<link rel="stylesheet" media="print" href="/static/receipt-print.`,
			`<span class="badge badge-neutral badge-soft font-mono">Version 2</span>`, `<li>v2</li>`, `class="alert alert-info alert-soft alert-vertical sm:alert-horizontal no-print"`, `Print</button>`,
		}, absent: []string{"CBL", `font-semibold">Voided</span> by`}},
		{n: 1, want: []string{"First version", "Previous</button>", `<bdi dir="auto">Acme</bdi>`, "<bdi>$</bdi>&nbsp;10.00"}, absent: []string{`rel="prev"`}},
		{n: 4, want: []string{
			"This is the current version", `<span class="badge badge-error badge-soft">Voided</span>`, "Next<svg", `rel="prev"`, `<span class="font-semibold">Voided</span> by `,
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
	t.Parallel()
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
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	for receipt, link := range map[string][2]string{
		purchasePath(p.ID): {purchasePath(p.ID) + "/history", "btn btn-sm gap-1.5 hidden sm:inline-flex"},
		salePath(sale.ID):  {salePath(sale.ID) + "/history", "btn btn-sm gap-1.5"},
	} {
		history := link[0]
		body := s.do(t, http.MethodGet, receipt, nil, root).Body.String()
		if !strings.Contains(body, `<a href="`+history+`" class="btn btn-sm gap-1.5`) {
			t.Errorf("%s does not link to %s", receipt, history)
		}
		if rec := s.do(t, http.MethodGet, history, nil, root); rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d", history, rec.Code)
		}
	}
}

func TestASaleRecostedByAnEditSaysSoWithoutItsCost(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, p2, sales := s.workedExample(t)
	s.editPurchase(t, p2.ID, p2.Version, ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "12.00")}})
	cause := fmt.Sprintf(`<span class="font-semibold">Re-cost</span> by the edit of <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase %s</a>`,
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
	t.Parallel()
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
	t.Parallel()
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

func TestTheHistoryPageTitlesItsBarAndDropsTheLocationSentence(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	body := s.do(t, http.MethodGet, fmt.Sprintf("/purchases/%d/history", p.ID), nil, root).Body.String()
	for _, want := range []string{
		fmt.Sprintf(`truncate">History of Purchase %s</h1>`, purchaseNumber(p.ID)), "Every version of this purchase, newest first.</p>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the history is missing %q", want)
		}
	}
	if strings.Contains(body, "where they were") {
		t.Error("the history still says where they were")
	}
}

func TestARefundOrReturnThatWroteAVersionSaysWhenItVoidedTheDocument(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, resource, action, want string
	}{
		{"a created refund", "refunds", "refund.create", ""},
		{"a voided refund", "refunds", "refund.void", " voided"},
		{"a created return", "returns", "return.create", ""},
		{"a voided return", "returns", "return.void", " voided"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			by := ledger.RecostBy{Resource: tt.resource, ResourceID: 2, Version: 3, Action: catalog.VersionAction{Name: tt.action}}
			parts := recostSentence(document{documentKind: saleDocs, ID: 1}, by)
			wantLen := 1
			if tt.want != "" {
				wantLen = 2
			}
			if len(parts) != wantLen || parts[0].Href == "" || (wantLen == 2 && parts[1].Text != tt.want) {
				t.Errorf("recostSentence = %+v, want a link then %q", parts, tt.want)
			}
		})
	}
}

func TestAVoidedThenRestoredDocumentSaysSoInItsHistory(t *testing.T) {
	t.Parallel()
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
				2: {`<span class="font-semibold">Voided</span> by `, `<span class="font-medium">Voided</span> <time datetime="`, "Removed"},
				3: {`<span class="font-semibold">Restored</span> by `, `title="admin"`, `<span class="font-medium">Restored</span>`, "Restored</span> <span class=\"font-mono\"><bdi dir=\"auto\">LMP</bdi>"},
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
			for _, want := range []string{`<span class="font-semibold">Restored</span> by `, `<span class="font-medium">Restored</span>`} {
				if !strings.Contains(version, want) {
					t.Errorf("the version page is missing %q", want)
				}
			}
		})
	}
}

func TestASaleRecostedByARestoreSaysSoWithoutItsCost(t *testing.T) {
	t.Parallel()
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
			return sale.ID, fmt.Sprintf(`<span class="font-semibold">Re-cost</span> by the restore of <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase %s</a>`,
				p2.ID, voided.Version+1, purchaseNumber(p2.ID))
		}, []string{"20.00", "21.14"}},
		{"by a sale restore", func(t *testing.T, s *testSite) (int64, string) {
			_, _, sales := s.workedExample(t)
			voided := s.mustVoidSale(t, sales[0].ID, sales[0].Version)
			if _, err := s.sales.Restore(t.Context(), s.actor(t), sales[0].ID, voided.Version); err != nil {
				t.Fatal(err)
			}
			return sales[2].ID, fmt.Sprintf(`<span class="font-semibold">Re-cost</span> by the restore of <a href="/sales/%d/history/%d" class="link link-hover font-medium">Sale %s</a>`,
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

// wantRecostBy checks the history page of a later sale, at its versions
// from the newest down, for a re-cost row that names by, the action's own
// document, each with its sentence.
func wantRecostBy(t *testing.T, history string, versions []int64, sentences []string) {
	t.Helper()
	for i, n := range versions {
		row := documentRowOf(t, history, n)
		for _, want := range []string{sentences[i], "Cost re-calculated"} {
			if !strings.Contains(row, want) {
				t.Errorf("v%d's row is missing %q", n, want)
			}
		}
		for _, absent := range []string{`<dt class="text-base-content/60">Refunded</dt>`, "admin", ">Session</span>"} {
			if strings.Contains(row, absent) {
				t.Errorf("v%d's row shows %q", n, absent)
			}
		}
	}
}

func TestASaleRecostedByARefundSaysItWasRecostedByIt(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	// The later sale is dated after the refund, which brings lamps back at the
	// first purchase's cost, so changing the refund changes what the later sale
	// cost.
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	parent := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "15.00")}})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "20.00")}})
	later := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "30.00")}})
	made := s.refund(t, parent.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	// A new refund is dated after every sale, so the later sale is moved after
	// it.
	s.moveSaleTo(t, later.ID, time.Now().Add(time.Hour))
	edited, err := s.refunds.Edit(t.Context(), s.actor(t), made.ID, made.Version, ledger.EditRefund{
		Lines: []ledger.NewRefundLine{{SaleLineNo: 1, Quantity: 3}},
	})
	if err != nil {
		t.Fatalf("edit refund %d: %v", made.ID, err)
	}
	if _, err := s.refunds.Void(t.Context(), s.actor(t), made.ID, edited.Version); err != nil {
		t.Fatalf("void refund %d: %v", made.ID, err)
	}

	by := func(cause string, version int64) string {
		return fmt.Sprintf(`<span class="font-semibold">Re-cost</span> by %s <a href="/sales/%d/refunds/%d/history/%d" class="link link-hover font-medium">Refund #%04d</a>`,
			cause, parent.ID, made.ID, version, made.ID)
	}
	history := s.do(t, http.MethodGet, salePath(later.ID)+"/history", nil, root).Body.String()
	if got := strings.Join(versionAnchors(history), ","); got != "4,3,2,1" {
		t.Fatalf("history lists versions %s, want 4,3,2,1", got)
	}
	wantRecostBy(t, history, []int64{3, 4}, []string{by("the edit of", 2), by("the void of", 3)})
	version := s.do(t, http.MethodGet, salePath(later.ID)+"/history/4", nil, root).Body.String()
	if want := by("the void of", 3); !strings.Contains(version, want) {
		t.Errorf("the version page is missing %q", want)
	}
	if strings.Contains(history, fmt.Sprintf("/sales/%d/refunds/", later.ID)) {
		t.Errorf("the history links to a refund of sale %d", later.ID)
	}
}

func TestASaleRecostedByAReturnSaysItWasRecostedByIt(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	// Two earlier sales and a purchase make the IDs of the return's purchase
	// and of the re-costed sale differ.
	filler := s.addItem(t, catalog.NewItem{SKU: "FLR", Name: "Filler", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(filler, 2, "1.00")}})
	for range 2 {
		s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(filler, 1, "2.00")}})
	}
	_, purchases, sale := s.recostedReturnExample(t)
	made := s.returnGoods(t, purchases[0].ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 5})
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
		t.Fatalf("void return %d: %v", made.ID, err)
	}

	by := func(cause string, version int64) string {
		return fmt.Sprintf(`<span class="font-semibold">Re-cost</span> by %s <a href="/purchases/%d/returns/%d/history/%d" class="link link-hover font-medium">Return #%04d</a>`,
			cause, purchases[0].ID, made.ID, version, made.ID)
	}
	history := s.do(t, http.MethodGet, salePath(sale.ID)+"/history", nil, root).Body.String()
	if got := strings.Join(versionAnchors(history), ","); got != "4,3,2,1" {
		t.Fatalf("history lists versions %s, want 4,3,2,1", got)
	}
	wantRecostBy(t, history, []int64{3, 4}, []string{by("the creation of", 1), by("the void of", 2)})
	if strings.Contains(history, fmt.Sprintf("/purchases/%d/returns/", sale.ID)) {
		t.Errorf("the history links to a return of purchase %d", sale.ID)
	}
}

func TestAVersionSentenceSetsItsVerbApart(t *testing.T) {
	t.Parallel()
	link := sentencePart{Text: "Purchase #0002", Href: "/purchases/2/history/2"}
	tests := []struct {
		name  string
		verb  []sentencePart
		lead  string
		parts []sentencePart
	}{
		{name: "a verb then a name", verb: []sentencePart{{Text: "Edited by "}, {Text: "admin"}}, lead: "Edited", parts: []sentencePart{{Text: " by "}, {Text: "admin"}}},
		{name: "a verb alone", verb: []sentencePart{{Text: "Created"}}, lead: "Created", parts: []sentencePart{{Text: ""}}},
		{name: "a verb then a link", verb: []sentencePart{{Text: "Re-cost by the void of "}, link}, lead: "Re-cost", parts: []sentencePart{{Text: " by the void of "}, link}},
		{name: "a link alone", verb: []sentencePart{link}, parts: []sentencePart{link}},
		{name: "nothing", verb: nil, parts: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := documentRow{feedRow: feedRow{Verb: tt.verb}}.Headline()
			if got.Lead != tt.lead || !slices.Equal(got.Parts, tt.parts) {
				t.Errorf("Headline() = %+v, want lead %q and parts %+v", got, tt.lead, tt.parts)
			}
		})
	}
}
