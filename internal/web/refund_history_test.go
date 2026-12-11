package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// refundedSales is the worked example's sales of 2, 3 and 2 lamps with two
// refunds. The first, of the first sale, is made with 1 lamp and a note,
// edited to 2 lamps and another note, and voided: three versions. The second,
// of the second sale, is made with 1 lamp, and the sale it belongs to is
// voided and restored: three versions, the last two made by the sale. It
// returns the sales, the two refunds and the version of the second sale that
// voided it.
func (s *testSite) refundedSales(t *testing.T) (sales []ledger.Sale, first, second ledger.Refund, saleVoid int64) {
	t.Helper()
	_, _, sales = s.workedExample(t)
	first = s.refund(t, sales[0].ID, "damaged", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	edited, err := s.refunds.Edit(t.Context(), s.actor(t), first.ID, first.Version, ledger.EditRefund{
		Note: "damaged in transit", Lines: []ledger.NewRefundLine{{SaleLineNo: 1, Quantity: 2}},
	})
	if err != nil {
		t.Fatalf("edit refund %d: %v", first.ID, err)
	}
	if _, err := s.refunds.Void(t.Context(), s.actor(t), first.ID, edited.Version); err != nil {
		t.Fatalf("void refund %d: %v", first.ID, err)
	}
	second = s.refund(t, sales[1].ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	current, err := s.sales.Get(t.Context(), sales[1].ID)
	if err != nil {
		t.Fatalf("read sale %d: %v", sales[1].ID, err)
	}
	voided := s.mustVoidSale(t, sales[1].ID, current.Version)
	if _, err := s.sales.Restore(t.Context(), s.actor(t), sales[1].ID, voided.Version); err != nil {
		t.Fatalf("restore sale %d: %v", sales[1].ID, err)
	}
	return sales, first, second, voided.Version
}

func TestRefundHistoryListsEachVersionWithWhoHowAndWhat(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	sales, first, _, _ := s.refundedSales(t)
	path := refundPath(sales[0].ID, first.ID) + "/history"

	body := s.do(t, http.MethodGet, path, nil, root).Body.String()
	if got := strings.Join(versionAnchors(body), ","); got != "3,2,1" {
		t.Fatalf("history lists versions %s, want 3,2,1", got)
	}
	for _, want := range []string{
		"History of refund #0001 · Invend", `<li><a href="/sales">Sales</a></li>`, `<li><a href="/sales/1">Sale #0001</a></li>`,
		`<li><a href="/sales/1/refunds/1">Refund #0001</a></li>`, "3</span> versions",
		`<li>History</li>`, `History of Refund&nbsp;<span class="tabular-nums">#0001</span>`, `Back to Refund&nbsp;#0001`, `<span class="sr-only">Version </span>v3`, `<del dir="auto"`,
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
		{n: 3, want: []string{
			`<span class="font-semibold">Voided</span> by `, `title="admin"`, "Changes from v2", `<span class="font-medium">Voided</span> <time datetime="`,
			`<span class="font-medium">Removed</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span> <bdi dir="auto">Desk lamp</bdi>`,
			`2&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span> × <bdi>$</bdi>&nbsp;15.00`,
		}},
		{n: 2, want: []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from v1", `<dt class="text-base-content/60">Note</dt>`, "</span>damaged</del>", "</span>damaged in transit</ins>",
			`<span class="font-medium">Changed</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span>`,
			`<dt class="text-base-content/60">Quantity</dt>`, "</span>1 pcs</del>", "</span>2 pcs</ins>",
		}},
		{n: 1, want: []string{
			`<span class="font-semibold">Created</span> by `, "Created with",
			`<span class="font-medium">Added</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span> <bdi dir="auto">Desk lamp</bdi>`,
			`1&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span> × <bdi>$</bdi>&nbsp;15.00`,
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
			view := fmt.Sprintf(`<a href="/sales/1/refunds/1/history/%d" class="link link-hover shrink-0 whitespace-nowrap text-sm">View version`, tt.n)
			if !strings.Contains(row, view) {
				t.Errorf("v%d has no link to its page", tt.n)
			}
		})
	}
	t.Run("it shows no cost", func(t *testing.T) {
		for _, cost := range []string{"10.00", "11.00", "20.00", "21.14", "Cost"} {
			if strings.Contains(body, cost) {
				t.Errorf("history shows %q", cost)
			}
		}
	})
	t.Run("a user who is not root sees it too", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path, nil, clerk)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `<span class="font-semibold">Voided</span> by `) {
			t.Errorf("GET %s as a clerk = %d", path, rec.Code)
		}
	})
}

func TestRefundHistoryNamesTheVoidAndRestoreOfItsSale(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	sales, _, second, saleVoid := s.refundedSales(t)
	path := refundPath(sales[1].ID, second.ID) + "/history"

	body := s.do(t, http.MethodGet, path, nil, root).Body.String()
	if got := strings.Join(versionAnchors(body), ","); got != "3,2,1" {
		t.Fatalf("history lists versions %s, want 3,2,1", got)
	}
	voided := fmt.Sprintf(`<span class="font-semibold">Voided</span> with <a href="/sales/%d/history/%d" class="link link-hover font-medium">Sale #%04d</a>`, sales[1].ID, saleVoid, sales[1].ID)
	restored := fmt.Sprintf(`<span class="font-semibold">Restored</span> with <a href="/sales/%d/history/%d" class="link link-hover font-medium">Sale #%04d</a>`, sales[1].ID, saleVoid+1, sales[1].ID)
	for n, want := range map[int64][]string{
		3: {restored, `<span class="font-medium">Restored</span>`, `<span class="font-medium">Restored</span> <span class="font-mono"><bdi dir="auto">LMP</bdi>`},
		2: {voided, `<span class="font-medium">Voided</span> <time datetime="`, `<span class="font-medium">Removed</span>`},
		1: {`<span class="font-semibold">Created</span> by `},
	} {
		row := documentRowOf(t, body, n)
		for _, w := range want {
			if !strings.Contains(row, w) {
				t.Errorf("version %d's row is missing %q", n, w)
			}
		}
		if n > 1 {
			for _, absent := range []string{"admin", ">Session</span>", "Who and how weren't recorded", "Changed</span>"} {
				if strings.Contains(row, absent) {
					t.Errorf("version %d's row shows %q, though the sale made it", n, absent)
				}
			}
		}
	}
	version := s.do(t, http.MethodGet, path+"/2", nil, root).Body.String()
	if !strings.Contains(version, voided) {
		t.Errorf("the version page is missing %q", voided)
	}
}

func TestRefundVersionPagesAreReadOnly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	sales, first, _, _ := s.refundedSales(t)
	history := refundPath(sales[0].ID, first.ID) + "/history"

	tests := []struct {
		n    int
		want []string
	}{
		{n: 1, want: []string{
			"v1 of refund #0001 · Invend", "First version", `<span class="font-semibold">Created</span> by `, `<span class="font-medium">Added</span>`,
			`<button type="button" class="btn btn-sm join-item gap-1" disabled>`, `href="` + history + `/2" class="btn btn-sm join-item gap-1" rel="next"`,
		}},
		{n: 2, want: []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from <span class=\"font-mono\">v1</span>", "</span>damaged in transit</ins>", "</span>2 pcs</ins>",
			`href="` + history + `/1" class="btn btn-sm join-item gap-1" rel="prev"`, `href="` + history + `/3" class="btn btn-sm join-item gap-1" rel="next"`,
			`<li><a href="/sales/1/refunds/1/history">History</a></li>`, "version 2 of 3",
			`<span class="badge badge-neutral badge-soft font-mono">Version 2</span>`, `<li>v2</li>`, `class="alert alert-info alert-soft alert-vertical sm:alert-horizontal no-print"`, `Print</button>`,
		}},
		{n: 3, want: []string{`<span class="font-semibold">Voided</span> by `, "This is the current version", `href="/sales/1/refunds/1" class="btn btn-sm">Open the receipt</a>`}},
	}
	for _, tt := range tests {
		t.Run("v"+strconv.Itoa(tt.n), func(t *testing.T) {
			rec := s.do(t, http.MethodGet, history+"/"+strconv.Itoa(tt.n), nil, root)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET = %d", rec.Code)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for _, absent := range []string{"/edit", "/void", "<dialog", "confirm-void", "10.00", "20.00", "Cost"} {
				if strings.Contains(body, absent) {
					t.Errorf("page shows %q", absent)
				}
			}
			for _, form := range formTag.FindAllString(body, -1) {
				if !strings.Contains(form, `action="/sign-out"`) {
					t.Errorf("page has a form %s", form)
				}
			}
		})
	}
}

func TestRefundVersionShowsTheReceiptAsItWas(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	sales, first, _, _ := s.refundedSales(t)
	history := refundPath(sales[0].ID, first.ID) + "/history"
	// qty is the quantity cell of n pieces, as the receipt writes it.
	qty := func(n int) string {
		return fmt.Sprintf(`>%d&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span></td>`, n)
	}

	tests := []struct {
		n      int
		want   []string
		absent []string
	}{
		{n: 1, want: []string{
			`<p class="text-sm">Version 1</p>`, `aria-label="Refund #0001"`, `<bdi dir="auto">LMP</bdi>`, `<bdi dir="auto">Desk lamp</bdi>`,
			qty(1), "<bdi>$</bdi>&nbsp;15.00", `<bdi dir="auto">damaged</bdi>`, `href="/sales/1" class="link">Sale #0001</a>`,
			`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`, `id="receipt-print"`,
			"You are viewing", `Go to the current receipt</a>`,
		}, absent: []string{"receipt-voided", "damaged in transit", "30.00"}},
		{n: 2, want: []string{
			`<p class="text-sm">Version 2</p>`, qty(2), "<bdi>$</bdi>&nbsp;15.00", "<bdi>$</bdi>&nbsp;30.00", `<bdi dir="auto">damaged in transit</bdi>`,
		}, absent: []string{"receipt-voided", qty(1)}},
		{n: 3, want: []string{
			`<p class="text-sm">Version 3</p>`, `<p class="receipt-voided">`, qty(2), "<bdi>$</bdi>&nbsp;30.00", `<bdi dir="auto">damaged in transit</bdi>`,
			"This is the current version", `Open the receipt</a>`,
		}, absent: []string{"You are viewing", qty(1)}},
	}
	for _, tt := range tests {
		t.Run("v"+strconv.Itoa(tt.n), func(t *testing.T) {
			rec := s.do(t, http.MethodGet, history+"/"+strconv.Itoa(tt.n), nil, root)
			body := rec.Body.String()
			if rec.Code != http.StatusOK {
				t.Fatalf("GET = %d", rec.Code)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for _, absent := range append(tt.absent, "Cost", "10.00", "20.00", "confirm-void", "<dialog") {
				if strings.Contains(body, absent) {
					t.Errorf("page shows %q", absent)
				}
			}
			head, _, _ := strings.Cut(body, "</header>")
			_, buttons, _ := strings.Cut(head, `<div class="no-print flex items-center gap-2">`)
			for _, absent := range []string{"History", "Edit", "Void"} {
				if strings.Contains(buttons, absent) {
					t.Errorf("the receipt's buttons offer %q", absent)
				}
			}
			if !strings.Contains(buttons, "Print") {
				t.Error("the receipt's buttons miss Print")
			}
		})
	}
}

func TestRefundHistoryOfAnUnknownRefundOrVersionIsNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	sales, first, _, _ := s.refundedSales(t)
	own := refundPath(sales[0].ID, first.ID)
	for _, path := range []string{
		own + "/history/4", own + "/history/0", own + "/history/01", own + "/history/abc",
		refundPath(sales[0].ID, 99) + "/history", refundPath(sales[0].ID, 99) + "/history/1",
		refundPath(sales[1].ID, first.ID) + "/history", refundPath(sales[1].ID, first.ID) + "/history/1",
		refundPath(99, first.ID) + "/history", "/sales/1/refunds/0/history", "/sales/1/refunds/01/history", "/sales/1/refunds/abc/history",
	} {
		t.Run(path, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, http.MethodGet, path, nil, root), root)
		})
	}
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, own+"/history", nil, ""), "/sign-in")
	})
}

func TestTheRefundPageLinksToItsHistory(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, first, second, _ := s.refundedSales(t)
	// The first refund is voided, the second live: both link to it.
	for _, r := range []ledger.Refund{first, second} {
		path := refundPath(r.SaleID, r.ID)
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		if want := `<a href="` + path + `/history" class="btn btn-sm gap-1.5 hidden sm:inline-flex">`; !strings.Contains(body, want) {
			t.Errorf("%s does not link to its history", path)
		}
		if rec := s.do(t, http.MethodGet, path+"/history", nil, root); rec.Code != http.StatusOK {
			t.Errorf("GET %s/history = %d", path, rec.Code)
		}
	}
}

func TestASaleRefundedByARefundSaysSoWithoutAnyCost(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	sales, first, _, _ := s.refundedSales(t)

	history := s.do(t, http.MethodGet, salePath(sales[0].ID)+"/history", nil, root).Body.String()
	if got := strings.Join(versionAnchors(history), ","); got != "4,3,2,1" {
		t.Fatalf("history lists versions %s, want 4,3,2,1", got)
	}
	for n, refundVersion := range map[int64]int64{2: 1, 3: 2, 4: 3} {
		row := documentRowOf(t, history, n)
		by := fmt.Sprintf(`<a href="/sales/%d/refunds/%d/history/%d" class="link link-hover font-medium">Refund #%04d</a>`,
			sales[0].ID, first.ID, refundVersion, first.ID)
		for _, want := range []string{by, `<dt class="text-base-content/60">Refunded</dt>`} {
			if !strings.Contains(row, want) {
				t.Errorf("v%d's row is missing %q", n, want)
			}
		}
		for _, absent := range []string{"Re-cost</span>", "Cost re-calculated", "admin", ">Session</span>", "Who and how weren't recorded"} {
			if strings.Contains(row, absent) {
				t.Errorf("v%d's row shows %q", n, absent)
			}
		}
	}
	// The line was refunded 0 to 1, then 1 to 2 by the edit, then 2 to 0 by
	// the void.
	for n, change := range map[int64][2]string{2: {"0", "1"}, 3: {"1", "2"}, 4: {"2", "0"}} {
		row := documentRowOf(t, history, n)
		if !strings.Contains(row, ">"+change[0]+"</del>") || !strings.Contains(row, ">"+change[1]+"</ins>") {
			t.Errorf("v%d does not read refunded %s to %s", n, change[0], change[1])
		}
	}
	version := s.do(t, http.MethodGet, salePath(sales[0].ID)+"/history/2", nil, root).Body.String()
	if want := fmt.Sprintf(`href="/sales/%d/refunds/%d/history/1"`, sales[0].ID, first.ID); !strings.Contains(version, want) {
		t.Errorf("the version page does not link to the refund's version: want %q", want)
	}
	for page, body := range map[string]string{"history": history, "version": version} {
		for _, cost := range []string{"20.00", "21.14", "31.72", "Cost"} {
			if strings.Contains(body, cost) {
				t.Errorf("the %s page shows %q", page, cost)
			}
		}
	}
}

func TestAReCostedSaleStillSaysReCostWhenItHasARefund(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, p2, sales := s.workedExample(t)
	s.refund(t, sales[0].ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	s.editPurchase(t, p2.ID, p2.Version, ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "12.00")}})

	history := s.do(t, http.MethodGet, salePath(sales[2].ID)+"/history", nil, root).Body.String()
	want := fmt.Sprintf(`<span class="font-semibold">Re-cost</span> by the edit of <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase %s</a>`,
		p2.ID, p2.Version+1, purchaseNumber(p2.ID))
	row := documentRowOf(t, history, 2)
	if !strings.Contains(row, want) || !strings.Contains(row, "Cost re-calculated") {
		t.Errorf("the re-cost row is missing %q or the re-cost", want)
	}
	if strings.Contains(row, "Refund #") {
		t.Error("the re-cost row names a refund")
	}
}
