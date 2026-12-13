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

// wasteEditForm is a waste's edit form as a browser sends it: the note, the
// version it was read at and the cart's lines as two parallel lists.
func wasteEditForm(version int64, note string, lines ...[2]string) url.Values {
	f := wasteForm(note, "", lines...)
	f.Del(fieldKey)
	f.Set("version", strconv.FormatInt(version, 10))
	return f
}

// mustGetWaste reads waste id.
func (s *testSite) mustGetWaste(t *testing.T, id int64) ledger.Waste {
	t.Helper()
	waste, err := s.site.wastes.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return waste
}

// countStock stores a stocktake of item that finds the books holding expected
// and counts counted, with no cost for any unit found.
func (s *testSite) countStock(t *testing.T, item catalog.Item, expected, counted int64) ledger.Stocktake {
	t.Helper()
	made, _, err := ledger.NewStocktakes(s.db).Create(t.Context(), s.actor(t), "", ledger.NewStocktake{
		Note:  "Count",
		Lines: []ledger.NewStocktakeLine{{ItemID: item.ID, Expected: expected, Counted: counted}},
	})
	if err != nil {
		t.Fatalf("create stocktake: %v", err)
	}
	return made
}

// wasteRecosting stores, in this order, 10 lamps bought at 10.00, a waste of 2,
// 4 more bought at 20.00, a sale of 2, a waste of 1 and a stocktake that
// counts one lamp less than the books hold, so that a change to the first
// waste re-costs the sale, the second waste and the stocktake. The ledger
// orders documents by their millisecond time, so each step waits it out.
func (s *testSite) wasteRecosting(t *testing.T) (lamp catalog.Item, first, later ledger.Waste, sale ledger.Sale, count ledger.Stocktake) {
	t.Helper()
	lamp = s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	first = s.writeOff(t, "First", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 2})
	time.Sleep(2 * time.Millisecond)
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "20.00")}})
	time.Sleep(2 * time.Millisecond)
	sale = s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "30.00")}})
	time.Sleep(2 * time.Millisecond)
	later = s.writeOff(t, "Later", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
	time.Sleep(2 * time.Millisecond)
	count = s.countStock(t, lamp, 9, 8)
	return lamp, first, later, sale, count
}

func TestTheWasteEditFormShowsTheWasteAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)

	rec := s.do(t, http.MethodGet, wasteEditPath(made.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit waste #0001 · Invend", `action="/waste/1/edit"`, `data-waste-form`, `name="version" value="1"`,
		`<li><a href="/waste">Waste</a></li>`, `<li><a href="/waste/1">Waste #0001</a></li>`, "<li>Edit</li>",
		">Dropped\nfrom the shelf</textarea>", `data-submit>Save changes`, `href="/waste/1" class="btn btn-ghost w-full">Cancel`,
		`data-up-to`, `data-lookup-url="/waste/1/edit/lookup"`, `name="line_quantity[]" value="3"`, `name="line_quantity[]" value="5"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the edit form is missing %q", want)
		}
	}
	for _, absent := range []string{`name="key"`, "Unit cost", "Price"} {
		if strings.Contains(body, absent) {
			t.Errorf("the edit form shows %q", absent)
		}
	}
	// Each line may take its own units and what the item can still give.
	labels := upToLabels(body)
	if len(labels) != 2 || labels[0] != "Most you can waste: 10 pcs" || labels[1] != "Most you can waste: 10 pcs" {
		t.Errorf("labels %q, want 10 pcs for the lamps and for the bulbs", labels)
	}

	t.Run("the page leads to it", func(t *testing.T) {
		page := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
		if !strings.Contains(page, `<a href="/waste/1/edit" class="btn btn-sm">Edit</a>`) {
			t.Error("the live waste page has no Edit button")
		}
	})
	t.Run("an unknown waste is not found", func(t *testing.T) {
		for _, path := range []string{"/waste/99/edit", "/waste/01/edit"} {
			if rec := s.do(t, http.MethodGet, path, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, "/waste/99/edit", wasteEditForm(1, "x"), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown waste = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, wasteEditPath(made.ID), nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, wasteEditPath(made.ID), wasteEditForm(1, "x"), ""), "/sign-in")
	})
}

func TestTheWasteEditFormLimitsAreWorkedOutNow(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp, first, later, _, _ := s.wasteRecosting(t)

	t.Run("each waste's limit is its own units plus what is left", func(t *testing.T) {
		for _, tt := range []struct {
			name  string
			waste ledger.Waste
			want  string
		}{
			{name: "the first waste", waste: first, want: "Most you can waste: 10 pcs"},
			{name: "the later waste", waste: later, want: "Most you can waste: 9 pcs"},
		} {
			got := upToLabels(s.do(t, http.MethodGet, wasteEditPath(tt.waste.ID), nil, root).Body.String())
			if len(got) != 1 || got[0] != tt.want {
				t.Errorf("%s: labels %q, want %q", tt.name, got, tt.want)
			}
		}
	})
	t.Run("a refused form shows the limits as they are now", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, wasteEditPath(first.ID), wasteEditForm(first.Version, "x", wasteLine(lamp, "99")), root)
		if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusConflict {
			t.Fatalf("POST = %d, want a refusal: %s", rec.Code, rec.Body.String())
		}
		if got := upToLabels(rec.Body.String()); len(got) != 1 || got[0] != "Most you can waste: 10 pcs" {
			t.Errorf("labels %q, want 10 pcs", got)
		}
	})
	t.Run("a line of an archived item is left as it is", func(t *testing.T) {
		old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
		s.stock(t, old, 4)
		made := s.writeOff(t, "Old", ledger.NewWasteLine{ItemID: old.ID, Quantity: 1})
		if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, wasteEditPath(made.ID), nil, root).Body.String()
		if got := upToLabels(body); len(got) != 1 || got[0] != "" {
			t.Errorf("labels %q, want none for an archived item", got)
		}
		if !strings.Contains(body, "data-archived") {
			t.Error("the archived line is not marked")
		}
	})
}

func TestSavingAWasteEdit(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00"), line(bulb, 10, "1.00")}})
	made := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 2})

	tests := []struct {
		name  string
		form  func(version int64) url.Values
		note  string
		lines map[string]int64 // SKU to quantity
		costs map[string]int64 // SKU to line cost
	}{
		{
			name:  "a new quantity re-costs the line",
			form:  func(v int64) url.Values { return wasteEditForm(v, "Dropped", wasteLine(lamp, "3")) },
			note:  "Dropped",
			lines: map[string]int64{"LMP": 3},
			costs: map[string]int64{"LMP": 3000},
		},
		{
			name:  "a note alone",
			form:  func(v int64) url.Values { return wasteEditForm(v, "Cracked", wasteLine(lamp, "3")) },
			note:  "Cracked",
			lines: map[string]int64{"LMP": 3},
			costs: map[string]int64{"LMP": 3000},
		},
		{
			name: "a line added",
			form: func(v int64) url.Values {
				return wasteEditForm(v, "Cracked", wasteLine(lamp, "3"), wasteLine(bulb, "4"))
			},
			note:  "Cracked",
			lines: map[string]int64{"LMP": 3, "BLB": 4},
			costs: map[string]int64{"LMP": 3000, "BLB": 400},
		},
		{
			name:  "a line removed",
			form:  func(v int64) url.Values { return wasteEditForm(v, "Cracked", wasteLine(bulb, "4")) },
			note:  "Cracked",
			lines: map[string]int64{"BLB": 4},
			costs: map[string]int64{"BLB": 400},
		},
	}
	version := made.Version
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantRedirect(t, s.do(t, http.MethodPost, wasteEditPath(made.ID), tt.form(version), root), wastePath(made.ID))
			got := s.mustGetWaste(t, made.ID)
			if got.Version != version+1 || got.Note != tt.note {
				t.Fatalf("stored version %d with note %q, want %d with %q", got.Version, got.Note, version+1, tt.note)
			}
			live := liveWasteLines(got)
			if len(live) != len(tt.lines) {
				t.Fatalf("%d live lines, want %d", len(live), len(tt.lines))
			}
			for _, l := range live {
				if l.Quantity != tt.lines[l.ItemSKU] || l.LineCost != tt.costs[l.ItemSKU] {
					t.Errorf("%s: %d costing %d, want %d costing %d",
						l.ItemSKU, l.Quantity, l.LineCost, tt.lines[l.ItemSKU], tt.costs[l.ItemSKU])
				}
			}
			version = got.Version
		})
	}
	t.Run("the page shows the new cost", func(t *testing.T) {
		page := s.do(t, http.MethodGet, wastePath(made.ID), nil, root).Body.String()
		for _, want := range []string{"Cracked", "Bulb", "<bdi>$</bdi>&nbsp;4.00"} {
			if !strings.Contains(page, want) {
				t.Errorf("the page is missing %q", want)
			}
		}
	})
	t.Run("a save that changes nothing goes to the page", func(t *testing.T) {
		actions := s.actionCount(t)
		wantRedirect(t, s.do(t, http.MethodPost, wasteEditPath(made.ID), wasteEditForm(version, "Cracked", wasteLine(bulb, "4")), root), wastePath(made.ID))
		if got := s.mustGetWaste(t, made.ID); got.Version != version || s.actionCount(t) != actions {
			t.Errorf("waste at version %d, want %d: an unchanged save wrote something", got.Version, version)
		}
	})
}

func TestARefusedWasteEditShowsWhatWasSent(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	made := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
	time.Sleep(2 * time.Millisecond)
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "15.00")}})
	actions := s.actionCount(t)

	t.Run("a blank note is marked beside the note", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, wasteEditPath(made.ID), wasteEditForm(made.Version, "  ", wasteLine(lamp, "1")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST = %d, want 422: %s", rec.Code, body)
		}
		if !strings.Contains(body, `id="note-error"`) || !inErrorToast(body, wasteRefused) {
			t.Error("the note is not marked, or the toast is missing")
		}
		if !strings.Contains(body, `name="version" value="1"`) {
			t.Error("the form does not carry the version")
		}
	})
	t.Run("a line over its limit names the date", func(t *testing.T) {
		// 3 lamps wasted leave too few for the sale of 3.
		rec := s.do(t, http.MethodPost, wasteEditPath(made.ID), wasteEditForm(made.Version, "Dropped", wasteLine(lamp, "3")), root)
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
		if errorToasts(body) != 1 || !inErrorToast(body, wasteRefused) {
			t.Errorf("want one toast saying %q", wasteRefused)
		}
		if !strings.Contains(body, `name="line_quantity[]" value="3"`) {
			t.Error("the form does not come back with what was sent")
		}
	})
	t.Run("a stale version shows the waste as it is now", func(t *testing.T) {
		if _, err := s.site.wastes.Edit(t.Context(), s.actor(t), made.ID, ledger.WasteEdit{
			Version: made.Version, Note: "Changed", Lines: []ledger.NewWasteLine{{ItemID: lamp.ID, Quantity: 2}},
		}); err != nil {
			t.Fatal(err)
		}
		before := s.actionCount(t)
		rec := s.do(t, http.MethodPost, wasteEditPath(made.ID), wasteEditForm(made.Version, "Mine", wasteLine(lamp, "1")), root)
		body := s.wantRefusedTo(t, rec, root, wasteEditPath(made.ID), wasteStale)
		if !strings.Contains(body, ">Changed</textarea>") || !strings.Contains(body, `name="version" value="2"`) ||
			!strings.Contains(body, `name="line_quantity[]" value="2"`) {
			t.Error("the form does not show the current waste and version")
		}
		if s.actionCount(t) != before {
			t.Error("a stale edit wrote something")
		}
	})
	if s.actionCount(t) < actions {
		t.Error("the action count went backwards")
	}
}

func TestAWasteEditOfAnArchivedItemsLineIsMarked(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.stock(t, lamp, 10)
	s.stock(t, bulb, 10)
	made := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 3}, ledger.NewWasteLine{ItemID: bulb.ID, Quantity: 2})
	for _, item := range []catalog.Item{lamp, bulb} {
		if _, err := s.items.Archive(t.Context(), s.actor(t), item.ID); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name  string
		lines [][2]string
		want  []string // each row's reason, in order
		toast string
	}{
		{
			name:  "a changed line is marked and left alone",
			lines: [][2]string{wasteLine(lamp, "4"), wasteLine(bulb, "2")},
			want:  []string{saleLineArchived, ""},
			toast: wasteRefused,
		},
		{
			name:  "a removed line is named in the toast",
			lines: [][2]string{wasteLine(lamp, "3")},
			want:  []string{""},
			toast: wasteNotSaved + " Bulb (BLB) is archived, so its line can't be removed.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actions := s.actionCount(t)
			rec := s.do(t, http.MethodPost, wasteEditPath(made.ID), wasteEditForm(made.Version, "Dropped", tt.lines...), root)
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

func TestAVoidedWasteCannotBeEdited(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	voided, err := s.site.wastes.Void(t.Context(), s.actor(t), made.ID, made.Version)
	if err != nil {
		t.Fatal(err)
	}
	lamp := voided.Lines[0]

	t.Run("the form leads to the page", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, wasteEditPath(made.ID), nil, root)
		body := s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteVoidedEdit)
		if strings.Contains(body, "/edit") {
			t.Error("the voided page still has an Edit button")
		}
	})
	t.Run("a post leads to the page", func(t *testing.T) {
		form := wasteEditForm(voided.Version, "Again", [2]string{strconv.FormatInt(lamp.ItemID, 10), "1"})
		rec := s.do(t, http.MethodPost, wasteEditPath(made.ID), form, root)
		s.wantRefusedTo(t, rec, root, wastePath(made.ID), wasteVoidedEdit)
	})
}

func TestAWasteEditThatRecostsLaterDocumentsIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp, first, later, sale, _ := s.wasteRecosting(t)
	form := wasteEditForm(first.Version, "First", wasteLine(lamp, "3"))
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, wasteEditPath(first.ID), form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit waste #0001 · Invend", `action="/waste/1/edit"`, `<input type="hidden" name="version" value="1">`,
		`<input type="hidden" name="note" value="First">`, `<li><a href="/waste">Waste</a></li>`,
		`<li><a href="/waste/1">Waste #0001</a></li>`, "<li>Edit</li>", "Waste #0001",
		"Saving Waste\u00a0#0001 re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Confirm saves Waste\u00a0#0001 and re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		"Sales re-costed", "Wastes re-costed", "Stocktakes re-costed", "Average cost, now",
		`href="/sales/` + strconv.FormatInt(sale.ID, 10) + `" class="link">Sale&nbsp;#0001</a>`,
		`href="/waste/` + strconv.FormatInt(later.ID, 10) + `" class="link">Waste&nbsp;#0002</a>`,
		"Stocktake&nbsp;#0001",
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
	if !strings.Contains(sectionOf(body, "Wastes re-costed"), "<bdi>$</bdi>") {
		t.Error("the wastes table shows no cost")
	}
	if got := sectionOf(body, "Stocktakes re-costed"); strings.Contains(got, "<bdi>$</bdi>") || strings.Contains(got, "Cost") {
		t.Errorf("the stocktakes table shows a cost: %s", got)
	}
	if s.actionCount(t) != actions || s.mustGetWaste(t, first.ID).Version != first.Version {
		t.Fatal("asking to confirm wrote something")
	}

	t.Run("cancel shows the form with what was sent", func(t *testing.T) {
		cancel := url.Values{fieldCancel: {"1"}}
		for k, v := range form {
			cancel[k] = v
		}
		rec := s.do(t, http.MethodPost, wasteEditPath(first.ID), cancel, root)
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel = %d", rec.Code)
		}
		if got := rec.Body.String(); !strings.Contains(got, `name="line_quantity[]" value="3"`) ||
			!strings.Contains(got, `name="version" value="1"`) {
			t.Error("the form does not come back with what was sent")
		}
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("confirm saves and goes to the waste", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, wasteEditPath(first.ID), confirmed(form), root), wastePath(first.ID))
		got := s.mustGetWaste(t, first.ID)
		if got.Version != first.Version+1 || got.Lines[0].Quantity != 3 {
			t.Errorf("stored %+v, want version %d with 3 lamps", got, first.Version+1)
		}
	})
}

// sectionOf is the section of body that holds heading, up to its end, or ""
// when there is none.
func sectionOf(body, heading string) string {
	_, after, found := strings.Cut(body, heading)
	if !found {
		return ""
	}
	section, _, _ := strings.Cut(after, "</section>")
	return section
}

func TestAWasteEditThatRunsStockShortNamesNoCostForAStocktake(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	made := s.writeOff(t, "Dropped", ledger.NewWasteLine{ItemID: lamp.ID, Quantity: 1})
	time.Sleep(2 * time.Millisecond)
	s.countStock(t, lamp, 2, 3)
	actions := s.actionCount(t)

	// All 3 lamps wasted leave no stock to value the unit the stocktake found.
	rec := s.do(t, http.MethodPost, wasteEditPath(made.ID), wasteEditForm(made.Version, "Dropped", wasteLine(lamp, "3")), root)
	body := rec.Body.String()
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST = %d, want 409: %s", rec.Code, body)
	}
	if !inErrorToast(body, wasteNotSaved) {
		t.Errorf("want a toast saying %q", wasteNotSaved)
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

func TestTheWasteEditFormEscapesWhatIsTyped(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	const hostile = `"><script>alert(1)</script>`
	item := s.addItem(t, catalog.NewItem{SKU: "ESC", Name: hostile, Unit: "pcs"})
	s.stock(t, item, 5)
	made := s.writeOff(t, hostile, ledger.NewWasteLine{ItemID: item.ID, Quantity: 1})

	for _, tt := range []struct{ name, path string }{
		{name: "the edit form", path: wasteEditPath(made.ID)},
		{name: "the waste page", path: wastePath(made.ID)},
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

// editFormRows are the lines the edit form draws, in order, as the markup of
// each row; the blank row the script clones is left out.
func editFormRows(t *testing.T, body string) []string {
	t.Helper()
	pieces := strings.Split(body, `<tr role="row" data-cart-line `)[1:]
	rows := make([]string, 0, len(pieces))
	for _, piece := range pieces {
		row, _, _ := strings.Cut(piece, "</tr>")
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		t.Fatal("the form draws no lines")
	}
	return rows[:len(rows)-1]
}

const archivedMarker = `<span class="badge badge-ghost badge-sm mt-1">Archived</span>`

// wantLockedLine checks that row is a line of an archived item as an edit form
// draws it: marked, its named boxes read-only and without a Remove button.
func wantLockedLine(t *testing.T, row string, boxes ...string) {
	t.Helper()
	if !strings.Contains(row, archivedMarker) {
		t.Error("the line is not marked Archived")
	}
	if strings.Contains(row, "data-remove-line") {
		t.Error("the line offers Remove")
	}
	for _, box := range boxes {
		input, _, _ := strings.Cut(row[strings.Index(row, `name="`+box+`"`):], ">")
		if !strings.Contains(input, " readonly") {
			t.Errorf("the box %s is not read-only: %s", box, input)
		}
	}
}

// wantOpenLine checks that row is a line of an active item as an edit form
// draws it: not marked, its boxes open and with a Remove button.
func wantOpenLine(t *testing.T, row string) {
	t.Helper()
	if strings.Contains(row, archivedMarker) || strings.Contains(row, " readonly") {
		t.Error("the line is locked")
	}
	if !strings.Contains(row, "data-remove-line") {
		t.Error("the line does not offer Remove")
	}
}

func TestTheWasteEditFormLocksTheLineOfAnArchivedItem(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	made, root := s.wastedLamps(t)
	if _, err := s.items.Archive(t.Context(), s.actor(t), 1); err != nil {
		t.Fatal(err)
	}

	body := s.do(t, http.MethodGet, wasteEditPath(made.ID), nil, root).Body.String()
	rows := editFormRows(t, body)
	if len(rows) != 2 {
		t.Fatalf("the form draws %d lines, want 2", len(rows))
	}
	t.Run("the archived line is locked", func(t *testing.T) {
		wantLockedLine(t, rows[0], "line_quantity[]")
		if !strings.Contains(rows[0], `name="line_quantity[]" value="3"`) {
			t.Error("the archived line does not send its quantity")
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
	t.Run("a new waste form locks nothing", func(t *testing.T) {
		fresh := s.do(t, http.MethodGet, "/waste/new", nil, root).Body.String()
		if strings.Contains(fresh, archivedMarker) || strings.Contains(fresh, " readonly") {
			t.Error("the new form locks a line")
		}
	})
}
