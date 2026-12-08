package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/ledger"
)

const refundKey = "0123456789abcdef0123456789abcdef"

// refundForm is a refund form as a browser sends it: the key, the note, and
// for each pair of a sale line number and a quantity its field.
func refundForm(key, note string, quantities ...[2]string) url.Values {
	f := url.Values{fieldKey: {key}, fieldNote: {note}}
	for _, q := range quantities {
		f.Set(fieldRefundQuantity+q[0], q[1])
	}
	return f
}

// refundRows are the rows of the refund form in body, one for each line.
func refundRows(body string) []string {
	rows := strings.Split(body, "data-refund-line")
	if len(rows) == 0 {
		return rows
	}
	return rows[1:]
}

func TestTheRefundFormListsWhatIsLeftToRefund(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
	for _, item := range []catalog.Item{lamp, bulb, old} {
		s.stock(t, item, 10)
	}
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{
		saleLine(lamp, 5, "15.00"), saleLine(bulb, 2, "3.00"), saleLine(old, 3, "4.00"),
	}})
	s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2}, ledger.NewRefundLine{SaleLineNo: 2, Quantity: 2})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.do(t, http.MethodGet, newRefundPath(sale.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"New refund · Invend", `action="/sales/1/refunds/new"`, `<li><a href="/sales/1">Sale #0001</a></li>`, "<li>New refund</li>",
		`<input type="hidden" name="key" value="`, `<label for="note" class="fieldset-legend">Note</label>`,
		`<h2 class="text-2xl font-bold">New refund</h2>`, `<span class="text-base-content/60">New refund of</span><a href="/sales/1" class="link font-medium">Sale&nbsp;#0001</a>`,
		`<h3 id="refund-lines-title" class="font-semibold">Units to refund</h3>`,
		`href="/sales/1" class="btn btn-ghost w-full">Cancel`, `class="btn btn-primary btn-lg w-full">Save refund`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	rows := refundRows(body)
	if len(rows) != 3 {
		t.Fatalf("the form has %d lines, want 3", len(rows))
	}

	t.Run("a line with units left takes them", func(t *testing.T) {
		for _, want := range []string{`<label for="quantity_1" class="block">`, `id="quantity_1" name="quantity_1" value="0" min="0" max="3"`} {
			if !strings.Contains(rows[0], want) {
				t.Errorf("the first line is missing %q", want)
			}
		}
		text := plainText(rows[0])
		if !strings.Contains(text, "Sold5 pcsAlready refunded2 pcsLeft to refund3 pcs") || strings.Contains(rows[0], " disabled") {
			t.Errorf("the first line does not offer its 3 units: %s", text)
		}
		for _, want := range []string{"From 0 to 3 pcs", `<span class="label">pcs</span>`, `class="input input-lg w-full tabular-nums"`} {
			if !strings.Contains(rows[0]+text, want) {
				t.Errorf("the first line is missing %q", want)
			}
		}
	})
	t.Run("a line with nothing left takes none and says why", func(t *testing.T) {
		if !strings.Contains(rows[1], `name="quantity_2"`) || !strings.Contains(rows[1], " disabled") ||
			!strings.Contains(plainText(rows[1]), refundAllRefunded) {
			t.Errorf("the second line is not disabled with its reason: %s", rows[1])
		}
	})
	t.Run("a line of an archived item takes none and says why", func(t *testing.T) {
		if !strings.Contains(rows[2], " disabled") || !strings.Contains(plainText(rows[2]), refundArchived) {
			t.Errorf("the third line is not disabled with its reason: %s", rows[2])
		}
	})
	t.Run("the form shows no cost", func(t *testing.T) {
		for _, absent := range []string{"Cost", "Profit", "</bdi>&nbsp;1.00"} {
			if strings.Contains(body, absent) {
				t.Errorf("the form shows %q", absent)
			}
		}
	})
	t.Run("a voided sale is shown with a toast instead", func(t *testing.T) {
		voided := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
		if _, err := s.sales.Void(t.Context(), s.actor(t), voided.ID, voided.Version); err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodGet, newRefundPath(voided.ID), nil, root)
		s.wantRefusedTo(t, rec, root, salePath(voided.ID), refundVoidedSale)
	})
	t.Run("an unknown sale is not found", func(t *testing.T) {
		for _, target := range []string{newRefundPath(99), "/sales/01/refunds/new"} {
			if rec := s.do(t, http.MethodGet, target, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, newRefundPath(99), refundForm(refundKey, "", [2]string{"1", "1"}), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown sale = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, newRefundPath(sale.ID), nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, newRefundPath(sale.ID), refundForm(refundKey, ""), ""), "/sign-in")
	})
}

func TestSavingARefund(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, sale := s.soldLamps(t)
	form := refundForm(refundKey, "  back  ", [2]string{"1", " 2 "})

	t.Run("a post with no quantity above 0 comes back with the message", func(t *testing.T) {
		for _, f := range []url.Values{
			refundForm(refundKey, "typed", [2]string{"1", "0"}), refundForm(refundKey, "typed"), refundForm(refundKey, "typed", [2]string{"1", ""}),
		} {
			rec := s.do(t, http.MethodPost, newRefundPath(sale.ID), f, root)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, refundNoQuantity) {
				t.Errorf("POST = %d, want 422 with %q in a toast: %s", rec.Code, refundNoQuantity, body)
			}
			if !strings.Contains(body, ">typed</textarea>") || !strings.Contains(body, `name="quantity_1" value="0"`) {
				t.Error("the form does not come back with what was sent")
			}
		}
		if s.refundCount(t) != 0 {
			t.Error("a refused refund was stored")
		}
	})
	t.Run("a good post goes to the refund's page and the goods come back", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, newRefundPath(sale.ID), form, root), refundPath(sale.ID, 1))
		got, err := s.refunds.Get(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if got.SaleID != sale.ID || got.Note != "back" || len(got.Lines) != 1 || got.Lines[0].Quantity != 2 || got.Total != 3000 {
			t.Errorf("stored %+v, want 2 lamps of the sale at 30.00 with the note back", got)
		}
		if line := s.mustGetSale(t, sale.ID).Lines[0]; line.Refunded != 2 {
			t.Errorf("the sale line is refunded %d, want 2", line.Refunded)
		}
		if info, err := s.purchases.ItemStock(t.Context(), lamp.ID); err != nil || info.Quantity != 7 {
			t.Errorf("stock = %+v, %v; want 7 lamps", info, err)
		}
		page := s.do(t, http.MethodGet, refundPath(sale.ID, 1), nil, root)
		if page.Code != http.StatusOK || !strings.Contains(plainText(page.Body.String()), "$ 30.00") {
			t.Errorf("the refund's page = %d, want it to show 30.00", page.Code)
		}
	})
	t.Run("the same key with the same refund goes to the same page and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		wantRedirect(t, s.do(t, http.MethodPost, newRefundPath(sale.ID), form, root), refundPath(sale.ID, 1))
		if s.refundCount(t) != 1 || s.actionCount(t) != actions {
			t.Errorf("%d refunds and %d actions, want 1 and %d: a replay writes nothing", s.refundCount(t), s.actionCount(t), actions)
		}
	})
	t.Run("the same key for another refund is refused with a fresh key", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newRefundPath(sale.ID), refundForm(refundKey, "", [2]string{"1", "1"}), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, refundKeyReused) || strings.Contains(body, refundKey) {
			t.Errorf("POST = %d, want 422 with %q and a new key: %s", rec.Code, refundKeyReused, body)
		}
		if s.refundCount(t) != 1 {
			t.Error("a refused refund was stored")
		}
	})
	t.Run("a missing key is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newRefundPath(sale.ID), refundForm("", "", [2]string{"1", "1"}), root)
		if rec.Code != http.StatusBadRequest || !inErrorToast(rec.Body.String(), refundBadKey) {
			t.Errorf("POST = %d, want 400 with %q: %s", rec.Code, refundBadKey, rec.Body.String())
		}
	})
}

func TestARefundThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	// The refund is dated now, so the last sale is dated after it.
	s.moveSaleTo(t, sales[2].ID, time.Now().Add(time.Hour))
	target := newRefundPath(sales[1].ID)
	form := refundForm(refundKey, "damaged", [2]string{"1", "2"})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, target, form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Refund sale #0002 · Invend", `action="/sales/2/refunds/new"`, `<input type="hidden" name="quantity_1" value="2">`,
		`<input type="hidden" name="key" value="` + refundKey + `">`, `<input type="hidden" name="note" value="damaged">`,
		`<li><a href="/sales">Sales</a></li>`, `<li><a href="/sales/2">Sale #0002</a></li>`, "<li>Refund</li>",
		"Saving a refund of Sale\u00a0#0002 re-costs 1 later sale.", `href="/sales/3" class="link">Sale&nbsp;#0003</a>`,
		"&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;21.15</span>",
		`name="cancel" value="1"`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions || s.refundCount(t) != 0 {
		t.Fatal("asking to confirm wrote something")
	}

	t.Run("cancel shows the form with what was sent", func(t *testing.T) {
		cancel := url.Values{fieldCancel: {"1"}}
		for k, v := range form {
			cancel[k] = v
		}
		rec := s.do(t, http.MethodPost, target, cancel, root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `name="quantity_1" value="2"`) || !strings.Contains(body, ">damaged</textarea>") {
			t.Errorf("cancel = %d, want the form with 2 lamps and the note: %s", rec.Code, body)
		}
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("confirm saves and goes to the refund's page", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), refundPath(sales[1].ID, 1))
		if s.refundCount(t) != 1 {
			t.Errorf("%d refunds stored, want 1", s.refundCount(t))
		}
	})
}

func TestARefundSentTwiceGoesToTheSamePageEvenWhenItTookTheLastUnits(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	target := newRefundPath(sale.ID)
	form := refundForm(refundKey, "back", [2]string{"1", "5"})

	wantRedirect(t, s.do(t, http.MethodPost, target, form, root), refundPath(sale.ID, 1))
	actions := s.actionCount(t)

	t.Run("the same form again goes to the same page and writes nothing", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, form, root), refundPath(sale.ID, 1))
		if s.refundCount(t) != 1 || s.actionCount(t) != actions {
			t.Errorf("%d refunds and %d actions, want 1 and %d: a replay writes nothing", s.refundCount(t), s.actionCount(t), actions)
		}
		if got := s.mustGetSale(t, sale.ID); got.Version != 2 || got.Lines[0].Refunded != 5 {
			t.Errorf("sale at version %d refunded %d, want version 2 refunded 5: once", got.Version, got.Lines[0].Refunded)
		}
	})
	t.Run("the same key for another refund is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, target, refundForm(refundKey, "back", [2]string{"1", "1"}), root)
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(rec.Body.String(), refundKeyReused) {
			t.Errorf("POST = %d, want 422 with %q: %s", rec.Code, refundKeyReused, rec.Body.String())
		}
	})
	t.Run("a new key for the same refund is refused as nothing is left", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, target, refundForm("fedcba9876543210fedcba9876543210", "back", [2]string{"1", "5"}), root)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("POST = %d, want 422: %s", rec.Code, rec.Body.String())
		}
		if s.refundCount(t) != 1 {
			t.Error("a refused refund was stored")
		}
	})
}

func TestAConfirmedRefundSentTwiceGoesToTheSamePage(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	s.moveSaleTo(t, sales[2].ID, time.Now().Add(time.Hour))
	target := newRefundPath(sales[1].ID)
	form := refundForm(refundKey, "damaged", [2]string{"1", "2"})

	if rec := s.do(t, http.MethodPost, target, form, root); rec.Code != http.StatusOK || s.refundCount(t) != 0 {
		t.Fatalf("POST = %d with %d refunds, want the confirmation and none", rec.Code, s.refundCount(t))
	}
	wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), refundPath(sales[1].ID, 1))
	actions := s.actionCount(t)

	t.Run("the confirmed form again goes to the same page", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), refundPath(sales[1].ID, 1))
	})
	t.Run("the first form again goes to the same page, not to the confirmation", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, form, root), refundPath(sales[1].ID, 1))
	})
	if s.refundCount(t) != 1 || s.actionCount(t) != actions {
		t.Errorf("%d refunds and %d actions, want 1 and %d: a replay writes nothing", s.refundCount(t), s.actionCount(t), actions)
	}
}

func TestARefusedRefundComesBackWithWhatWasSent(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, sale := s.soldLamps(t)
	target := newRefundPath(sale.ID)

	t.Run("a quantity over what is left marks its line", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, target, refundForm(refundKey, "kept", [2]string{"1", "9"}), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, refundRefused) {
			t.Fatalf("POST = %d, want 422 with %q in a toast: %s", rec.Code, refundRefused, body)
		}
		rows := refundRows(body)
		if len(rows) != 1 || !strings.Contains(rows[0], `name="quantity_1" value="9"`) ||
			!strings.Contains(plainText(rows[0]), "A quantity is 1 to 5.") || !strings.Contains(rows[0], "input-error") {
			t.Errorf("the line is not marked with what was sent and why: %v", rows)
		}
		if !strings.Contains(body, ">kept</textarea>") || s.refundCount(t) != 0 {
			t.Error("the note was not kept, or something was stored")
		}
	})
	t.Run("a quantity that is not a whole number marks its line", func(t *testing.T) {
		for _, sent := range []string{"abc", "-1", "1.5"} {
			rec := s.do(t, http.MethodPost, target, refundForm(refundKey, "", [2]string{"1", sent}), root)
			rows := refundRows(rec.Body.String())
			if rec.Code != http.StatusUnprocessableEntity || len(rows) != 1 ||
				!strings.Contains(rows[0], `value="`+sent+`"`) || !strings.Contains(plainText(rows[0]), refundNotWhole) {
				t.Errorf("sending %q = %d, want 422 with the line marked", sent, rec.Code)
			}
		}
	})
	t.Run("a note that is too long is marked", func(t *testing.T) {
		long := strings.Repeat("n", 501)
		rec := s.do(t, http.MethodPost, target, refundForm(refundKey, long, [2]string{"1", "1"}), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, `id="note-error"`) || !strings.Contains(body, ">"+long+"</textarea>") {
			t.Errorf("POST = %d, want 422 with the note marked and kept", rec.Code)
		}
	})
	t.Run("a line of an archived item is named", func(t *testing.T) {
		old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
		s.stock(t, old, 4)
		two := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00"), saleLine(old, 2, "4.00")}})
		if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodPost, newRefundPath(two.ID), refundForm(refundKey, "", [2]string{"1", "1"}, [2]string{"2", "1"}), root)
		rows := refundRows(rec.Body.String())
		if rec.Code != http.StatusConflict || len(rows) != 2 {
			t.Fatalf("POST = %d with %d lines, want 409 with 2", rec.Code, len(rows))
		}
		if strings.Contains(plainText(rows[0]), refundArchived+".") || !strings.Contains(rows[0], `value="1"`) {
			t.Errorf("the lamp's line is marked, or lost what was sent: %s", plainText(rows[0]))
		}
		if !strings.Contains(plainText(rows[1]), refundArchived) || !strings.Contains(rows[1], "input-error") {
			t.Errorf("the archived line is not marked: %s", plainText(rows[1]))
		}
		if s.refundCount(t) != 0 {
			t.Error("a refused refund was stored")
		}
	})
	t.Run("a refund over an item's limit names the time", func(t *testing.T) {
		big := s.addItem(t, catalog.NewItem{SKU: "BIG", Name: "Big crate", Unit: "pcs"})
		s.stock(t, big, costing.MaxQuantity)
		made := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(big, 5, "1.00")}})
		s.stock(t, big, 5)
		rec := s.do(t, http.MethodPost, newRefundPath(made.ID), refundForm(refundKey, "", [2]string{"1", "5"}), root)
		body := rec.Body.String()
		rows := refundRows(body)
		if rec.Code != http.StatusConflict || len(rows) != 1 {
			t.Fatalf("POST = %d with %d lines, want 409 with 1: %s", rec.Code, len(rows), body)
		}
		if !strings.Contains(plainText(rows[0]), "Stock would go over its limit on ") || !strings.Contains(rows[0], `<time datetime="`) ||
			!strings.Contains(body, `src="/static/local-time.`) {
			t.Errorf("the line does not name the time of the limit: %s", rows[0])
		}
		if !inErrorToast(body, refundRefused) {
			t.Error("the toast does not say the refund was not saved")
		}
	})
	t.Run("a sale that was voided meanwhile shows its receipt with a toast", func(t *testing.T) {
		gone := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}})
		if _, err := s.sales.Void(t.Context(), s.actor(t), gone.ID, gone.Version); err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodPost, newRefundPath(gone.ID), refundForm(refundKey, "", [2]string{"1", "1"}), root)
		s.wantRefusedTo(t, rec, root, salePath(gone.ID), refundVoidedSale)
	})
}

func TestARefundNoteHoldsLineBreaksAndTabs(t *testing.T) {
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)

	wantRedirect(t, s.do(t, http.MethodPost, newRefundPath(sale.ID), refundForm(refundKey, "line one\r\nline two\tend", [2]string{"1", "1"}), root), refundPath(sale.ID, 1))
	receipt := s.do(t, http.MethodGet, refundPath(sale.ID, 1), nil, root).Body.String()
	if !strings.Contains(receipt, "line one\nline two\tend") {
		t.Errorf("the refund page does not show both lines of the note: %s", receipt)
	}

	rec := s.do(t, http.MethodPost, newRefundPath(sale.ID), refundForm("feedfeedfeedfeedfeedfeedfeedfeed", "bell\x07", [2]string{"1", "1"}), root)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(plainText(rec.Body.String()), "A note can't hold control characters other than line breaks and tabs.") {
		t.Errorf("POST = %d, want 422 with the note refused: %s", rec.Code, rec.Body.String())
	}
}
