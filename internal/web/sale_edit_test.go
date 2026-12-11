package web

import (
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

// saleEditForm is a sale's edit form as a browser sends it: the header, the
// version it was read at, and the cart's lines as three parallel lists.
func saleEditForm(version int64, lines ...sentLine) url.Values {
	f := saleForm("", lines...)
	f.Del(fieldKey)
	f.Set("version", strconv.FormatInt(version, 10))
	return f
}

// recostedExample stores 4 lamps bought at 10.00, a sale of 1, 2 more bought
// at 16.00 and a sale of 2, so that a change to the first sale re-costs the
// second. It returns the lamp and the two sales. The ledger orders documents
// by their millisecond time and then by kind, so each step waits out the
// millisecond to keep the order in which they are written.
func (s *testSite) recostedExample(t *testing.T) (catalog.Item, ledger.Sale, ledger.Sale) {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "10.00")}})
	time.Sleep(2 * time.Millisecond)
	first := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
	time.Sleep(2 * time.Millisecond)
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 2, "16.00")}})
	time.Sleep(2 * time.Millisecond)
	second := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	return lamp, first, second
}

func TestTheSaleEditFormShowsTheSaleAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.stock(t, lamp, 10)
	s.stock(t, bulb, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{
		Client: "Acme", Reference: "INV-9", Note: "Late",
		Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "10.00"), saleLine(bulb, 5, "0.50")},
	})

	rec := s.do(t, http.MethodGet, saleEditPath(made.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	wantSaleLinesBack(t, body, []sentLine{at(lamp, "3", "10.00"), at(bulb, "5", "0.50")})
	for _, want := range []string{
		"Edit sale #0001 · Invend", `action="/sales/1/edit"`, `data-sale-form`, `name="version" value="1"`,
		`<li><a href="/sales">Sales</a></li>`, `<li><a href="/sales/1">Sale #0001</a></li>`, "<li>Edit</li>",
		`value="Acme"`, `value="INV-9"`, ">Late</textarea>", `data-submit>Save changes`, `href="/sales/1" class="btn btn-ghost w-full">Cancel`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the edit form is missing %q", want)
		}
	}
	if strings.Contains(body, `name="key"`) {
		t.Error("the edit form carries a key")
	}

	t.Run("the receipt leads to it", func(t *testing.T) {
		receipt := s.do(t, http.MethodGet, salePath(made.ID), nil, root).Body.String()
		if !strings.Contains(receipt, `<a href="/sales/1/edit" class="btn btn-sm">Edit</a>`) {
			t.Error("the live receipt has no Edit button")
		}
	})
	t.Run("an unknown sale is not found", func(t *testing.T) {
		for _, path := range []string{"/sales/99/edit", "/sales/02/edit"} {
			if rec := s.do(t, http.MethodGet, path, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, "/sales/99/edit", saleEditForm(1, at(lamp, "1", "1.00")), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown sale = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, saleEditPath(made.ID), nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, saleEditPath(made.ID), saleEditForm(1, at(lamp, "1", "1.00")), ""), "/sign-in")
	})
}

// upToLabels is the label under each line of the form in body, in line order,
// or "" for a line that has none.
func upToLabels(body string) []string {
	rows := strings.Split(body, "data-cart-line")[1:]
	labels := make([]string, 0, len(rows))
	for _, row := range rows {
		label := ""
		if _, after, found := strings.Cut(row, `data-line-stock class="mt-1 text-xs text-base-content/60 tabular-nums empty:hidden">`); found {
			label, _, _ = strings.Cut(after, "</p>")
			label = strings.ReplaceAll(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(label, ""), "&nbsp;", " ")
		}
		labels = append(labels, label)
	}
	return labels[:len(labels)-1]
}

func TestTheSaleEditFormSaysHowManyUnitsEachLineCanTake(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)

	t.Run("a sale that sold all the stock can take its own quantity", func(t *testing.T) {
		for i, want := range []string{"Most you can sell: 2 pcs", "Most you can sell: 3 pcs", "Most you can sell: 2 pcs"} {
			rec := s.do(t, http.MethodGet, saleEditPath(sales[i].ID), nil, root)
			body := rec.Body.String()
			if got := upToLabels(body); rec.Code != http.StatusOK || len(got) != 1 || got[0] != want {
				t.Errorf("sale %d: got %d with labels %q, want %q", i+1, rec.Code, got, want)
			}
			if strings.Contains(body, "in stock") {
				t.Errorf("sale %d: the edit form still says what is in stock", i+1)
			}
			if !strings.Contains(body, "data-up-to") || !strings.Contains(body, `data-lookup-url="`+saleLookupPathOf(sales[i].ID)+`"`) {
				t.Errorf("sale %d: the form does not ask the script for limits from its own lookup", i+1)
			}
		}
	})
	t.Run("the limit is the quantity the script checks", func(t *testing.T) {
		body := s.do(t, http.MethodGet, saleEditPath(sales[1].ID), nil, root).Body.String()
		if !strings.Contains(body, `data-stock-quantity="3"`) {
			t.Error("the line's stock quantity is not its limit")
		}
	})
	t.Run("the new sale form is unchanged", func(t *testing.T) {
		body := s.do(t, http.MethodGet, newSalePath, nil, root).Body.String()
		if strings.Contains(body, "data-up-to") || !strings.Contains(body, `data-lookup-url="`+saleLookupPath+`"`) {
			t.Error("the new sale form changed")
		}
	})
	t.Run("a line of an archived item is left as it is", func(t *testing.T) {
		old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
		s.stock(t, old, 4)
		made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(old, 1, "2.00")}})
		if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
			t.Fatal(err)
		}
		body := s.do(t, http.MethodGet, saleEditPath(made.ID), nil, root).Body.String()
		if got := upToLabels(body); len(got) != 1 || got[0] != "" {
			t.Errorf("labels %q, want none for an archived item", got)
		}
		if !strings.Contains(body, "data-archived") || !strings.Contains(body, `name="line_quantity[]" value="1"`) {
			t.Error("the archived line is not shown as it is")
		}
	})
	t.Run("stock bought before the sales raises each limit", func(t *testing.T) {
		early := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "12.00")}})
		s.moveTo(t, early.ID, time.Now().Add(-time.Hour))
		for i, want := range []string{"Most you can sell: 7 ", "Most you can sell: 8 ", "Most you can sell: 7 "} {
			got := upToLabels(s.do(t, http.MethodGet, saleEditPath(sales[i].ID), nil, root).Body.String())
			if len(got) != 1 || !strings.HasPrefix(got[0], want) {
				t.Errorf("sale %d: labels %q, want one starting %q", i+1, got, want)
			}
		}
	})
}

func TestARefusedSaleEditShowsTheLimitsAsTheyAreNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)

	t.Run("a refused line", func(t *testing.T) {
		sent := saleEditForm(sales[0].Version, at(lamp, "9", "15.00"))
		rec := s.do(t, http.MethodPost, saleEditPath(sales[0].ID), sent, root)
		body := rec.Body.String()
		if rec.Code != http.StatusConflict {
			t.Fatalf("POST = %d, want 409: %s", rec.Code, body)
		}
		if got := upToLabels(body); len(got) != 1 || !strings.HasPrefix(got[0], "Most you can sell: 2 ") {
			t.Errorf("labels %q, want Most you can sell: 2", got)
		}
	})
	t.Run("the form shown again after a cancel", func(t *testing.T) {
		sent := saleEditForm(sales[2].Version, at(lamp, "9", "15.00"))
		sent.Set(fieldCancel, "1")
		body := s.do(t, http.MethodPost, saleEditPath(sales[2].ID), sent, root).Body.String()
		if got := upToLabels(body); len(got) != 1 || !strings.HasPrefix(got[0], "Most you can sell: 2 ") {
			t.Errorf("labels %q, want Most you can sell: 2", got)
		}
	})
}

func TestSavingASaleEdit(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.stock(t, lamp, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Client: "Acme", Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})

	tests := []struct {
		name     string
		form     func(version int64) url.Values
		quantity int64
		price    int64
		client   string
	}{
		{
			name:     "a new quantity and price",
			form:     func(v int64) url.Values { return saleEditForm(v, at(lamp, "3", "16.00")) },
			quantity: 3, price: 1600, client: "Acme",
		},
		{
			name:     "a price alone",
			form:     func(v int64) url.Values { return saleEditForm(v, at(lamp, "3", "17.50")) },
			quantity: 3, price: 1750, client: "Acme",
		},
		{
			name: "a client",
			form: func(v int64) url.Values {
				f := saleEditForm(v, at(lamp, "3", "17.50"))
				f.Set("client", "Bolt & Co")
				return f
			},
			quantity: 3, price: 1750, client: "Bolt & Co",
		},
	}
	version := made.Version
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantRedirect(t, s.do(t, http.MethodPost, saleEditPath(made.ID), tt.form(version), root), salePath(made.ID))
			got := s.mustGetSale(t, made.ID)
			if got.Version != version+1 || got.Client != tt.client || len(got.Lines) != 1 || got.Lines[0].Quantity != tt.quantity || got.Lines[0].UnitPrice != tt.price {
				t.Fatalf("stored %+v, want version %d for %q with %d at %d", got, version+1, tt.client, tt.quantity, tt.price)
			}
			version = got.Version
			receipt := s.do(t, http.MethodGet, salePath(made.ID), nil, root).Body.String()
			for _, want := range []string{"LMP", "Desk lamp", "<bdi>$</bdi>&nbsp;" + shownMoney(tt.price), "<bdi>$</bdi>&nbsp;" + shownMoney(tt.price*tt.quantity)} {
				if !strings.Contains(receipt, want) {
					t.Errorf("the receipt is missing %q", want)
				}
			}
		})
	}
	t.Run("a save that changes nothing goes to the receipt", func(t *testing.T) {
		actions := s.actionCount(t)
		form := saleEditForm(version, at(lamp, "3", "17.50"))
		form.Set("client", "Bolt & Co")
		wantRedirect(t, s.do(t, http.MethodPost, saleEditPath(made.ID), form, root), salePath(made.ID))
		if got := s.mustGetSale(t, made.ID); got.Version != version || s.actionCount(t) != actions {
			t.Errorf("sale at version %d with %d actions, want version %d with %d: an unchanged save wrote something", got.Version, s.actionCount(t), version, actions)
		}
	})
}

// shownMoney is minor units as the receipt writes them, in dollars.
func shownMoney(minor int64) string {
	return strconv.FormatInt(minor/100, 10) + "." + strconv.FormatInt(minor%100/10, 10) + strconv.FormatInt(minor%10, 10)
}

func TestASaleEditThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, first, second := s.recostedExample(t)
	form := saleEditForm(first.Version, at(lamp, "2", "15.00"))
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleEditPath(first.ID), form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Edit sale #0001 · Invend", `action="/sales/1/edit"`, `<input type="hidden" name="version" value="1">`, `<input type="hidden" name="line_price[]" value="15.00">`,
		`<li><a href="/sales">Sales</a></li>`, `<li><a href="/sales/1">Sale #0001</a></li>`, "<li>Edit</li>",
		"Saving Sale\u00a0#0001 re-costs 1 later sale.", `href="/sales/2" class="link">Sale&nbsp;#0002</a>`,
		"&nbsp;24.80</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;26.00</span>", `<bdi dir="auto">LMP</bdi>`,
		`name="cancel" value="1"`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if got := strings.Count(body, "data-confirm-sale"); got != 1 {
		t.Errorf("%d sales shown, want 1", got)
	}
	if s.actionCount(t) != actions || s.mustGetSale(t, first.ID).Version != first.Version {
		t.Fatal("asking to confirm wrote something")
	}

	t.Run("cancel shows the form with what was sent", func(t *testing.T) {
		cancel := url.Values{fieldCancel: {"1"}}
		for k, v := range form {
			cancel[k] = v
		}
		rec := s.do(t, http.MethodPost, saleEditPath(first.ID), cancel, root)
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel = %d", rec.Code)
		}
		body := rec.Body.String()
		wantSaleLinesBack(t, body, []sentLine{at(lamp, "2", "15.00")})
		if !strings.Contains(body, `name="version" value="1"`) {
			t.Error("the form does not carry the version")
		}
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("the form and the receipts show no cost", func(t *testing.T) {
		for _, path := range []string{saleEditPath(first.ID), salePath(first.ID), salePath(second.ID)} {
			page := s.do(t, http.MethodGet, path, nil, root).Body.String()
			for _, cost := range []string{"24.80", "26.00", "10.00"} {
				if strings.Contains(page, cost) {
					t.Errorf("%s shows the cost %s", path, cost)
				}
			}
		}
	})
	t.Run("confirm saves and goes to the receipt", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, saleEditPath(first.ID), confirmed(form), root), salePath(first.ID))
		got := s.mustGetSale(t, first.ID)
		if got.Version != first.Version+1 || got.Lines[0].Quantity != 2 {
			t.Errorf("stored %+v, want version %d with 2 lamps", got, first.Version+1)
		}
	})
}

func TestAStaleSaleEditShowsTheSaleAsItIsNow(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.stock(t, lamp, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "10.00")}})
	if _, err := s.sales.Edit(t.Context(), s.actor(t), made.ID, ledger.SaleEdit{
		Version: made.Version, Sale: ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 7, "8.00")}},
	}); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleEditPath(made.ID), saleEditForm(made.Version, at(lamp, "5", "9.00")), root)
	body := s.wantRefusedTo(t, rec, root, saleEditPath(made.ID), saleStale)
	wantSaleLinesBack(t, body, []sentLine{at(lamp, "7", "8.00")})
	if !strings.Contains(body, `name="version" value="2"`) {
		t.Error("the form does not carry the current version")
	}
	if s.actionCount(t) != actions {
		t.Error("a stale edit wrote something")
	}
}

func TestASaleEditThatRunsStockShortMarksItsLine(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)
	actions := s.actionCount(t)

	// 5 lamps in the first sale leave too few for the second.
	rec := s.do(t, http.MethodPost, saleEditPath(sales[0].ID), saleEditForm(sales[0].Version, at(lamp, "5", "15.00")), root)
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
	if errorToasts(body) != 1 || !inErrorToast(body, saleRefused) {
		t.Errorf("want one toast saying %q", saleRefused)
	}
	wantSaleLinesBack(t, body, []sentLine{at(lamp, "5", "15.00")})
	if !strings.Contains(body, `name="version" value="1"`) {
		t.Error("the form does not carry the version")
	}
	if s.actionCount(t) != actions || s.mustGetSale(t, sales[0].ID).Version != sales[0].Version {
		t.Error("a refused edit wrote something")
	}
}

func TestASaleEditOfAnArchivedItemsLineIsMarked(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.stock(t, lamp, 10)
	s.stock(t, bulb, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "10.00"), saleLine(bulb, 2, "1.00")}})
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
			want:  []string{saleLineArchived, ""},
			toast: saleRefused,
		},
		{
			name:  "a removed line is named in the toast",
			lines: []sentLine{at(lamp, "3", "10.00")},
			want:  []string{""},
			toast: saleNotSaved + " Bulb (BLB) is archived, so its line can't be removed.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, saleEditPath(made.ID), saleEditForm(made.Version, tt.lines...), root)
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

func TestAVoidedSaleCannotBeEdited(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.stock(t, lamp, 10)
	made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "10.00")}})
	if _, err := s.sales.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
		t.Fatal(err)
	}
	version := s.mustGetSale(t, made.ID).Version

	t.Run("the form leads to the receipt", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, saleEditPath(made.ID), nil, root)
		body := s.wantRefusedTo(t, rec, root, salePath(made.ID), saleVoidedEdit)
		if strings.Contains(body, "/edit") {
			t.Error("the voided receipt still has an Edit button")
		}
	})
	t.Run("a post leads to the receipt", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, saleEditPath(made.ID), saleEditForm(version, at(lamp, "4", "10.00")), root)
		s.wantRefusedTo(t, rec, root, salePath(made.ID), saleVoidedEdit)
	})
}

func TestASaleEditBelowWhatIsRefundedIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, sale := s.soldLamps(t)
	s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	version := s.mustGetSale(t, sale.ID).Version

	t.Run("the form is shown", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, saleEditPath(sale.ID), nil, root)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("a quantity under the refunded units is marked and nothing is written", func(t *testing.T) {
		actions := s.actionCount(t)
		rec := s.do(t, http.MethodPost, saleEditPath(sale.ID), saleEditForm(version, at(lamp, "1", "15.00")), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("POST = %d, want 422: %s", rec.Code, body)
		}
		want := "This line has 2 refunded; a quantity is at least 2."
		if got := lineReasons(body); len(got) != 1 || got[0] != want {
			t.Errorf("the line says %q, want %q", got, want)
		}
		if s.actionCount(t) != actions || s.mustGetSale(t, sale.ID).Version != version {
			t.Error("a refused edit wrote something")
		}
	})
}
