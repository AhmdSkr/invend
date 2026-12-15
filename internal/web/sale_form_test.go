package web

import (
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// saleForm is a new sale form as a browser sends it: the header, the key, and
// the cart's lines as three parallel lists, the sent line's third entry being
// the unit price.
func saleForm(key string, lines ...sentLine) url.Values {
	f := url.Values{"client": {"Acme"}, "reference": {"INV-1"}, "note": {"Delivered"}, "key": {key}}
	for _, l := range lines {
		f.Add(fieldLineItem, l[0])
		f.Add(fieldLineQty, l[1])
		f.Add(fieldLinePrice, l[2])
	}
	return f
}

// saleCount is how many sales are stored.
func (s *testSite) saleCount(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM sales")
}

// saleActions is how many sales the audit says were made.
func (s *testSite) saleActions(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM action_audit WHERE action = 'sale.create'")
}

// wantSaleLinesBack checks the form in body shows each of lines as it was
// sent, besides the one row the script clones.
func wantSaleLinesBack(t *testing.T, body string, lines []sentLine) {
	t.Helper()
	if got := strings.Count(body, "data-cart-line"); got != len(lines)+1 {
		t.Errorf("the form has %d rows, want %d and the template's", got, len(lines))
	}
	for _, l := range lines {
		for _, want := range []string{
			`name="line_item[]" value="` + template.HTMLEscapeString(l[0]) + `"`,
			`name="line_quantity[]" value="` + template.HTMLEscapeString(l[1]) + `"`,
			`name="line_price[]" value="` + template.HTMLEscapeString(l[2]) + `"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
	}
}

func TestTheNewSaleFormRenders(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 5)
	for _, client := range []string{"Bolt & Co", "Acme"} {
		s.sell(t, s.actor(t), ledger.NewSale{Client: client, Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "2.00")}})
	}

	rec := s.do(t, http.MethodGet, newSalePath, nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d", rec.Code)
	}
	for _, want := range []string{
		"New sale · Invend", "menu-active", `action="/sales/new"`, `data-sale-form`, `data-lookup-url="/sales/new/lookup"`,
		`data-currency-code="USD"`, `data-currency-symbol="$"`, `data-currency-exponent="2"`,
		`data-picker="text"`, `<datalist id="client-suggestions"><option value="Acme"></option><option value="Bolt &amp; Co"></option></datalist>`,
		`name="reference"`, `name="note"`, `<tbody id="cart-lines" role="rowgroup"`, `<template id="cart-line-template">`, `<dialog id="scan-dialog"`,
		`id="cart-search"`, `id="cart-scan" hidden`, `id="cart-total"`, `This page needs script`, `data-submit>Save sale`,
		`<h3 id="f-cart" class="font-semibold">Items sold</h3>`, `Price (USD)`, `Amount (USD)`, `<li>New sale</li>`, `name="line_price[]"`, `data-line-amount`, `data-line-stock`, `data-unit=`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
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
		first, second := keyOf(t, body), keyOf(t, s.do(t, http.MethodGet, newSalePath, nil, root).Body.String())
		if !freshKey.MatchString(first) || !freshKey.MatchString(second) || first == second {
			t.Errorf("keys %q and %q, want two different 32 hex characters", first, second)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, newSalePath, nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, newSalePath, saleForm("k", at(lamp, "1", "1.00")), ""), "/sign-in")
	})
	t.Run("the list has a button to it", func(t *testing.T) {
		list := s.do(t, http.MethodGet, salesPath, nil, root).Body.String()
		if !strings.Contains(list, `<a href="/sales/new" class="btn btn-primary btn-sm max-md:btn-md gap-1.5">`) {
			t.Error("the sales list has no New sale button")
		}
	})
}

func TestTheSaleFormIsDisabledBeforeACurrency(t *testing.T) {
	t.Parallel()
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
			body := s.do(t, http.MethodGet, newSalePath, nil, who.token).Body.String()
			for _, want := range []string{
				`id="client"`, `data-submit disabled`, `aria-controls="cart-results" disabled`, `id="cart-scan" hidden disabled`, `data-currency-code=""`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("the form is missing %q", want)
				}
			}
			if got := strings.Contains(body, link); got != who.isRoot {
				t.Errorf("the link to the currency is shown = %v, want %v", got, who.isRoot)
			}
			if got := strings.Contains(body, "Root hasn't set the currency yet, so no sale can be saved"); got == who.isRoot {
				t.Errorf("the notice for others is shown = %v, want %v", got, !who.isRoot)
			}
		})
	}
	t.Run("a post is refused", func(t *testing.T) {
		sent := []sentLine{at(lamp, "1", "1.00")}
		rec := s.do(t, http.MethodPost, newSalePath, saleForm("a-key", sent...), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, saleNoCurrency) || errorToasts(body) != 1 {
			t.Errorf("got %d, want 422 with one toast saying %q: %s", rec.Code, saleNoCurrency, body)
		}
		wantSaleLinesBack(t, body, sent)
		if keyOf(t, body) != "a-key" {
			t.Error("the key changed")
		}
		if s.saleCount(t) != 0 {
			t.Error("a sale was stored")
		}
	})
}

func TestTheCartScriptNamesTheSaleHooksTheSalePageHas(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "cart.js"))
	page := saleCartPageBody(t)
	for _, hook := range []string{"data-sale-form", "line_price[]", "data-line-amount", "data-line-stock", "data-unit"} {
		if !strings.Contains(js, hook) {
			t.Errorf("cart.js never names %s", hook)
		}
		if !strings.Contains(page, hook) {
			t.Errorf("the sale page has no %s", hook)
		}
	}
	for _, hook := range []string{"data-purchase-form", "line_cost[]", "data-line-cost", "data-line-average"} {
		if strings.Contains(page, hook) {
			t.Errorf("the sale page has %s, a purchase's hook", hook)
		}
	}
}

// saleCartPageBody is the sale page drawn with a refused line, so every hook
// the server draws is there.
func saleCartPageBody(t *testing.T) string {
	t.Helper()
	return renderPage(t, saleFormPage{
		viewer: viewer{Username: "root", IsRoot: true},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Lines:  []cartLine{{ItemText: "4", Quantity: "3", Cost: "1.00", SKU: "LMP", Name: "Desk lamp", Unit: "box", OnHand: 2, IsKnown: true, IsArchived: true, Reason: []messagePart{{Text: "This item is archived."}}}},
		Key:    "0123456789abcdef0123456789abcdef",
	}).Body.String()
}

func TestSavingASale(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.stock(t, lamp, 5)
	s.stock(t, bulb, 9)
	form := saleForm("0123456789abcdef0123456789abcdef", at(lamp, "3", "10.00"), at(bulb, " 5 ", "0.50"))
	form.Set("client", "  Acme  ")

	t.Run("a good post goes to the receipt and the stock falls", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newSalePath, form, root)
		wantRedirect(t, rec, salePath(1))
		got, err := s.sales.Get(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Client != "Acme" || got.Reference != "INV-1" || got.Note != "Delivered" || len(got.Lines) != 2 || got.Total != 3250 {
			t.Errorf("stored %+v, want Acme, INV-1, the note, two lines and a total of 3250", got)
		}
		if got.Lines[1].ItemID != bulb.ID || got.Lines[1].Quantity != 5 || got.Lines[1].UnitPrice != 50 {
			t.Errorf("second line %+v, want 5 bulbs at 50", got.Lines[1])
		}
		if info, err := s.purchases.ItemStock(t.Context(), lamp.ID); err != nil || info.Quantity != 2 {
			t.Errorf("stock = %+v, %v; want 2 lamps left", info, err)
		}
		if s.saleCount(t) != 1 || s.saleActions(t) != 1 {
			t.Errorf("%d sales and %d actions, want one of each", s.saleCount(t), s.saleActions(t))
		}
	})
	t.Run("the same key with the same sale goes to the same receipt and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		wantRedirect(t, s.do(t, http.MethodPost, newSalePath, form, root), salePath(1))
		if s.saleCount(t) != 1 || s.actionCount(t) != actions {
			t.Errorf("%d sales and %d actions, want 1 and %d: a replay writes nothing", s.saleCount(t), s.actionCount(t), actions)
		}
		if info, err := s.purchases.ItemStock(t.Context(), lamp.ID); err != nil || info.Quantity != 2 {
			t.Errorf("stock = %+v, %v; want 2 lamps, sold once", info, err)
		}
	})
}

func TestARefusedSaleComesBackWithWhatWasSent(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "box"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp"})
	s.stock(t, lamp, 2)
	s.stock(t, bulb, 5)
	s.stock(t, old, 3)
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	const sentKey = "feedfeedfeedfeedfeedfeedfeedfeed"
	long := func(n int) string { return strings.Repeat("x", n) }

	t.Run("an archived item and a line over its stock are both marked", func(t *testing.T) {
		sent := []sentLine{at(old, "1", "1.00"), at(lamp, "3", "9.99"), at(bulb, "2", "1.50")}
		rec := s.do(t, http.MethodPost, newSalePath, saleForm(sentKey, sent...), root)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict {
			t.Fatalf("got %d, want 409: %s", rec.Code, body)
		}
		want := []string{saleLineArchived, "Only 2 box in stock.", ""}
		got := lineReasons(body)
		if len(got) != len(want) {
			t.Fatalf("%d rows, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("line %d says %q, want %q", i+1, got[i], want[i])
			}
		}
		if errorToasts(body) != 1 || !inErrorToast(body, saleRefused) {
			t.Errorf("want one toast saying %q", saleRefused)
		}
		wantSaleLinesBack(t, body, sent)
		if keyOf(t, body) != sentKey {
			t.Error("the key changed, though it was not the fault")
		}
		for _, want := range []string{`<bdi dir="auto">LMP</bdi>`, `Most you can sell: 2&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span>`, `data-stock-quantity="2"`, `data-unit="box"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
		if s.saleCount(t) != 0 || s.saleActions(t) != 0 {
			t.Error("a refused sale was stored")
		}
	})

	t.Run("a field problem on one line does not hide another line over its stock", func(t *testing.T) {
		tests := []struct {
			name  string
			lines []sentLine
			want  []string
		}{
			{
				"a line over its stock and a line with no price",
				[]sentLine{at(lamp, "3", "9.99"), at(bulb, "1", "")},
				[]string{"Only 2 box in stock.", "A price is digits with up to 2 decimals after a point, like 12.50."},
			},
			{
				"a line with a bad quantity keeps only its field reason",
				[]sentLine{at(lamp, "3", "9.99"), at(bulb, "0", "1.00")},
				[]string{"Only 2 box in stock.", "A quantity is 1 to 1000000000."},
			},
			{
				"a line over its stock with a bad price carries both reasons",
				[]sentLine{at(lamp, "3", "")},
				[]string{"A price is digits with up to 2 decimals after a point, like 12.50. Only 2 box in stock."},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := s.do(t, http.MethodPost, newSalePath, saleForm(sentKey, tt.lines...), root)
				body := rec.Body.String()
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("got %d, want 422: %s", rec.Code, body)
				}
				got := lineReasons(body)
				if !slices.Equal(got, tt.want) {
					t.Errorf("line reasons = %q, want %q", got, tt.want)
				}
				wantSaleLinesBack(t, body, tt.lines)
				if s.saleCount(t) != 0 || s.saleActions(t) != 0 {
					t.Error("a refused sale was stored")
				}
			})
		}
	})

	tests := []struct {
		name      string
		client    string
		reference string
		note      string
		lines     []sentLine
		marks     []string // each in the page
	}{
		{
			name: "a client that is too long", client: long(201), lines: []sentLine{at(lamp, "1", "10.00")},
			marks: []string{`<p id="client-error"`, `aria-describedby="client-error"`, ` autofocus`},
		},
		{
			name: "a reference and a note that are too long", reference: long(101), note: long(501), lines: []sentLine{at(lamp, "1", "10.00")},
			marks: []string{`<p id="reference-error"`, `<p id="note-error"`},
		},
		{
			name: "a quantity of 0", lines: []sentLine{at(lamp, "0", "10.00")},
			marks: []string{`data-line-reason>A quantity is 1 to 1000000000.</p>`},
		},
		{
			name: "a price that is not a price", lines: []sentLine{at(lamp, "1", "12.5.0"), at(bulb, "1", "")},
			marks: []string{`data-line-reason>A price is digits with up to 2 decimals after a point, like 12.50.</p>`},
		},
		{
			name: "a price of nothing", lines: []sentLine{at(lamp, "1", "0")},
			marks: []string{`data-line-reason>A unit price is at least`},
		},
		{
			name: "an item twice", lines: []sentLine{at(lamp, "1", "1.00"), at(lamp, "1", "1.00")},
			marks: []string{`data-line-reason>An item appears once in a sale.</p>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			form := saleForm(sentKey, tt.lines...)
			form.Set("client", tt.client)
			form.Set("reference", tt.reference)
			form.Set("note", tt.note)
			rec := s.do(t, http.MethodPost, newSalePath, form, root)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("got %d, want 422: %s", rec.Code, body)
			}
			if errorToasts(body) != 1 || !inErrorToast(body, saleRefused) {
				t.Errorf("want one toast saying %q", saleRefused)
			}
			for _, want := range tt.marks {
				if !strings.Contains(body, want) {
					t.Errorf("the form is missing %q", want)
				}
			}
			wantSaleLinesBack(t, body, tt.lines)
			if keyOf(t, body) != sentKey {
				t.Error("the key changed, though it was not the fault")
			}
			if s.saleCount(t) != 0 {
				t.Error("a refused sale was stored")
			}
		})
	}

	t.Run("a refusal keeps no key, so a valid cart still saves with it", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newSalePath, saleForm(sentKey, at(lamp, "2", "1.00"), at(bulb, "3", "2.00")), root)
		if rec.Code != http.StatusSeeOther || s.saleCount(t) != 1 {
			t.Errorf("got %d with %d sales, want a redirect and 1", rec.Code, s.saleCount(t))
		}
	})
}

func TestASaleKeyThatIsTheFaultIsReplaced(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 9)
	const used = "usedusedusedusedusedusedusedused"
	wantRedirect(t, s.do(t, http.MethodPost, newSalePath, saleForm(used, at(lamp, "1", "1.00")), root), salePath(1))

	tests := []struct {
		name    string
		key     string
		lines   []sentLine
		status  int
		message string
	}{
		{"a key used for another sale", used, []sentLine{at(lamp, "2", "1.00")}, 422, saleKeyReused},
		{"no key", "", []sentLine{at(lamp, "1", "1.00")}, 400, saleBadKey},
		{"a key with a space", "a b", []sentLine{at(lamp, "1", "1.00")}, 400, saleBadKey},
		{"a key over 64 characters", strings.Repeat("k", 65), []sentLine{at(lamp, "1", "1.00")}, 400, saleBadKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, newSalePath, saleForm(tt.key, tt.lines...), root)
			body := rec.Body.String()
			if rec.Code != tt.status || !inErrorToast(body, tt.message) || errorToasts(body) != 1 {
				t.Fatalf("got %d, want %d with one toast saying %q: %s", rec.Code, tt.status, tt.message, body)
			}
			wantSaleLinesBack(t, body, tt.lines)
			if got := keyOf(t, body); !freshKey.MatchString(got) || got == tt.key {
				t.Errorf("the key is %q, want a fresh one", got)
			}
			if s.saleCount(t) != 1 || s.saleActions(t) != 1 {
				t.Error("a refused sale wrote something")
			}
		})
	}
}

func TestASaleFormThatCannotBeReadComesBackEmpty(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})

	uneven := saleForm("k", at(lamp, "1", "1.00"))
	uneven.Add(fieldLineItem, "2")
	crowded := saleForm("k")
	for range maxCartRows + 1 {
		crowded.Add(fieldLineItem, "1")
		crowded.Add(fieldLineQty, "1")
		crowded.Add(fieldLinePrice, "1.00")
	}
	big := saleForm("k", at(lamp, "1", "1.00"))
	big.Set("note", strings.Repeat("x", maxBodyBytes))

	tests := []struct {
		name    string
		form    url.Values
		message string
	}{
		{"lists of different lengths", uneven, saleCartUnread},
		{"more lines than a page shows", crowded, saleCartUnread},
		{"a body over the limit", big, saleTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, newSalePath, tt.form, root)
			body := s.wantRefusedTo(t, rec, root, newSalePath, tt.message)
			if strings.Contains(body, `value="Acme"`) || strings.Count(body, "data-cart-line") != 1 {
				t.Error("the form keeps what could not be read")
			}
			if s.saleCount(t) != 0 {
				t.Error("a sale was stored")
			}
		})
	}
}

func TestTheSaleLookupAnswersAtItsOwnPath(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", SellingPrice: new("12.50")})

	rec := s.do(t, http.MethodGet, saleLookupPath+"?q=lamp", nil, root)
	var answer struct {
		Items []cartItemJSON `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || rec.Code != http.StatusOK || len(answer.Items) != 1 {
		t.Fatalf("got %d %q (%v), want one item", rec.Code, rec.Body.String(), err)
	}
	if got := answer.Items[0]; got.SKU != "LMP" || got.Price == nil || *got.Price != 1250 {
		t.Errorf("found %+v, want LMP at 1250", got)
	}
	wantRedirect(t, s.do(t, http.MethodGet, saleLookupPath+"?q=lamp", nil, ""), "/sign-in")
}

// The client field is the themed text combobox: it keeps what was typed after
// a refusal and is marked with the reason that says why.
func TestSaleFormUsesTheTextCombobox(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 5)
	t.Run("the form", func(t *testing.T) {
		body := s.do(t, http.MethodGet, newSalePath, nil, root).Body.String()
		for _, want := range []string{`data-picker="text"`, `<ul id="client-options" role="listbox" aria-label="Clients"`, `<input type="text" id="client" name="client" value=""`, `placeholder="Who it was sold to"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
		if strings.Contains(body, "aria-describedby=\"client-error\"") || strings.Contains(body, "input-error") {
			t.Error("a form nothing refused marks the client")
		}
	})
	t.Run("a refused form", func(t *testing.T) {
		form := saleForm("k", at(lamp, "1", "1.00"))
		form.Set("client", strings.Repeat("x", 201))
		rec := s.do(t, http.MethodPost, newSalePath, form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("got %d, want 422", rec.Code)
		}
		for _, want := range []string{`data-picker="text"`, `name="client" value="` + strings.Repeat("x", 201) + `"`, `class="input w-full pr-9 input-error" aria-invalid="true" aria-describedby="client-error"`, `<p id="client-error"`} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
	})
}

func TestTheSaleFormEscapesHostileText(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "HST", Name: hostile, Unit: hostile})
	s.stock(t, item, 5)
	s.sell(t, s.actor(t), ledger.NewSale{Client: hostile, Lines: []ledger.NewSaleLine{saleLine(item, 1, "1.00")}})
	const raw = "<script>alert(1)</script>"

	t.Run("the form", func(t *testing.T) {
		body := s.do(t, http.MethodGet, newSalePath, nil, root).Body.String()
		if strings.Contains(body, raw) || !strings.Contains(body, `<option value="&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;&lt;style&gt;">`) {
			t.Error("the clients are not escaped")
		}
	})
	t.Run("a refused form", func(t *testing.T) {
		form := saleForm("k", at(item, "9", hostile))
		form.Set("client", hostile)
		form.Set("note", hostile)
		rec := s.do(t, http.MethodPost, newSalePath, form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || strings.Contains(body, raw) {
			t.Errorf("got %d, want a 422 with everything sent escaped", rec.Code)
		}
		for _, want := range []string{
			`name="line_price[]" value="&#34;&gt;&lt;script&gt;`, `name="client" value="&#34;&gt;&lt;script&gt;`, `&lt;script&gt;alert(1)&lt;/script&gt;&lt;style&gt;</textarea>`,
			`<bdi dir="auto">&#34;&gt;&lt;script&gt;`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
	})
	t.Run("a refused line over its stock", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newSalePath, saleForm("k2", at(item, "9", "1.00")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict || strings.Contains(body, raw) || !strings.Contains(body, `Only 4 &#34;&gt;&lt;script&gt;`) {
			t.Errorf("got %d, want a 409 saying how much is in stock, escaped: %s", rec.Code, body)
		}
	})
}

// A sale never shows what its goods cost, so the form says nothing of cost
// besides item names.
func TestTheSaleFormNeverMentionsCost(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 2)

	for name, body := range map[string]string{
		"a new form":     s.do(t, http.MethodGet, newSalePath, nil, root).Body.String(),
		"a refused form": s.do(t, http.MethodPost, newSalePath, saleForm("k", at(lamp, "3", "1.00")), root).Body.String(),
	} {
		if strings.Contains(strings.ToLower(body), "cost") {
			t.Errorf("%s mentions cost", name)
		}
	}
}

func TestASaleNoteHoldsLineBreaksAndTabs(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 5)

	const sentKey = "0123456789abcdef0123456789abcdef"
	form := saleForm(sentKey, at(lamp, "1", "10.00"))
	form.Set("note", "line one\r\nline two\tend")
	wantRedirect(t, s.do(t, http.MethodPost, newSalePath, form, root), salePath(1))
	receipt := s.do(t, http.MethodGet, salePath(1), nil, root).Body.String()
	if !strings.Contains(receipt, "line one\nline two\tend") {
		t.Errorf("the receipt does not show both lines of the note: %s", receipt)
	}

	bad := saleForm("feedfeedfeedfeedfeedfeedfeedfeed", at(lamp, "1", "10.00"))
	bad.Set("note", "bell\x07")
	rec := s.do(t, http.MethodPost, newSalePath, bad, root)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(plainText(rec.Body.String()), "A note can't hold control characters other than line breaks and tabs.") {
		t.Errorf("POST = %d, want 422 with the note refused: %s", rec.Code, rec.Body.String())
	}
}

// The sale form is one column in one card, its lines say the most each can
// sell, and a refused note says so with the full sentence.
func TestTheSaleFormIsOneColumnWithTheMostYouCanSell(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.stock(t, lamp, 12)

	body := s.do(t, http.MethodPost, newSalePath, saleForm("0123456789abcdef0123456789abcdef", at(lamp, "15", "24.50")), root).Body.String()
	for _, want := range []string{
		`<h1 class="text-xl font-bold truncate">New sale</h1>`, `<h3 id="f-details" class="font-semibold">Details</h3>`, `max-md:sticky max-md:bottom-3`,
		`<label class="input input-sm w-36 tabular-nums max-md:input-md max-md:min-h-10 max-md:w-full input-error">`,
		`Most you can sell: 12&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span>`,
		`Only 12 pcs in stock.`, `[&_[data-archived]]:cursor-not-allowed`, `<dd id="cart-count" class="tabular-nums">1 line</dd>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	if strings.Contains(body, "lg:grid-cols-3") || strings.Contains(body, "Up to ") {
		t.Error("the form is still in two columns or says Up to")
	}
}
