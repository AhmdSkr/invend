package web

import (
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// voidForm is the receipt's void dialog as a browser sends it.
func voidForm(version int64) url.Values {
	return url.Values{"version": {strconv.FormatInt(version, 10)}}
}

func TestTheReceiptOffersVoidOnlyWhileLive(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})

	body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
	wantConfirmDialog(t, body, confirmDialog{
		id: "confirm-void", trigger: "Void", title: "Void purchase #0001", says: "re-costed",
		action: "/purchases/1/void", confirm: "btn-error",
	})
	if !strings.Contains(body, `<input type="hidden" name="version" value="1">`) {
		t.Error("the dialog does not send the version")
	}
	if !strings.Contains(body, `<script src="/static/dialog-commands.`) {
		t.Error("the receipt does not load dialog-commands.js")
	}

	s.void(t, p.ID)
	voided := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
	for _, unwanted := range []string{"confirm-void", "/void", "/edit"} {
		if strings.Contains(voided, unwanted) {
			t.Errorf("the voided receipt still has %q", unwanted)
		}
	}
}

func TestAVoidWithNoLaterSalesVoidsDirectly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})

	wantRedirect(t, s.do(t, http.MethodPost, purchaseVoidPath(p.ID), voidForm(p.Version), root), purchasePath(p.ID))
	got := s.mustGetPurchase(t, p.ID)
	if got.VoidedAt.IsZero() {
		t.Fatal("the purchase is not voided")
	}
	body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
	want := `<span class="font-semibold">Voided</span> <time datetime="` + got.VoidedAt.UTC().Format("2006-01-02T15:04:05Z07:00") + `">` + when(got.VoidedAt) + `</time>`
	if !strings.Contains(body, want) {
		t.Errorf("the receipt does not say it was voided, and when: want %q", want)
	}
	for _, unwanted := range []string{">Edit</a>", ">Void</button>"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the voided receipt still has %q", unwanted)
		}
	}

	t.Run("voiding it again is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseVoidPath(p.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseVoidedAlready)
	})
	t.Run("an unknown purchase is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/purchases/99/void", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
}

func TestAVoidThatRunsStockShortIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, p2, sales := s.workedExample(t)
	// The toast names the item as it is now, escaped.
	if _, err := s.db.ExecContext(t.Context(), "UPDATE items SET name = ?, version = version + 1 WHERE id = ?", hostile, lamp.ID); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseVoidPath(p2.ID), voidForm(p2.Version), root)
	body := s.wantRefusedTo(t, rec, root, purchasePath(p2.ID), purchaseNotVoided)
	want := purchaseNotVoided + " " + template.HTMLEscapeString(hostile) + " (LMP): stock would fall to −2 pcs on " + localTime(sales[1].CreatedAt) + ".</span>"
	if !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q: %s", want, body)
	}
	_, toasts, _ := strings.Cut(body, toastStack)
	if strings.Contains(withoutTimes(toasts), "UTC") {
		t.Error("the toast names its date as UTC text")
	}
	got := s.mustGetPurchase(t, p2.ID)
	if s.actionCount(t) != actions || got.Version != p2.Version || !got.VoidedAt.IsZero() {
		t.Error("a refused void wrote something")
	}
}

func TestAVoidThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "11.00")}})
	s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseVoidPath(p2.ID), voidForm(p2.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Void purchase #0002 · Invend", `action="/purchases/2/void"`, `<input type="hidden" name="version" value="1">`,
		`href="/sales/1" class="link">Sale&nbsp;#0001</a>`, "&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;20.00</span>",
		`href="/purchases/2" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions || !s.mustGetPurchase(t, p2.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}

	wantRedirect(t, s.do(t, http.MethodPost, purchaseVoidPath(p2.ID), confirmed(voidForm(p2.Version)), root), purchasePath(p2.ID))
	if s.mustGetPurchase(t, p2.ID).VoidedAt.IsZero() {
		t.Error("the confirmed void did not void the purchase")
	}
}

func TestAStaleVoidIsRefused(t *testing.T) {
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

	rec := s.do(t, http.MethodPost, purchaseVoidPath(p.ID), voidForm(p.Version), root)
	s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseVoidStale)
	if s.actionCount(t) != actions || !s.mustGetPurchase(t, p.ID).VoidedAt.IsZero() {
		t.Error("a stale void wrote something")
	}
}

func TestAVoidedReceiptShowsTheLinesItHeldBeforeTheVoid(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	fan := s.addItem(t, catalog.NewItem{SKU: "FAN", Name: "Fan", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(bulb, 5, "0.50"), line(fan, 1, "40.00")}})
	// An edit drops the fan before the void; the receipt leaves it out.
	s.editPurchase(t, p.ID, p.Version, ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00"), line(bulb, 5, "0.50")}})
	edited := s.mustGetPurchase(t, p.ID)

	wantRedirect(t, s.do(t, http.MethodPost, purchaseVoidPath(p.ID), voidForm(edited.Version), root), purchasePath(p.ID))
	got := s.mustGetPurchase(t, p.ID)
	body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
	badge := `<span class="font-semibold">Voided</span> <time datetime="` + got.VoidedAt.UTC().Format("2006-01-02T15:04:05Z07:00") + `">` + when(got.VoidedAt) + `</time>`
	for _, want := range []string{
		badge, "LMP", "Desk lamp", "BLB", "Bulb",
		`3&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span>`,
		`5&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">box</bdi></span>`,
		"<bdi>$</bdi>&nbsp;30.00", "<bdi>$</bdi>&nbsp;2.50", "<bdi>$</bdi>&nbsp;32.50",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the voided receipt is missing %q", want)
		}
	}
	if strings.Index(body, badge) > strings.Index(body, `class="receipt-lines`) {
		t.Error("the Voided badge is not above the lines")
	}
	for _, unwanted := range []string{"FAN", "<bdi>$</bdi>&nbsp;40.00", ">Edit</a>", ">Void</button>"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the voided receipt has %q", unwanted)
		}
	}
	t.Run("printed for 58 mm paper it shows the same lines", func(t *testing.T) {
		printed := s.do(t, http.MethodGet, purchasePath(p.ID)+"?paper=58", nil, root).Body.String()
		for _, want := range []string{"Desk lamp", "Bulb", "<bdi>$</bdi>&nbsp;32.50"} {
			if !strings.Contains(printed, want) {
				t.Errorf("the 58 mm receipt is missing %q", want)
			}
		}
	})
}

func TestAPurchaseVoidListsItsReturnsAndVoidsThem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	version := s.mustGetPurchase(t, p.ID).Version
	actions := s.actionCount(t)

	t.Run("the receipt's dialog says its returns are voided too", func(t *testing.T) {
		body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-void", trigger: "Void", title: "Void purchase #0001", says: "Its returns are voided too.",
			action: "/purchases/1/void", confirm: "btn-error",
		})
	})
	t.Run("a void that re-costs nothing still asks, listing the return", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseVoidPath(p.ID), voidForm(version), root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("POST = %d: %s", rec.Code, body)
		}
		for _, want := range []string{
			"Void purchase #0001 · Invend", "Voiding Purchase\u00a0#0001 re-costs no sale.", "Confirm voids Purchase\u00a0#0001 and its 1 return.",
			`href="/purchases/1/returns/1" class="link">Return&nbsp;#0001</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the confirmation is missing %q", want)
			}
		}
		if strings.Contains(body, "Sales re-costed") {
			t.Error("the confirmation lists re-costed sales though none are")
		}
		if s.actionCount(t) != actions || !s.mustGetPurchase(t, p.ID).VoidedAt.IsZero() {
			t.Fatal("asking to confirm wrote something")
		}
	})
	t.Run("confirming voids the purchase and its return", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, purchaseVoidPath(p.ID), confirmed(voidForm(version)), root), purchasePath(p.ID))
		body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, made.ID), nil, root).Body.String()
		if !strings.Contains(plainText(body), "Voided with its purchase Purchase #0001") {
			t.Errorf("the return's page does not say it was voided with its purchase: %s", plainText(body))
		}
	})
}
