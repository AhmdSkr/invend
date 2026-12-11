package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// mustGetSale reads sale id.
func (s *testSite) mustGetSale(t *testing.T, id int64) ledger.Sale {
	t.Helper()
	sale, err := s.sales.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return sale
}

func TestAVoidOfTheLastSaleVoidsDirectly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]

	wantRedirect(t, s.do(t, http.MethodPost, saleVoidPath(last.ID), voidForm(last.Version), root), salePath(last.ID))
	got := s.mustGetSale(t, last.ID)
	if got.VoidedAt.IsZero() {
		t.Fatal("the sale is not voided")
	}
	body := s.do(t, http.MethodGet, salePath(last.ID), nil, root).Body.String()
	want := `<span class="font-semibold">Voided</span> <time datetime="` + got.VoidedAt.UTC().Format("2006-01-02T15:04:05Z07:00") + `">` + when(got.VoidedAt) + `</time>`
	if !strings.Contains(body, want) {
		t.Errorf("the receipt does not say it was voided, and when: want %q", want)
	}
	for _, unwanted := range []string{">Edit</a>", ">Void</button>", "confirm-void"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the voided receipt still has %q", unwanted)
		}
	}
	// The lines and total it held before the void stay on the receipt.
	for _, want := range []string{"LMP", "Desk lamp", "2&nbsp;<span", "<bdi>$</bdi>&nbsp;15.00", "<bdi>$</bdi>&nbsp;30.00"} {
		if !strings.Contains(body, want) {
			t.Errorf("the voided receipt is missing %q", want)
		}
	}

	t.Run("voiding it again is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, saleVoidPath(last.ID), voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, salePath(last.ID), saleVoidedAlready)
	})
	t.Run("an unknown sale is not found", func(t *testing.T) {
		if rec := s.do(t, http.MethodPost, "/sales/99/void", voidForm(1), root); rec.Code != http.StatusNotFound {
			t.Errorf("POST = %d, want 404", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, saleVoidPath(sales[0].ID), voidForm(sales[0].Version), ""), "/sign-in")
	})
}

func TestASaleVoidThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	first := sales[0]
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleVoidPath(first.ID), voidForm(first.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Void sale #0001 · Invend", `action="/sales/1/void"`, `<input type="hidden" name="version" value="1">`,
		`<li><a href="/sales">Sales</a></li>`, `<li><a href="/sales/1">Sale #0001</a></li>`, "<li>Void</li>",
		"Voiding Sale\u00a0#0001 re-costs 2 later sales.",
		`href="/sales/2" class="link">Sale&nbsp;#0002</a>`, "&nbsp;31.72</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;31.71</span>",
		`href="/sales/3" class="link">Sale&nbsp;#0003</a>`,
		`href="/sales/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions || !s.mustGetSale(t, first.ID).VoidedAt.IsZero() {
		t.Fatal("asking to confirm wrote something")
	}

	wantRedirect(t, s.do(t, http.MethodPost, saleVoidPath(first.ID), confirmed(voidForm(first.Version)), root), salePath(first.ID))
	if s.mustGetSale(t, first.ID).VoidedAt.IsZero() {
		t.Error("the confirmed void did not void the sale")
	}
	if receipt := s.do(t, http.MethodGet, salePath(first.ID), nil, root).Body.String(); strings.Contains(receipt, "31.7") {
		t.Error("the receipt shows a cost")
	}
}

func TestAStaleSaleVoidIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]
	if _, err := s.sales.Edit(t.Context(), s.actor(t), last.ID, ledger.SaleEdit{
		Version: last.Version, Sale: ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "15.00")}},
	}); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleVoidPath(last.ID), voidForm(last.Version), root)
	s.wantRefusedTo(t, rec, root, salePath(last.ID), saleVoidStale)
	if s.actionCount(t) != actions || !s.mustGetSale(t, last.ID).VoidedAt.IsZero() {
		t.Error("a stale void wrote something")
	}
}

func TestAVoidOfASaleOfAnArchivedItemIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)
	if _, err := s.items.Archive(t.Context(), s.actor(t), lamp.ID); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleVoidPath(sales[0].ID), voidForm(sales[0].Version), root)
	body := s.wantRefusedTo(t, rec, root, salePath(sales[0].ID), saleNotVoided)
	if want := " Desk lamp (LMP) is archived; unarchive it to void this sale."; !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q", want)
	}
	if s.actionCount(t) != actions || !s.mustGetSale(t, sales[0].ID).VoidedAt.IsZero() {
		t.Error("a refused void wrote something")
	}
}

func TestAVoidThatTakesStockOverItsLimitIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, costing.MaxQuantity, "1.00")}})
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 1, "2.00")}})
	s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 1, "1.00")}})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, saleVoidPath(sale.ID), voidForm(sale.Version), root)
	body := s.wantRefusedTo(t, rec, root, salePath(sale.ID), saleNotVoided)
	if want := " Desk lamp (LMP): stock would go over its limit on "; !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q", want)
	}
	if s.actionCount(t) != actions || !s.mustGetSale(t, sale.ID).VoidedAt.IsZero() {
		t.Error("a refused void wrote something")
	}
}

func TestASaleVoidListsItsRefundsAndVoidsThem(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	last := sales[len(sales)-1]
	made := s.refund(t, last.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	version := s.mustGetSale(t, last.ID).Version
	actions := s.actionCount(t)

	t.Run("the receipt's dialog says its refunds are voided too", func(t *testing.T) {
		body := s.do(t, http.MethodGet, salePath(last.ID), nil, root).Body.String()
		wantConfirmDialog(t, body, confirmDialog{
			id: "confirm-void", trigger: "Void", title: "Void sale #0003", says: "Its refunds are voided too.",
			action: "/sales/3/void", confirm: "btn-error",
		})
	})
	t.Run("a void that re-costs nothing still asks, listing the refund", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, saleVoidPath(last.ID), voidForm(version), root)
		body := rec.Body.String()
		if rec.Code != http.StatusOK {
			t.Fatalf("POST = %d: %s", rec.Code, body)
		}
		for _, want := range []string{
			"Void sale #0003 · Invend", "Voiding Sale\u00a0#0003 re-costs no sale.", "Confirm voids Sale\u00a0#0003 and its 1 refund.",
			`href="/sales/3/refunds/1" class="link">Refund&nbsp;#0001</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("the confirmation is missing %q", want)
			}
		}
		if strings.Contains(body, "Sales re-costed") {
			t.Error("the confirmation lists re-costed sales though none are")
		}
		if s.actionCount(t) != actions || !s.mustGetSale(t, last.ID).VoidedAt.IsZero() {
			t.Fatal("asking to confirm wrote something")
		}
	})
	t.Run("confirming voids the sale and its refund", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, saleVoidPath(last.ID), confirmed(voidForm(version)), root), salePath(last.ID))
		body := s.do(t, http.MethodGet, refundPath(last.ID, made.ID), nil, root).Body.String()
		if !strings.Contains(plainText(body), "Voided with its sale Sale #0003") {
			t.Errorf("the refund's page does not say it was voided with its sale: %s", plainText(body))
		}
	})
}
