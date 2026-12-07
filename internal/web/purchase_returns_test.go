package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// returnGoods makes a return of the purchase purchaseID straight through the
// ledger and returns it, each line being a purchase line number and a
// quantity.
func (s *testSite) returnGoods(t *testing.T, purchaseID int64, note string, lines ...ledger.NewPurchaseReturnLine) ledger.PurchaseReturn {
	t.Helper()
	made, _, err := s.purchaseReturns.Create(t.Context(), s.actor(t), "", ledger.NewPurchaseReturn{PurchaseID: purchaseID, Note: note, Lines: lines})
	if err != nil {
		t.Fatalf("create return: %v", err)
	}
	return made
}

// returnCount is how many returns are stored.
func (s *testSite) returnCount(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM purchase_returns")
}

func TestThePurchaseReturnPage(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "damaged in transit", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	path := purchaseReturnPath(p.ID, made.ID)

	t.Run("a live return shows its purchase, who made it, its note, its lines and its total", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path, nil, root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d: %s", rec.Code, body)
		}
		for _, want := range []string{
			"Return #0001 · Invend", `<li><a href="/purchases">Purchases</a></li>`, `<li><a href="/purchases/1">Purchase #0001</a></li>`,
			`<a href="/purchases/1" class="link">Purchase #0001</a>`, `<time datetime="`, "damaged in transit", `<bdi dir="auto">` + rootName + `</bdi>`,
			`<bdi dir="auto">LMP</bdi>`, `<bdi dir="auto">Desk lamp</bdi>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the page is missing %q", want)
			}
		}
		text := plainText(body)
		for _, want := range []string{"2 pcs", "Unit cost (USD)", "$ 10.00", "$ 20.00"} {
			if !strings.Contains(text, want) {
				t.Errorf("the page does not read %q: %s", want, text)
			}
		}
		for _, absent := range []string{"Voided", "Cost", "Profit", "Average"} {
			if strings.Contains(body, absent) {
				t.Errorf("the page shows %q", absent)
			}
		}
	})
	t.Run("a return prints as a receipt headed with the brand, naming its purchase, with no footer", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		for _, want := range []string{
			`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
			`<span class="sr-only print:not-sr-only">Return </span>#0001</p>`, `aria-label="Return #0001"`,
			`<a href="/purchases/1" class="link">Purchase #0001</a>`,
			`<div class="flex flex-wrap justify-end gap-2 no-print">`,
			`<button type="button" id="receipt-print" class="btn btn-primary btn-sm gap-1.5 no-print" hidden><span class="block size-4"><svg `,
			`<script src="/static/receipt-print.`, `<link rel="stylesheet" media="print" href="/static/receipt-print.`,
			`>Edit</a>`, `>History</a>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the page is missing %q", want)
			}
		}
		for _, absent := range []string{"receipt-voided", `receipt-print-58.`, "onclick", "<style"} {
			if strings.Contains(body, absent) {
				t.Errorf("the page shows %q", absent)
			}
		}
		_, article, _ := strings.Cut(body, `<article class="receipt `)
		article, _, _ = strings.Cut(article, "</article>")
		if strings.Contains(article, "<footer") {
			t.Error("the receipt has a footer")
		}
		// The buttons sit in the header, and the print stylesheet hides them.
		head, _, _ := strings.Cut(body, "</header>")
		_, buttons, _ := strings.Cut(head, `justify-end gap-2 no-print">`)
		for _, want := range []string{"History", "Edit", "Void", "Print"} {
			if !strings.Contains(buttons, want) {
				t.Errorf("the header's no-print buttons miss %q", want)
			}
		}
	})
	t.Run("on 58 mm paper it links the narrower print stylesheet after the wider", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path+"?paper=58", nil, root).Body.String()
		i, j := strings.Index(body, `href="/static/receipt-print.`), strings.Index(body, `href="/static/receipt-print-58.`)
		if i < 0 || j < i {
			t.Errorf("the 58 mm stylesheet is not linked after the 80 mm one (%d, %d)", i, j)
		}
	})
	t.Run("a voided return says so and still shows the lines it held", func(t *testing.T) {
		if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		text := plainText(body)
		for _, want := range []string{"Voided", "2 pcs", "$ 10.00", "Total (USD) $ 20.00"} {
			if !strings.Contains(text, want) {
				t.Errorf("the page does not read %q: %s", want, text)
			}
		}
		if !strings.Contains(body, `<span class="badge badge-error badge-soft">Voided</span> <time datetime="`) {
			t.Error("the voided badge does not carry the date")
		}
		if !strings.Contains(body, `<p class="receipt-voided">`) {
			t.Error("the voided receipt has no mark to print")
		}
		if head, _, _ := strings.Cut(body, "</header>"); strings.Contains(head, ">Edit</a>") || strings.Contains(head, ">Void</button>") {
			t.Error("a voided return offers Edit or Void")
		}
	})
	t.Run("a return of another purchase or none is not found", func(t *testing.T) {
		other := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 1, "10.00")}})
		for _, target := range []string{
			purchaseReturnPath(other.ID, made.ID), purchaseReturnPath(p.ID, 99), purchasePath(p.ID) + "/returns/01",
			purchaseReturnPath(99, 1), purchasePath(p.ID) + "/returns/x",
		} {
			if rec := s.do(t, http.MethodGet, target, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, path, nil, ""), "/sign-in")
	})
}

func TestThePurchaseReceiptShowsItsReturns(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	untouched := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 2, "10.00")}})

	t.Run("a purchase with nothing returned reads as it did", func(t *testing.T) {
		body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
		text := plainText(body)
		for _, absent := range []string{"returned", "Returned", "Net", "Returns"} {
			if strings.Contains(text, absent) {
				t.Errorf("the receipt mentions %q with nothing returned", absent)
			}
		}
		if !strings.Contains(text, "5 pcs") || !strings.Contains(text, "Total (USD) $ 50.00") {
			t.Errorf("the receipt does not read as before: %s", text)
		}
		if !strings.Contains(body, `<a href="/purchases/1/returns/new" class="btn btn-sm">Return</a>`) {
			t.Error("the live receipt has no Return button")
		}
	})

	s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	second := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), second.ID, second.Version); err != nil {
		t.Fatal(err)
	}

	t.Run("a returned line reads bought, returned and net", func(t *testing.T) {
		text := plainText(s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String())
		for _, want := range []string{
			"5 pcs bought, 1 pcs returned, net 4 pcs", "Total (USD) $ 50.00", "Returned (USD) $ 10.00", "Net (USD) $ 40.00",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("the receipt does not read %q: %s", want, text)
			}
		}
	})
	t.Run("the returns are listed by number, date and units, a voided one marked", func(t *testing.T) {
		body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
		for _, want := range []string{
			`<a href="/purchases/1/returns/1" class="link">Return #0001</a></span>`,
			`<a href="/purchases/1/returns/2" class="link">Return #0002</a> <span class="badge badge-error badge-soft">Voided</span>`,
			">1 unit</span>", ">2 units</span>",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the receipt is missing %q", want)
			}
		}
		if got := strings.Count(body, `class="link">Return #`); got != 2 {
			t.Errorf("%d returns listed, want 2", got)
		}
	})
	t.Run("another purchase lists none of them", func(t *testing.T) {
		text := plainText(s.do(t, http.MethodGet, purchasePath(untouched.ID), nil, root).Body.String())
		if strings.Contains(text, "Return #") {
			t.Errorf("the receipt lists a return of another purchase: %s", text)
		}
	})
	t.Run("a voided purchase lists its returns and offers no Return", func(t *testing.T) {
		voided := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
		held := s.returnGoods(t, voided.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
		current := s.mustGetPurchase(t, voided.ID)
		if _, err := s.purchases.Void(t.Context(), s.actor(t), voided.ID, current.Version); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, purchasePath(voided.ID), nil, root).Body.String()
		text := plainText(body)
		for _, want := range []string{"Total (USD) $ 30.00", "Voided"} {
			if !strings.Contains(text, want) {
				t.Errorf("the receipt does not read %q: %s", want, text)
			}
		}
		if !strings.Contains(body, purchaseReturnPath(voided.ID, held.ID)+`" class="link">Return #`) {
			t.Error("the receipt does not list its return")
		}
		if strings.Contains(body, "/returns/new") || strings.Contains(body, ">Return<") {
			t.Error("a voided purchase offers a return")
		}
	})
}
