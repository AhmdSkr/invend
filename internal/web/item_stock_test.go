package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// getLedgerHTMX asks for the item's stock movements as htmx turning pages
// does.
func (s *testSite) getLedgerHTMX(t *testing.T, target, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-ledger")
	req.AddCookie(session(token))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

// stockCell finds what the stock block shows under id (quantity, value,
// average or latest).
func stockCell(t *testing.T, body, id string) string {
	t.Helper()
	m := regexp.MustCompile(`id="stock-` + id + `">(.*?)</div>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the page has no stock %s", id)
	}
	return m[1]
}

// ledgerPart is the stock movements' section of an item's page.
func ledgerPart(t *testing.T, body string) string {
	t.Helper()
	_, part, ok := strings.Cut(body, `aria-label="Stock movements"`)
	if !ok {
		t.Fatal("the page has no stock movements")
	}
	return part
}

// movementDocs finds the purchases the ledger table links to, in order.
func movementDocs(body string) []string {
	var ids []string
	for _, m := range regexp.MustCompile(`<a href="/purchases/(\d+)" class="link link-primary font-semibold">Purchase`).FindAllStringSubmatch(body, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

func TestTheItemPageShowsItsStock(t *testing.T) {
	t.Parallel()
	const dollars = "<bdi>$</bdi>&nbsp;"
	tests := []struct {
		name  string
		buys  []string // each is bought as 1 or more units: "quantity@cost"
		quant string
		value string
		avg   string
		last  string
	}{
		{"three at 10.00 then four at 11.00", []string{"3@10.00", "4@11.00"}, "7", dollars + "74.00", dollars + "10.57", dollars + "11.00"},
		{"one purchase", []string{"3@10.00"}, "3", dollars + "30.00", dollars + "10.00", dollars + "10.00"},
		{"never bought", nil, "0", dollars + "0.00", "No stock", "—"},
		{"free stock has a latest cost of 0", []string{"2@0.00"}, "2", dollars + "0.00", dollars + "0.00", dollars + "0.00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			_, root := s.setUp(t)
			item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
			for _, b := range tt.buys {
				var q int64
				var cost string
				if _, err := fmt.Sscanf(strings.Replace(b, "@", " ", 1), "%d %s", &q, &cost); err != nil {
					t.Fatal(err)
				}
				s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, q, cost)}})
			}
			rec := s.do(t, http.MethodGet, itemPath(item.ID), nil, root)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s = %d", itemPath(item.ID), rec.Code)
			}
			body := rec.Body.String()
			for id, want := range map[string]string{"quantity": tt.quant, "value": tt.value, "average": tt.avg, "latest": tt.last} {
				if got := stockCell(t, body, id); got != want {
					t.Errorf("stock %s shows %q, want %q", id, got, want)
				}
			}
		})
	}
}

func TestTheItemPageShowsNoMoneyWithoutACurrency(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	root := s.signIn(t, rootName, key)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
	for id, want := range map[string]string{"quantity": "0", "value": "—", "average": "—", "latest": "—"} {
		if got := stockCell(t, body, id); got != want {
			t.Errorf("stock %s shows %q, want %q", id, got, want)
		}
	}
	if !strings.Contains(body, "No stock movements yet.") {
		t.Error("an item with no movements does not say so")
	}
}

func TestTheItemPageListsItsLedgerNewestFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})
	other := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 3, "10.00")}})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(other, 9, "1.00")}})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 4, "11.00")}})

	body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
	if ids := movementDocs(body); len(ids) != 2 || ids[0] != "3" || ids[1] != "1" {
		t.Errorf("the ledger links to purchases %v, want 3 then 1, and none of another item's", ids)
	}
	for _, want := range []string{
		`<a href="/purchases/3" class="link link-primary font-semibold">Purchase #0003</a>`,
		`<td class="text-right tabular-nums"><span class="font-medium text-info">&#43;4</span>&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span></td>`,
		`<td class="text-right tabular-nums">7&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span></td>`,
		`<td class="text-right tabular-nums"><span class="font-medium text-info">&#43;3</span>&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span></td>`,
		`<td class="text-right tabular-nums">3&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span></td>`,
		`<bdi>$</bdi>&nbsp;11.00</td>`,
		`<bdi>$</bdi>&nbsp;10.00</td>`,
		`<time datetime="`,
		"Per unit (USD)",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the item page is missing %q", want)
		}
	}
	if strings.Contains(body, "No stock movements yet.") || strings.Contains(body, "Purchase #0002<") {
		t.Error("the ledger says it is empty or lists another item's purchase")
	}
}

func TestTheItemLedgerPagesByTwenty(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for range 22 {
		s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "2.00")}})
	}
	path := itemPath(item.ID)

	body := s.do(t, http.MethodGet, path, nil, root).Body.String()
	if ids := movementDocs(body); len(ids) != 20 || ids[0] != "22" || ids[19] != "3" {
		t.Errorf("first page lists %v, want 22 down to 3", ids)
	}
	for _, want := range []string{"Showing 1–20 of 22", `href="` + path + `?ledger.page=2"`, `id="table-ledger"`} {
		if !strings.Contains(body, want) {
			t.Errorf("first page is missing %q", want)
		}
	}

	t.Run("second page", func(t *testing.T) {
		body := s.do(t, http.MethodGet, path+"?ledger.page=2", nil, root).Body.String()
		if ids := movementDocs(body); len(ids) != 2 || ids[0] != "2" || ids[1] != "1" {
			t.Errorf("second page lists %v, want 2 and 1", ids)
		}
		if got := stockCell(t, body, "quantity"); got != "22" {
			t.Errorf("stock quantity on page 2 is %q, want 22", got)
		}
	})
	t.Run("htmx gets only the table", func(t *testing.T) {
		rec := s.getLedgerHTMX(t, path+"?ledger.page=2", root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || strings.Contains(body, "<html") || strings.Contains(body, `id="table-ledger"`) || strings.Contains(body, "stock-quantity") {
			t.Fatalf("got %d %q, want the table alone", rec.Code, body)
		}
		if !strings.Contains(body, "Showing 21–22 of 22") || len(movementDocs(body)) != 2 {
			t.Error("the fragment is not the second page")
		}
		if vary := strings.Join(rec.Header().Values("Vary"), ","); !strings.Contains(vary, "HX-Request") {
			t.Errorf("Vary = %q, want HX-Request", vary)
		}
	})
	t.Run("a page past the end shows the last", func(t *testing.T) {
		for _, target := range []string{path + "?ledger.page=9", path + "?ledger.page=99999999999999999"} {
			if body := s.do(t, http.MethodGet, target, nil, root).Body.String(); !strings.Contains(body, "Showing 21–22 of 22") {
				t.Errorf("%s does not show the last page", target)
			}
		}
	})
	t.Run("an unreadable page is the first", func(t *testing.T) {
		if body := s.do(t, http.MethodGet, path+"?ledger.page=x", nil, root).Body.String(); !strings.Contains(body, "Showing 1–20 of 22") {
			t.Error("an unreadable page is not the first")
		}
	})
}

func TestTheItemPageEscapesTheItemName(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "XSS", Name: `<script>alert(1)</script>`})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "1.00")}})
	body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
	if strings.Contains(body, "<script>alert(1)") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("the item name is not escaped")
	}
}

func TestAnArchivedItemShowsItsStock(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 3, "10.00")}})
	if _, err := s.items.Archive(t.Context(), s.actor(t), item.ID); err != nil {
		t.Fatal(err)
	}
	body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
	if !strings.Contains(body, "archived") {
		t.Error("the page does not say the item is archived")
	}
	if got := stockCell(t, body, "quantity"); got != "3" {
		t.Errorf("stock quantity is %q, want 3", got)
	}
	if ids := movementDocs(body); len(ids) != 1 || ids[0] != "1" {
		t.Errorf("the ledger links to %v, want purchase 1", ids)
	}
}

func TestMovementRowsNameAndLinkTheirDocument(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		row      ledger.LedgerRow
		label    string
		path     string
		quantity string
		tone     string
	}{
		{"purchase", ledger.LedgerRow{Kind: "purchase", DocumentID: 17, Quantity: 3}, "Purchase #0017", "/purchases/17", "+3", "in"},
		{"sale", ledger.LedgerRow{Kind: "sale", DocumentID: 4, Quantity: -2}, "Sale #0004", "/sales/4", "-2", "out"},
		{"refund", ledger.LedgerRow{Kind: "refund", DocumentID: 3, ParentID: 7, Quantity: 1}, "Refund #0003", "/sales/7/refunds/3", "+1", "in"},
		{"return", ledger.LedgerRow{Kind: "return", DocumentID: 3, ParentID: 7, Quantity: -1}, "Return #0003", "/purchases/7/returns/3", "-1", "out"},
		{"waste", ledger.LedgerRow{Kind: "waste", DocumentID: 4, Quantity: -1}, "Waste #0004", "/waste/4", "-1", "out"},
		{"stocktake", ledger.LedgerRow{Kind: "stocktake", DocumentID: 4, Quantity: 2}, "Stocktake #0004", "/stocktakes/4", "+2", ""},
		{"a kind with no page", ledger.LedgerRow{Kind: "adjustment", DocumentID: 4, Quantity: -1}, "Adjustment 4", "", "-1", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := movementRows([]ledger.LedgerRow{tt.row})[0]
			if got.Label != tt.label || got.Path != tt.path || got.Quantity != tt.quantity || got.Tone != tt.tone {
				t.Errorf("got %q %q %q %q, want %q %q %q %q", got.Label, got.Path, got.Quantity, got.Tone, tt.label, tt.path, tt.quantity, tt.tone)
			}
		})
	}
}

func TestMovementRowsCarryTheUnitPriceOfARefundAndTheUnitCostOfAReturn(t *testing.T) {
	t.Parallel()
	price, cost := int64(1500), int64(1100)
	tests := []struct {
		name string
		row  ledger.LedgerRow
		want int64
	}{
		{"refund", ledger.LedgerRow{Kind: "refund", DocumentID: 3, ParentID: 7, Quantity: 1, UnitPrice: &price}, price},
		{"return", ledger.LedgerRow{Kind: "return", DocumentID: 3, ParentID: 7, Quantity: -1, UnitCost: &cost}, cost},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := movementRows([]ledger.LedgerRow{tt.row})[0]
			if got.PerUnit == nil || *got.PerUnit != tt.want {
				t.Errorf("per unit = %v, want %d", got.PerUnit, tt.want)
			}
		})
	}
}

func TestTheItemLedgerShowsARefundWithItsPriceAndALinkAndNoCost(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)
	made := s.refund(t, sales[0].ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})

	body := s.do(t, http.MethodGet, itemPath(lamp.ID), nil, root).Body.String()
	for _, want := range []string{
		fmt.Sprintf(`<a href="/sales/%d/refunds/%d" class="link link-primary font-semibold">Refund #%04d</a>`, sales[0].ID, made.ID, made.ID),
		`<td class="text-right tabular-nums"><span class="font-medium text-info">&#43;1</span>&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span></td>`,
		`<bdi>$</bdi>&nbsp;15.00</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the item page is missing %q", want)
		}
	}
	for _, cost := range []string{"21.14", "31.72", "22.29"} {
		if strings.Contains(ledgerPart(t, body), cost) {
			t.Errorf("the ledger shows what sold goods cost: %s", cost)
		}
	}
}

func TestTheItemLedgerShowsAReturnWithItsCostAndALink(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	purchases, _, second, _ := s.returnedPurchases(t)

	body := s.do(t, http.MethodGet, itemPath(1), nil, root).Body.String()
	for _, want := range []string{
		fmt.Sprintf(`<a href="/purchases/%d/returns/%d" class="link link-primary font-semibold">Return #%04d</a>`, purchases[1].ID, second.ID, second.ID),
		`<td class="text-right tabular-nums"><span class="font-medium text-success">-1</span>&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span></td>`,
		`<bdi>$</bdi>&nbsp;11.00</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the item page is missing %q", want)
		}
	}
}

func TestTheItemLedgerShowsASaleWithItsPriceAndNoCost(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 7, "10.57")}})
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(item, 2, "25.00")}})

	body := s.do(t, http.MethodGet, itemPath(item.ID), nil, root).Body.String()
	for _, want := range []string{
		fmt.Sprintf(`<a href="/sales/%d" class="link link-primary font-semibold">Sale #%04d</a>`, made.ID, made.ID),
		`<td class="text-right tabular-nums"><span class="font-medium text-success">-2</span>&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span></td>`,
		`<td class="text-right tabular-nums">5&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span></td>`,
		`<bdi>$</bdi>&nbsp;25.00</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the item page is missing %q", want)
		}
	}
	if strings.Contains(ledgerPart(t, body), "21.14") {
		t.Error("the ledger shows what the sold goods cost")
	}
}

// ledgerSwitch is the switch's link to view, marked when it is the one shown.
func ledgerSwitch(itemID int64, view string, shown bool) string {
	href, label := itemPath(itemID)+"?view=recorded", "Recorded"
	if view == "corrected" {
		href, label = itemPath(itemID), "Corrected"
	}
	href += "#ledger"
	if shown {
		return `<a href="` + href + `" class="btn btn-sm max-md:btn-md join-item btn-primary" aria-current="page">` + label + `</a>`
	}
	return `<a href="` + href + `" class="btn btn-sm max-md:btn-md join-item">` + label + `</a>`
}

func TestTheItemLedgerSwitchesBetweenRecordedAndCorrected(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	p1 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 3, "10.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 4, "11.00")}})
	// Both purchases are dated in the past, P1 first, so the edit of P1 is
	// the newest event whatever the clock reads.
	s.moveTo(t, p1.ID, time.Now().Add(-2*time.Hour))
	s.moveTo(t, p2.ID, time.Now().Add(-time.Hour))
	s.editPurchase(t, p1.ID, s.mustGetPurchase(t, p1.ID).Version, ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 5, "10.00")}})
	path := itemPath(item.ID)
	tests := []struct {
		name      string
		target    string
		corrected bool
		docs      string
		want      []string
		absent    []string
		// newest is what the newest row holds: on the recorded ledger, the
		// correction of P1 from 3 to 5, and the balance after it.
		newest []string
	}{
		{
			name: "recorded", target: path + "?view=recorded", docs: "1,2,1", want: []string{"&#43;3", "&#43;4"},
			newest: []string{`<span class="font-medium text-info">&#43;2</span>`, `<td class="text-right tabular-nums">9&nbsp;`},
		},
		{name: "corrected by default", target: path, corrected: true, docs: "2,1", want: []string{"&#43;5", "&#43;4"}, absent: []string{"&#43;3"}},
		{name: "corrected", target: path + "?view=corrected", corrected: true, docs: "2,1", want: []string{"&#43;5"}, absent: []string{"&#43;3"}},
		{name: "an unknown view is corrected", target: path + "?view=bogus", corrected: true, docs: "2,1", want: []string{"&#43;5"}, absent: []string{"&#43;3"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page := s.do(t, http.MethodGet, tt.target, nil, root).Body.String()
			body := ledgerPart(t, page)
			if got := strings.Join(movementDocs(body), ","); got != tt.docs {
				t.Errorf("the ledger lists purchases %s, want %s", got, tt.docs)
			}
			want := append(tt.want, ledgerSwitch(item.ID, "recorded", !tt.corrected), ledgerSwitch(item.ID, "corrected", tt.corrected),
				"every change as it was entered", "each document's current lines at its date")
			for _, w := range want {
				if !strings.Contains(body, w) {
					t.Errorf("the item page is missing %q", w)
				}
			}
			for _, a := range tt.absent {
				if strings.Contains(body, a) {
					t.Errorf("the item page shows %q", a)
				}
			}
			_, after, _ := strings.Cut(body, `<tr class="row-hover">`)
			row, _, _ := strings.Cut(after, "</tr>")
			for _, w := range tt.newest {
				if !strings.Contains(row, w) {
					t.Errorf("the newest row is %q, want it to hold %q", row, w)
				}
			}
		})
	}
}

func TestTheItemLedgerKeepsItsViewAcrossPages(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for range 22 {
		s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(item, 1, "2.00")}})
	}
	path := itemPath(item.ID)

	body := s.do(t, http.MethodGet, path+"?view=recorded", nil, root).Body.String()
	if want := `href="` + path + `?ledger.page=2&amp;view=recorded"`; !strings.Contains(body, want) {
		t.Errorf("the pager does not keep the view: missing %q", want)
	}
	rec := s.getLedgerHTMX(t, path+"?ledger.page=2&view=recorded", root)
	fragment := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(fragment, "Showing 21–22 of 22") {
		t.Fatalf("htmx page 2 = %d, not the second page", rec.Code)
	}
	// Page 1 is the default, so its link carries the view alone.
	if want := `href="` + path + `?view=recorded"`; !strings.Contains(fragment, want) {
		t.Errorf("page 2's pager does not keep the view: missing %q", want)
	}
}
