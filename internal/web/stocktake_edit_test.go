package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// stocktakeEditForm is a stocktake's edit form as a browser sends it: the note,
// the version it was read at and the cart's lines as four parallel lists.
func stocktakeEditForm(version int64, note string, lines ...stocktakeSent) url.Values {
	f := stocktakeForm(note, "", lines...)
	f.Del(fieldKey)
	f.Set("version", strconv.FormatInt(version, 10))
	return f
}

// mustGetStocktake reads stocktake id.
func (s *testSite) mustGetStocktake(t *testing.T, id int64) ledger.Stocktake {
	t.Helper()
	stocktake, err := s.site.stocktakes.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return stocktake
}

// shelfCount makes the shelf, an ink item holding 5 that no stocktake counts,
// then a stocktake that counts 14 lamps against 12, found at 3.00 each, and 2
// pens against 3.
func (s *testSite) shelfCount(t *testing.T) (stocktakeShelf, catalog.Item, ledger.Stocktake) {
	t.Helper()
	shelf := s.shelf(t)
	ink := s.addItem(t, catalog.NewItem{SKU: "INK", Name: "Black ink"})
	s.stock(t, ink, 5)
	time.Sleep(2 * time.Millisecond)
	made := s.count(t, "Shelf check",
		ledger.NewStocktakeLine{ItemID: shelf.lamp.ID, Expected: 12, Counted: 14, UnitCost: "3.00"},
		ledger.NewStocktakeLine{ItemID: shelf.pen.ID, Expected: 3, Counted: 2},
	)
	return shelf, ink, made
}

// stocktakeRecosting stores, in this order, 10 lamps bought at 10.00, a
// stocktake that finds 2 more at 20.00, a sale of 2, a waste of 1 and a
// stocktake that counts one lamp less than the books hold, so that a change
// to the first stocktake re-costs the sale, the waste and the second stocktake.
// The ledger orders documents by their millisecond time, so each step waits
// it out.
func (s *testSite) stocktakeRecosting(t *testing.T) (lamp catalog.Item, first, last ledger.Stocktake, sale ledger.Sale, waste ledger.Waste) {
	t.Helper()
	lamp = s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	first = s.count(t, "First", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 10, Counted: 12, UnitCost: "20.00"})
	time.Sleep(2 * time.Millisecond)
	sale = s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "30.00")}})
	time.Sleep(2 * time.Millisecond)
	waste = s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
	time.Sleep(2 * time.Millisecond)
	last = s.countStock(t, lamp, 9, 8)
	return lamp, first, last, sale, waste
}

func TestTheStocktakeEditFormShowsTheStocktakeAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)

	rec := s.do(t, http.MethodGet, stocktakeEditPath(made.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit stocktake #0001 · Invend", `action="/stocktakes/1/edit"`, `data-stocktake-form`, `name="version" value="1"`,
		`<li><a href="/stocktakes">Stocktakes</a></li>`, `<li><a href="/stocktakes/1">Stocktake #0001</a></li>`, "<li>Edit</li>",
		">Shelf check\nsecond line</textarea>", `data-submit>Save changes`, `href="/stocktakes/1" class="btn btn-ghost w-full">Cancel`,
		`data-lookup-url="/stocktakes/1/edit/lookup"`, `name="line_expected[]" value="10"`, `name="line_counted[]" value="12"`,
		`name="line_counted[]" value="8"`, `name="line_cost[]" value="` + typedFigure + `"`, "&#43;2", ">-2<",
		`<div data-cost-box><label`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the edit form is missing %q", want)
		}
	}
	t.Run("only a line that found units shows its cost box", func(t *testing.T) {
		if got := strings.Count(body, `<div data-cost-box><label`); got != 1 {
			t.Errorf("%d cost boxes shown, want 1", got)
		}
	})
	t.Run("the typed cost is shown once, in its box", func(t *testing.T) {
		if got := strings.Count(body, typedFigure); got != 1 {
			t.Errorf("the typed cost appears %d times, want 1", got)
		}
	})
	t.Run("it shows no other price, total or key", func(t *testing.T) {
		for _, absent := range []string{`name="key"`, "Total", "Price", "Amount", "Average cost", "data-up-to", "line_quantity[]"} {
			if strings.Contains(body, absent) {
				t.Errorf("the edit form shows %q", absent)
			}
		}
	})
	t.Run("an unknown stocktake is not found", func(t *testing.T) {
		for _, path := range []string{"/stocktakes/99/edit", "/stocktakes/01/edit"} {
			if rec := s.do(t, http.MethodGet, path, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, "/stocktakes/99/edit", stocktakeEditForm(1, "x"), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown stocktake = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, stocktakeEditPath(made.ID), nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, stocktakeEditPath(made.ID), stocktakeEditForm(1, "x"), ""), "/sign-in")
	})
}

func TestSavingAStocktakeEdit(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	shelf, ink, made := s.shelfCount(t)
	lamp, pen := shelf.lamp, shelf.pen

	type stored struct {
		expected, counted int64
		cost              string
	}
	tests := []struct {
		name  string
		form  func(version int64) url.Values
		note  string
		lines map[string]stored // SKU to what the line holds
	}{
		{
			name: "a new count",
			form: func(v int64) url.Values {
				return stocktakeEditForm(v, "Shelf check", stocktakeLineOf(lamp, "12", "15", "3.00"), stocktakeLineOf(pen, "3", "2", ""))
			},
			note:  "Shelf check",
			lines: map[string]stored{"LMP": {12, 15, "3.00"}, "PEN": {3, 2, ""}},
		},
		{
			name: "a new cost and note",
			form: func(v int64) url.Values {
				return stocktakeEditForm(v, "Recount", stocktakeLineOf(lamp, "12", "15", "6.37"), stocktakeLineOf(pen, "3", "2", ""))
			},
			note:  "Recount",
			lines: map[string]stored{"LMP": {12, 15, "6.37"}, "PEN": {3, 2, ""}},
		},
		{
			name: "a line removed",
			form: func(v int64) url.Values {
				return stocktakeEditForm(v, "Recount", stocktakeLineOf(lamp, "12", "15", "6.37"))
			},
			note:  "Recount",
			lines: map[string]stored{"LMP": {12, 15, "6.37"}},
		},
		{
			name: "a line added carries the stock before the stocktake",
			form: func(v int64) url.Values {
				return stocktakeEditForm(v, "Recount", stocktakeLineOf(lamp, "12", "15", "6.37"), stocktakeLineOf(ink, "5", "7", "2.00"))
			},
			note:  "Recount",
			lines: map[string]stored{"LMP": {12, 15, "6.37"}, "INK": {5, 7, "2.00"}},
		},
	}
	version := made.Version
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantRedirect(t, s.do(t, http.MethodPost, stocktakeEditPath(made.ID), tt.form(version), root), stocktakePath(made.ID))
			got := s.mustGetStocktake(t, made.ID)
			if got.Version != version+1 || got.Note != tt.note {
				t.Fatalf("stored version %d with note %q, want %d with %q", got.Version, got.Note, version+1, tt.note)
			}
			live := liveStocktakeLines(got)
			if len(live) != len(tt.lines) {
				t.Fatalf("%d live lines, want %d", len(live), len(tt.lines))
			}
			for _, l := range live {
				want := tt.lines[l.SKU]
				if l.Expected != want.expected || l.Counted != want.counted || l.UnitCost != want.cost {
					t.Errorf("%s: expected %d counted %d cost %q, want %d, %d and %q",
						l.SKU, l.Expected, l.Counted, l.UnitCost, want.expected, want.counted, want.cost)
				}
			}
			version = got.Version
		})
	}
	t.Run("the page shows no cost", func(t *testing.T) {
		page := s.do(t, http.MethodGet, stocktakePath(made.ID), nil, root).Body.String()
		for _, absent := range []string{`value="6.37"`, `>6.37`, `&nbsp;6.37`, `value="2.00"`, `>2.00`, `&nbsp;2.00`, "<bdi>$</bdi>", "Unit cost"} {
			if strings.Contains(page, absent) {
				t.Errorf("the page shows %q", absent)
			}
		}
		if !strings.Contains(page, "Recount") || !strings.Contains(page, "Black ink") {
			t.Error("the page does not show the saved note and lines")
		}
	})
	t.Run("a save that changes nothing goes to the page", func(t *testing.T) {
		actions := s.actionCount(t)
		form := stocktakeEditForm(version, "Recount", stocktakeLineOf(lamp, "12", "15", "6.37"), stocktakeLineOf(ink, "5", "7", "2.00"))
		wantRedirect(t, s.do(t, http.MethodPost, stocktakeEditPath(made.ID), form, root), stocktakePath(made.ID))
		if got := s.mustGetStocktake(t, made.ID); got.Version != version || s.actionCount(t) != actions {
			t.Errorf("stocktake at version %d, want %d: an unchanged save wrote something", got.Version, version)
		}
	})
}

func TestARefusedStocktakeEditShowsWhatWasSent(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	shelf, ink, made := s.shelfCount(t)
	lamp, pen := shelf.lamp, shelf.pen
	actions := s.actionCount(t)

	t.Run("a blank note is marked beside the note", func(t *testing.T) {
		form := stocktakeEditForm(made.Version, "  ", stocktakeLineOf(lamp, "12", "14", "3.00"), stocktakeLineOf(pen, "3", "2", ""))
		rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST = %d, want 422: %s", rec.Code, body)
		}
		if !strings.Contains(body, `id="note-error"`) || !inErrorToast(body, stocktakeRefused) {
			t.Error("the note is not marked, or the toast is missing")
		}
		if !strings.Contains(body, `name="version" value="1"`) {
			t.Error("the form does not carry the version")
		}
	})
	t.Run("a saved line's expected number cannot change", func(t *testing.T) {
		form := stocktakeEditForm(made.Version, "Shelf check", stocktakeLineOf(lamp, "11", "14", "3.00"), stocktakeLineOf(pen, "3", "2", ""))
		rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST = %d, want 422: %s", rec.Code, body)
		}
		got := lineReasons(body)
		if len(got) != 2 || got[0] != "The expected count of a saved line cannot change." || got[1] != "" {
			t.Errorf("the lines say %q, want the first alone refused", got)
		}
		if !strings.Contains(body, `name="line_expected[]" value="11"`) {
			t.Error("the form does not come back with what was sent")
		}
	})
	t.Run("a cost on a count that found no units is marked", func(t *testing.T) {
		form := stocktakeEditForm(made.Version, "Shelf check", stocktakeLineOf(lamp, "12", "14", "3.00"), stocktakeLineOf(pen, "3", "2", "5.00"))
		rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST = %d, want 422: %s", rec.Code, body)
		}
		got := lineReasons(body)
		if len(got) != 2 || got[0] != "" || got[1] == "" {
			t.Errorf("the lines say %q, want the second alone refused", got)
		}
		if !strings.Contains(body, `name="line_cost[]" value="5.00"`) || !strings.Contains(body, "input-error") {
			t.Error("the cost box is not shown with what was typed, marked")
		}
		if !inErrorToast(body, stocktakeRefused) {
			t.Errorf("want a toast saying %q", stocktakeRefused)
		}
	})
	t.Run("a stale count on an added line names the item and keeps the counts", func(t *testing.T) {
		form := stocktakeEditForm(made.Version, "Shelf check",
			stocktakeLineOf(lamp, "12", "14", "3.00"), stocktakeLineOf(pen, "3", "2", ""), stocktakeLineOf(ink, "4", "7", "2.00"))
		rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), form, root)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict {
			t.Fatalf("POST = %d, want 409: %s", rec.Code, body)
		}
		want := "The stock of Black ink is 5 now, not 4 as it was when you started counting. Check the count and save again."
		if errorToasts(body) != 1 || !inErrorToast(body, want) {
			t.Errorf("want one toast saying %q", want)
		}
		for _, want := range []string{
			`name="line_expected[]" value="5"`, `name="line_counted[]" value="7"`, `name="line_cost[]" value="2.00"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the form is missing %q", want)
			}
		}
		if strings.Contains(body, `name="line_expected[]" value="4"`) {
			t.Error("the form keeps the stale expected number")
		}
	})
	t.Run("a stale version shows the stocktake as it is now", func(t *testing.T) {
		if _, err := s.site.stocktakes.Edit(t.Context(), s.actor(t), made.ID, ledger.StocktakeEdit{
			Version: made.Version, Note: "Changed", Lines: []ledger.NewStocktakeLine{
				{ItemID: lamp.ID, Expected: 12, Counted: 14, UnitCost: "3.00"},
				{ItemID: pen.ID, Expected: 3, Counted: 2},
			},
		}); err != nil {
			t.Fatal(err)
		}
		before := s.actionCount(t)
		form := stocktakeEditForm(made.Version, "Mine", stocktakeLineOf(lamp, "12", "14", "3.00"), stocktakeLineOf(pen, "3", "2", ""))
		rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), form, root)
		body := s.wantRefusedTo(t, rec, root, stocktakeEditPath(made.ID), stocktakeStale)
		if !strings.Contains(body, ">Changed</textarea>") || !strings.Contains(body, `name="version" value="2"`) {
			t.Error("the form does not show the current stocktake and version")
		}
		if s.actionCount(t) != before {
			t.Error("a stale edit wrote something")
		}
	})
	if s.actionCount(t) < actions {
		t.Error("the action count went backwards")
	}
}

func TestAStocktakeEditThatBreaksALaterStockNamesTheDate(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	made := s.count(t, "Count", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 5, Counted: 4})
	time.Sleep(2 * time.Millisecond)
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 4, "15.00")}})
	actions := s.actionCount(t)

	// 3 lamps left after the count cannot cover the sale of 4.
	rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), stocktakeEditForm(made.Version, "Count", stocktakeLineOf(lamp, "5", "3", "")), root)
	body := rec.Body.String()
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST = %d, want 409: %s", rec.Code, body)
	}
	want := "Stock would fall to −1 pcs on " + localTime(sale.CreatedAt) + "."
	if got := lineReasons(body); len(got) != 1 || got[0] != want {
		t.Errorf("the line says %q, want %q", got, want)
	}
	if !strings.Contains(body, `<script src="/static/local-time.`) {
		t.Error("the form does not load local-time.js")
	}
	if errorToasts(body) != 1 || !inErrorToast(body, stocktakeRefused) {
		t.Errorf("want one toast saying %q", stocktakeRefused)
	}
	if s.actionCount(t) != actions {
		t.Error("a refused edit wrote something")
	}
}

func TestAStocktakeEditOfAnArchivedItemsLineIsMarked(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb"})
	s.stock(t, lamp, 10)
	s.stock(t, bulb, 10)
	time.Sleep(2 * time.Millisecond)
	made := s.count(t, "Count",
		ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 10, Counted: 8},
		ledger.NewStocktakeLine{ItemID: bulb.ID, Expected: 10, Counted: 9},
	)
	for _, item := range []catalog.Item{lamp, bulb} {
		if _, err := s.items.Archive(t.Context(), s.actor(t), item.ID); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name  string
		lines []stocktakeSent
		want  []string // each row's reason, in order
		toast string
	}{
		{
			name:  "a changed line is marked and left alone",
			lines: []stocktakeSent{stocktakeLineOf(lamp, "10", "7", ""), stocktakeLineOf(bulb, "10", "9", "")},
			want:  []string{purchaseLineArchived, ""},
			toast: stocktakeRefused,
		},
		{
			name:  "a removed line is named in the toast",
			lines: []stocktakeSent{stocktakeLineOf(lamp, "10", "8", "")},
			want:  []string{""},
			toast: stocktakeNotSaved + " Bulb (BLB) is archived, so its line can't be removed.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actions := s.actionCount(t)
			rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), stocktakeEditForm(made.Version, "Count", tt.lines...), root)
			body := rec.Body.String()
			if rec.Code != http.StatusConflict {
				t.Fatalf("got %d, want 409: %s", rec.Code, body)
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
			if errorToasts(body) != 1 || !inErrorToast(body, tt.toast) {
				t.Errorf("want one toast saying %q", tt.toast)
			}
			if s.actionCount(t) != actions {
				t.Error("a refused edit wrote something")
			}
		})
	}
}

func TestAStocktakeEditThatLeavesNoStockToValueALaterCountNamesTheDate(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	made := s.count(t, "Count", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 3, Counted: 2})
	time.Sleep(2 * time.Millisecond)
	s.count(t, "Later", ledger.NewStocktakeLine{ItemID: lamp.ID, Expected: 2, Counted: 3})
	actions := s.actionCount(t)

	// All 3 lamps counted away leave no stock to value the unit the later count found.
	rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), stocktakeEditForm(made.Version, "Count", stocktakeLineOf(lamp, "3", "0", "")), root)
	body := rec.Body.String()
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST = %d, want 409: %s", rec.Code, body)
	}
	if !inErrorToast(body, stocktakeNotSaved) {
		t.Errorf("want a toast saying %q", stocktakeNotSaved)
	}
	text := plainText(body)
	for _, want := range []string{"Desk lamp (LMP) has no stock at ", "to value the units a stocktake found; give that stocktake a cost, or leave stock before it."} {
		if !strings.Contains(text, want) {
			t.Errorf("the toast does not say %q", want)
		}
	}
	if s.actionCount(t) != actions {
		t.Error("a refused edit wrote something")
	}
}

func TestAVoidedStocktakeCannotBeEdited(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	voided, err := s.site.stocktakes.Void(t.Context(), s.actor(t), made.ID, made.Version)
	if err != nil {
		t.Fatal(err)
	}
	lamp := voided.Lines[0]

	t.Run("the form leads to the page", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, stocktakeEditPath(made.ID), nil, root)
		body := s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeVoidedEdit)
		if strings.Contains(body, "/edit") {
			t.Error("the voided page still has an Edit button")
		}
	})
	t.Run("a post leads to the page", func(t *testing.T) {
		form := stocktakeEditForm(voided.Version, "Again", stocktakeSent{
			item: strconv.FormatInt(lamp.ItemID, 10), expected: "10", counted: "12", cost: typedFigure,
		})
		rec := s.do(t, http.MethodPost, stocktakeEditPath(made.ID), form, root)
		s.wantRefusedTo(t, rec, root, stocktakePath(made.ID), stocktakeVoidedEdit)
	})
}

func TestAStocktakeEditThatRecostsLaterDocumentsIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t).withWastes()
	_, root := s.setUp(t)
	lamp, first, last, sale, waste := s.stocktakeRecosting(t)
	form := stocktakeEditForm(first.Version, "First", stocktakeLineOf(lamp, "10", "12", "30.00"))
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, stocktakeEditPath(first.ID), form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit stocktake #0001 · Invend", `action="/stocktakes/1/edit"`, `<input type="hidden" name="version" value="1">`,
		`<input type="hidden" name="note" value="First">`, `<input type="hidden" name="line_cost[]" value="30.00">`,
		`<li><a href="/stocktakes">Stocktakes</a></li>`, `<li><a href="/stocktakes/1">Stocktake #0001</a></li>`, "<li>Edit</li>",
		"Saving Stocktake\u00a0#0001 re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Confirm saves Stocktake\u00a0#0001 and re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Sales re-costed", "Wastes re-costed", "Stocktakes re-costed",
		`href="/sales/` + strconv.FormatInt(sale.ID, 10) + `" class="link">Sale&nbsp;#0001</a>`,
		`href="/waste/` + strconv.FormatInt(waste.ID, 10) + `" class="link">Waste&nbsp;#0001</a>`,
		`href="/stocktakes/` + strconv.FormatInt(last.ID, 10) + `" class="link">Stocktake&nbsp;#0002</a>`,
		`name="cancel" value="1"`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	for _, table := range []string{"data-confirm-sale", "data-confirm-waste", "data-confirm-stocktake"} {
		if got := strings.Count(body, table); got != 1 {
			t.Errorf("%d rows of %s, want 1", got, table)
		}
	}
	for _, heading := range []string{"Sales re-costed", "Wastes re-costed"} {
		if !strings.Contains(sectionOf(body, heading), "<bdi>$</bdi>") {
			t.Errorf("the %s table shows no cost", heading)
		}
	}
	if got := sectionOf(body, "Stocktakes re-costed"); strings.Contains(got, "<bdi>$</bdi>") || strings.Contains(got, "Cost") {
		t.Errorf("the stocktakes table shows a cost: %s", got)
	}
	if s.actionCount(t) != actions || s.mustGetStocktake(t, first.ID).Version != first.Version {
		t.Fatal("asking to confirm wrote something")
	}

	t.Run("cancel shows the form with what was sent", func(t *testing.T) {
		cancel := url.Values{fieldCancel: {"1"}}
		for k, v := range form {
			cancel[k] = v
		}
		rec := s.do(t, http.MethodPost, stocktakeEditPath(first.ID), cancel, root)
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel = %d", rec.Code)
		}
		if got := rec.Body.String(); !strings.Contains(got, `name="line_cost[]" value="30.00"`) ||
			!strings.Contains(got, `name="version" value="1"`) {
			t.Error("the form does not come back with what was sent")
		}
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("confirm saves and goes to the stocktake", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, stocktakeEditPath(first.ID), confirmed(form), root), stocktakePath(first.ID))
		got := s.mustGetStocktake(t, first.ID)
		if got.Version != first.Version+1 || got.Lines[0].UnitCost != "30.00" {
			t.Errorf("stored %+v, want version %d with the cost 30.00", got, first.Version+1)
		}
	})
}

func TestTheStocktakePagesShowNoCostButTheEditFormsCostBox(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t).withWastes()
	_, root := s.setUp(t)
	lamp, first, _, _, _ := s.stocktakeRecosting(t)
	const typed = "20.00"

	t.Run("the page and its print", func(t *testing.T) {
		page := s.do(t, http.MethodGet, stocktakePath(first.ID), nil, root).Body.String()
		for _, absent := range []string{typed, "<bdi>$</bdi>", "Unit cost", "Total", "Value"} {
			if strings.Contains(page, absent) || strings.Contains(printSheet(t, page), absent) {
				t.Errorf("the page or its print shows %q", absent)
			}
		}
	})
	t.Run("the confirmation lists its stocktakes without cost", func(t *testing.T) {
		form := stocktakeEditForm(first.Version, "First", stocktakeLineOf(lamp, "10", "12", "30.00"))
		for _, path := range []string{stocktakeEditPath(first.ID), stocktakeVoidPath(first.ID)} {
			f := form
			if path == stocktakeVoidPath(first.ID) {
				f = voidForm(first.Version)
			}
			body := s.do(t, http.MethodPost, path, f, root).Body.String()
			section := sectionOf(body, "Stocktakes re-costed")
			if section == "" || strings.Contains(section, "<bdi>$</bdi>") || strings.Contains(section, "Cost") ||
				strings.Contains(section, typed) {
				t.Errorf("%s: the stocktakes table is %q, want rows without a cost", path, section)
			}
		}
	})
	t.Run("the edit form shows the typed cost in its box alone", func(t *testing.T) {
		body := s.do(t, http.MethodGet, stocktakeEditPath(first.ID), nil, root).Body.String()
		if got := strings.Count(body, typed); got != 1 || !strings.Contains(body, `name="line_cost[]" value="`+typed+`"`) {
			t.Errorf("the typed cost appears %d times, want once in its box", got)
		}
	})
}

func TestTheStocktakeEditFormEscapesWhatIsTyped(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	const hostile = `"><script>alert(1)</script>`
	item := s.addItem(t, catalog.NewItem{SKU: "ESC", Name: hostile, Unit: "pcs"})
	s.stock(t, item, 5)
	time.Sleep(2 * time.Millisecond)
	made := s.count(t, hostile, ledger.NewStocktakeLine{ItemID: item.ID, Expected: 5, Counted: 6, UnitCost: "1.00"})

	for _, tt := range []struct{ name, path string }{
		{name: "the edit form", path: stocktakeEditPath(made.ID)},
		{name: "the stocktake page", path: stocktakePath(made.ID)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := s.do(t, http.MethodGet, tt.path, nil, root).Body.String()
			if strings.Contains(body, "<script>alert(1)") {
				t.Error("the page holds the typed text unescaped")
			}
			if !strings.Contains(body, "&gt;&lt;script&gt;alert(1)") {
				t.Error("the page does not show the typed text escaped")
			}
		})
	}
}

func TestTheStocktakeEditFormLocksTheLineOfAnArchivedItem(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	made, root := s.countedLamps(t)
	if _, err := s.items.Archive(t.Context(), s.actor(t), 1); err != nil {
		t.Fatal(err)
	}

	body := s.do(t, http.MethodGet, stocktakeEditPath(made.ID), nil, root).Body.String()
	rows := editFormRows(t, body)
	if len(rows) != 2 {
		t.Fatalf("the form draws %d lines, want 2", len(rows))
	}
	t.Run("the archived line is locked", func(t *testing.T) {
		wantLockedLine(t, rows[0], "line_counted[]", "line_cost[]")
		for _, want := range []string{`name="line_counted[]" value="12"`, `name="line_cost[]" value="` + typedFigure + `"`} {
			if !strings.Contains(rows[0], want) {
				t.Errorf("the archived line does not send %q", want)
			}
		}
	})
	t.Run("the other line stays open", func(t *testing.T) {
		wantOpenLine(t, rows[1])
	})
	t.Run("the note stays editable", func(t *testing.T) {
		_, note, _ := strings.Cut(body, `<textarea id="note"`)
		note, _, _ = strings.Cut(note, ">")
		if strings.Contains(note, "readonly") || strings.Contains(note, "disabled") {
			t.Errorf("the note is locked: %s", note)
		}
	})
	t.Run("a new stocktake form locks nothing", func(t *testing.T) {
		fresh := s.do(t, http.MethodGet, "/stocktakes/new", nil, root).Body.String()
		if strings.Contains(fresh, archivedMarker) || strings.Contains(fresh, " readonly") {
			t.Error("the new form locks a line")
		}
	})
}
