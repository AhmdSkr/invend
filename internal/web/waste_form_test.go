package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// wasteForm is a new waste form as a browser sends it: the note, the key and
// the cart's lines as two parallel lists, a sent line being an item and a
// quantity.
func wasteForm(note, key string, lines ...[2]string) url.Values {
	f := url.Values{"note": {note}, "key": {key}}
	for _, l := range lines {
		f.Add(fieldLineItem, l[0])
		f.Add(fieldLineQty, l[1])
	}
	return f
}

// wasteLine is the line of item as sent, for the quantity.
func wasteLine(item catalog.Item, quantity string) [2]string {
	return [2]string{strconv.FormatInt(item.ID, 10), quantity}
}

// wasteCount is how many wastes are stored.
func (s *testSite) wasteCount(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM wastes")
}

func TestTheNewWasteFormRenders(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)

	rec := s.do(t, http.MethodGet, newWastePath, nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d", rec.Code)
	}
	for _, want := range []string{
		"New waste · Invend", "menu-active", `action="/waste/new"`, `data-waste-form`, `data-lookup-url="/waste/new/lookup"`,
		`name="note"`, `<label for="note" class="fieldset-legend">Note</label>`, `maxlength="500"`, `<textarea`,
		`<tbody id="cart-lines" role="rowgroup"`, `<template id="cart-line-template">`, `<dialog id="scan-dialog"`,
		`id="cart-search"`, `id="cart-scan" hidden`, `This page needs script`, `data-submit>Save</button>`, `>Cancel</a>`,
		`<h3 id="f-cart" class="font-semibold">Items wasted</h3>`, `<li>New waste</li>`, `name="line_item[]"`,
		`name="line_quantity[]"`, `data-line-stock`, `data-unit=`, `id="cart-count"`, `href="/waste"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	t.Run("it shows no price, cost or client", func(t *testing.T) {
		for _, unwanted := range []string{
			"line_price[]", "line_cost[]", "data-line-amount", "data-line-cost", "cart-total", "Unit cost", "Price", "Amount",
			"Total", `name="client"`, `name="reference"`, "Reference", "data-sale-form", "data-purchase-form",
		} {
			if strings.Contains(body, unwanted) {
				t.Errorf("the form shows %q", unwanted)
			}
		}
	})
	t.Run("each render has its own key", func(t *testing.T) {
		first, second := keyOf(t, body), keyOf(t, s.do(t, http.MethodGet, newWastePath, nil, root).Body.String())
		if !freshKey.MatchString(first) || !freshKey.MatchString(second) || first == second {
			t.Errorf("keys %q and %q, want two different 32 hex characters", first, second)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, newWastePath, nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, newWastePath, wasteForm("x", "k"), ""), "/sign-in")
	})
}

func TestTheWasteFormIsDisabledBeforeACurrency(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	s.withWastes()
	root := s.signIn(t, rootName, key)
	body := s.do(t, http.MethodGet, newWastePath, nil, root).Body.String()
	for _, want := range []string{`data-submit disabled`, `aria-controls="cart-results" disabled`, `<textarea id="note" name="note" rows="2" maxlength="500" disabled`} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
}

func TestTheWasteLookupAnswersLikeTheSaleFormsDoes(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	s.stock(t, lamp, 7)
	tests := []struct {
		name, target string
		wantStatus   int
		want         []string
	}{
		{name: "by search", target: newWastePath + "/lookup?q=lamp", wantStatus: http.StatusOK, want: []string{`"sku":"LMP"`, `"quantity":7`}},
		{name: "by SKU", target: newWastePath + "/lookup?sku=lmp", wantStatus: http.StatusOK, want: []string{`"name":"Desk lamp"`}},
		{name: "an unknown SKU", target: newWastePath + "/lookup?sku=nope", wantStatus: http.StatusNotFound},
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

func TestCreatingAWaste(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	pen := s.addItem(t, catalog.NewItem{SKU: "PEN", Name: "Blue pen"})
	s.stock(t, lamp, 12)
	s.stock(t, pen, 3)
	short := s.addItem(t, catalog.NewItem{SKU: "SHT", Name: "Short item"})
	s.stock(t, short, 3)
	archived := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old thing"})
	s.stock(t, archived, 2)
	if _, err := s.items.Archive(t.Context(), s.actor(t), archived.ID); err != nil {
		t.Fatalf("archive: %v", err)
	}

	t.Run("a good form saves and goes to the waste with no toast", func(t *testing.T) {
		before := s.wasteCount(t)
		rec := s.do(t, http.MethodPost, newWastePath, wasteForm("Dropped\non the floor", "good-key", wasteLine(lamp, "2"), wasteLine(pen, "1")), root)
		id := s.queryCount(t, "SELECT max(id) FROM wastes")
		wantRedirect(t, rec, "/waste/"+strconv.Itoa(id))
		if got := s.wasteCount(t); got != before+1 {
			t.Errorf("%d wastes stored, want %d", got, before+1)
		}
		if got := s.queryCount(t, "SELECT count(*) FROM waste_lines WHERE waste_id = ?", id); got != 2 {
			t.Errorf("%d lines stored, want 2", got)
		}
		if strings.Contains(rec.Header().Get("Set-Cookie"), "toast") {
			t.Error("a saved waste sets a toast")
		}
	})
	t.Run("the same key again goes to the same waste and saves nothing", func(t *testing.T) {
		form := wasteForm("Once only", "same-key", wasteLine(lamp, "1"))
		first := s.do(t, http.MethodPost, newWastePath, form, root)
		count := s.wasteCount(t)
		second := s.do(t, http.MethodPost, newWastePath, form, root)
		if first.Code != http.StatusSeeOther || second.Header().Get("Location") != first.Header().Get("Location") {
			t.Errorf("got %q then %q, want the same waste", first.Header().Get("Location"), second.Header().Get("Location"))
		}
		if got := s.wasteCount(t); got != count {
			t.Errorf("%d wastes stored, want %d", got, count)
		}
	})
	t.Run("a key used for a different waste is refused with a fresh key", func(t *testing.T) {
		s.do(t, http.MethodPost, newWastePath, wasteForm("First", "reused-key", wasteLine(lamp, "1")), root)
		count := s.wasteCount(t)
		rec := s.do(t, http.MethodPost, newWastePath, wasteForm("Other", "reused-key", wasteLine(lamp, "2")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "already used for a different waste") {
			t.Fatalf("got %d, want 422 saying the form was used", rec.Code)
		}
		if keyOf(t, body) == "reused-key" {
			t.Error("the form keeps the key that was refused")
		}
		if got := s.wasteCount(t); got != count {
			t.Errorf("%d wastes stored, want %d", got, count)
		}
	})
	t.Run("a missing key is refused", func(t *testing.T) {
		count := s.wasteCount(t)
		rec := s.do(t, http.MethodPost, newWastePath, wasteForm("No key", "", wasteLine(lamp, "1")), root)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "key was missing or unreadable") {
			t.Errorf("got %d, want 400 saying the key was missing", rec.Code)
		}
		if got := s.wasteCount(t); got != count {
			t.Errorf("%d wastes stored, want %d", got, count)
		}
	})

	refusals := []struct {
		name       string
		form       url.Values
		wantStatus int
		want       []string
	}{
		{
			name: "a missing note", form: wasteForm("  ", "k1", wasteLine(lamp, "1")), wantStatus: http.StatusUnprocessableEntity,
			want: []string{"The waste was not saved.", "A note is required.", `aria-describedby="note-error"`, `name="line_quantity[]" value="1"`},
		},
		{
			name: "a note over 500 characters", form: wasteForm(strings.Repeat("n", 501), "k2", wasteLine(lamp, "1")),
			wantStatus: http.StatusUnprocessableEntity, want: []string{"A note is at most 500 characters."},
		},
		{
			name: "no lines", form: wasteForm("Why", "k3"), wantStatus: http.StatusUnprocessableEntity,
			want: []string{"A waste has 1 to 200 lines.", ">Why</textarea>"},
		},
		{
			name: "a quantity of zero", form: wasteForm("Why", "k4", wasteLine(lamp, "0")), wantStatus: http.StatusUnprocessableEntity,
			want: []string{`name="line_quantity[]" value="0"`, "data-line-reason"},
		},
		{
			name: "a quantity that is not a number", form: wasteForm("Why", "k5", wasteLine(lamp, "two")), wantStatus: http.StatusUnprocessableEntity,
			want: []string{`name="line_quantity[]" value="two"`, "A quantity is a whole number."},
		},
		{
			name: "an item twice", form: wasteForm("Why", "k6", wasteLine(lamp, "1"), wasteLine(lamp, "2")), wantStatus: http.StatusUnprocessableEntity,
			want: []string{"data-line-reason"},
		},
		{
			name: "more than the stock", form: wasteForm("Why", "k7", wasteLine(short, "4")), wantStatus: http.StatusConflict,
			want: []string{"Only 3 pcs in stock.", "Most you can waste: 3", `name="line_quantity[]" value="4"`},
		},
		{
			name: "an archived item", form: wasteForm("Why", "k8", wasteLine(archived, "1")), wantStatus: http.StatusConflict,
			want: []string{"This item is archived.", "data-archived"},
		},
		{
			name: "an item that does not exist", form: wasteForm("Why", "k9", [2]string{"99999", "1"}), wantStatus: http.StatusUnprocessableEntity,
			want: []string{`name="line_item[]" value="99999"`, "Unknown item"},
		},
		{
			name: "an item that is not a number", form: wasteForm("Why", "k10", [2]string{"<b>", "1"}), wantStatus: http.StatusUnprocessableEntity,
			want: []string{`value="&lt;b&gt;"`, "could not be read"},
		},
	}
	for _, tt := range refusals {
		t.Run(tt.name+" is refused with the form back", func(t *testing.T) {
			count := s.wasteCount(t)
			rec := s.do(t, http.MethodPost, newWastePath, tt.form, root)
			body := rec.Body.String()
			if rec.Code != tt.wantStatus {
				t.Fatalf("POST = %d, want %d", rec.Code, tt.wantStatus)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("the form is missing %q", want)
				}
			}
			if got := s.wasteCount(t); got != count {
				t.Errorf("%d wastes stored, want %d", got, count)
			}
			if errorToasts(body) != 1 {
				t.Errorf("the form shows %d error toasts, want 1", errorToasts(body))
			}
			for _, unwanted := range []string{"line_price[]", "line_cost[]", "Unit cost", "cart-total"} {
				if strings.Contains(body, unwanted) {
					t.Errorf("the form shows %q", unwanted)
				}
			}
		})
	}
	t.Run("what was sent comes back escaped", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newWastePath, wasteForm("<script>alert(1)</script>", "k11"), root)
		body := rec.Body.String()
		if strings.Contains(body, "<script>alert(1)") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
			t.Error("the note is not escaped")
		}
	})
	t.Run("lists of different lengths are refused", func(t *testing.T) {
		form := wasteForm("Why", "k12", wasteLine(lamp, "1"))
		form.Add(fieldLineQty, "1")
		rec := s.do(t, http.MethodPost, newWastePath, form, root)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != newWastePath {
			t.Errorf("got %d to %q, want 303 back to the form", rec.Code, rec.Header().Get("Location"))
		}
	})
}

func TestCreatingAWasteBeforeACurrencyIsRefused(t *testing.T) {
	t.Parallel()
	s, key := siteWithoutCurrency(t)
	s.withWastes()
	root := s.signIn(t, rootName, key)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	rec := s.do(t, http.MethodPost, newWastePath, wasteForm("Why", "k1", wasteLine(lamp, "1")), root)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "No currency is set yet, so no waste can be saved.") {
		t.Errorf("got %d, want 422 saying no currency is set", rec.Code)
	}
	if got := s.wasteCount(t); got != 0 {
		t.Errorf("%d wastes stored, want none", got)
	}
}
