package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// mustVoidPurchase voids purchase id at version, as the ledger does it, and
// returns it voided.
func (s *testSite) mustVoidPurchase(t *testing.T, id, version int64) ledger.Purchase {
	t.Helper()
	p, err := s.purchases.Void(t.Context(), s.actor(t), id, version)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestThePurchaseReceiptOffersRestoreOnlyWhileVoided(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})

	live := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
	for _, unwanted := range []string{"confirm-restore", "/restore", ">Restore</button>"} {
		if strings.Contains(live, unwanted) {
			t.Errorf("the live receipt has %q", unwanted)
		}
	}

	voided := s.mustVoidPurchase(t, p.ID, p.Version)
	body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
	wantConfirmDialog(t, body, confirmDialog{
		id: "confirm-restore", trigger: "Restore", title: "Restore purchase #0001", says: "re-costed",
		action: "/purchases/1/restore", confirm: "btn-primary",
	})
	if want := `<input type="hidden" name="version" value="2">`; voided.Version != 2 || !strings.Contains(body, want) {
		t.Errorf("the dialog does not send version %d: want %q", voided.Version, want)
	}
	if !strings.Contains(body, `<script src="/static/dialog-commands.`) {
		t.Error("the receipt does not load dialog-commands.js")
	}
	for _, unwanted := range []string{"confirm-void", "/void", ">Void</button>", ">Edit</a>"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the voided receipt has %q", unwanted)
		}
	}
}

func TestARestoreWithNoLaterSalesRestoresDirectly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	voided := s.mustVoidPurchase(t, p.ID, p.Version)

	wantRedirect(t, s.do(t, http.MethodPost, purchaseRestorePath(p.ID), voidForm(voided.Version), root), purchasePath(p.ID))
	got := s.mustGetPurchase(t, p.ID)
	if !got.VoidedAt.IsZero() || got.Version != voided.Version+1 {
		t.Fatalf("the purchase is voided at version %d, want live at %d", got.Version, voided.Version+1)
	}
	body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
	for _, want := range []string{"confirm-void", ">Void</button>", ">Edit</a>", "Desk lamp"} {
		if !strings.Contains(body, want) {
			t.Errorf("the restored receipt is missing %q", want)
		}
	}
	for _, unwanted := range []string{`badge-soft">Voided`, "confirm-restore"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the restored receipt has %q", unwanted)
		}
	}

	t.Run("restoring it again is refused as already restored", func(t *testing.T) {
		actions := s.actionCount(t)
		rec := s.do(t, http.MethodPost, purchaseRestorePath(p.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseRestoredAlready)
		if s.actionCount(t) != actions {
			t.Error("a restore of a live purchase wrote something")
		}
	})
	t.Run("an unknown purchase is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/purchases/99/restore", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, purchaseRestorePath(p.ID), voidForm(got.Version), ""), "/sign-in")
	})
}

func TestARestoreThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	p2 := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 4, "11.00")}})
	s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	voided := s.mustVoidPurchase(t, p2.ID, p2.Version)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseRestorePath(p2.ID), voidForm(voided.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Restore purchase #0002 · Invend", `action="/purchases/2/restore"`, `<input type="hidden" name="version" value="2">`,
		"<li>Restore</li>", "Restoring Purchase\u00a0#0002 re-costs 1 later sale.",
		`href="/sales/1" class="link">Sale&nbsp;#0001</a>`, "&nbsp;20.00</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;21.14</span>",
		`href="/purchases/2" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions || s.mustGetPurchase(t, p2.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}

	wantRedirect(t, s.do(t, http.MethodPost, purchaseRestorePath(p2.ID), confirmed(voidForm(voided.Version)), root), purchasePath(p2.ID))
	if !s.mustGetPurchase(t, p2.ID).VoidedAt.IsZero() {
		t.Error("the confirmed restore did not restore the purchase")
	}
}

func TestAStaleRestoreIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	voided := s.mustVoidPurchase(t, p.ID, p.Version)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseRestorePath(p.ID), voidForm(voided.Version-1), root)
	s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseRestoreStale)
	if s.actionCount(t) != actions || s.mustGetPurchase(t, p.ID).VoidedAt.IsZero() {
		t.Error("a stale restore wrote something")
	}
}

func TestARestoreOfAPurchaseOfAnArchivedItemIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	voided := s.mustVoidPurchase(t, p.ID, p.Version)
	if _, err := s.items.Archive(t.Context(), s.actor(t), lamp.ID); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseRestorePath(p.ID), voidForm(voided.Version), root)
	body := s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseNotRestored)
	if want := " Desk lamp (LMP) is archived; unarchive it to restore this purchase."; !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q", want)
	}
	if s.actionCount(t) != actions || s.mustGetPurchase(t, p.ID).VoidedAt.IsZero() {
		t.Error("a refused restore wrote something")
	}
}

func TestARestoreThatTakesStockOverItsLimitIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, costing.MaxQuantity, "1.00")}})
	voided := s.mustVoidPurchase(t, p.ID, p.Version)
	later := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, costing.MaxQuantity, "1.00")}})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseRestorePath(p.ID), voidForm(voided.Version), root)
	body := s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseNotRestored)
	want := purchaseNotRestored + " Desk lamp (LMP): stock would go over its limit on " + localTime(later.CreatedAt) + ".</span>"
	if !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q: %s", want, body)
	}
	if s.actionCount(t) != actions || s.mustGetPurchase(t, p.ID).VoidedAt.IsZero() {
		t.Error("a refused restore wrote something")
	}
}

func TestAPurchaseRestoreListsItsReturnsAndRestoresThem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	voided := s.mustVoidPurchase(t, p.ID, s.mustGetPurchase(t, p.ID).Version)
	actions := s.actionCount(t)

	t.Run("the receipt's dialog says its returns are restored too", func(t *testing.T) {
		body := s.do(t, http.MethodGet, purchasePath(p.ID), nil, root).Body.String()
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-restore", trigger: "Restore", title: "Restore purchase #0001", says: "Its returns are restored too.",
			action: "/purchases/1/restore", confirm: "btn-primary",
		})
	})
	t.Run("a restore that re-costs nothing still asks, listing the return", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, purchaseRestorePath(p.ID), voidForm(voided.Version), root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("POST = %d: %s", rec.Code, body)
		}
		for _, want := range []string{
			"Restore purchase #0001 · Invend", "Restoring Purchase\u00a0#0001 re-costs no sale.", "Confirm restores Purchase\u00a0#0001 and its 1 return.", "Voided with purchase",
			`href="/purchases/1/returns/1" class="link">Return&nbsp;#0001</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the confirmation is missing %q", want)
			}
		}
		if strings.Contains(body, "Sales re-costed") {
			t.Error("the confirmation lists re-costed sales though none are")
		}
		if s.actionCount(t) != actions || s.mustGetPurchase(t, p.ID).VoidedAt.IsZero() {
			t.Fatal("asking to confirm wrote something")
		}
	})
	t.Run("confirming restores the purchase and its return", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, purchaseRestorePath(p.ID), confirmed(voidForm(voided.Version)), root), purchasePath(p.ID))
		body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, made.ID), nil, root).Body.String()
		if strings.Contains(body, "Voided") || !strings.Contains(body, `<a href="/purchases/1/returns/1/edit" class="btn btn-sm">Edit</a>`) {
			t.Errorf("the return's page is still voided: %s", plainText(body))
		}
	})
}
