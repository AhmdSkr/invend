package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// stocktakeSent is a line of a stocktake form as a browser sends it: the item,
// what was expected, what was counted and the cost typed, "" for none.
type stocktakeSent struct{ item, expected, counted, cost string }

// stocktakeForm is a new stocktake form as a browser sends it: the note, the
// key and the cart's lines as four parallel lists.
func stocktakeForm(note, key string, lines ...stocktakeSent) url.Values {
	f := url.Values{"note": {note}, "key": {key}}
	for _, l := range lines {
		f.Add(fieldLineItem, l.item)
		f.Add(fieldLineExpected, l.expected)
		f.Add(fieldLineCounted, l.counted)
		f.Add(fieldLineCost, l.cost)
	}
	return f
}

// stocktakeLineOf is the line of item as sent.
func stocktakeLineOf(item catalog.Item, expected, counted, cost string) stocktakeSent {
	return stocktakeSent{item: strconv.FormatInt(item.ID, 10), expected: expected, counted: counted, cost: cost}
}

// stocktakeCount is how many stocktakes are stored.
func (s *testSite) stocktakeCount(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM stocktakes")
}

// stocktakeShelf is the items a stocktake test counts, each made fresh for the
// test that asks, so no test depends on what another did to the stock.
type stocktakeShelf struct{ lamp, pen, bare, archived catalog.Item }

// shelf makes a lamp holding 12, a pen holding 3, a bare item holding none and
// an archived item that held 2.
func (s *testSite) shelf(t *testing.T) stocktakeShelf {
	t.Helper()
	made := stocktakeShelf{
		lamp:     s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"}),
		pen:      s.addItem(t, catalog.NewItem{SKU: "PEN", Name: "Blue pen"}),
		bare:     s.addItem(t, catalog.NewItem{SKU: "BRE", Name: "Bare shelf"}),
		archived: s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old thing"}),
	}
	s.stock(t, made.lamp, 12)
	s.stock(t, made.pen, 3)
	s.stock(t, made.archived, 2)
	if _, err := s.items.Archive(t.Context(), s.actor(t), made.archived.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}
	return made
}

func TestTheNewStocktakeFormRenders(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)

	rec := s.do(t, http.MethodGet, newStocktakePath, nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d", rec.Code)
	}
	for _, want := range []string{
		"New stocktake · Invend", "menu-active", `action="/stocktakes/new"`, `data-stocktake-form`,
		`data-lookup-url="/stocktakes/new/lookup"`, `name="note"`, `<label for="note" class="fieldset-legend">Note</label>`,
		`maxlength="500"`, `<textarea`, `<tbody id="cart-lines" role="rowgroup"`, `<template id="cart-line-template">`,
		`<dialog id="scan-dialog"`, `id="cart-search"`, `id="cart-scan" hidden`, `This page needs script`, `data-submit>Save</button>`,
		`>Cancel</a>`, `<h3 id="f-cart" class="font-semibold">Items counted</h3>`, `<li>New stocktake</li>`, `name="line_item[]"`,
		`name="line_expected[]"`, `name="line_counted[]"`, `data-line-change`, `data-cost-box`, `data-cost-hint`, `id="cart-count"`,
		`href="/stocktakes"`, `>Expected</th>`, `>Counted</th>`, `>Change</th>`, `Leave empty to value at the average`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	t.Run("it shows no price, total, average or stock value", func(t *testing.T) {
		for _, unwanted := range []string{
			"line_price[]", "line_quantity[]", "data-line-amount", "data-line-cost", "data-line-average", "data-stock-value", "cart-total",
			"Total", "Price", "Amount", "Average cost", `name="client"`, `name="reference"`, "data-sale-form", "data-purchase-form",
			"data-waste-form", "data-line-stock",
		} {
			if strings.Contains(body, unwanted) {
				t.Errorf("the form shows %q", unwanted)
			}
		}
	})
	t.Run("each render has its own key", func(t *testing.T) {
		first, second := keyOf(t, body), keyOf(t, s.do(t, http.MethodGet, newStocktakePath, nil, root).Body.String())
		if !freshKey.MatchString(first) || !freshKey.MatchString(second) || first == second {
			t.Errorf("keys %q and %q, want two different 32 hex characters", first, second)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, newStocktakePath, nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, newStocktakePath, stocktakeForm("x", "k"), ""), "/sign-in")
	})
}

func TestTheStocktakeFormIsDisabledBeforeACurrency(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	s.withStocktakes()
	root := s.signIn(t, rootName, key)
	body := s.do(t, http.MethodGet, newStocktakePath, nil, root).Body.String()
	for _, want := range []string{
		`data-submit disabled`, `aria-controls="cart-results" disabled`, `<textarea id="note" name="note" rows="2" maxlength="500" disabled`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
}

func TestTheStocktakeLookupAnswersLikeTheSaleFormsDoes(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 7)
	tests := []struct {
		name, target string
		wantStatus   int
		want         []string
	}{
		{name: "by search", target: newStocktakePath + "/lookup?q=lamp", wantStatus: http.StatusOK, want: []string{`"sku":"LMP"`, `"quantity":7`}},
		{name: "by SKU", target: newStocktakePath + "/lookup?sku=lmp", wantStatus: http.StatusOK, want: []string{`"name":"Desk lamp"`}},
		{name: "an unknown SKU", target: newStocktakePath + "/lookup?sku=nope", wantStatus: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodGet, tt.target, nil, root)
			if rec.Code != tt.wantStatus {
				t.Fatalf("GET = %d, want %d", rec.Code, tt.wantStatus)
			}
			for _, want := range tt.want {
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("the answer is missing %q: %s", want, rec.Body.String())
				}
			}
		})
	}
}

// newShelfSite is a new site with the stocktake routes served, root signed in
// and the shelf made, so a test starts from stock of its own.
func newShelfSite(t *testing.T) (*testSite, string, stocktakeShelf) {
	t.Helper()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	return s, root, s.shelf(t)
}

func TestCreatingAStocktake(t *testing.T) {
	t.Parallel()
	t.Run("a good form saves and goes to the stocktake with no toast", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		form := stocktakeForm("Shelf\ncount", "good-key", stocktakeLineOf(sh.lamp, "12", "10", ""), stocktakeLineOf(sh.pen, "3", "4", "1.50"))
		rec := s.do(t, http.MethodPost, newStocktakePath, form, root)
		id := s.queryCount(t, "SELECT max(id) FROM stocktakes")
		wantRedirect(t, rec, "/stocktakes/"+strconv.Itoa(id))
		if got := s.stocktakeCount(t); got != 1 {
			t.Errorf("%d stocktakes stored, want 1", got)
		}
		if got := s.queryCount(t, "SELECT count(*) FROM stocktake_lines WHERE stocktake_id = ?", id); got != 2 {
			t.Errorf("%d lines stored, want 2", got)
		}
		if strings.Contains(rec.Header().Get("Set-Cookie"), "toast") {
			t.Error("a saved stocktake sets a toast")
		}
	})
	t.Run("the same key again goes to the same stocktake and saves nothing", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		form := stocktakeForm("Once only", "same-key", stocktakeLineOf(sh.pen, "3", "4", "1.00"))
		first := s.do(t, http.MethodPost, newStocktakePath, form, root)
		second := s.do(t, http.MethodPost, newStocktakePath, form, root)
		if first.Code != http.StatusSeeOther || second.Header().Get("Location") != first.Header().Get("Location") {
			t.Errorf("got %q then %q, want the same stocktake", first.Header().Get("Location"), second.Header().Get("Location"))
		}
		if got := s.stocktakeCount(t); got != 1 {
			t.Errorf("%d stocktakes stored, want 1", got)
		}
	})
	t.Run("a key used for a different stocktake is refused with a fresh key", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		s.do(t, http.MethodPost, newStocktakePath, stocktakeForm("First", "reused-key", stocktakeLineOf(sh.pen, "3", "4", "1.00")), root)
		rec := s.do(t, http.MethodPost, newStocktakePath, stocktakeForm("Other", "reused-key", stocktakeLineOf(sh.lamp, "12", "13", "1.00")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "already used for a different stocktake") {
			t.Fatalf("got %d, want 422 saying the form was used", rec.Code)
		}
		if keyOf(t, body) == "reused-key" {
			t.Error("the form keeps the key that was refused")
		}
		if got := s.stocktakeCount(t); got != 1 {
			t.Errorf("%d stocktakes stored, want 1", got)
		}
	})
	t.Run("a missing key is refused", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		rec := s.do(t, http.MethodPost, newStocktakePath, stocktakeForm("No key", "", stocktakeLineOf(sh.pen, "3", "3", "")), root)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "key was missing or unreadable") {
			t.Errorf("got %d, want 400 saying the key was missing", rec.Code)
		}
		if got := s.stocktakeCount(t); got != 0 {
			t.Errorf("%d stocktakes stored, want none", got)
		}
	})

	refusals := []struct {
		name       string
		form       func(sh stocktakeShelf) url.Values
		wantStatus int
		want       []string
	}{
		{
			name: "a missing note",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("  ", "k1", stocktakeLineOf(sh.lamp, "12", "12", ""))
			},
			wantStatus: http.StatusUnprocessableEntity,
			want: []string{
				"The stocktake was not saved.", "A note is required.", `aria-describedby="note-error"`,
				`name="line_counted[]" value="12"`, `name="line_expected[]" value="12"`,
			},
		},
		{
			name: "a note over 500 characters",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm(strings.Repeat("n", 501), "k2", stocktakeLineOf(sh.lamp, "12", "12", ""))
			},
			wantStatus: http.StatusUnprocessableEntity, want: []string{"A note is at most 500 characters."},
		},
		{
			name: "no lines", form: func(stocktakeShelf) url.Values { return stocktakeForm("Why", "k3") },
			wantStatus: http.StatusUnprocessableEntity, want: []string{"A stocktake has 1 to 200 lines.", ">Why</textarea>"},
		},
		{
			name: "a count that is not a number",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k4", stocktakeLineOf(sh.lamp, "12", "two", ""))
			},
			wantStatus: http.StatusUnprocessableEntity,
			want:       []string{`name="line_counted[]" value="two"`, "A count is a whole number.", `aria-invalid="true"`},
		},
		{
			name: "an empty count",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k4b", stocktakeLineOf(sh.lamp, "12", " ", ""))
			},
			wantStatus: http.StatusUnprocessableEntity,
			want:       []string{"A count is required.", `aria-invalid="true"`},
		},
		{
			name: "a negative count",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k5", stocktakeLineOf(sh.lamp, "12", "-1", ""))
			},
			wantStatus: http.StatusUnprocessableEntity, want: []string{`name="line_counted[]" value="-1"`, "A counted number is 0 to"},
		},
		{
			name: "an item twice",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k6", stocktakeLineOf(sh.lamp, "12", "12", ""), stocktakeLineOf(sh.lamp, "12", "11", ""))
			},
			wantStatus: http.StatusUnprocessableEntity, want: []string{"data-line-reason", "An item appears once in a stocktake."},
		},
		{
			name: "an archived item",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k7", stocktakeLineOf(sh.archived, "2", "1", ""))
			},
			wantStatus: http.StatusConflict, want: []string{"This item is archived.", "data-archived"},
		},
		{
			name: "an item that does not exist",
			form: func(stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k8", stocktakeSent{item: "99999", expected: "1", counted: "1"})
			},
			wantStatus: http.StatusUnprocessableEntity, want: []string{`name="line_item[]" value="99999"`, "Unknown item"},
		},
		{
			name: "an item that is not a number",
			form: func(stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k9", stocktakeSent{item: "<b>", expected: "1", counted: "1"})
			},
			wantStatus: http.StatusUnprocessableEntity, want: []string{`value="&lt;b&gt;"`, "could not be read"},
		},
		{
			name: "units found of an item that holds none with no cost",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k10", stocktakeLineOf(sh.bare, "0", "3", ""))
			},
			wantStatus: http.StatusUnprocessableEntity,
			want:       []string{"A cost is required.", `name="line_cost[]" value=""`, `<div data-cost-box>`, "input-error"},
		},
		{
			name: "a cost on a line that lost units",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k11", stocktakeLineOf(sh.lamp, "12", "10", "1.00"))
			},
			wantStatus: http.StatusUnprocessableEntity,
			want: []string{
				"A cost is only for units found", `name="line_cost[]" value="1.00"`, `<div data-cost-box>`, `aria-invalid="true"`,
			},
		},
		{
			name: "a cost that is not money",
			form: func(sh stocktakeShelf) url.Values {
				return stocktakeForm("Why", "k12", stocktakeLineOf(sh.lamp, "12", "14", "abc"))
			},
			wantStatus: http.StatusUnprocessableEntity, want: []string{`name="line_cost[]" value="abc"`, "data-line-reason"},
		},
	}
	for _, tt := range refusals {
		t.Run(tt.name+" is refused with the form back", func(t *testing.T) {
			s, root, sh := newShelfSite(t)
			rec := s.do(t, http.MethodPost, newStocktakePath, tt.form(sh), root)
			body := rec.Body.String()
			if rec.Code != tt.wantStatus {
				t.Fatalf("POST = %d, want %d", rec.Code, tt.wantStatus)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("the form is missing %q", want)
				}
			}
			if got := s.stocktakeCount(t); got != 0 {
				t.Errorf("%d stocktakes stored, want none", got)
			}
			if errorToasts(body) != 1 {
				t.Errorf("the form shows %d error toasts, want 1", errorToasts(body))
			}
			for _, unwanted := range []string{"line_price[]", "line_quantity[]", "data-stock-value", "cart-total", "Average cost", "internal"} {
				if strings.Contains(body, unwanted) {
					t.Errorf("the form shows %q", unwanted)
				}
			}
		})
	}
	t.Run("an unreadable count is given one reason only", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		form := stocktakeForm("Why", "k13", stocktakeLineOf(sh.lamp, "12", "two", ""))
		body := s.do(t, http.MethodPost, newStocktakePath, form, root).Body.String()
		if got := strings.Count(body, "A count is a whole number."); got != 1 {
			t.Errorf("the count is explained %d times, want once", got)
		}
		if strings.Contains(body, "A counted number is 0 to") {
			t.Error("the ledger's reason is shown beside the form's own")
		}
	})
	t.Run("the cost box is drawn only where units were found", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		form := stocktakeForm(
			"", "k14", stocktakeLineOf(sh.lamp, "12", "15", "1.00"), stocktakeLineOf(sh.pen, "3", "2", ""), stocktakeLineOf(sh.bare, "0", "0", ""),
		)
		body := s.do(t, http.MethodPost, newStocktakePath, form, root).Body.String()
		rows := strings.Split(body, `<tr role="row" data-cart-line`)[1:]
		if len(rows) < 4 { // the three lines and the blank row of the template
			t.Fatalf("%d rows drawn, want at least 4", len(rows))
		}
		const change = `data-line-change class="tabular-nums whitespace-nowrap md:inline-block md:leading-8 max-md:font-semibold">`
		wants := []struct{ box, change string }{
			{"<div data-cost-box>", "&#43;3"}, {"<div data-cost-box hidden>", "-1"}, {"<div data-cost-box hidden>", "0"},
		}
		for i, want := range wants {
			if !strings.Contains(rows[i], want.box) {
				t.Errorf("line %d does not draw %s", i+1, want.box)
			}
			if !strings.Contains(rows[i], change+want.change+"<") {
				t.Errorf("line %d does not show the change %s", i+1, want.change)
			}
		}
		if !strings.Contains(rows[0], `<p data-cost-hint class="mt-1 text-xs text-base-content/60">`) {
			t.Error("a line of an item that holds stock does not offer to leave the cost empty")
		}
		if !strings.Contains(rows[2], `<p data-cost-hint class="mt-1 text-xs text-base-content/60" hidden>`) {
			t.Error("a line of an item that holds none offers to leave the cost empty")
		}
	})
	t.Run("what was sent comes back escaped", func(t *testing.T) {
		s, root, _ := newShelfSite(t)
		body := s.do(t, http.MethodPost, newStocktakePath, stocktakeForm("<script>alert(1)</script>", "k15"), root).Body.String()
		if strings.Contains(body, "<script>alert(1)") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Error("the note is not escaped")
		}
	})
	t.Run("lists of different lengths are refused", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		form := stocktakeForm("Why", "k16", stocktakeLineOf(sh.lamp, "12", "12", ""))
		form.Add(fieldLineCounted, "1")
		rec := s.do(t, http.MethodPost, newStocktakePath, form, root)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != newStocktakePath {
			t.Errorf("got %d to %q, want 303 back to the form", rec.Code, rec.Header().Get("Location"))
		}
	})
}

func TestACountMadeAgainstStockThatChangedComesBackWithTheNewStock(t *testing.T) {
	t.Parallel()
	t.Run("the counts and costs are kept and the expected number is the stock now", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		form := stocktakeForm("Shelf", "stale-key", stocktakeLineOf(sh.lamp, "11", "14", "1.25"), stocktakeLineOf(sh.pen, "3", "3", ""))
		rec := s.do(t, http.MethodPost, newStocktakePath, form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict {
			t.Fatalf("POST = %d, want 409", rec.Code)
		}
		for _, want := range []string{
			"The stock of Desk lamp is 12 now, not 11 as it was when you started counting. Check the count and save again.",
			`name="line_expected[]" value="12"`, `name="line_counted[]" value="14"`, `name="line_cost[]" value="1.25"`,
			`name="line_expected[]" value="3"`, `>Shelf</textarea>`, "stale-key",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
		if strings.Contains(body, `name="line_expected[]" value="11"`) {
			t.Error("the stale expected number is kept")
		}
		if strings.Contains(body, "The stock of Blue pen") {
			t.Error("a line that is not stale is named")
		}
		if errorToasts(body) != 1 {
			t.Errorf("the form shows %d error toasts, want 1", errorToasts(body))
		}
		if got := s.stocktakeCount(t); got != 0 {
			t.Errorf("%d stocktakes stored, want none", got)
		}
	})
	t.Run("each stale item is named, escaped", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		hostile := s.addItem(t, catalog.NewItem{SKU: "HST", Name: "<i>Blue pen</i>"})
		s.stock(t, hostile, 3)
		form := stocktakeForm("Shelf", "stale-key-2", stocktakeLineOf(sh.lamp, "8", "9", "1.25"), stocktakeLineOf(hostile, "5", "5", ""))
		body := s.do(t, http.MethodPost, newStocktakePath, form, root).Body.String()
		for _, want := range []string{
			"The stock of Desk lamp is 12 now, not 8 as it was when you started counting.",
			"The stock of &lt;i&gt;Blue pen&lt;/i&gt; is 3 now, not 5 as it was when you started counting.",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
		if strings.Contains(body, "<i>Blue pen</i>") {
			t.Error("an item name is not escaped")
		}
	})
	t.Run("saving again with the new stock works", func(t *testing.T) {
		s, root, sh := newShelfSite(t)
		stale := stocktakeForm("Shelf", "stale-key", stocktakeLineOf(sh.lamp, "11", "14", "1.25"))
		s.do(t, http.MethodPost, newStocktakePath, stale, root)
		fresh := stocktakeForm("Shelf", "stale-key", stocktakeLineOf(sh.lamp, "12", "14", "1.25"))
		rec := s.do(t, http.MethodPost, newStocktakePath, fresh, root)
		if rec.Code != http.StatusSeeOther {
			t.Errorf("POST = %d, want 303", rec.Code)
		}
	})
}

func TestCreatingAStocktakeBeforeACurrencyIsRefused(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	s.withStocktakes()
	root := s.signIn(t, rootName, key)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	rec := s.do(t, http.MethodPost, newStocktakePath, stocktakeForm("Why", "k1", stocktakeLineOf(lamp, "0", "0", "")), root)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "No currency is set yet, so no stocktake can be saved.") {
		t.Errorf("got %d, want 422 saying no currency is set", rec.Code)
	}
	if got := s.stocktakeCount(t); got != 0 {
		t.Errorf("%d stocktakes stored, want none", got)
	}
}

func TestTheStocktakeFormHasTheHooksTheCartScriptNeeds(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 7)
	form := stocktakeForm("", "k1", stocktakeLineOf(lamp, "7", "9", "1.00"))
	body := s.do(t, http.MethodPost, newStocktakePath, form, root).Body.String()
	js := string(embeddedFile(t, "cart.js"))
	for _, hook := range []string{
		"data-stocktake-form", "line_expected[]", "line_counted[]", "line_cost[]", "data-line-expected", "data-line-change",
		"data-cost-box", "data-cost-hint", "data-stock-quantity", "data-item-id",
	} {
		if !strings.Contains(js, hook) {
			t.Errorf("cart.js never names %s", hook)
		}
		if !strings.Contains(body, hook) {
			t.Errorf("the page has no %s", hook)
		}
	}
}

// costHint is the hint a cost box offers where the cost may be left empty,
// and costHintHidden the same hint on a line whose item holds none, where a
// cost is required, as the script hides it.
const (
	costHint       = `<p data-cost-hint class="mt-1 text-xs text-base-content/60">Leave empty to value at the average</p>`
	costHintHidden = `<p data-cost-hint class="mt-1 text-xs text-base-content/60" hidden>Leave empty to value at the average</p>`
)

// A line whose item holds none needs a cost, so its box never offers to leave
// it empty, whether the form comes back after a missing cost or after the
// stock changed under a count; a line that holds stock still offers it.
func TestARedrawnStocktakeLineOfAnEmptyItemDoesNotOfferToLeaveTheCostEmpty(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		line     func(sh stocktakeShelf) stocktakeSent
		wantCode int
		want     string
		absent   string
	}{
		{
			name:     "a missing cost on a line of an empty item",
			line:     func(sh stocktakeShelf) stocktakeSent { return stocktakeLineOf(sh.bare, "0", "3", "") },
			wantCode: http.StatusUnprocessableEntity, want: costHintHidden, absent: costHint,
		},
		{
			name:     "a stale count of an empty item",
			line:     func(sh stocktakeShelf) stocktakeSent { return stocktakeLineOf(sh.bare, "5", "3", "") },
			wantCode: http.StatusConflict, want: costHintHidden, absent: costHint,
		},
		{
			name:     "a stale count with a missing cost of an empty item",
			line:     func(sh stocktakeShelf) stocktakeSent { return stocktakeLineOf(sh.bare, "5", "9", "") },
			wantCode: http.StatusConflict, want: costHintHidden, absent: costHint,
		},
		{
			name:     "a refused cost on a line of an item that holds stock",
			line:     func(sh stocktakeShelf) stocktakeSent { return stocktakeLineOf(sh.lamp, "12", "14", "abc") },
			wantCode: http.StatusUnprocessableEntity, want: costHint,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, root, sh := newShelfSite(t)
			rec := s.do(t, http.MethodPost, newStocktakePath, stocktakeForm("Why", "hint-key", tt.line(sh)), root)
			if rec.Code != tt.wantCode {
				t.Fatalf("POST = %d, want %d", rec.Code, tt.wantCode)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tt.want) {
				t.Errorf("the form is missing %q", tt.want)
			}
			if tt.absent != "" && strings.Contains(body, tt.absent) {
				t.Errorf("the form shows %q", tt.absent)
			}
		})
	}
}
