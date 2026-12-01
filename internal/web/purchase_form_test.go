package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/ledger"
	jsonproblem "github.com/AhmdSkr/invend/internal/problem"
)

// formKey finds the key a purchase form carries.
var formKey = regexp.MustCompile(`name="key" value="([^"]*)"`)

// freshKey is the shape of a key the server makes.
var freshKey = regexp.MustCompile(`^[0-9a-f]{32}$`)

// keyOf is the key the purchase form in body carries.
func keyOf(t *testing.T, body string) string {
	t.Helper()
	m := formKey.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("the form carries no key")
	}
	return m[1]
}

// sentLine is a line of the cart as sent: the item ID, the quantity and the
// unit cost, all as text.
type sentLine [3]string

// at is the line of item as sent, for the quantity and cost.
func at(item catalog.Item, quantity, cost string) sentLine {
	return sentLine{strconv.FormatInt(item.ID, 10), quantity, cost}
}

// purchaseForm is a new purchase form as a browser sends it: the header, the
// key, and the cart's lines as three parallel lists.
func purchaseForm(key string, lines ...sentLine) url.Values {
	f := url.Values{"supplier": {"Acme"}, "reference": {"INV-1"}, "note": {"Delivered"}, "key": {key}}
	for _, l := range lines {
		f.Add(fieldLineItem, l[0])
		f.Add(fieldLineQty, l[1])
		f.Add(fieldLineCost, l[2])
	}
	return f
}

// purchaseCount is how many purchases are stored.
func (s *testSite) purchaseCount(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM purchases")
}

// purchaseActions is how many purchases the audit says were made.
func (s *testSite) purchaseActions(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM action_audit WHERE action = 'purchase.create'")
}

// errorToasts is how many error toasts body shows.
func errorToasts(body string) int { return strings.Count(body, "alert-error max-w-sm") }

// wantLinesBack checks the form in body shows each of lines as it was sent,
// besides the one row the script clones.
func wantLinesBack(t *testing.T, body string, lines []sentLine) {
	t.Helper()
	if got := strings.Count(body, "data-cart-line"); got != len(lines)+1 {
		t.Errorf("the form has %d rows, want %d and the template's", got, len(lines))
	}
	for _, l := range lines {
		for _, want := range []string{
			`name="line_item[]" value="` + template.HTMLEscapeString(l[0]) + `"`,
			`name="line_quantity[]" value="` + template.HTMLEscapeString(l[1]) + `"`,
			`name="line_cost[]" value="` + template.HTMLEscapeString(l[2]) + `"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
	}
}

func TestTheNewPurchaseFormRenders(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	for _, supplier := range []string{"Bolt & Co", "Acme"} {
		s.buy(t, s.actor(t), ledger.NewPurchase{Supplier: supplier, Lines: []ledger.NewLine{line(lamp, 1, "1.00")}})
	}

	rec := s.do(t, http.MethodGet, newPurchasePath, nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d", rec.Code)
	}
	for _, want := range []string{
		"New purchase · Invend", "menu-active", `action="/purchases/new"`, `data-purchase-form`, `data-lookup-url="/purchases/new/lookup"`,
		`data-currency-code="USD"`, `data-currency-symbol="$"`, `data-currency-exponent="2"`,
		`data-picker="text"`, `<datalist id="supplier-suggestions"><option value="Acme"></option><option value="Bolt &amp; Co"></option></datalist>`,
		`name="reference"`, `name="note"`, `<tbody id="cart-lines" role="rowgroup"`, `<template id="cart-line-template">`, `<dialog id="scan-dialog"`,
		`id="cart-search"`, `id="cart-scan" hidden`, `id="cart-total"`, `This page needs script`, `data-submit>Save purchase`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	if !strings.Contains(body, `<span id="cart-count" class="text-xs text-base-content/60">0 lines</span>`) {
		t.Error("the total row does not count the lines")
	}
	if got := strings.Count(body, "data-cart-line"); got != 1 {
		t.Errorf("the form has %d rows, want only the template's: the server clones none", got)
	}
	if strings.Contains(body, " disabled") {
		t.Error("a form with a currency has something disabled")
	}
	if errorToasts(body) != 0 {
		t.Error("a fresh form shows a toast")
	}

	t.Run("each render has its own key", func(t *testing.T) {
		first, second := keyOf(t, body), keyOf(t, s.do(t, http.MethodGet, newPurchasePath, nil, root).Body.String())
		if !freshKey.MatchString(first) || !freshKey.MatchString(second) || first == second {
			t.Errorf("keys %q and %q, want two different 32 hex characters", first, second)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, newPurchasePath, nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, newPurchasePath, purchaseForm("k", at(lamp, "1", "1.00")), ""), "/sign-in")
	})
}

func TestThePurchaseFormIsDisabledBeforeACurrency(t *testing.T) {
	s, key := siteWithoutCurrency(t)
	root := s.signIn(t, rootName, key)
	clerk := s.signInClerk(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	const link = `<a href="/currency" class="link font-semibold">Set the currency</a>`

	for _, who := range []struct {
		name, token string
		isRoot      bool
	}{{"root", root, true}, {"clerk", clerk, false}} {
		t.Run(who.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, newPurchasePath, nil, who.token).Body.String()
			for _, want := range []string{
				`id="supplier"`, `data-submit disabled`, `aria-controls="cart-results" disabled`, `id="cart-scan" hidden disabled`, `data-currency-code=""`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("the form is missing %q", want)
				}
			}
			if got := strings.Contains(body, link); got != who.isRoot {
				t.Errorf("the link to the currency is shown = %v, want %v", got, who.isRoot)
			}
			if got := strings.Contains(body, "Root hasn't set the currency yet"); got == who.isRoot {
				t.Errorf("the notice for others is shown = %v, want %v", got, !who.isRoot)
			}
		})
	}
	t.Run("a post is refused", func(t *testing.T) {
		sent := []sentLine{at(lamp, "1", "1.00")}
		rec := s.do(t, http.MethodPost, newPurchasePath, purchaseForm("a-key", sent...), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, purchaseNoCurrency) || errorToasts(body) != 1 {
			t.Errorf("got %d, want 422 with one toast saying %q: %s", rec.Code, purchaseNoCurrency, body)
		}
		wantLinesBack(t, body, sent)
		if keyOf(t, body) != "a-key" {
			t.Error("the key changed")
		}
		if s.purchaseCount(t) != 0 {
			t.Error("a purchase was stored")
		}
	})
}

// The cart is the wide left column and the details, Save and Cancel are the
// right one; nothing sticks to the bottom of the window, and the toasts sit
// above every bar.
func TestThePurchaseFormHasTwoColumns(t *testing.T) {
	body := cartPageBody(t)
	for _, want := range []string{
		`class="grid grid-cols-1 lg:grid-cols-3 gap-4 items-start"`, `lg:col-span-2" aria-label="Items bought"`,
		`class="input input-lg w-full"`, `class="btn btn-lg btn-square shrink-0"`, `aria-label="Scan with camera"`,
		`<h2 id="purchase-details-title" class="card-title text-base">Details</h2>`,
		`class="btn btn-primary btn-lg w-full" data-submit>Save purchase</button>`,
		`<a href="/purchases" class="btn btn-ghost w-full">Cancel</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	if strings.Contains(body, "sticky bottom-0") {
		t.Error("the form has a sticky bottom bar")
	}
	// Source order is the order on a narrow screen: the cart, then the details,
	// then Save and Cancel.
	last := -1
	for _, mark := range []string{`id="cart-search"`, `id="cart-total"`, `id="purchase-details-title"`, `id="supplier"`, `id="reference"`, `id="note"`, `Save purchase</button>`, `>Cancel</a>`} {
		i := strings.Index(body, mark)
		if i < 0 || i < last {
			t.Fatalf("%s is missing or out of order", mark)
		}
		last = i
	}
	rule := regexp.MustCompile(`\.toast\.page-toasts\{[^}]*z-index:(\d+)`).FindStringSubmatch(string(embeddedFile(t, "app.css")))
	if rule == nil {
		t.Fatal("the toast stack has no z-index")
	}
	if z, _ := strconv.Atoi(rule[1]); z <= 20 {
		t.Errorf("the toast stack's z-index is %d, not above the bars and lists at 20", z)
	}
}

// Below sm each cart line is a card, from the same row markup the script
// clones; the table keeps its meaning through roles.
func TestACartLineIsACardOnANarrowScreen(t *testing.T) {
	body := cartPageBody(t)
	for _, want := range []string{
		`<table id="cart" role="table" class="table table-sm max-sm:block">`,
		`<thead role="rowgroup" class="bg-base-200/60 text-xs uppercase tracking-wide max-sm:hidden">`,
		`<tbody id="cart-lines" role="rowgroup" class="max-sm:block">`,
		`<tfoot role="rowgroup" class="max-sm:block">`,
		`max-sm:flex max-sm:items-baseline max-sm:justify-between`,
		`id="cart-empty" role="row" hidden class="max-sm:block"`,
		`text-center text-base-content/60 py-12 max-sm:block`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the table is missing %q", want)
		}
	}
	// The refused line the page draws and the template's row are both cards.
	rows := regexp.MustCompile(`<tr role="row" data-cart-line `).FindAllString(body, -1)
	if len(rows) != 2 {
		t.Fatalf("%d card rows, want 2", len(rows))
	}
	for _, want := range []string{`max-sm:grid max-sm:grid-cols-2`, `max-sm:relative`, `max-sm:col-span-2`, `max-sm:pr-12`, `max-sm:absolute max-sm:right-4`} {
		if got := strings.Count(body, want); got != 2 {
			t.Errorf("%q is on %d rows, want 2", want, got)
		}
	}
	for _, label := range []string{"Quantity", "Unit cost", "Cost"} {
		cell := regexp.MustCompile(`<td role="cell" data-label="` + label + `" class="[^"]*max-sm:before:content-\[attr\(data-label\)\]"`)
		if got := len(cell.FindAllString(body, -1)); got != 2 {
			t.Errorf("%d cells labelled %q, want 2", got, label)
		}
	}
	// The inputs keep their own labels, input modes and a full width.
	for _, want := range []string{
		`inputmode="numeric" autocomplete="off" aria-label="Quantity" class="input input-sm w-20 text-right tabular-nums max-sm:w-full`,
		`inputmode="decimal" autocomplete="off" spellcheck="false" aria-label="Unit cost" class="input input-sm w-28 text-right font-mono tabular-nums max-sm:w-full`,
	} {
		if got := strings.Count(body, want); got != 2 {
			t.Errorf("%q is on %d rows, want 2", want, got)
		}
	}
	// The figures are the elements the script writes to; the average is a
	// labelled line of the item cell.
	for _, want := range []string{`data-line-average data-label="Average cost"`, `max-sm:before:content-[attr(data-label)]"></p>`, `data-line-cost>`} {
		if got := strings.Count(body, want); got != 2 {
			t.Errorf("%q is on %d rows, want 2", want, got)
		}
	}
	css := string(embeddedFile(t, "app.css"))
	for _, want := range []string{"max-sm\\:grid", "max-sm\\:before\\:content-\\[attr\\(data-label\\)\\]", "max-sm\\:hidden"} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css has no %s rule", want)
		}
	}
}

// The table's faint rule under each cell would show as stray lines inside a
// phone card, so every cell of a line drops it there; the wide table keeps it.
func TestTheCartCardsCellsHaveNoRowRules(t *testing.T) {
	body := cartPageBody(t)
	rows := regexp.MustCompile(`(?s)<tr role="row" data-cart-line.*?</tr>`).FindAllString(body, -1)
	if len(rows) < 2 {
		t.Fatalf("found %d cart lines, want a line and the template's", len(rows))
	}
	for _, row := range rows {
		cells := regexp.MustCompile(`<td role="cell"[^>]*>`).FindAllString(row, -1)
		if len(cells) != 5 {
			t.Fatalf("a line has %d cells, want 5", len(cells))
		}
		for _, cell := range cells {
			if !strings.Contains(cell, " max-sm:border-b-0 ") || strings.Contains(cell, " border-b-0 ") {
				t.Errorf("a line cell does not drop its rule on the card alone: %s", cell)
			}
		}
	}
	css := string(embeddedFile(t, "app.css"))
	if !regexp.MustCompile(`\.max-sm\\:border-b-0\{[^}]*border-bottom-width:0\}`).MatchString(css) {
		t.Error("app.css has no max-sm border-b-0 rule")
	}
}

// The cart table has five columns that fit the card at lg: the average cost
// sits under the item, the Remove button is an icon, and no input is wider
// than the compact sizes.
func TestTheCartTableHasFiveColumnsThatFitTheCard(t *testing.T) {
	body := cartPageBody(t)
	head := body[strings.Index(body, "<thead"):strings.Index(body, "</thead>")]
	if got := strings.Count(head, "<th "); got != 5 {
		t.Errorf("%d header cells, want 5", got)
	}
	for _, want := range []string{">Item</th>", ">Quantity</th>", "Unit cost (USD)</th>", ">Cost (USD)</th>", `<span class="sr-only">Remove</span>`} {
		if !strings.Contains(head, want) {
			t.Errorf("the header is missing %q", want)
		}
	}
	if strings.Contains(head, "Average cost") {
		t.Error("the header still has an Average cost column")
	}
	for _, want := range []string{`<td role="cell" colspan="5" class="text-center`, `<td role="cell" colspan="3" class="text-right`} {
		if !strings.Contains(body, want) {
			t.Errorf("the table is missing %q", want)
		}
	}
	foot := body[strings.Index(body, "<tfoot"):strings.Index(body, "</tfoot>")]
	if got := strings.Count(foot, "<td "); got != 3 {
		t.Errorf("the total row has %d cells, want the label, the amount and an empty one", got)
	}
	// In each row the average is inside the first cell, with the item and the
	// reasons, which wrap there.
	rows := strings.Split(body, `<tr role="row" data-cart-line `)[1:]
	if len(rows) != 2 {
		t.Fatalf("%d rows, want 2", len(rows))
	}
	for _, row := range rows {
		row = row[:strings.Index(row, "</tr>")]
		if got := strings.Count(row, "<td "); got != 5 {
			t.Errorf("a row has %d cells, want 5", got)
		}
		if got := strings.Count(row, "data-line-average"); got != 1 {
			t.Errorf("a row has %d average elements, want 1", got)
		}
		first := row[:strings.Index(row, "</td>")]
		if !strings.Contains(first, "data-line-average") || !strings.Contains(first, "data-line-sku") {
			t.Error("the average is not in the item cell")
		}
		for _, want := range []string{"min-w-0", "max-w-0", "whitespace-normal break-words"} {
			if !strings.Contains(first, want) {
				t.Errorf("the item cell is missing %s, so it cannot wrap", want)
			}
		}
		if !strings.Contains(row, `data-remove-line class="btn btn-ghost btn-xs btn-square" aria-label="Remove line" title="Remove line"`) {
			t.Error("the Remove button is not an icon button with a label")
		}
		if strings.Contains(row, ">Remove</button>") {
			t.Error("the Remove button still has text")
		}
	}
	// The page draws the refused line first; its reasons are in its item cell.
	if cell := rows[0][:strings.Index(rows[0], "</td>")]; !strings.Contains(cell, `<p class="text-xs text-error" data-line-reason>This item is archived.</p>`) {
		t.Error("the refused line's reasons are not in its item cell")
	}
	for _, old := range []string{"w-24", "w-32"} {
		if regexp.MustCompile(`class="input[^"]*\b` + old + `\b`).MatchString(body) {
			t.Errorf("an input is still %s wide", old)
		}
	}
	if !strings.Contains(body, `placeholder="Search SKU or name"`) {
		t.Error("the search box has not the short placeholder")
	}
}

func TestSavingAPurchase(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	form := purchaseForm("0123456789abcdef0123456789abcdef", at(lamp, "3", "10.00"), at(bulb, " 5 ", "0.50"))
	form.Set("supplier", "  Acme  ")

	t.Run("a good post goes to the receipt", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newPurchasePath, form, root)
		wantRedirect(t, rec, purchasePath(1))
		got, err := s.purchases.Get(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Supplier != "Acme" || got.Reference != "INV-1" || got.Note != "Delivered" || len(got.Lines) != 2 || got.Total != 3250 {
			t.Errorf("stored %+v, want Acme, INV-1, the note, two lines and a total of 3250", got)
		}
		if got.Lines[1].ItemID != bulb.ID || got.Lines[1].Quantity != 5 || got.Lines[1].UnitCost != 50 {
			t.Errorf("second line %+v, want 5 bulbs at 50", got.Lines[1])
		}
		if s.purchaseCount(t) != 1 || s.purchaseActions(t) != 1 {
			t.Errorf("%d purchases and %d actions, want one of each", s.purchaseCount(t), s.purchaseActions(t))
		}
	})
	t.Run("the same key with the same purchase goes to the same receipt and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		wantRedirect(t, s.do(t, http.MethodPost, newPurchasePath, form, root), purchasePath(1))
		if s.purchaseCount(t) != 1 || s.actionCount(t) != actions {
			t.Errorf("%d purchases and %d actions, want 1 and %d: a replay writes nothing", s.purchaseCount(t), s.actionCount(t), actions)
		}
		if info, err := s.purchases.ItemStock(t.Context(), lamp.ID); err != nil || info.Quantity != 3 {
			t.Errorf("stock = %+v, %v; want 3 lamps, bought once", info, err)
		}
	})
}

func TestARefusedPurchaseComesBackWithWhatWasSent(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp"})
	heavy := s.addItem(t, catalog.NewItem{SKU: "HVY", Name: "Heavy"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{
		line(lamp, 4, "2.00"), line(heavy, costing.MaxQuantity, "0"),
	}})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	const sentKey = "feedfeedfeedfeedfeedfeedfeedfeed"
	long := func(n int) string { return strings.Repeat("x", n) }

	tests := []struct {
		name      string
		supplier  string
		reference string
		note      string
		lines     []sentLine
		status    int
		toast     []string // each in the one toast
		marks     []string // each in the page
	}{
		{
			name: "a supplier that is too long", supplier: long(201), lines: []sentLine{at(lamp, "2", "10.00")}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`<p id="supplier-error"`, `aria-describedby="supplier-error"`, ` autofocus`},
		},
		{
			name: "a reference and a note that are too long", reference: long(101), note: long(501), lines: []sentLine{at(lamp, "2", "10.00")}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`<p id="reference-error"`, `<p id="note-error"`},
		},
		{
			name: "a quantity of 0", lines: []sentLine{at(lamp, "0", "10.00")}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`data-line-reason>A quantity is 1 to 1000000000.</p>`},
		},
		{
			name: "a quantity that is not a whole number", lines: []sentLine{at(lamp, "2.5", "10.00"), at(bulb, "1", "1.00")}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`data-line-reason>` + purchaseQuantityUnread + `</p>`},
		},
		{
			name: "an item that is not a whole number", lines: []sentLine{{"abc", "1", "1.00"}}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`Unknown item <bdi dir="auto">abc</bdi>`},
		},
		{
			name: "a cost that is not a price", lines: []sentLine{at(lamp, "2", "12.5.0")}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`data-line-reason>`},
		},
		{
			name: "an item that does not exist", lines: []sentLine{at(lamp, "1", "1.00"), {"999", "1", "1.00"}}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`Unknown item <bdi dir="auto">999</bdi>`, `data-line-reason>There is no such item.</p>`},
		},
		{
			name: "an item twice", lines: []sentLine{at(lamp, "1", "1.00"), at(lamp, "2", "1.00")}, status: 422,
			toast: []string{purchaseRefused}, marks: []string{`data-line-reason>An item appears once in a purchase.</p>`},
		},
		{
			name: "no lines", status: 422,
			toast: []string{purchaseRefused}, marks: []string{`id="cart-error"`},
		},
		{
			name: "many refused lines", status: 422,
			lines: []sentLine{at(lamp, "0", "1.00"), at(bulb, "0", "1.00"), at(heavy, "0", "1.00"), at(old, "0", "1.00"), at(lamp, "0", "1.00")},
			toast: []string{purchaseRefused}, marks: []string{`data-line-reason>`},
		},
		{
			name: "an archived item", lines: []sentLine{at(lamp, "1", "1.00"), at(old, "1", "1.00")}, status: 409,
			toast: []string{purchaseRefused}, marks: []string{`data-line-reason>` + purchaseLineArchived + `</p>`, `data-archived`},
		},
		{
			name: "stock over its limit", lines: []sentLine{at(heavy, "1", "1.00")}, status: 409,
			toast: []string{purchaseRefused}, marks: []string{`data-line-reason>` + template.HTMLEscapeString(purchaseLineOverLimit) + `</p>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			purchases, actions := s.purchaseCount(t), s.actionCount(t)
			form := purchaseForm(sentKey, tt.lines...)
			for field, v := range map[string]string{"supplier": tt.supplier, "reference": tt.reference, "note": tt.note} {
				if v != "" {
					form.Set(field, v)
				}
			}
			rec := s.do(t, http.MethodPost, newPurchasePath, form, root)
			body := rec.Body.String()
			if rec.Code != tt.status {
				t.Fatalf("got %d, want %d: %s", rec.Code, tt.status, body)
			}
			if got := errorToasts(body); got != 1 {
				t.Errorf("%d toasts, want 1", got)
			}
			for _, want := range tt.toast {
				if !inErrorToast(body, want) {
					t.Errorf("no toast says %q", want)
				}
			}
			if inErrorToast(body, " Line ") {
				t.Error("the toast names a line, which has its own reason")
			}
			for _, want := range tt.marks {
				if !strings.Contains(body, want) {
					t.Errorf("the form is missing %q", want)
				}
			}
			wantLinesBack(t, body, tt.lines)
			for _, field := range []string{"supplier", "reference"} {
				if sent := form.Get(field); !strings.Contains(body, `name="`+field+`" value="`+template.HTMLEscapeString(sent)+`"`) {
					t.Errorf("the form lost the %s %q", field, sent)
				}
			}
			if !strings.Contains(body, ">"+template.HTMLEscapeString(form.Get("note"))+"</textarea>") {
				t.Error("the form lost the note")
			}
			if keyOf(t, body) != sentKey {
				t.Errorf("the key is %q, want the one sent", keyOf(t, body))
			}
			if s.purchaseCount(t) != purchases || s.actionCount(t) != actions {
				t.Error("a refused purchase wrote something")
			}
		})
	}

	t.Run("the line count is refused once", func(t *testing.T) {
		body := s.do(t, http.MethodPost, newPurchasePath, purchaseForm(sentKey), root).Body.String()
		if got := strings.Count(body, "A purchase has 1 to 200 lines."); got != 1 {
			t.Errorf("the page says the line count %d times, want once", got)
		}
		if inErrorToast(body, "A purchase has 1 to 200 lines.") {
			t.Error("the toast repeats the line count")
		}
	})

	t.Run("the rows show the stock now", func(t *testing.T) {
		body := s.do(t, http.MethodPost, newPurchasePath, purchaseForm(sentKey, at(lamp, "0", "1.00")), root).Body.String()
		for _, want := range []string{`data-sku="LMP"`, `data-stock-quantity="4"`, `data-stock-value="800"`, `<bdi dir="auto">Desk lamp</bdi>`, `per <bdi dir="auto">box</bdi>`, `class="text-xs text-base-content/60">1 line</span>`} {
			if !strings.Contains(body, want) {
				t.Errorf("the row is missing %q", want)
			}
		}
	})
}

func TestAKeyThatIsTheFaultIsReplaced(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	const used = "usedusedusedusedusedusedusedused"
	wantRedirect(t, s.do(t, http.MethodPost, newPurchasePath, purchaseForm(used, at(lamp, "1", "1.00")), root), purchasePath(1))

	tests := []struct {
		name    string
		key     string
		lines   []sentLine
		status  int
		message string
	}{
		{"a key used for another purchase", used, []sentLine{at(lamp, "2", "1.00")}, 422, purchaseKeyReused},
		{"no key", "", []sentLine{at(lamp, "1", "1.00")}, 400, purchaseBadKey},
		{"a key with a space", "a b", []sentLine{at(lamp, "1", "1.00")}, 400, purchaseBadKey},
		{"a key over 64 characters", strings.Repeat("k", 65), []sentLine{at(lamp, "1", "1.00")}, 400, purchaseBadKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, newPurchasePath, purchaseForm(tt.key, tt.lines...), root)
			body := rec.Body.String()
			if rec.Code != tt.status || !inErrorToast(body, tt.message) || errorToasts(body) != 1 {
				t.Fatalf("got %d, want %d with one toast saying %q: %s", rec.Code, tt.status, tt.message, body)
			}
			wantLinesBack(t, body, tt.lines)
			if got := keyOf(t, body); !freshKey.MatchString(got) || got == tt.key {
				t.Errorf("the key is %q, want a fresh one", got)
			}
			if s.purchaseCount(t) != 1 || s.purchaseActions(t) != 1 {
				t.Error("a refused purchase wrote something")
			}
		})
	}
}

func TestAPurchaseFormThatCannotBeReadComesBackEmpty(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})

	uneven := purchaseForm("k", at(lamp, "1", "1.00"))
	uneven.Add(fieldLineItem, "2")
	crowded := purchaseForm("k")
	for range maxCartRows + 1 {
		crowded.Add(fieldLineItem, "1")
		crowded.Add(fieldLineQty, "1")
		crowded.Add(fieldLineCost, "1.00")
	}
	big := purchaseForm("k", at(lamp, "1", "1.00"))
	big.Set("note", strings.Repeat("x", maxBodyBytes))

	tests := []struct {
		name    string
		form    url.Values
		message string
	}{
		{"lists of different lengths", uneven, purchaseCartUnread},
		{"more lines than a page shows", crowded, purchaseCartUnread},
		{"a body over the limit", big, purchaseTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, newPurchasePath, tt.form, root)
			body := s.wantRefusedTo(t, rec, root, newPurchasePath, tt.message)
			if strings.Contains(body, `value="Acme"`) || strings.Count(body, "data-cart-line") != 1 {
				t.Error("the form keeps what could not be read")
			}
			if s.purchaseCount(t) != 0 {
				t.Error("a purchase was stored")
			}
		})
	}
}

// lookup asks the cart's lookup for target and returns the answer.
func (s *testSite) lookup(t *testing.T, query, token string) *httptest.ResponseRecorder {
	t.Helper()
	return s.do(t, http.MethodGet, lookupPath+"?"+query, nil, token)
}

// itemsFound decodes the items a search answered with.
func itemsFound(t *testing.T, rec *httptest.ResponseRecorder) []cartItemJSON {
	t.Helper()
	var answer struct {
		Items []cartItemJSON `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || answer.Items == nil {
		t.Fatalf("body %q is not a list of items: %v", rec.Body.String(), err)
	}
	return answer.Items
}

func TestTheCartLookupSearches(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})
	s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp"})
	for i := range 25 {
		s.addItem(t, catalog.NewItem{SKU: fmt.Sprintf("WGT-%02d", i), Name: fmt.Sprintf("Widget %02d", i)})
	}
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})

	tests := []struct {
		name  string
		query string
		want  int
		first string
	}{
		{"by name, leaving out an archived item", "q=lamp", 1, "LMP"},
		{"ignoring case", "q=DESK", 1, "LMP"},
		{"by SKU", "q=blb", 1, "BLB"},
		{"nothing matches", "q=nothing", 0, ""},
		{"a percent matches itself", "q=" + url.QueryEscape("%"), 0, ""},
		{"empty lists items by name", "q=", 20, "BLB"},
		{"no more than 20", "q=widget", 20, "WGT-00"},
		{"a few of them", "q=wgt-0", 10, "WGT-00"},
		{"200 characters", "q=" + strings.Repeat("a", 200), 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.lookup(t, tt.query, root)
			if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("got %d %q with Cache-Control %q, want 200 JSON that is not stored",
					rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
			}
			items := itemsFound(t, rec)
			found := ""
			if len(items) > 0 {
				found = items[0].SKU
			}
			if len(items) != tt.want || found != tt.first {
				t.Errorf("found %d items starting %q, want %d starting %q", len(items), found, tt.want, tt.first)
			}
		})
	}

	t.Run("each item has its stock now", func(t *testing.T) {
		got := itemsFound(t, s.lookup(t, "q=lmp", root))
		want := cartItemJSON{ID: lamp.ID, SKU: "LMP", Name: "Desk lamp", Unit: "box", Quantity: 3, Value: 3000}
		if len(got) != 1 || got[0] != want {
			t.Errorf("found %+v, want %+v", got, want)
		}
		if bulb := itemsFound(t, s.lookup(t, "q=blb", root)); bulb[0].Unit != "pcs" || bulb[0].Quantity != 0 || bulb[0].Value != 0 {
			t.Errorf("an item never bought is %+v, want its unit and no stock", bulb[0])
		}
	})
	t.Run("each item has its listed price, or null", func(t *testing.T) {
		priced := s.addItem(t, catalog.NewItem{SKU: "PRC", Name: "Priced", SellingPrice: new("12.50")})
		got := itemsFound(t, s.lookup(t, "q=priced", root))
		if len(got) != 1 || got[0].ID != priced.ID || got[0].Price == nil || *got[0].Price != 1250 {
			t.Errorf("found %+v, want the price 1250", got)
		}
		if body := s.lookup(t, "q=blb", root).Body.String(); !strings.Contains(body, `"price":null`) {
			t.Errorf("an item without a price is answered %s, want a null price", body)
		}
	})
	t.Run("the SKU names one item, ignoring case", func(t *testing.T) {
		rec := s.lookup(t, "sku=lmp", root)
		var got cartItemJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.SKU != "LMP" || got.Quantity != 3 || got.Value != 3000 {
			t.Errorf("got %d %+v (%v), want LMP with its stock", rec.Code, got, err)
		}
	})
	t.Run("a SKU of nobody, or of an archived item, is a 404 problem", func(t *testing.T) {
		for _, sku := range []string{"nope", "OLD", "", "lm"} {
			rec := s.lookup(t, "sku="+sku, root)
			var p jsonproblem.Body
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusNotFound ||
				rec.Header().Get("Content-Type") != "application/problem+json" || p.Status != http.StatusNotFound ||
				rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("sku=%q: got %d %q %+v (%v), want a 404 problem", sku, rec.Code, rec.Header().Get("Content-Type"), p, err)
			}
		}
	})
	t.Run("what can't be used is a 400 problem", func(t *testing.T) {
		for name, query := range map[string]string{
			"a search over 200 characters": "q=" + strings.Repeat("a", 201),
			"a SKU over 200 characters":    "sku=" + strings.Repeat("a", 201),
			"both given":                   "q=lamp&sku=LMP",
		} {
			rec := s.lookup(t, query, root)
			var p jsonproblem.Body
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusBadRequest ||
				rec.Header().Get("Content-Type") != "application/problem+json" || p.Status != http.StatusBadRequest {
				t.Errorf("%s: got %d %+v (%v), want a 400 problem", name, rec.Code, p, err)
			}
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.lookup(t, "q=lamp", ""), "/sign-in")
	})
}

func TestThePurchaseFormAndLookupEscapeHostileText(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "HST", Name: hostile, Unit: hostile})
	s.buy(t, s.actor(t), ledger.NewPurchase{Supplier: hostile, Lines: []ledger.NewLine{line(item, 1, "1.00")}})
	const raw = "<script>alert(1)</script>"

	t.Run("the form", func(t *testing.T) {
		body := s.do(t, http.MethodGet, newPurchasePath, nil, root).Body.String()
		if strings.Contains(body, raw) || !strings.Contains(body, `<option value="&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;&lt;style&gt;">`) {
			t.Error("the suppliers are not escaped")
		}
	})
	t.Run("a refused form", func(t *testing.T) {
		form := purchaseForm("k", at(item, "1", hostile))
		form.Set("supplier", hostile)
		form.Set("note", hostile)
		rec := s.do(t, http.MethodPost, newPurchasePath, form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || strings.Contains(body, raw) {
			t.Errorf("got %d, want a 422 with everything sent escaped", rec.Code)
		}
		for _, want := range []string{
			`name="line_cost[]" value="&#34;&gt;&lt;script&gt;`, `name="supplier" value="&#34;&gt;&lt;script&gt;`, `&lt;script&gt;alert(1)&lt;/script&gt;&lt;style&gt;</textarea>`,
			`<bdi dir="auto">&#34;&gt;&lt;script&gt;`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
	})
	t.Run("the lookup", func(t *testing.T) {
		rec := s.lookup(t, "q=hst", root)
		if strings.Contains(rec.Body.String(), raw) {
			t.Errorf("the JSON holds the text unescaped: %s", rec.Body.String())
		}
		if items := itemsFound(t, rec); len(items) != 1 || items[0].Name != hostile || items[0].Unit != hostile {
			t.Errorf("found %+v, want the item with its text intact", items)
		}
	})
}

// lineReasons is the reason each row of the form in body shows, in row order,
// "" for a row that shows none; the template's own row is left out.
func lineReasons(body string) []string {
	rows := strings.Split(body, "data-cart-line")[1:]
	reasons := make([]string, 0, len(rows))
	for _, row := range rows {
		reason := ""
		if _, after, found := strings.Cut(row, "data-line-reason>"); found {
			reason, _, _ = strings.Cut(after, "</p>")
		}
		reasons = append(reasons, reason)
	}
	return reasons[:len(reasons)-1]
}

// The supplier field is the themed text combobox: it keeps what was typed after
// a refusal and is marked with the reason that says why.
func TestPurchaseFormUsesTheTextCombobox(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	t.Run("the form", func(t *testing.T) {
		body := s.do(t, http.MethodGet, newPurchasePath, nil, root).Body.String()
		for _, want := range []string{`data-picker="text"`, `<ul id="supplier-options" role="listbox" aria-label="Suppliers"`, `<input type="text" id="supplier" name="supplier" value=""`, `placeholder="Who it was bought from"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
		if strings.Contains(body, "aria-describedby=\"supplier-error\"") || strings.Contains(body, "input-error") {
			t.Error("a form nothing refused marks the supplier")
		}
	})
	t.Run("a refused form", func(t *testing.T) {
		form := purchaseForm("k", at(lamp, "1", "1.00"))
		form.Set("supplier", strings.Repeat("x", 201))
		rec := s.do(t, http.MethodPost, newPurchasePath, form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("got %d, want 422", rec.Code)
		}
		for _, want := range []string{`data-picker="text"`, `name="supplier" value="` + strings.Repeat("x", 201) + `"`, `class="input w-full pr-9 input-error" aria-invalid="true" aria-describedby="supplier-error"`, `<p id="supplier-error"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
	})
}

func TestARefusedPurchaseMarksEveryRefusedLine(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	a := s.addItem(t, catalog.NewItem{SKU: "AAA", Name: "Item A"})
	b := s.addItem(t, catalog.NewItem{SKU: "BBB", Name: "Item B"})
	const (
		sentKey   = "feedfeedfeedfeedfeedfeedfeedfeed"
		badCost   = "A price is digits with up to 2 decimals after a point, like 12.50."
		quantity0 = "A quantity is 1 to 1000000000."
	)
	itemUnread := template.HTMLEscapeString(purchaseItemUnread)

	tests := []struct {
		name  string
		lines []sentLine
		want  []string // each row's reason, in order
	}{
		{
			name:  "every line says every reason",
			lines: []sentLine{at(a, "0", "1,5"), at(b, "", "abc")},
			want:  []string{quantity0 + " " + badCost, purchaseQuantityUnread + " " + badCost},
		},
		{
			name:  "an unreadable line among fine ones marks only that line",
			lines: []sentLine{at(a, "2", "1.00"), {"abc", "1", "1.00"}, at(b, "3", "2.00")},
			want:  []string{"", itemUnread, ""},
		},
		{
			name:  "an unreadable item and quantity say both, and its cost too",
			lines: []sentLine{{"abc", "x", "nope"}},
			want:  []string{itemUnread + " " + purchaseQuantityUnread + " " + badCost},
		},
		{
			name:  "unreadable lines before a refused one keep their order",
			lines: []sentLine{{"abc", "1", "1.00"}, at(a, "1", "1.00"), at(a, "1", "1.00")},
			want:  []string{itemUnread, "", "An item appears once in a purchase."},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, newPurchasePath, purchaseForm(sentKey, tt.lines...), root)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("got %d, want 422: %s", rec.Code, body)
			}
			got := lineReasons(body)
			if len(got) != len(tt.want) {
				t.Fatalf("%d rows, want %d", len(got), len(tt.want))
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("line %d says %q, want %q", i+1, got[i], tt.want[i])
				}
			}
			if errorToasts(body) != 1 || !inErrorToast(body, purchaseRefused) {
				t.Errorf("want one toast saying %q", purchaseRefused)
			}
			wantLinesBack(t, body, tt.lines)
			if s.purchaseCount(t) != 0 || s.purchaseActions(t) != 0 {
				t.Error("a refused purchase was stored")
			}
		})
	}

	t.Run("a refusal keeps no key, so a valid cart still saves with it", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newPurchasePath, purchaseForm(sentKey, at(a, "2", "1.00"), at(b, "3", "2.00")), root)
		if rec.Code != http.StatusSeeOther || s.purchaseCount(t) != 1 {
			t.Errorf("got %d with %d purchases, want a redirect and 1", rec.Code, s.purchaseCount(t))
		}
	})
}

func TestARefusedPurchaseMarksEveryArchivedAndOverLimitLine(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp"})
	older := s.addItem(t, catalog.NewItem{SKU: "OLR", Name: "Older lamp"})
	heavy := s.addItem(t, catalog.NewItem{SKU: "HVY", Name: "Heavy"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(heavy, costing.MaxQuantity, "0")}})
	for _, archived := range []catalog.Item{old, older} {
		if _, err := s.items.Archive(t.Context(), s.actor(t), archived.ID); err != nil {
			t.Fatal(err)
		}
	}
	lines := []sentLine{at(old, "1", "1.00"), at(heavy, "1", "1.00"), at(older, "1", "1.00")}

	rec := s.do(t, http.MethodPost, newPurchasePath, purchaseForm("feedfeedfeedfeedfeedfeedfeedfeed", lines...), root)
	body := rec.Body.String()
	if rec.Code != http.StatusConflict {
		t.Fatalf("got %d, want 409: %s", rec.Code, body)
	}
	want := []string{purchaseLineArchived, template.HTMLEscapeString(purchaseLineOverLimit), purchaseLineArchived}
	got := lineReasons(body)
	if len(got) != len(want) {
		t.Fatalf("%d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d says %q, want %q", i+1, got[i], want[i])
		}
	}
	if errorToasts(body) != 1 || !inErrorToast(body, purchaseRefused) {
		t.Errorf("want one toast saying %q", purchaseRefused)
	}
}

func TestTheCartRowShowsTheItemsUnitBesideItsQuantity(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})

	body := s.do(t, http.MethodPost, newPurchasePath, purchaseForm("feedfeedfeedfeedfeedfeedfeedfeed", at(lamp, "0", "1.00")), root).Body.String()
	rows := strings.Split(body, "data-cart-line")
	if len(rows) != 3 {
		t.Fatalf("%d rows, want the sent one and the template's", len(rows)-1)
	}
	want := `aria-label="Quantity" class="input input-sm w-20 text-right tabular-nums max-sm:w-full input-error"><span data-line-unit class="max-w-40 shrink-0">&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span></span>`
	if !strings.Contains(rows[1], want) {
		t.Errorf("the row does not show the unit beside its quantity: %s", rows[1])
	}
	if strings.Contains(rows[1], `data-line-unit class="min-w-0"`) {
		t.Error("the unit can still shrink to a letter per line")
	}
	if !strings.Contains(rows[2], `<span data-line-unit class="max-w-40 shrink-0"></span>`) {
		t.Error("the template's row shows a unit before an item is in it")
	}
}
