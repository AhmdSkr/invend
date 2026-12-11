package web

import (
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// editForm is a purchase's edit form as a browser sends it: the header, the
// version it was read at, and the cart's lines as three parallel lists.
func editForm(version int64, lines ...sentLine) url.Values {
	f := purchaseForm("", lines...)
	f.Del(fieldKey)
	f.Set("version", strconv.FormatInt(version, 10))
	return f
}

// confirmed is form as the confirmation step's Confirm sends it again.
func confirmed(form url.Values) url.Values {
	out := url.Values{fieldConfirm: {"1"}}
	for k, v := range form {
		out[k] = v
	}
	return out
}

// mustGetPurchase reads purchase id.
func (s *testSite) mustGetPurchase(t *testing.T, id int64) ledger.Purchase {
	t.Helper()
	p, err := s.purchases.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// localTime is at as the pages write a time for local-time.js to show in the
// viewer's own zone.
func localTime(at time.Time) string {
	return `<time datetime="` + at.UTC().Format(time.RFC3339) + `">` + when(at) + `</time>`
}

// timeElement finds a <time> element and what it holds.
var timeElement = regexp.MustCompile(`<time [^>]*>[^<]*</time>`)

// withoutTimes is html with every <time> element taken out, leaving the text
// around them.
func withoutTimes(html string) string { return timeElement.ReplaceAllString(html, "") }

// workedExample stores 3 lamps bought at 10.00, then 4 at 11.00, then sales
// of 2, 3 and 2. It returns the lamp, the second purchase and the sales.
func (s *testSite) workedExample(t *testing.T) (catalog.Item, ledger.Purchase, []ledger.Sale) {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "11.00")}})
	sales := []ledger.Sale{}
	for _, n := range []int64{2, 3, 2} {
		sales = append(sales, s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, n, "15.00")}}))
	}
	return lamp, p2, sales
}

func TestTheEditFormShowsThePurchaseAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 1, "12.00")}})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{
		Supplier: "Acme", Reference: "INV-9", Note: "Late",
		Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(bulb, 5, "0.50")},
	})

	rec := s.do(t, http.MethodGet, purchaseEditPath(p.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	wantLinesBack(t, body, []sentLine{at(lamp, "3", "10.00"), at(bulb, "5", "0.50")})
	for _, want := range []string{
		"Edit purchase #0002 · Invend", `truncate">Edit purchase #0002</h1>`, `action="/purchases/2/edit"`, `name="version" value="1"`, `data-average-now`,
		`value="Acme"`, `value="INV-9"`, ">Late</textarea>", `data-submit>Save changes`, `href="/purchases/2" class="btn btn-ghost w-full">Cancel`,
		// The average now: (12.00 + 30.00) / 4 lamps, and 2.50 / 5 bulbs.
		`before:content-[attr(data-label)]">10.50</p>`, `before:content-[attr(data-label)]">0.50</p>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the edit form is missing %q", want)
		}
	}
	for _, unwanted := range []string{`name="key"`, "→"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the edit form shows %q", unwanted)
		}
	}

	t.Run("the receipt leads to it", func(t *testing.T) {
		receipt := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
		if !strings.Contains(receipt, `<a href="/purchases/2/edit" class="btn btn-sm">Edit</a>`) {
			t.Error("the live receipt has no Edit button")
		}
	})
	t.Run("an unknown purchase is not found", func(t *testing.T) {
		for _, path := range []string{"/purchases/99/edit", "/purchases/02/edit"} {
			if rec := s.do(t, http.MethodGet, path, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, "/purchases/99/edit", editForm(1, at(lamp, "1", "1.00")), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown purchase = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, purchaseEditPath(p.ID), nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(1, at(lamp, "1", "1.00")), ""), "/sign-in")
	})
}

func TestAnEditThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, p2, _ := s.workedExample(t)
	form := editForm(p2.Version, at(lamp, "4", "12.00"))
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseEditPath(p2.ID), form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		`action="/purchases/2/edit"`, `<input type="hidden" name="version" value="1">`, `<input type="hidden" name="line_cost[]" value="12.00">`,
		`href="/sales/1" class="link">Sale&nbsp;#0001</a>`, `href="/sales/2" class="link">Sale&nbsp;#0002</a>`, `href="/sales/3" class="link">Sale&nbsp;#0003</a>`,
		"&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;22.29</span>", "&nbsp;31.72</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;33.43</span>", "&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;22.28</span>",
		// Every lamp is sold, so there is no average before or after.
		`<bdi dir="auto">LMP</bdi>`, "none &rarr; none", `name="confirm" value="1"`, `name="cancel" value="1"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if got := strings.Count(body, "data-confirm-sale"); got != 3 {
		t.Errorf("%d sales shown, want 3", got)
	}
	if s.actionCount(t) != actions || s.mustGetPurchase(t, p2.ID).Version != p2.Version {
		t.Fatal("asking to confirm wrote something")
	}

	t.Run("cancel shows the form with what was sent", func(t *testing.T) {
		cancel := url.Values{fieldCancel: {"1"}}
		for k, v := range form {
			cancel[k] = v
		}
		rec := s.do(t, http.MethodPost, purchaseEditPath(p2.ID), cancel, root)
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel = %d", rec.Code)
		}
		wantLinesBack(t, rec.Body.String(), []sentLine{at(lamp, "4", "12.00")})
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("confirm saves and goes to the receipt", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, purchaseEditPath(p2.ID), confirmed(form), root), purchasePath(p2.ID))
		got := s.mustGetPurchase(t, p2.ID)
		if got.Version != p2.Version+1 || got.Lines[0].UnitCost != 1200 {
			t.Errorf("stored %+v, want version %d at 12.00", got, p2.Version+1)
		}
	})
	t.Run("no sale's cost shows on the edit form or the receipt", func(t *testing.T) {
		for _, path := range []string{purchaseEditPath(p2.ID), purchasePath(p2.ID)} {
			page := s.do(t, http.MethodGet, path, nil, root).Body.String()
			for _, cost := range []string{"22.29", "33.43", "22.28"} {
				if strings.Contains(page, cost) {
					t.Errorf("%s shows the sale cost %s", path, cost)
				}
			}
		}
	})
}

func TestTheConfirmationPagesTheSales(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 25, "10.00")}})
	for range 21 {
		s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	}
	form := editForm(p.Version, at(lamp, "25", "12.00"))

	tests := []struct {
		name  string
		page  string
		shown int
		want  string
	}{
		{name: "the first page has twenty", page: "", shown: 20, want: "Showing 1–20 of 21"},
		{name: "the second has the rest", page: "2", shown: 1, want: "Showing 21–21 of 21"},
		{name: "a page past the end shows the last", page: "9", shown: 1, want: "Showing 21–21 of 21"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sent := url.Values{fieldPage: {tt.page}}
			for k, v := range form {
				sent[k] = v
			}
			body := s.do(t, http.MethodPost, purchaseEditPath(p.ID), sent, root).Body.String()
			if got := strings.Count(body, "data-confirm-sale"); got != tt.shown || !strings.Contains(body, tt.want) {
				t.Errorf("%d sales shown, want %d and %q", got, tt.shown, tt.want)
			}
		})
	}
}

func TestAnEditWithNoLaterSalesSavesDirectly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})

	wantRedirect(t, s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(p.Version, at(lamp, "5", "9.00")), root), purchasePath(p.ID))
	got := s.mustGetPurchase(t, p.ID)
	if got.Version != p.Version+1 || got.Lines[0].Quantity != 5 || got.Lines[0].UnitCost != 900 || got.Supplier != "Acme" {
		t.Errorf("stored %+v, want 5 at 9.00 from Acme", got)
	}
}

func TestAStaleEditShowsThePurchaseAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	if _, err := s.purchases.Edit(t.Context(), s.actor(t), p.ID, ledger.PurchaseEdit{
		Version: p.Version, Purchase: ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 7, "8.00")}},
	}); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(p.Version, at(lamp, "5", "9.00")), root)
	body := s.wantRefusedTo(t, rec, root, purchaseEditPath(p.ID), purchaseStale)
	wantLinesBack(t, body, []sentLine{at(lamp, "7", "8.00")})
	if !strings.Contains(body, `name="version" value="2"`) {
		t.Error("the form does not carry the current version")
	}
	if s.actionCount(t) != actions {
		t.Error("a stale edit wrote something")
	}
}

func TestAnEditThatRunsStockShortMarksItsLine(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, p2, sales := s.workedExample(t)
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	actions := s.actionCount(t)

	t.Run("a line in the form says where its stock falls short", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseEditPath(p2.ID), editForm(p2.Version, at(lamp, "1", "11.00")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict {
			t.Fatalf("got %d, want 409: %s", rec.Code, body)
		}
		want := "Stock would fall to −1 pcs on " + localTime(sales[1].CreatedAt) + "."
		got := lineReasons(body)
		if len(got) != 1 || got[0] != want {
			t.Errorf("the line says %q, want %q", got, want)
		}
		if len(got) == 1 && strings.Contains(withoutTimes(got[0]), "UTC") {
			t.Error("the line names its date as UTC text")
		}
		if !strings.Contains(body, `<script src="/static/local-time.`) {
			t.Error("the form does not load local-time.js")
		}
		if errorToasts(body) != 1 || !inErrorToast(body, purchaseRefused) {
			t.Errorf("want one toast saying %q", purchaseRefused)
		}
		wantLinesBack(t, body, []sentLine{at(lamp, "1", "11.00")})
	})
	t.Run("a removed line's shortfall names its item in the toast", func(t *testing.T) {
		// The toast names the item as it is now, escaped.
		if _, err := s.db.ExecContext(t.Context(), "UPDATE items SET name = ?, version = version + 1 WHERE id = ?", hostile, lamp.ID); err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodPost, purchaseEditPath(p2.ID), editForm(p2.Version, at(bulb, "1", "1.00")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict {
			t.Fatalf("got %d, want 409: %s", rec.Code, body)
		}
		want := purchaseNotSaved + " " + template.HTMLEscapeString(hostile) + " (LMP): stock would fall to −2 pcs on " + localTime(sales[1].CreatedAt) + ".</span>"
		if errorToasts(body) != 1 || !inErrorToast(body, purchaseNotSaved) || !strings.Contains(body, want) {
			t.Errorf("want one toast saying %q: %s", want, body)
		}
		_, toasts, _ := strings.Cut(body, toastStack)
		if strings.Contains(withoutTimes(toasts), "UTC") {
			t.Error("the toast names its date as UTC text")
		}
		if !strings.Contains(body, `<script src="/static/local-time.`) {
			t.Error("the form does not load local-time.js")
		}
		if got := lineReasons(body); len(got) != 1 || got[0] != "" {
			t.Errorf("the lines say %q, want the bulb's to say nothing", got)
		}
	})
	if s.actionCount(t) != actions || s.mustGetPurchase(t, p2.ID).Version != p2.Version {
		t.Error("a refused edit wrote something")
	}
}

func TestAnEditOfAnArchivedItemsLineIsMarked(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(bulb, 2, "1.00")}})
	for _, item := range []catalog.Item{lamp, bulb} {
		if _, err := s.items.Archive(t.Context(), s.actor(t), item.ID); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name  string
		lines []sentLine
		want  []string // each row's reason, in order
		toast string
	}{
		{
			name:  "a changed line is marked",
			lines: []sentLine{at(lamp, "4", "10.00"), at(bulb, "2", "1.00")},
			want:  []string{purchaseLineArchived, ""},
			toast: purchaseRefused,
		},
		{
			name:  "a removed line is named in the toast",
			lines: []sentLine{at(lamp, "3", "10.00")},
			want:  []string{""},
			toast: purchaseNotSaved + " Bulb (BLB) is archived, so its line can't be removed.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(p.Version, tt.lines...), root)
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
		})
	}
}

func TestAVoidedPurchaseCannotBeEdited(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	s.void(t, p.ID)
	version := s.mustGetPurchase(t, p.ID).Version

	t.Run("the form leads to the receipt", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, purchaseEditPath(p.ID), nil, root)
		body := s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseVoidedEdit)
		if strings.Contains(body, "/edit") {
			t.Error("the voided receipt still has an Edit button")
		}
	})
	t.Run("a post leads to the receipt", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(version, at(lamp, "4", "10.00")), root)
		s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseVoidedEdit)
	})
}

func TestThePurchaseEditPageWithLiveReturns(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00"), line(bulb, 2, "3.00")}})
	s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	version := s.mustGetPurchase(t, p.ID).Version

	t.Run("the form loads", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, purchaseEditPath(p.ID), nil, root)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
		}
		wantLinesBack(t, rec.Body.String(), []sentLine{at(lamp, "5", "10.00"), at(bulb, "2", "3.00")})
	})
	t.Run("a quantity below what is returned says so on its line", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(version, at(lamp, "1", "10.00"), at(bulb, "2", "3.00")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, purchaseRefused) {
			t.Fatalf("POST = %d, want 422 with %q in a toast: %s", rec.Code, purchaseRefused, body)
		}
		if want := `data-line-reason>This line has 2 returned; a quantity is at least 2.</p>`; !strings.Contains(body, want) {
			t.Errorf("the line does not say why: want %q", want)
		}
		if got := s.mustGetPurchase(t, p.ID); got.Version != version {
			t.Errorf("a refused edit changed the purchase: version %d, want %d", got.Version, version)
		}
	})
	t.Run("a removed line with returns says so in the cart's error", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(version, at(bulb, "2", "3.00")), root)
		body := rec.Body.String()
		if want := `role="alert" class="text-sm text-error">Item LMP has 2 returned; void its returns before removing it.</p>`; rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, want) {
			t.Errorf("POST = %d, want 422 with %q: %s", rec.Code, want, body)
		}
	})
}
