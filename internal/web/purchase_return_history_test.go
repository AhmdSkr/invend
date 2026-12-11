package web

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// returnedPurchases buys 3 lamps at 10.00 and then 4 at 11.00, and sells 2.
// The first return, of the second purchase, is made with 1 lamp and a note,
// edited to 2 lamps and another note, and voided: three versions. The second,
// of the same purchase, is made with 1 lamp, and the purchase is voided and
// restored: three versions, the last two made by the purchase. It returns the
// purchases, the two returns and the version of the second purchase that
// voided it.
func (s *testSite) returnedPurchases(t *testing.T) (purchases []ledger.Purchase, first, second ledger.PurchaseReturn, purchaseVoid int64) {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p1 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "11.00")}})
	s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	first = s.returnGoods(t, p2.ID, "wrong lamps", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	edited, err := s.purchaseReturns.Edit(t.Context(), s.actor(t), first.ID, first.Version, ledger.EditPurchaseReturn{
		Note: "wrong lamps sent", Lines: []ledger.NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}},
	})
	if err != nil {
		t.Fatalf("edit return %d: %v", first.ID, err)
	}
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), first.ID, edited.Version); err != nil {
		t.Fatalf("void return %d: %v", first.ID, err)
	}
	second = s.returnGoods(t, p2.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	current, err := s.purchases.Get(t.Context(), p2.ID)
	if err != nil {
		t.Fatalf("read purchase %d: %v", p2.ID, err)
	}
	voided := s.mustVoidPurchase(t, p2.ID, current.Version)
	if _, err := s.purchases.Restore(t.Context(), s.actor(t), p2.ID, voided.Version); err != nil {
		t.Fatalf("restore purchase %d: %v", p2.ID, err)
	}
	return []ledger.Purchase{p1, p2}, first, second, voided.Version
}

func TestPurchaseReturnHistoryListsEachVersionWithWhoHowAndWhat(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	purchases, first, _, _ := s.returnedPurchases(t)
	path := purchaseReturnPath(purchases[1].ID, first.ID) + "/history"

	body := s.do(t, http.MethodGet, path, nil, root).Body.String()
	if got := strings.Join(versionAnchors(body), ","); got != "3,2,1" {
		t.Fatalf("history lists versions %s, want 3,2,1", got)
	}
	for _, want := range []string{
		"History of return #0001 · Invend", `<li><a href="/purchases">Purchases</a></li>`, `<li><a href="/purchases/2">Purchase #0002</a></li>`,
		`<li><a href="/purchases/2/returns/1">Return #0001</a></li>`, "3</span> versions",
		`<li>History</li>`, `History of Return&nbsp;<span class="tabular-nums">#0001</span>`, `Back to Return&nbsp;#0001`, `<span class="sr-only">Version </span>v3`, `<del dir="auto"`,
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
			`2&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span> × <bdi>$</bdi>&nbsp;11.00`,
		}},
		{n: 2, want: []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from v1", `<dt class="text-base-content/60">Note</dt>`, "</span>wrong lamps</del>", "</span>wrong lamps sent</ins>",
			`<span class="font-medium">Changed</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span>`,
			`<dt class="text-base-content/60">Quantity</dt>`, "</span>1 pcs</del>", "</span>2 pcs</ins>",
		}},
		{n: 1, want: []string{
			`<span class="font-semibold">Created</span> by `, "Created with",
			`<span class="font-medium">Added</span> <span class="font-mono"><bdi dir="auto">LMP</bdi></span> <bdi dir="auto">Desk lamp</bdi>`,
			`1&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span> × <bdi>$</bdi>&nbsp;11.00`,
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
			view := fmt.Sprintf(`<a href="/purchases/2/returns/1/history/%d" class="link link-hover shrink-0 whitespace-nowrap text-sm">View version`, tt.n)
			if !strings.Contains(row, view) {
				t.Errorf("v%d has no link to its page", tt.n)
			}
		})
	}
	t.Run("it shows no cost", func(t *testing.T) {
		for _, cost := range []string{"10.00", "15.00", "20.00", "Cost"} {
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

func TestPurchaseReturnHistoryNamesTheVoidAndRestoreOfItsPurchase(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	purchases, _, second, purchaseVoid := s.returnedPurchases(t)
	path := purchaseReturnPath(purchases[1].ID, second.ID) + "/history"

	body := s.do(t, http.MethodGet, path, nil, root).Body.String()
	if got := strings.Join(versionAnchors(body), ","); got != "3,2,1" {
		t.Fatalf("history lists versions %s, want 3,2,1", got)
	}
	voided := fmt.Sprintf(`<span class="font-semibold">Voided</span> with <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase #%04d</a>`, purchases[1].ID, purchaseVoid, purchases[1].ID)
	restored := fmt.Sprintf(`<span class="font-semibold">Restored</span> with <a href="/purchases/%d/history/%d" class="link link-hover font-medium">Purchase #%04d</a>`, purchases[1].ID, purchaseVoid+1, purchases[1].ID)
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
					t.Errorf("version %d's row shows %q, though the purchase made it", n, absent)
				}
			}
		}
	}
	version := s.do(t, http.MethodGet, path+"/2", nil, root).Body.String()
	if !strings.Contains(version, voided) {
		t.Errorf("the version page is missing %q", voided)
	}
}

func TestPurchaseReturnVersionPagesAreReadOnly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	purchases, first, _, _ := s.returnedPurchases(t)
	history := purchaseReturnPath(purchases[1].ID, first.ID) + "/history"

	tests := []struct {
		n    int
		want []string
	}{
		{n: 1, want: []string{
			"v1 of return #0001 · Invend", "First version", `<span class="font-semibold">Created</span> by `, `<span class="font-medium">Added</span>`,
			`<button type="button" class="btn btn-sm join-item gap-1" disabled>`, `href="` + history + `/2" class="btn btn-sm join-item gap-1" rel="next"`,
		}},
		{n: 2, want: []string{
			`<span class="font-semibold">Edited</span> by `, "Changes from <span class=\"font-mono\">v1</span>", "</span>wrong lamps sent</ins>", "</span>2 pcs</ins>",
			`href="` + history + `/1" class="btn btn-sm join-item gap-1" rel="prev"`, `href="` + history + `/3" class="btn btn-sm join-item gap-1" rel="next"`,
			`<li><a href="/purchases/2/returns/1/history">History</a></li>`, "version 2 of 3",
			`<span class="badge badge-neutral badge-soft font-mono">Version 2</span>`, `<li>v2</li>`, `class="alert alert-info alert-soft alert-vertical sm:alert-horizontal no-print"`, `Print</button>`,
		}},
		{n: 3, want: []string{`<span class="font-semibold">Voided</span> by `, "This is the current version", `href="/purchases/2/returns/1" class="btn btn-sm">Open the receipt</a>`}},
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

func TestPurchaseReturnVersionShowsTheReceiptAsItWas(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	purchases, first, _, _ := s.returnedPurchases(t)
	history := purchaseReturnPath(purchases[1].ID, first.ID) + "/history"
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
			`<p class="text-sm">Version 1</p>`, `aria-label="Return #0001"`, `<bdi dir="auto">LMP</bdi>`, `<bdi dir="auto">Desk lamp</bdi>`,
			qty(1), "<bdi>$</bdi>&nbsp;11.00", `<bdi dir="auto">wrong lamps</bdi>`, `href="/purchases/2" class="link">Purchase #0002</a>`,
			`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`, `id="receipt-print"`,
			"You are viewing", `Go to the current receipt</a>`,
		}, absent: []string{"receipt-voided", "wrong lamps sent", "22.00"}},
		{n: 2, want: []string{
			`<p class="text-sm">Version 2</p>`, qty(2), "<bdi>$</bdi>&nbsp;11.00", "<bdi>$</bdi>&nbsp;22.00", `<bdi dir="auto">wrong lamps sent</bdi>`,
		}, absent: []string{"receipt-voided", qty(1)}},
		{n: 3, want: []string{
			`<p class="text-sm">Version 3</p>`, `<p class="receipt-voided">`, qty(2), "<bdi>$</bdi>&nbsp;22.00", `<bdi dir="auto">wrong lamps sent</bdi>`,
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
			for _, absent := range append(tt.absent, "10.00", "confirm-void", "<dialog") {
				if strings.Contains(body, absent) {
					t.Errorf("page shows %q", absent)
				}
			}
			head, _, _ := strings.Cut(body, "</header>")
			_, buttons, _ := strings.Cut(head, `class="no-print flex items-center gap-2">`)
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

func TestPurchaseReturnHistoryOfAnUnknownReturnOrVersionIsNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	purchases, first, _, _ := s.returnedPurchases(t)
	own := purchaseReturnPath(purchases[1].ID, first.ID)
	for _, path := range []string{
		own + "/history/4", own + "/history/0", own + "/history/01", own + "/history/abc",
		purchaseReturnPath(purchases[1].ID, 99) + "/history", purchaseReturnPath(purchases[1].ID, 99) + "/history/1",
		purchaseReturnPath(purchases[0].ID, first.ID) + "/history", purchaseReturnPath(purchases[0].ID, first.ID) + "/history/1",
		purchaseReturnPath(99, first.ID) + "/history", "/purchases/2/returns/0/history", "/purchases/2/returns/01/history", "/purchases/2/returns/abc/history",
	} {
		t.Run(path, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, http.MethodGet, path, nil, root), root)
		})
	}
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, own+"/history", nil, ""), "/sign-in")
	})
}

func TestThePurchaseReturnPageLinksToItsHistory(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, first, second, _ := s.returnedPurchases(t)
	// The first return is voided, the second live: both link to it.
	for _, r := range []ledger.PurchaseReturn{first, second} {
		path := purchaseReturnPath(r.PurchaseID, r.ID)
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		if want := `<a href="` + path + `/history" class="btn btn-sm gap-1.5 hidden sm:inline-flex">`; !strings.Contains(body, want) {
			t.Errorf("%s does not link to its history", path)
		}
		if rec := s.do(t, http.MethodGet, path+"/history", nil, root); rec.Code != http.StatusOK {
			t.Errorf("GET %s/history = %d", path, rec.Code)
		}
	}
}

func TestAPurchaseReturnedByAReturnSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	purchases, first, _, _ := s.returnedPurchases(t)

	history := s.do(t, http.MethodGet, purchasePath(purchases[1].ID)+"/history", nil, root).Body.String()
	if got := strings.Join(versionAnchors(history), ","); got != "7,6,5,4,3,2,1" {
		t.Fatalf("history lists versions %s, want 7,6,5,4,3,2,1", got)
	}
	// The line was returned 0 to 1, then 1 to 2 by the edit, then 2 to 0 by
	// the void.
	for n, change := range map[int64][3]string{2: {"1", "0", "1"}, 3: {"2", "1", "2"}, 4: {"3", "2", "0"}} {
		row := documentRowOf(t, history, n)
		by := fmt.Sprintf(`<a href="/purchases/%d/returns/%d/history/%s" class="link link-hover font-medium">Return #%04d</a>`,
			purchases[1].ID, first.ID, change[0], first.ID)
		for _, want := range []string{by, `<dt class="text-base-content/60">Returned</dt>`, "</span>" + change[1] + "</del>", "</span>" + change[2] + "</ins>"} {
			if !strings.Contains(row, want) {
				t.Errorf("v%d's row is missing %q", n, want)
			}
		}
		for _, absent := range []string{"Re-cost</span>", "admin", ">Session</span>", "Who and how weren't recorded"} {
			if strings.Contains(row, absent) {
				t.Errorf("v%d's row shows %q", n, absent)
			}
		}
	}
	version := s.do(t, http.MethodGet, purchasePath(purchases[1].ID)+"/history/2", nil, root).Body.String()
	if want := fmt.Sprintf(`href="/purchases/%d/returns/%d/history/1"`, purchases[1].ID, first.ID); !strings.Contains(version, want) {
		t.Errorf("the version page does not link to the return's version: want %q", want)
	}
}

func TestAnEditedPurchaseStillSaysItsOwnWordsWhenItHasAReturn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	purchases, _, _, _ := s.returnedPurchases(t)
	history := s.do(t, http.MethodGet, purchasePath(purchases[1].ID)+"/history", nil, root).Body.String()
	for n, want := range map[int64]string{1: `<span class="font-semibold">Created</span> by `, 6: `<span class="font-semibold">Voided</span> by `, 7: `<span class="font-semibold">Restored</span> by `} {
		if row := documentRowOf(t, history, n); !strings.Contains(row, want) || strings.Contains(row, "Return #") {
			t.Errorf("v%d's row does not read %q alone", n, want)
		}
	}
}
