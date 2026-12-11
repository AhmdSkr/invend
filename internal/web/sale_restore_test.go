package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// mustVoidSale voids sale id at version, as the ledger does it, and returns
// it voided.
func (s *testSite) mustVoidSale(t *testing.T, id, version int64) ledger.Sale {
	t.Helper()
	sale, err := s.sales.Void(t.Context(), s.actor(t), id, version)
	if err != nil {
		t.Fatal(err)
	}
	return sale
}

func TestTheSaleReceiptOffersRestoreOnlyWhileVoided(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]

	live := s.do(t, http.MethodGet, salePath(last.ID), nil, root).Body.String()
	for _, unwanted := range []string{"confirm-restore", "/restore", ">Restore</button>"} {
		if strings.Contains(live, unwanted) {
			t.Errorf("the live receipt has %q", unwanted)
		}
	}

	voided := s.mustVoidSale(t, last.ID, last.Version)
	body := s.do(t, http.MethodGet, salePath(last.ID), nil, root).Body.String()
	wantConfirmDialog(t, body, confirmDialog{
		id: "confirm-restore", trigger: "Restore", title: "Restore sale #0003", says: "recalculated",
		action: "/sales/3/restore", confirm: "btn-primary",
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

func TestARestoreOfTheLastSaleRestoresDirectly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]
	voided := s.mustVoidSale(t, last.ID, last.Version)

	wantRedirect(t, s.do(t, http.MethodPost, saleRestorePath(last.ID), voidForm(voided.Version), root), salePath(last.ID))
	got := s.mustGetSale(t, last.ID)
	if !got.VoidedAt.IsZero() || got.Version != voided.Version+1 {
		t.Fatalf("the sale is voided at version %d, want live at %d", got.Version, voided.Version+1)
	}
	body := s.do(t, http.MethodGet, salePath(last.ID), nil, root).Body.String()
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
		rec := s.do(t, http.MethodPost, saleRestorePath(last.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, salePath(last.ID), saleRestoredAlready)
		if s.actionCount(t) != actions {
			t.Error("a restore of a live sale wrote something")
		}
	})
	t.Run("an unknown sale is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/sales/99/restore", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, saleRestorePath(sales[0].ID), voidForm(sales[0].Version), ""), "/sign-in")
	})
}

func TestASaleRestoreThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	first := sales[0]
	voided := s.mustVoidSale(t, first.ID, first.Version)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleRestorePath(first.ID), voidForm(voided.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Restore sale #0001 · Invend", `action="/sales/1/restore"`, `<input type="hidden" name="version" value="2">`,
		`<li><a href="/sales">Sales</a></li>`, `<li><a href="/sales/1">Sale #0001</a></li>`, "<li>Restore</li>",
		"Restoring Sale\u00a0#0001 re-costs 2 later sales.",
		`href="/sales/2" class="link">Sale&nbsp;#0002</a>`, "&nbsp;31.71</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;31.72</span>",
		`href="/sales/3" class="link">Sale&nbsp;#0003</a>`,
		`href="/sales/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions || s.mustGetSale(t, first.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}

	wantRedirect(t, s.do(t, http.MethodPost, saleRestorePath(first.ID), confirmed(voidForm(voided.Version)), root), salePath(first.ID))
	if !s.mustGetSale(t, first.ID).VoidedAt.IsZero() {
		t.Error("the confirmed restore did not restore the sale")
	}
	if receipt := s.do(t, http.MethodGet, salePath(first.ID), nil, root).Body.String(); strings.Contains(receipt, "31.7") {
		t.Error("the receipt shows a cost")
	}
}

func TestASaleRestoreListsItsRefundsAndRestoresThem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]
	made := s.refund(t, last.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	voided := s.mustVoidSale(t, last.ID, s.mustGetSale(t, last.ID).Version)
	actions := s.actionCount(t)

	t.Run("the receipt's dialog says its refunds are restored too", func(t *testing.T) {
		body := s.do(t, http.MethodGet, salePath(last.ID), nil, root).Body.String()
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-restore", trigger: "Restore", title: "Restore sale #0003", says: "Its refunds are restored too.",
			action: "/sales/3/restore", confirm: "btn-primary",
		})
	})
	t.Run("a restore that re-costs nothing still asks, listing the refund", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, saleRestorePath(last.ID), voidForm(voided.Version), root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("POST = %d: %s", rec.Code, body)
		}
		for _, want := range []string{
			"Restore sale #0003 · Invend", "Restoring Sale\u00a0#0003 re-costs no sale.", "Confirm restores Sale\u00a0#0003 and its 1 refund.", "Voided with sale",
			`href="/sales/3/refunds/1" class="link">Refund&nbsp;#0001</a>`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the confirmation is missing %q", want)
			}
		}
		if strings.Contains(body, "Sales re-costed") {
			t.Error("the confirmation lists re-costed sales though none are")
		}
		if s.actionCount(t) != actions || s.mustGetSale(t, last.ID).VoidedAt.IsZero() {
			t.Fatal("asking to confirm wrote something")
		}
	})
	t.Run("confirming restores the sale and its refund", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, saleRestorePath(last.ID), confirmed(voidForm(voided.Version)), root), salePath(last.ID))
		body := s.do(t, http.MethodGet, refundPath(last.ID, made.ID), nil, root).Body.String()
		if strings.Contains(body, "Voided") || !strings.Contains(body, `<a href="/sales/3/refunds/1/edit" class="btn btn-sm">Edit</a>`) {
			t.Errorf("the refund's page is still voided: %s", plainText(body))
		}
	})
}

func TestAStaleSaleRestoreIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]
	voided := s.mustVoidSale(t, last.ID, last.Version)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleRestorePath(last.ID), voidForm(voided.Version-1), root)
	s.wantRefusedTo(t, rec, root, salePath(last.ID), saleRestoreStale)
	if s.actionCount(t) != actions || s.mustGetSale(t, last.ID).VoidedAt.IsZero() {
		t.Error("a stale restore wrote something")
	}
}

func TestARestoreOfASaleThatTheStockCannotSupplyIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 3, "10.00")}})
	first := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	voided := s.mustVoidSale(t, first.ID, first.Version)
	second := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 2, "15.00")}})
	actions := s.actionCount(t)

	for _, tt := range []struct {
		name string
		form url.Values
	}{
		{name: "asking to confirm", form: voidForm(voided.Version)},
		{name: "confirming", form: confirmed(voidForm(voided.Version))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := s.do(t, http.MethodPost, saleRestorePath(first.ID), tt.form, root)
			body := s.wantRefusedTo(t, rec, root, salePath(first.ID), saleNotRestored)
			want := saleNotRestored + " Desk lamp (LMP): stock would fall to −1 pcs on " + localTime(second.CreatedAt) + ".</span>"
			if !strings.Contains(body, want) {
				t.Errorf("the toast does not say %q: %s", want, body)
			}
			_, toasts, _ := strings.Cut(body, toastStack)
			if strings.Contains(withoutTimes(toasts), "UTC") {
				t.Error("the toast names its date as UTC text")
			}
			got := s.mustGetSale(t, first.ID)
			if s.actionCount(t) != actions || got.Version != voided.Version || got.VoidedAt.IsZero() {
				t.Error("a refused restore wrote something")
			}
		})
	}
}

func TestARestoreOfASaleOfAnArchivedItemIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]
	voided := s.mustVoidSale(t, last.ID, last.Version)
	if _, err := s.items.Archive(t.Context(), s.actor(t), lamp.ID); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleRestorePath(last.ID), voidForm(voided.Version), root)
	body := s.wantRefusedTo(t, rec, root, salePath(last.ID), saleNotRestored)
	if want := " Desk lamp (LMP) is archived; unarchive it to restore this sale."; !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q", want)
	}
	if s.actionCount(t) != actions || s.mustGetSale(t, last.ID).VoidedAt.IsZero() {
		t.Error("a refused restore wrote something")
	}
}
