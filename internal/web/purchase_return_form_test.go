package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

const returnKey = "0123456789abcdef0123456789abcdef"

// returnForm is a return form as a browser sends it: the key, the note, and
// for each pair of a purchase line number and a quantity its field.
func returnForm(key, note string, quantities ...[2]string) url.Values {
	f := url.Values{fieldKey: {key}, fieldNote: {note}}
	for _, q := range quantities {
		f.Set(fieldReturnQuantity+q[0], q[1])
	}
	return f
}

// returnRows are the rows of the return form in body, one for each line.
func returnRows(body string) []string {
	rows := strings.Split(body, "data-return-line")
	if len(rows) == 0 {
		return rows
	}
	return rows[1:]
}

func TestTheReturnFormListsWhatIsLeftToReturn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{
		line(lamp, 5, "10.00"), line(bulb, 2, "3.00"), line(old, 3, "4.00"),
	}})
	s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, ledger.NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 2})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}

	rec := s.do(t, http.MethodGet, newPurchaseReturnPath(p.ID), nil, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"New return · Invend", `action="/purchases/1/returns/new"`, `<li><a href="/purchases/1">Purchase #0001</a></li>`, "<li>New return</li>",
		`<input type="hidden" name="key" value="`, `<label for="note" class="fieldset-legend">Note</label>`,
		`href="/purchases/1" class="btn btn-ghost w-full">Cancel`, `class="btn btn-primary btn-lg w-full">Save return`,
		"New return of", `class="link font-medium">Purchase&nbsp;#0001</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the form is missing %q", want)
		}
	}
	rows := returnRows(body)
	if len(rows) != 3 {
		t.Fatalf("the form has %d lines, want 3", len(rows))
	}

	t.Run("a line with units left takes them", func(t *testing.T) {
		for _, want := range []string{`<label for="quantity_1" class="block">`, `id="quantity_1" name="quantity_1" value="0" min="0" max="3"`} {
			if !strings.Contains(rows[0], want) {
				t.Errorf("the first line is missing %q", want)
			}
		}
		if !strings.Contains(rows[0], `Left to return</dt><dd class="tabular-nums font-semibold">3&nbsp;`) || !strings.Contains(rows[0], `Bought</dt><dd class="tabular-nums">5&nbsp;`) || strings.Contains(rows[0], " disabled") {
			t.Errorf("the first line does not offer its 3 units: %s", plainText(rows[0]))
		}
	})
	t.Run("a line with nothing left takes none and says why", func(t *testing.T) {
		if !strings.Contains(rows[1], `name="quantity_2"`) || !strings.Contains(rows[1], " disabled") ||
			!strings.Contains(plainText(rows[1]), returnAllReturned) {
			t.Errorf("the second line is not disabled with its reason: %s", rows[1])
		}
	})
	t.Run("a line of an archived item takes none and says why", func(t *testing.T) {
		if !strings.Contains(rows[2], " disabled") || !strings.Contains(plainText(rows[2]), returnArchived) {
			t.Errorf("the third line is not disabled with its reason: %s", rows[2])
		}
	})
	t.Run("a voided purchase is shown with a toast instead", func(t *testing.T) {
		voided := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 1, "10.00")}})
		if _, err := s.purchases.Void(t.Context(), s.actor(t), voided.ID, voided.Version); err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodGet, newPurchaseReturnPath(voided.ID), nil, root)
		s.wantRefusedTo(t, rec, root, purchasePath(voided.ID), returnVoidedPurch)
	})
	t.Run("an unknown purchase is not found", func(t *testing.T) {
		for _, target := range []string{newPurchaseReturnPath(99), "/purchases/01/returns/new"} {
			if rec := s.do(t, http.MethodGet, target, nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
		if rec := s.do(t, http.MethodPost, newPurchaseReturnPath(99), returnForm(returnKey, "", [2]string{"1", "1"}), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST to an unknown purchase = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, newPurchaseReturnPath(p.ID), nil, ""), "/sign-in")
		wantRedirect(t, s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), returnForm(returnKey, ""), ""), "/sign-in")
	})
}

func TestSavingAReturn(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	form := returnForm(returnKey, "  back  ", [2]string{"1", " 2 "})

	t.Run("a post with no quantity above 0 comes back with the message", func(t *testing.T) {
		for _, f := range []url.Values{
			returnForm(returnKey, "typed", [2]string{"1", "0"}), returnForm(returnKey, "typed"), returnForm(returnKey, "typed", [2]string{"1", ""}),
		} {
			rec := s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), f, root)
			body := rec.Body.String()
			if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, returnNoQuantity) {
				t.Errorf("POST = %d, want 422 with %q in a toast: %s", rec.Code, returnNoQuantity, body)
			}
			if !strings.Contains(body, ">typed</textarea>") || !strings.Contains(body, `name="quantity_1" value="0"`) {
				t.Error("the form does not come back with what was sent")
			}
		}
		if s.returnCount(t) != 0 {
			t.Error("a refused return was stored")
		}
	})
	t.Run("a good post goes to the return's page and the goods leave stock", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), form, root), purchaseReturnPath(p.ID, 1))
		got, err := s.purchaseReturns.Get(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		if got.PurchaseID != p.ID || got.Note != "back" || len(got.Lines) != 1 || got.Lines[0].Quantity != 2 || got.Total != 2000 {
			t.Errorf("stored %+v, want 2 lamps of the purchase at 20.00 with the note back", got)
		}
		if line := s.mustGetPurchase(t, p.ID).Lines[0]; line.Returned != 2 {
			t.Errorf("the purchase line is returned %d, want 2", line.Returned)
		}
		if info, err := s.purchases.ItemStock(t.Context(), lamp.ID); err != nil || info.Quantity != 3 {
			t.Errorf("stock = %+v, %v; want 3 lamps", info, err)
		}
		page := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, 1), nil, root)
		if page.Code != http.StatusOK || !strings.Contains(plainText(page.Body.String()), "$ 20.00") {
			t.Errorf("the return's page = %d, want it to show 20.00", page.Code)
		}
	})
	t.Run("the same key with the same return goes to the same page and writes nothing", func(t *testing.T) {
		actions := s.actionCount(t)
		wantRedirect(t, s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), form, root), purchaseReturnPath(p.ID, 1))
		if s.returnCount(t) != 1 || s.actionCount(t) != actions {
			t.Errorf("%d returns and %d actions, want 1 and %d: a replay writes nothing", s.returnCount(t), s.actionCount(t), actions)
		}
	})
	t.Run("the same key for another return is refused with a fresh key", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), returnForm(returnKey, "", [2]string{"1", "1"}), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, returnKeyReused) || strings.Contains(body, returnKey) {
			t.Errorf("POST = %d, want 422 with %q and a new key: %s", rec.Code, returnKeyReused, body)
		}
		if s.returnCount(t) != 1 {
			t.Error("a refused return was stored")
		}
	})
	t.Run("a missing key is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), returnForm("", "", [2]string{"1", "1"}), root)
		if rec.Code != http.StatusBadRequest || !inErrorToast(rec.Body.String(), returnBadKey) {
			t.Errorf("POST = %d, want 400 with %q: %s", rec.Code, returnBadKey, rec.Body.String())
		}
	})
}

// recostedReturnExample buys 5 lamps at 10.00, then 5 at 2.00, then sells 5
// for 30.00 of cost, each a day after the one before and all before now. It
// returns the lamp, the two purchases and the sale.
func (s *testSite) recostedReturnExample(t *testing.T) (catalog.Item, []ledger.Purchase, ledger.Sale) {
	t.Helper()
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p1 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "2.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 5, "15.00")}})
	now := time.Now()
	s.moveTo(t, p1.ID, now.Add(-72*time.Hour))
	s.moveTo(t, p2.ID, now.Add(-48*time.Hour))
	s.moveSaleTo(t, sale.ID, now.Add(-24*time.Hour))
	return lamp, []ledger.Purchase{p1, p2}, sale
}

func TestAReturnThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, purchases, _ := s.recostedReturnExample(t)
	target := newPurchaseReturnPath(purchases[0].ID)
	form := returnForm(returnKey, "damaged", [2]string{"1", "5"})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, target, form, root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Return to supplier from purchase #0001 · Invend", `action="/purchases/1/returns/new"`, `<input type="hidden" name="quantity_1" value="5">`,
		`<input type="hidden" name="key" value="` + returnKey + `">`, `<input type="hidden" name="note" value="damaged">`,
		`<li><a href="/purchases">Purchases</a></li>`, `<li><a href="/purchases/1">Purchase #0001</a></li>`, "<li>Return</li>",
		"Saving a return of Purchase\u00a0#0001 re-costs 1 later sale.", `href="/sales/1" class="link">Sale&nbsp;#0001</a>`,
		"&nbsp;30.00</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;10.00</span>",
		`name="cancel" value="1"`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions || s.returnCount(t) != 0 {
		t.Fatal("asking to confirm wrote something")
	}

	t.Run("cancel shows the form with what was sent", func(t *testing.T) {
		cancel := url.Values{fieldCancel: {"1"}}
		for k, v := range form {
			cancel[k] = v
		}
		rec := s.do(t, http.MethodPost, target, cancel, root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, `name="quantity_1" value="5"`) || !strings.Contains(body, ">damaged</textarea>") {
			t.Errorf("cancel = %d, want the form with 5 lamps and the note: %s", rec.Code, body)
		}
		if s.actionCount(t) != actions {
			t.Error("cancel wrote something")
		}
	})
	t.Run("confirm saves and goes to the return's page", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), purchaseReturnPath(purchases[0].ID, 1))
		if s.returnCount(t) != 1 {
			t.Errorf("%d returns stored, want 1", s.returnCount(t))
		}
	})
}

func TestAReturnSentTwiceGoesToTheSamePageEvenWhenItTookTheLastUnits(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	target := newPurchaseReturnPath(p.ID)
	form := returnForm(returnKey, "back", [2]string{"1", "5"})

	wantRedirect(t, s.do(t, http.MethodPost, target, form, root), purchaseReturnPath(p.ID, 1))
	actions := s.actionCount(t)

	t.Run("the same form again goes to the same page and writes nothing", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, form, root), purchaseReturnPath(p.ID, 1))
		if s.returnCount(t) != 1 || s.actionCount(t) != actions {
			t.Errorf("%d returns and %d actions, want 1 and %d: a replay writes nothing", s.returnCount(t), s.actionCount(t), actions)
		}
		if got := s.mustGetPurchase(t, p.ID); got.Version != 2 || got.Lines[0].Returned != 5 {
			t.Errorf("purchase at version %d returned %d, want version 2 returned 5: once", got.Version, got.Lines[0].Returned)
		}
	})
	t.Run("the same key for another return is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, target, returnForm(returnKey, "back", [2]string{"1", "1"}), root)
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(rec.Body.String(), returnKeyReused) {
			t.Errorf("POST = %d, want 422 with %q: %s", rec.Code, returnKeyReused, rec.Body.String())
		}
	})
	t.Run("a new key for the same return is refused as nothing is left", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, target, returnForm("fedcba9876543210fedcba9876543210", "back", [2]string{"1", "5"}), root)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("POST = %d, want 422: %s", rec.Code, rec.Body.String())
		}
		if s.returnCount(t) != 1 {
			t.Error("a refused return was stored")
		}
	})
}

func TestAConfirmedReturnSentTwiceGoesToTheSamePage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, purchases, _ := s.recostedReturnExample(t)
	target := newPurchaseReturnPath(purchases[0].ID)
	form := returnForm(returnKey, "damaged", [2]string{"1", "5"})

	if rec := s.do(t, http.MethodPost, target, form, root); rec.Code != http.StatusOK || s.returnCount(t) != 0 {
		t.Fatalf("POST = %d with %d returns, want the confirmation and none", rec.Code, s.returnCount(t))
	}
	wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), purchaseReturnPath(purchases[0].ID, 1))
	actions := s.actionCount(t)

	t.Run("the confirmed form again goes to the same page", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(form), root), purchaseReturnPath(purchases[0].ID, 1))
	})
	t.Run("the first form again goes to the same page, not to the confirmation", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, target, form, root), purchaseReturnPath(purchases[0].ID, 1))
	})
	if s.returnCount(t) != 1 || s.actionCount(t) != actions {
		t.Errorf("%d returns and %d actions, want 1 and %d: a replay writes nothing", s.returnCount(t), s.actionCount(t), actions)
	}
}

func TestAReturnThatRunsALaterSaleShortNamesItAndTheDate(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p1 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 5, "15.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "2.00")}})
	now := time.Now()
	s.moveTo(t, p1.ID, now.Add(-72*time.Hour))
	s.moveSaleTo(t, sale.ID, now.Add(-48*time.Hour))
	s.moveTo(t, p2.ID, now.Add(-24*time.Hour))
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, newPurchaseReturnPath(p1.ID), returnForm(returnKey, "", [2]string{"1", "5"}), root)
	body := rec.Body.String()
	rows := returnRows(body)
	if rec.Code != http.StatusConflict || len(rows) != 1 {
		t.Fatalf("POST = %d with %d lines, want 409 with 1: %s", rec.Code, len(rows), body)
	}
	want := "Stock would fall to −5 pcs on " + localTime(s.mustGetSale(t, sale.ID).CreatedAt) + "."
	if !strings.Contains(rows[0], `<bdi dir="auto">Desk lamp</bdi>`) || !strings.Contains(rows[0], want) || !strings.Contains(rows[0], `name="quantity_1" value="5"`) {
		t.Errorf("the line does not name its item and the date, or lost what was sent: %s", rows[0])
	}
	if strings.Contains(withoutTimes(rows[0]), "UTC") || !strings.Contains(body, `src="/static/local-time.`) {
		t.Error("the date is not left to local-time.js")
	}
	if !inErrorToast(body, returnRefused) {
		t.Errorf("the toast does not say %q", returnRefused)
	}
	if s.actionCount(t) != actions || s.returnCount(t) != 0 {
		t.Error("a refused return wrote something")
	}
}

func TestARefusedReturnComesBackWithWhatWasSent(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	target := newPurchaseReturnPath(p.ID)

	t.Run("a quantity over what is left marks its line", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, target, returnForm(returnKey, "kept", [2]string{"1", "9"}), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !inErrorToast(body, returnRefused) {
			t.Fatalf("POST = %d, want 422 with %q in a toast: %s", rec.Code, returnRefused, body)
		}
		rows := returnRows(body)
		if len(rows) != 1 || !strings.Contains(rows[0], `name="quantity_1" value="9"`) ||
			!strings.Contains(plainText(rows[0]), "A quantity is 1 to 5.") || !strings.Contains(rows[0], "input-error") {
			t.Errorf("the line is not marked with what was sent and why: %v", rows)
		}
		if !strings.Contains(body, ">kept</textarea>") || s.returnCount(t) != 0 {
			t.Error("the note was not kept, or something was stored")
		}
	})
	t.Run("a quantity that is not a whole number marks its line", func(t *testing.T) {
		for _, sent := range []string{"abc", "-1", "1.5"} {
			rec := s.do(t, http.MethodPost, target, returnForm(returnKey, "", [2]string{"1", sent}), root)
			rows := returnRows(rec.Body.String())
			if rec.Code != http.StatusUnprocessableEntity || len(rows) != 1 ||
				!strings.Contains(rows[0], `value="`+sent+`"`) || !strings.Contains(plainText(rows[0]), returnNotWhole) {
				t.Errorf("sending %q = %d, want 422 with the line marked", sent, rec.Code)
			}
		}
	})
	t.Run("a note that is too long is marked", func(t *testing.T) {
		long := strings.Repeat("n", 501)
		rec := s.do(t, http.MethodPost, target, returnForm(returnKey, long, [2]string{"1", "1"}), root)
		body := rec.Body.String()
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, `id="note-error"`) || !strings.Contains(body, ">"+long+"</textarea>") {
			t.Errorf("POST = %d, want 422 with the note marked and kept", rec.Code)
		}
	})
	t.Run("a line of an archived item is marked", func(t *testing.T) {
		old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
		two := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 1, "10.00"), line(old, 2, "4.00")}})
		if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodPost, newPurchaseReturnPath(two.ID), returnForm(returnKey, "", [2]string{"1", "1"}, [2]string{"2", "1"}), root)
		rows := returnRows(rec.Body.String())
		if rec.Code != http.StatusConflict || len(rows) != 2 {
			t.Fatalf("POST = %d with %d lines, want 409 with 2", rec.Code, len(rows))
		}
		if strings.Contains(plainText(rows[0]), returnArchived+".") || !strings.Contains(rows[0], `value="1"`) {
			t.Errorf("the lamp's line is marked, or lost what was sent: %s", plainText(rows[0]))
		}
		if !strings.Contains(plainText(rows[1]), returnArchived) || !strings.Contains(rows[1], "input-error") {
			t.Errorf("the archived line is not marked: %s", plainText(rows[1]))
		}
		if s.returnCount(t) != 0 {
			t.Error("a refused return was stored")
		}
	})
	t.Run("a purchase that was voided meanwhile shows its receipt with a toast", func(t *testing.T) {
		gone := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 1, "10.00")}})
		if _, err := s.purchases.Void(t.Context(), s.actor(t), gone.ID, gone.Version); err != nil {
			t.Fatal(err)
		}
		rec := s.do(t, http.MethodPost, newPurchaseReturnPath(gone.ID), returnForm(returnKey, "", [2]string{"1", "1"}), root)
		s.wantRefusedTo(t, rec, root, purchasePath(gone.ID), returnVoidedPurch)
	})
}

func TestAReturnNoteHoldsLineBreaksAndTabs(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})

	wantRedirect(t, s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), returnForm(returnKey, "line one\r\nline two\tend", [2]string{"1", "1"}), root), purchaseReturnPath(p.ID, 1))
	page := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, 1), nil, root).Body.String()
	if !strings.Contains(page, "line one\nline two\tend") {
		t.Errorf("the return page does not show both lines of the note: %s", page)
	}

	rec := s.do(t, http.MethodPost, newPurchaseReturnPath(p.ID), returnForm("feedfeedfeedfeedfeedfeedfeedfeed", "bell\x07", [2]string{"1", "1"}), root)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(plainText(rec.Body.String()), "A note can't hold control characters other than line breaks and tabs.") {
		t.Errorf("POST = %d, want 422 with the note refused: %s", rec.Code, rec.Body.String())
	}
}
