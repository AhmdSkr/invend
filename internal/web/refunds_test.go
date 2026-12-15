package web

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

var markupTag = regexp.MustCompile(`<[^>]*>`)

// plainText is body as a reader sees it: no tags, entities decoded, and any
// run of spaces, line breaks and no-break spaces as one space.
func plainText(body string) string {
	return strings.Join(strings.Fields(html.UnescapeString(markupTag.ReplaceAllString(body, ""))), " ")
}

// refund makes a refund of the sale saleID straight through the ledger and
// returns it, each line being a sale line number and a quantity.
func (s *testSite) refund(t *testing.T, saleID int64, note string, lines ...ledger.NewRefundLine) ledger.Refund {
	t.Helper()
	made, _, err := s.refunds.Create(t.Context(), s.actor(t), "", ledger.NewRefund{SaleID: saleID, Note: note, Lines: lines})
	if err != nil {
		t.Fatalf("create refund: %v", err)
	}
	return made
}

// refundCount is how many refunds are stored.
func (s *testSite) refundCount(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM refunds")
}

// soldLamps sells 5 desk lamps at 15.00 each, from stock bought at 1.00, and
// returns the lamp and the sale.
func (s *testSite) soldLamps(t *testing.T) (catalog.Item, ledger.Sale) {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.stock(t, lamp, 10)
	return lamp, s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 5, "15.00")}})
}

func TestTheRefundPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, sale := s.soldLamps(t)
	made := s.refund(t, sale.ID, "damaged in transit", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	path := refundPath(sale.ID, made.ID)

	t.Run("a live refund shows its sale, who made it, its note, its lines and its total", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path, nil, root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d: %s", rec.Code, body)
		}
		for _, want := range []string{
			"Refund #0001 · Invend", `<li><a href="/sales">Sales</a></li>`, `<li><a href="/sales/1">Sale #0001</a></li>`,
			`<a href="/sales/1" class="link">Sale #0001</a>`, `<time datetime="`, "damaged in transit", `<bdi dir="auto">` + rootName + `</bdi>`,
			`<bdi dir="auto">LMP</bdi>`, `<bdi dir="auto">Desk lamp</bdi>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the page is missing %q", want)
			}
		}
		text := plainText(body)
		for _, want := range []string{"2 pcs", "$ 15.00", "$ 30.00"} {
			if !strings.Contains(text, want) {
				t.Errorf("the page does not read %q: %s", want, text)
			}
		}
		for _, absent := range []string{"Voided", "Cost", "Profit"} {
			if strings.Contains(body, absent) {
				t.Errorf("the page shows %q", absent)
			}
		}
	})
	t.Run("a refund prints as a receipt headed with the brand, naming its sale, with no footer", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		for _, want := range []string{
			`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
			`<span class="sr-only print:not-sr-only">Refund </span>#0001</p>`, `aria-label="Refund #0001"`,
			`<a href="/sales/1" class="link">Sale #0001</a>`,
			`<button type="button" id="receipt-print" hidden class="btn btn-primary btn-sm gap-1.5"><span class="block size-4 shrink-0"><svg `,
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
		_, buttons, _ := strings.Cut(head, `<div class="no-print flex items-center gap-2">`)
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
	t.Run("a voided refund says so and still shows the lines it held", func(t *testing.T) {
		if _, err := s.refunds.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		text := plainText(body)
		for _, want := range []string{"Voided", "2 pcs", "$ 30.00"} {
			if !strings.Contains(text, want) {
				t.Errorf("the page does not read %q: %s", want, text)
			}
		}
		if !strings.Contains(body, `<span class="font-semibold">Voided</span> <time datetime="`) {
			t.Error("the voided badge does not carry the date")
		}
		if !strings.Contains(body, `<p class="receipt-voided">`) {
			t.Error("the voided receipt has no mark to print")
		}
		if head, _, _ := strings.Cut(body, "</header>"); strings.Contains(head, ">Edit</a>") || strings.Contains(head, ">Void</button>") {
			t.Error("a voided refund offers Edit or Void")
		}
	})
	t.Run("a refund of another sale or none is not found", func(t *testing.T) {
		other := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
		for _, target := range []string{
			refundPath(other.ID, made.ID), refundPath(sale.ID, 99), salePath(sale.ID) + "/refunds/01", salePath(99) + "/refunds/1",
			salePath(sale.ID) + "/refunds/x",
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

// The page of a refund is laid out as the other document pages are: its
// status, the sale it belongs to, who voided it and when, its note with its
// line breaks, and its lines as a table or as cards.
func TestTheRefundPageIsLaidOutAsADocumentPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	note := "damaged\nin transit"
	made := s.refund(t, sale.ID, note, ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	other := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	path := refundPath(sale.ID, made.ID)

	t.Run("a live refund says Live, links its sale with its date and offers Edit, History and Void", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		for _, want := range []string{
			`<div class="flex flex-wrap items-center gap-x-3 gap-y-1"><span class="badge badge-success badge-soft">Live</span>`,
			`<span class="text-base-content/60">Refund of</span><a href="/sales/1" class="link font-medium">Sale&nbsp;#0001</a>`,
			`>Edit</a>`, `>History</a>`, `command="show-modal" commandfor="confirm-void" class="btn btn-error btn-soft btn-sm ml-auto">Void</button>`,
			`whitespace-pre-wrap`, "damaged\nin transit",
			`<th scope="col" class="text-right">Price (`, `<th scope="col" class="text-right">Quantity</th>`, `<th scope="col" class="text-right">Amount (`,
			`<ul class="flex flex-col gap-3 md:hidden">`, `<dt>Total (`, `<dialog id="confirm-void"`,
			`<li><a href="/sales">Sales</a></li>`, `<li>Refund #0001</li>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the page is missing %q", want)
			}
		}
		if strings.Contains(body, "doc-banner") || strings.Contains(body, "This refund is voided.") {
			t.Error("a live refund shows the voided notice")
		}
	})
	t.Run("a voided refund says who voided it and when, and offers Print and History only", func(t *testing.T) {
		if _, err := s.refunds.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, path, nil, root).Body.String()
		text := plainText(body)
		for _, want := range []string{"This refund is voided.", "by " + rootName + ". The lines are shown as they were just before."} {
			if !strings.Contains(text, want) {
				t.Errorf("the page does not read %q: %s", want, text)
			}
		}
		for _, want := range []string{`<span class="badge badge-error badge-soft">Voided</span>`, `>History</a>`, `id="receipt-print"`, `opacity-60`} {
			if !strings.Contains(body, want) {
				t.Errorf("the page is missing %q", want)
			}
		}
		for _, absent := range []string{`>Edit</a>`, `>Void</button>`, `<dialog id="confirm-void"`, `badge-success`} {
			if strings.Contains(body, absent) {
				t.Errorf("a voided refund shows %q", absent)
			}
		}
	})
	t.Run("a refund voided with its sale names the sale, its voider and its date", func(t *testing.T) {
		s.mustVoidSale(t, sale.ID, s.mustGetSale(t, sale.ID).Version)
		body := s.do(t, http.MethodGet, refundPath(sale.ID, other.ID), nil, root).Body.String()
		text := plainText(body)
		for _, want := range []string{
			"Voided with Sale #0001", "This refund is voided.", "which " + rootName + " voided on", "Restore the sale to bring this refund back.",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("the page does not read %q: %s", want, text)
			}
		}
		if !strings.Contains(body, `<a href="/sales/1" class="link font-medium">Sale&nbsp;#0001</a> <span class="badge badge-error badge-soft badge-sm">Voided</span>`) {
			t.Error("the context bar does not mark the sale voided")
		}
		for _, absent := range []string{`>Edit</a>`, `>Void</button>`, `>Restore</button>`} {
			if strings.Contains(body, absent) {
				t.Errorf("a refund voided with its sale shows %q", absent)
			}
		}
	})
}

// paperRefunds is the list of refunds the paper half of a receipt holds.
func paperRefunds(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, `<section aria-labelledby="receipt-related-title">`)
	if start < 0 {
		t.Fatal("the paper receipt lists no refunds")
	}
	end := strings.Index(body[start:], "</section>")
	if end < 0 {
		t.Fatal("the paper list of refunds does not end")
	}
	return body[start : start+end]
}

func TestTheSaleReceiptShowsItsRefunds(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, sale := s.soldLamps(t)
	untouched := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})

	t.Run("a sale with nothing refunded reads as it did", func(t *testing.T) {
		body := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
		text := plainText(body)
		for _, absent := range []string{"refunded", "Refunded", "Net"} {
			if strings.Contains(text, absent) {
				t.Errorf("the receipt mentions %q with nothing refunded", absent)
			}
		}
		if !strings.Contains(text, "5 pcs") || !strings.Contains(text, "Total (USD) $ 75.00") {
			t.Errorf("the receipt does not read as before: %s", text)
		}
		if !strings.Contains(text, "No refunds yet.") {
			t.Errorf("the receipt does not say there are no refunds: %s", text)
		}
		if !strings.Contains(body, `<a href="/sales/1/refunds/new" class="btn btn-sm btn-soft btn-primary">Refund</a>`) {
			t.Error("the live receipt has no Refund button")
		}
	})

	s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	second := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	if _, err := s.refunds.Void(t.Context(), s.actor(t), second.ID, second.Version); err != nil {
		t.Fatal(err)
	}

	t.Run("a refunded line reads sold, refunded and net", func(t *testing.T) {
		body := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
		text := plainText(body)
		for _, want := range []string{
			"5 pcs sold, 1 pcs refunded, net 4 pcs", "Total (USD) $ 75.00", "Refunded (USD) $ 15.00", "Net (USD) $ 60.00",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("the receipt does not read %q: %s", want, text)
			}
		}
		for _, absent := range []string{"Cost", "Profit", "</bdi>&nbsp;1.00"} {
			if strings.Contains(body, absent) {
				t.Errorf("the receipt shows %q", absent)
			}
		}
	})
	t.Run("the refunds are listed with their lines on paper, a voided one marked as text", func(t *testing.T) {
		body := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
		paper := paperRefunds(t, body)
		text := plainText(paper)
		for _, want := range []string{
			"Refunds Refund #0001", "Desk lamp 1 pcs Live $ 15.00", "Refund #0002", "Desk lamp 2 pcs Voided $ 30.00",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("the paper refunds do not read %q: %s", want, text)
			}
		}
		for _, absent := range []string{"unit", `class="link"`, "badge", "underline"} {
			if strings.Contains(paper, absent) {
				t.Errorf("the paper refunds show %q: %s", absent, paper)
			}
		}
		if got := strings.Count(body, `Refund&nbsp;#0001</a>`); got != 1 {
			t.Errorf("the screen table lists refund 1 %d times, want 1", got)
		}
	})
	t.Run("the refunds table keeps a refund's lines together with their units", func(t *testing.T) {
		body := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
		for _, want := range []string{
			`<div class="mt-1 text-xs text-base-content/70 sm:hidden"><div class="break-words"><bdi dir="auto">Desk lamp</bdi> <span class="whitespace-nowrap tabular-nums`,
			`<td class="hidden min-w-0 whitespace-normal sm:table-cell"><div class="break-words"><bdi dir="auto">Desk lamp</bdi>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the refunds table is missing %q", want)
			}
		}
	})
	t.Run("another sale lists none of them", func(t *testing.T) {
		text := plainText(s.do(t, http.MethodGet, salePath(untouched.ID), nil, root).Body.String())
		if strings.Contains(text, "Refund #") {
			t.Errorf("the receipt lists a refund of another sale: %s", text)
		}
	})
	t.Run("a voided sale shows what it held and offers no Refund", func(t *testing.T) {
		voided := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "15.00")}})
		held := s.refund(t, voided.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
		current := s.mustGetSale(t, voided.ID)
		if _, err := s.sales.Void(t.Context(), s.actor(t), voided.ID, current.Version); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, salePath(voided.ID), nil, root).Body.String()
		text := plainText(body)
		for _, want := range []string{
			"3 pcs sold, 1 pcs refunded, net 2 pcs", "Total (USD) $ 45.00", "Refunded (USD) $ 15.00", "Net (USD) $ 30.00", "Voided",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("the receipt does not read %q: %s", want, text)
			}
		}
		if !strings.Contains(plainText(paperRefunds(t, body)), "Refund "+refundNumber(held.ID)) {
			t.Error("the receipt does not list its refund")
		}
		if strings.Contains(body, "/refunds/new") || strings.Contains(body, ">Refund<") {
			t.Error("a voided sale offers a refund")
		}
	})
}

func TestAVoidedSalesPaperStillListsItsRefunds(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	s.mustVoidSale(t, sale.ID, s.mustGetSale(t, sale.ID).Version)

	body := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
	text := plainText(paperRefunds(t, body))
	for _, want := range []string{"Refund #0001", "Desk lamp 2 pcs Voided with sale $ 30.00"} {
		if !strings.Contains(text, want) {
			t.Errorf("the voided sale's paper does not read %q: %s", want, text)
		}
	}
}
