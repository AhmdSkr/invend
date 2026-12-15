package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// stock buys quantity of item in, so that sales of it can be made.
func (s *testSite) stock(t *testing.T, item catalog.Item, quantity int64) {
	t.Helper()
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, quantity, "1")}})
}

// sell makes a sale straight through the ledger as who and returns it.
func (s *testSite) sell(t *testing.T, who audit.Actor, in ledger.NewSale) ledger.Sale {
	t.Helper()
	made, _, err := s.sales.Create(t.Context(), who, "", in)
	if err != nil {
		t.Fatalf("create sale: %v", err)
	}
	return made
}

// saleLine is a line of quantity of item at price.
func saleLine(item catalog.Item, quantity int64, price string) ledger.NewSaleLine {
	return ledger.NewSaleLine{ItemID: item.ID, Quantity: quantity, UnitPrice: price}
}

// moveSaleTo gives the sale the creation time at.
func (s *testSite) moveSaleTo(t *testing.T, id int64, at time.Time) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(),
		"UPDATE sales SET created_at = ?, version = version + 1 WHERE id = ?", at.UnixMilli(), id); err != nil {
		t.Fatal(err)
	}
}

// voidSale marks the sale voided.
func (s *testSite) voidSale(t *testing.T, id int64) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(),
		"UPDATE sales SET voided_at = ?, version = version + 1 WHERE id = ?", time.Now().UnixMilli(), id); err != nil {
		t.Fatal(err)
	}
}

// getSalesHTMX asks for the sales results as htmx searching or turning pages
// does.
func (s *testSite) getSalesHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-sales")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// soldListed finds the IDs of the sales a list shows, in order.
func soldListed(body string) []string {
	var ids []string
	for _, m := range regexp.MustCompile(`<td class="whitespace-nowrap"><div class="flex items-center gap-2"><a href="/sales/(\d+)" class="link`).FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

func TestTheSalesEntryIsInTheSidebarForEveryone(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	entry := `<li><a href="/sales" class="is-drawer-close:tooltip is-drawer-close:tooltip-right`
	for name, token := range map[string]string{"root": root, "clerk": clerk} {
		t.Run(name, func(t *testing.T) {
			if body := s.do(t, http.MethodGet, "/", nil, token).Body.String(); !strings.Contains(body, entry+`" data-tip="Sales">`) {
				t.Error("home has no inactive Sales entry")
			}
			if body := s.do(t, http.MethodGet, "/sales", nil, token).Body.String(); !strings.Contains(body, entry+` menu-active" data-tip="Sales">`) {
				t.Error("the sales page does not mark its entry active")
			}
			if body := s.do(t, http.MethodGet, "/purchases", nil, token).Body.String(); strings.Contains(body, entry+` menu-active"`) {
				t.Error("the purchases page marks the Sales entry active")
			}
		})
	}
}

func TestTheSalesListIsForSignedInUsers(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	if rec := s.do(t, http.MethodGet, "/sales", nil, ""); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sign-in" {
		t.Errorf("GET /sales signed out = %d to %q, want 303 to /sign-in", rec.Code, rec.Header().Get("Location"))
	}
}

func TestTheSalesListShowsSalesNewestFirstAndPages(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, item, 100)
	for range 22 {
		s.sell(t, s.actor(t), ledger.NewSale{Client: "Acme", Lines: []ledger.NewSaleLine{saleLine(item, 2, "1.50")}})
	}

	rec := s.do(t, http.MethodGet, "/sales", nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sales = %d", rec.Code)
	}
	ids := soldListed(body)
	if len(ids) != 20 || ids[0] != "22" || ids[19] != "3" {
		t.Errorf("first page lists %v, want 22 down to 3", ids)
	}
	for _, want := range []string{"Showing 1–20 of 22", `name="q"`, ">Sale&nbsp;#0022</a>", "Acme", `<th scope="col">Client</th>`, "<bdi>$</bdi>&nbsp;3.00", `tabular-nums">1</td>`, "Total (USD)"} {
		if !strings.Contains(body, want) {
			t.Errorf("first page is missing %q", want)
		}
	}
	if !strings.Contains(body, `href="/sales/new"`) {
		t.Error("the list does not link to the new sale form")
	}
	if !strings.Contains(body, `<time datetime="`) || !strings.Contains(body, "UTC</time>") {
		t.Error("the date is not a UTC time for the script to localize")
	}

	t.Run("second page", func(t *testing.T) {
		ids := soldListed(s.do(t, http.MethodGet, "/sales?sales.page=2", nil, root).Body.String())
		if len(ids) != 2 || ids[0] != "2" || ids[1] != "1" {
			t.Errorf("second page lists %v, want 2 and 1", ids)
		}
	})
	t.Run("htmx gets only the results", func(t *testing.T) {
		rec := s.getSalesHTMX(t, "/sales?sales.page=2", root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, `id="table-sales"`) || strings.Contains(body, `name="q"`) {
			t.Fatalf("got %d %q, want the results alone, without the search box", rec.Code, body)
		}
		if !strings.Contains(body, "Showing 21–22 of 22") || !strings.Contains(body, `<div id="sales-toasts" hx-swap-oob="true">`) {
			t.Error("the fragment is not the second page with the toasts out of band")
		}
		if vary := rec.Header().Values("Vary"); !strings.Contains(strings.Join(vary, ","), "HX-Request") {
			t.Errorf("Vary = %v, want HX-Request", vary)
		}
	})
	t.Run("a page past the end shows the last", func(t *testing.T) {
		if body := s.do(t, http.MethodGet, "/sales?sales.page=9", nil, root).Body.String(); !strings.Contains(body, "Showing 21–22 of 22") {
			t.Error("a page past the end is not the last")
		}
	})
}

func TestAnEmptySalesListSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	if body := s.do(t, http.MethodGet, "/sales", nil, root).Body.String(); !strings.Contains(body, "No sales yet.") {
		t.Error("an empty list does not say so")
	}
	if body := s.do(t, http.MethodGet, "/sales?q=zzz", nil, root).Body.String(); !strings.Contains(body, "No sales match this filter.") {
		t.Error("an empty filtered list does not say so")
	}
}

func TestTheSalesListSearchesAndFilters(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP-1", Name: "Desk lamp"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.stock(t, lamp, 10)
	s.stock(t, bulb, 10)
	day := func(d int) time.Time { return time.Date(2026, 3, d, 23, 30, 0, 0, time.UTC) }
	rootActor, clerkActor := s.actor(t), s.userActor(t, "clerk")

	s1 := s.sell(t, rootActor, ledger.NewSale{Client: "Acme", Reference: "INV-100", Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "5")}})
	s2 := s.sell(t, clerkActor, ledger.NewSale{Client: "Bolt & Co", Lines: []ledger.NewSaleLine{saleLine(bulb, 1, "1")}})
	s3 := s.sell(t, rootActor, ledger.NewSale{Client: "100% Lamps", Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "1"), saleLine(bulb, 1, "1")}})
	s4 := s.sell(t, clerkActor, ledger.NewSale{Client: "Acme", Lines: []ledger.NewSaleLine{saleLine(bulb, 1, "1")}})
	s.moveSaleTo(t, s1.ID, day(1))
	s.moveSaleTo(t, s2.ID, day(2))
	s.moveSaleTo(t, s3.ID, day(3))
	s.moveSaleTo(t, s4.ID, day(4))
	s.voidSale(t, s4.ID)

	tests := []struct {
		name  string
		query url.Values
		want  []int64 // newest first
	}{
		{name: "no filter hides voided", want: []int64{s3.ID, s2.ID, s1.ID}},
		{name: "voided included", query: url.Values{"voided": {"include"}}, want: []int64{s4.ID, s3.ID, s2.ID, s1.ID}},
		{name: "search matches the client, ignoring case", query: url.Values{"q": {"ACME"}}, want: []int64{s1.ID}},
		{name: "search matches the reference", query: url.Values{"q": {"inv-1"}}, want: []int64{s1.ID}},
		{name: "percent matches itself", query: url.Values{"q": {"100%"}}, want: []int64{s3.ID}},
		{name: "item by SKU", query: url.Values{"item": {"lmp-1"}}, want: []int64{s3.ID, s1.ID}},
		{name: "made by", query: url.Values{"made_by": {fmt.Sprint(clerkActor.UserID)}}, want: []int64{s2.ID}},
		{name: "from a day, both ends included", query: url.Values{"from": {"2026-03-02"}, "to": {"2026-03-02"}}, want: []int64{s2.ID}},
		{name: "nothing matches", query: url.Values{"q": {"chair"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, "/sales?"+tt.query.Encode(), nil, root)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || strings.Contains(body, toastStack) {
				t.Fatalf("got %d, toast shown = %v", rec.Code, strings.Contains(body, toastStack))
			}
			var want []string
			for _, id := range tt.want {
				want = append(want, fmt.Sprint(id))
			}
			if got := soldListed(body); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("lists %v, want %v", got, want)
			}
			if tt.want == nil && !strings.Contains(body, "No sales match this filter.") {
				t.Error("an empty result does not say so")
			}
		})
	}
	t.Run("the badges link back to the sales list", func(t *testing.T) {
		body := s.do(t, http.MethodGet, "/sales?q=acme", nil, root).Body.String()
		if !strings.Contains(body, `<a href="/sales" class="btn btn-ghost btn-sm max-md:btn-md">Clear all</a>`) || !strings.Contains(body, `<a href="/sales" data-filter-control="sales-q" class="badge`) {
			t.Error("the badges do not link back to the sales list")
		}
	})
	t.Run("a voided sale is struck through", func(t *testing.T) {
		body := s.do(t, http.MethodGet, "/sales?voided=include", nil, root).Body.String()
		if !strings.Contains(body, fmt.Sprintf(`line-through">Sale&nbsp;#%04d</a>`, s4.ID)) || !strings.Contains(body, ">Voided</span>") {
			t.Error("a voided sale is not struck through")
		}
	})
}

func TestTheSaleReceiptShowsTheSale(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP-1", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.stock(t, lamp, 10)
	s.stock(t, bulb, 10)
	made := s.sell(t, s.userActor(t, "clerk"), ledger.NewSale{
		Client: "Acme", Reference: "INV-100", Note: "Collected today",
		Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "10.00"), saleLine(bulb, 5, "0.50")},
	})

	rec := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d", made.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET receipt = %d", rec.Code)
	}
	for _, want := range []string{
		`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		fmt.Sprintf(`<span class="sr-only print:not-sr-only">Sale </span>#%04d</p>`, made.ID),
		fmt.Sprintf(`aria-label="Sale #%04d"`, made.ID), fmt.Sprintf("<li>Sale #%04d</li>", made.ID),
		fmt.Sprintf("<title>Sale #%04d · Invend</title>", made.ID),
		`<button type="button" id="receipt-print" hidden class="btn btn-primary btn-sm gap-1.5">`,
		`<dt class="opacity-60">Client</dt>`, "Acme", "INV-100", "Collected today", ">clerk</bdi>", `<time datetime="`,
		"LMP-1", "Desk lamp", "BLB", "Bulb",
		`<th scope="col" role="columnheader" class="text-right">Price (USD)</th>`, `<th scope="col" role="columnheader" class="text-right">Amount (USD)</th>`,
		"<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;30.00", "<bdi>$</bdi>&nbsp;0.50", "<bdi>$</bdi>&nbsp;2.50", "<bdi>$</bdi>&nbsp;32.50",
		`<th role="rowheader" colspan="4" class="text-right">Total (USD)</th>`, `href="/sales"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the receipt is missing %q", want)
		}
	}
	cells := quantityCells(body)
	if len(cells) != 2 || !strings.HasPrefix(cells[0], "3&nbsp;<span") || !strings.Contains(cells[0], `<bdi dir="auto">pcs</bdi></span>`) || !strings.HasPrefix(cells[1], "5") {
		t.Errorf("quantity cells = %q, want 3 pcs and 5", cells)
	}
	if strings.Contains(body, "Voided") {
		t.Error("a live sale is marked voided")
	}
	if !strings.Contains(body, `<script src="/static/receipt-print.`) {
		t.Error("the receipt does not load the Print script")
	}
}

func TestTheSaleReceiptShowsNoCost(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, item, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 2, "5")}})
	body := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d", made.ID), nil, root).Body.String()
	text := regexp.MustCompile(`<[^>]*>`).ReplaceAllString(body, " ")
	if strings.Contains(strings.ToLower(text), "cost") {
		t.Error("the receipt page text mentions a cost")
	}
}

func TestTheSaleReceiptEscapesWhatUsersWrote(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "HOS", Name: hostile})
	s.stock(t, item, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Client: hostile, Reference: hostile, Note: hostile, Lines: []ledger.NewSaleLine{saleLine(item, 1, "1")}})
	for _, target := range []string{fmt.Sprintf("/sales/%d", made.ID), "/sales"} {
		t.Run(target, func(t *testing.T) {
			body := s.do(t, http.MethodGet, target, nil, root).Body.String()
			if strings.Contains(body, "<script>alert") || strings.Contains(body, "<style>") {
				t.Error("hostile text is not escaped")
			}
			if !strings.Contains(body, `<bdi dir="auto">&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;&lt;style&gt;</bdi>`) {
				t.Error("hostile text is not isolated in <bdi dir=\"auto\">")
			}
		})
	}
}

func TestAVoidedSaleReceiptSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, item, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 1, "1")}})
	s.voidSale(t, made.ID)
	if body := s.do(t, http.MethodGet, fmt.Sprintf("/sales/%d", made.ID), nil, root).Body.String(); !strings.Contains(body, "Voided") {
		t.Error("a voided receipt does not say so")
	}
}

func TestTheSaleReceiptOffersEditAndVoidOnlyWhileLive(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.stock(t, item, 10)
	s.stock(t, bulb, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 3, "10.00"), saleLine(bulb, 5, "0.50")}})

	body := s.do(t, http.MethodGet, salePath(made.ID), nil, root).Body.String()
	wantConfirmDialog(t, body, confirmDialog{
		id: "confirm-void", trigger: "Void", title: "Void sale #0001", says: "recalculated",
		action: "/sales/1/void", confirm: "btn-error",
	})
	for _, want := range []string{`<a href="/sales/1/edit" class="btn btn-sm">Edit</a>`, `<input type="hidden" name="version" value="1">`, `<script src="/static/dialog-commands.`} {
		if !strings.Contains(body, want) {
			t.Errorf("the live receipt is missing %q", want)
		}
	}

	if _, err := s.sales.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
		t.Fatal(err)
	}
	voided := s.do(t, http.MethodGet, salePath(made.ID), nil, root).Body.String()
	for _, unwanted := range []string{"confirm-void", "/void", "/edit"} {
		if strings.Contains(voided, unwanted) {
			t.Errorf("the voided receipt still has %q", unwanted)
		}
	}
	// The voided receipt keeps the lines and total it held.
	for _, want := range []string{"Voided", "LMP", "Desk lamp", "BLB", "Bulb", "<bdi>$</bdi>&nbsp;30.00", "<bdi>$</bdi>&nbsp;2.50", "<bdi>$</bdi>&nbsp;32.50"} {
		if !strings.Contains(voided, want) {
			t.Errorf("the voided receipt is missing %q", want)
		}
	}
}

func TestSaleReceiptsThatDoNotExistAreNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	for _, target := range []string{"/sales/999", "/sales/abc", "/sales/007", "/sales/0", "/sales/-1", "/sales/99999999999999999999"} {
		t.Run(target, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, target, nil, root)
			if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), noSuchPage) {
				t.Errorf("GET %s = %d, want the not-found page", target, rec.Code)
			}
		})
	}
}

func TestTheSaleReceiptNeedsASession(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	if rec := s.do(t, http.MethodGet, "/sales/1", nil, ""); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sign-in" {
		t.Errorf("GET /sales/1 signed out = %d to %q, want 303 to /sign-in", rec.Code, rec.Header().Get("Location"))
	}
}

func TestThePaperPicksTheSaleReceiptsPrintStylesheet(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, item, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 1, "1")}})
	base := fmt.Sprintf("/sales/%d", made.ID)

	tests := []struct {
		name   string
		target string
		is58   bool
	}{
		{"no paper is 80 mm", base, false},
		{"an unknown paper is 80 mm", base + "?paper=70", false},
		{"paper 58", base + "?paper=58", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.target, nil, root).Body.String()
			if !regexp.MustCompile(`<link rel="stylesheet" media="print" href="/static/receipt-print\.[0-9a-f]{12}\.css">`).MatchString(body) {
				t.Error("the receipt does not link the print stylesheet")
			}
			if got := strings.Contains(body, `href="/static/receipt-print-58.`); got != tt.is58 {
				t.Errorf("links the 58 mm file = %v, want %v", got, tt.is58)
			}
		})
	}
}

func TestTheSaleReceiptIsBuiltOfTheDocumentPieces(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, sale := s.soldLamps(t)
	noted := s.sell(t, s.actor(t), ledger.NewSale{Note: "Side door.\nBefore noon.", Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	get := func(id int64) string { return s.do(t, http.MethodGet, salePath(id), nil, root).Body.String() }

	t.Run("a live sale with nothing refunded", func(t *testing.T) {
		body := get(noted.ID)
		for _, want := range []string{
			`<span class="badge badge-success badge-soft">Live</span>`, `<th scope="col" class="text-right">Quantity</th>`,
			`whitespace-pre-wrap md:text-left"><bdi dir="auto">Side door.` + "\n" + `Before noon.</bdi>`,
			`class="btn btn-error btn-soft btn-sm ml-auto">Void</button>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the receipt is missing %q", want)
			}
		}
		if strings.Contains(body, `<th scope="col" class="text-right">Sold</th>`) {
			t.Error("the receipt has refund columns with nothing refunded")
		}
	})

	first := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	t.Run("a refund adds its columns and a row naming its lines", func(t *testing.T) {
		body := get(sale.ID)
		for _, want := range []string{
			`<th scope="col" class="text-right">Sold</th>`, `<th scope="col" class="text-right">Refunded</th>`, `<th scope="col" class="text-right">Net</th>`,
			`<bdi dir="auto">Desk lamp</bdi> <span class="whitespace-nowrap tabular-nums [&_span]:whitespace-nowrap [&_span]:wrap-normal">1&nbsp;`, `badge-success badge-soft badge-sm whitespace-nowrap">Live</span>`,
			`href="/sales/1/refunds/` + strconv.FormatInt(first.ID, 10) + `" class="link">Refund&nbsp;#`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the receipt is missing %q", want)
			}
		}
	})

	s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 4})
	t.Run("nothing left to refund takes the button away", func(t *testing.T) {
		body := get(sale.ID)
		if strings.Contains(body, `btn-soft btn-primary">Refund</a>`) {
			t.Error("the receipt offers a Refund with nothing left")
		}
		if !strings.Contains(body, "Fully refunded") {
			t.Error("the fully refunded line is not tagged")
		}
	})

	t.Run("a voided sale says who and when and which refunds went with it", func(t *testing.T) {
		current := s.mustGetSale(t, sale.ID)
		if _, err := s.sales.Void(t.Context(), s.actor(t), sale.ID, current.Version); err != nil {
			t.Fatal(err)
		}
		body := get(sale.ID)
		for _, want := range []string{
			`<span class="badge badge-error badge-soft">Voided</span>`, "This sale is voided.", "Voided <time datetime=",
			"Refunds #", "were voided with it.", `badge-error badge-soft badge-sm whitespace-nowrap">Voided with sale</span>`,
			`<button type="button" command="show-modal" commandfor="confirm-restore" class="btn btn-sm">Restore</button>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the voided receipt is missing %q", want)
			}
		}
		if strings.Contains(body, `btn-soft btn-primary">Refund</a>`) {
			t.Error("the voided receipt offers a Refund")
		}
	})
}

func TestAVoidedSaleSaysWhichRefundWentWithItAndWhichWasVoidedOnItsOwn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	early := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if _, err := s.refunds.Void(t.Context(), s.actor(t), early.ID, early.Version); err != nil {
		t.Fatal(err)
	}
	taken := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	if _, err := s.sales.Void(t.Context(), s.actor(t), sale.ID, s.mustGetSale(t, sale.ID).Version); err != nil {
		t.Fatal(err)
	}
	body := s.do(t, http.MethodGet, salePath(sale.ID), nil, root).Body.String()
	rowOf := func(id int64) string {
		_, rest, _ := strings.Cut(body, `href="`+refundPath(sale.ID, id)+`"`)
		row, _, _ := strings.Cut(rest, "</tr>")
		return row
	}
	if row := rowOf(early.ID); !strings.Contains(row, `whitespace-nowrap">Voided</span>`) || strings.Contains(row, "Voided with") {
		t.Errorf("the refund voided on its own does not say only Voided: %s", row)
	}
	if row := rowOf(taken.ID); !strings.Contains(row, `whitespace-nowrap">Voided with sale</span>`) {
		t.Errorf("the refund the sale's void took does not say so: %s", row)
	}
	if strings.Contains(body, "/refunds/new") {
		t.Error("a voided sale offers a Refund")
	}
}

func TestTheSalesListSaysLiveOrVoidedAndWhatWasRefunded(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, item, 100)
	plain := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 1, "5.00")}})
	part := s.sell(t, s.actor(t), ledger.NewSale{Client: "Acme", Lines: []ledger.NewSaleLine{saleLine(item, 3, "10.00")}})
	s.refund(t, part.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	full := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 2, "10.00")}})
	s.refund(t, full.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	gone := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 4, "2.50")}})
	if _, err := s.sales.Void(t.Context(), s.actor(t), gone.ID, gone.Version); err != nil {
		t.Fatal(err)
	}

	row := func(body string, id int64) string {
		t.Helper()
		_, rest, found := strings.Cut(body, `<td class="whitespace-nowrap"><div class="flex items-center gap-2"><a href="/sales/`+strconv.FormatInt(id, 10)+`"`)
		if !found {
			t.Fatalf("sale %d is not listed", id)
		}
		row, _, _ := strings.Cut(rest, "</tr>")
		return row
	}
	body := s.do(t, http.MethodGet, "/sales?voided=include", nil, root).Body.String()
	for name, c := range map[string]struct {
		id          int64
		want, avoid []string
	}{
		"a live sale":                     {plain.ID, []string{">Live</span>", "<bdi>$</bdi>&nbsp;5.00"}, []string{"Voided", "refunded", "Fully"}},
		"a part refunded sale":            {part.ID, []string{">Live</span>", "<bdi>$</bdi>&nbsp;30.00", "&minus;&nbsp;<bdi>$</bdi>&nbsp;10.00 refunded"}, []string{"Voided", "Fully refunded"}},
		"a fully refunded sale":           {full.ID, []string{">Live</span>", ">Fully refunded</span>", "&minus;&nbsp;<bdi>$</bdi>&nbsp;20.00 refunded"}, []string{"Voided"}},
		"a voided sale keeps its amounts": {gone.ID, []string{">Voided</span> <time datetime=", "line-through", `tabular-nums">1</td>`, `<div class="line-through"><bdi>$</bdi>&nbsp;10.00</div>`}, []string{">Live</span>"}},
	} {
		got := row(body, c.id)
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: the row is missing %q in %q", name, want, got)
			}
		}
		for _, avoid := range c.avoid {
			if strings.Contains(got, avoid) {
				t.Errorf("%s: the row has %q", name, avoid)
			}
		}
	}
	if !strings.Contains(body, `<ul class="divide-y divide-base-300 md:hidden">`) {
		t.Error("the list has no stacked rows for a phone")
	}
}
