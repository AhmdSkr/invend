package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

func TestAVoidOfARefundThatRecostsNothingVoidsDirectly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	made := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	path := refundVoidPath(sale.ID, made.ID)

	wantRedirect(t, s.do(t, http.MethodPost, path, voidForm(made.Version), root), refundPath(sale.ID, made.ID))
	got, err := s.refunds.Get(t.Context(), made.ID)
	if err != nil || got.VoidedAt.IsZero() {
		t.Fatalf("the refund is not voided: %+v, %v", got, err)
	}
	body := s.do(t, http.MethodGet, refundPath(sale.ID, made.ID), nil, root).Body.String()
	want := `<span class="font-semibold">Voided</span> <time datetime="` + got.VoidedAt.UTC().Format(time.RFC3339) + `">` + when(got.VoidedAt) + `</time>`
	if !strings.Contains(body, want) {
		t.Errorf("the page does not say it was voided, and when: want %q", want)
	}
	for _, unwanted := range []string{">Edit</a>", ">Void</button>", "confirm-void", "Voided with its sale"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the voided refund's page has %q", unwanted)
		}
	}
	if text := plainText(body); !strings.Contains(text, "2 pcs") || !strings.Contains(text, "$ 30.00") {
		t.Errorf("the voided refund does not show what it held: %s", text)
	}
	if line := s.mustGetSale(t, sale.ID).Lines[0]; line.Refunded != 0 {
		t.Errorf("the sale line is still refunded %d", line.Refunded)
	}

	t.Run("voiding it again is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, path, voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, refundPath(sale.ID, made.ID), refundVoidedAlready)
	})
	t.Run("an unknown refund is not found", func(t *testing.T) {
		for _, target := range []string{refundVoidPath(sale.ID, 99), refundVoidPath(99, made.ID)} {
			if rec := s.do(t, http.MethodPost, target, voidForm(1), root); rec.Code != http.StatusNotFound {
				t.Errorf("POST %s = %d, want 404", target, rec.Code)
			}
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, path, voidForm(1), ""), "/sign-in")
	})
}

func TestARefundVoidThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, _, sales := s.workedExample(t)
	first := s.refund(t, sales[1].ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	// A new refund is dated after every sale, so the last sale is moved after
	// it. Raising the refund then re-costs that sale, and voiding it would
	// re-cost it back.
	s.moveSaleTo(t, sales[2].ID, time.Now().Add(time.Hour))
	made, err := s.refunds.Edit(t.Context(), s.actor(t), first.ID, first.Version, ledger.EditRefund{
		Lines: []ledger.NewRefundLine{{SaleLineNo: 1, Quantity: 2}},
	})
	if err != nil {
		t.Fatalf("edit refund %d: %v", first.ID, err)
	}
	target := refundVoidPath(sales[1].ID, made.ID)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, target, voidForm(made.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Void refund #0001 · Invend", `action="/sales/2/refunds/1/void"`, `<input type="hidden" name="version" value="2">`,
		`<li><a href="/sales/2">Sale #0002</a></li>`, `<li><a href="/sales/2/refunds/1">Refund #0001</a></li>`, "<li>Void</li>",
		"Voiding Refund\u00a0#0001 re-costs 1 later sale.", `href="/sales/3" class="link">Sale&nbsp;#0003</a>`,
		`href="/sales/2/refunds/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions {
		t.Fatal("asking to confirm wrote something")
	}

	wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(voidForm(made.Version)), root), refundPath(sales[1].ID, made.ID))
	if got, err := s.refunds.Get(t.Context(), made.ID); err != nil || got.VoidedAt.IsZero() {
		t.Errorf("the confirmed void did not void the refund: %+v, %v", got, err)
	}
}

func TestAStaleRefundVoidIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	made := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	if _, err := s.refunds.Edit(t.Context(), s.actor(t), made.ID, made.Version, ledger.EditRefund{
		Note: "changed", Lines: []ledger.NewRefundLine{{SaleLineNo: 1, Quantity: 2}},
	}); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, refundVoidPath(sale.ID, made.ID), voidForm(made.Version), root)
	s.wantRefusedTo(t, rec, root, refundPath(sale.ID, made.ID), refundVoidStale)
	if s.actionCount(t) != actions {
		t.Error("a stale void wrote something")
	}
}

func TestAVoidOfARefundWhoseUnitsWereSoldAgainIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, sale := s.soldLamps(t)
	made := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	// The 5 lamps left and the 2 that came back are all sold again.
	later := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 7, "15.00")}})
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, refundVoidPath(sale.ID, made.ID), voidForm(made.Version), root)
	body := s.wantRefusedTo(t, rec, root, refundPath(sale.ID, made.ID), refundNotVoided)
	if want := " Desk lamp (LMP): stock would fall to −2 pcs on " + localTime(later.CreatedAt); !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q", want)
	}
	if got, err := s.refunds.Get(t.Context(), made.ID); err != nil || !got.VoidedAt.IsZero() || s.actionCount(t) != actions {
		t.Error("a refused void wrote something")
	}
}

func TestAVoidedRefundShowsOnlyTheLinesItsVoidRemoved(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	clock := s.addItem(t, catalog.NewItem{SKU: "CLK", Name: "Wall clock", Unit: "pcs"})
	s.stock(t, lamp, 10)
	s.stock(t, clock, 10)
	sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 5, "15.00"), saleLine(clock, 5, "15.00")}})
	made := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2}, ledger.NewRefundLine{SaleLineNo: 2, Quantity: 1})
	// The edit removes the clock line, then the void removes the lamp line.
	edited, err := s.refunds.Edit(t.Context(), s.actor(t), made.ID, made.Version, ledger.EditRefund{Lines: []ledger.NewRefundLine{{SaleLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.refunds.Void(t.Context(), s.actor(t), made.ID, edited.Version); err != nil {
		t.Fatal(err)
	}
	// Both removals land in the same millisecond.
	for _, q := range []string{
		"DROP TRIGGER refund_lines_version_must_rise",
		"UPDATE refund_lines SET removed_at = (SELECT voided_at FROM refunds WHERE id = refund_id)",
	} {
		if _, err := s.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}

	text := plainText(s.do(t, http.MethodGet, refundPath(sale.ID, made.ID), nil, root).Body.String())
	if !strings.Contains(text, "Desk lamp") || strings.Contains(text, "Wall clock") || !strings.Contains(text, "$ 30.00") {
		t.Errorf("the voided refund does not show only the lamp line it held: %s", text)
	}
}

func TestARefundVoidedWithItsSaleSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	alone := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	with := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
	if _, err := s.refunds.Void(t.Context(), s.actor(t), alone.ID, alone.Version); err != nil {
		t.Fatal(err)
	}
	s.mustVoidSale(t, sale.ID, s.mustGetSale(t, sale.ID).Version)
	// Both voids land in the same millisecond.
	if _, err := s.db.ExecContext(t.Context(), "UPDATE refunds SET version = version + 1, voided_at = (SELECT voided_at FROM refunds WHERE id = ?) WHERE id = ?", with.ID, alone.ID); err != nil {
		t.Fatal(err)
	}

	body := s.do(t, http.MethodGet, refundPath(sale.ID, with.ID), nil, root).Body.String()
	if !strings.Contains(plainText(body), "Voided with its sale Sale #0001") || !strings.Contains(body, `href="/sales/1" class="link">Sale #0001</a></p>`) {
		t.Errorf("the page does not say the sale voided it: %s", plainText(body))
	}
	if strings.Contains(body, ">Edit</a>") || strings.Contains(body, "confirm-void") {
		t.Error("the page offers a change to a voided refund")
	}
	if body := s.do(t, http.MethodGet, refundPath(sale.ID, alone.ID), nil, root).Body.String(); !strings.Contains(body, "Voided") ||
		strings.Contains(body, "Voided with its sale") {
		t.Error("a refund voided on its own says its sale voided it")
	}
}

func TestARefundSaysItsSaleVoidedItOnlyWhenThatVoidTookIt(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, sale := s.soldLamps(t)
	before := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	after := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	taken := s.refund(t, sale.ID, "", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if _, err := s.refunds.Void(t.Context(), s.actor(t), before.ID, before.Version); err != nil {
		t.Fatal(err)
	}

	// The void takes the other two refunds, the restore brings them back, and
	// one is then voided by hand.
	voided := s.mustVoidSale(t, sale.ID, s.mustGetSale(t, sale.ID).Version)
	if _, err := s.sales.Restore(t.Context(), s.actor(t), sale.ID, voided.Version); err != nil {
		t.Fatal(err)
	}
	got, err := s.refunds.Get(t.Context(), after.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.refunds.Void(t.Context(), s.actor(t), after.ID, got.Version); err != nil {
		t.Fatal(err)
	}

	for _, suffix := range []string{"", "?paper=58"} {
		for _, id := range []int64{before.ID, after.ID} {
			body := s.do(t, http.MethodGet, refundPath(sale.ID, id)+suffix, nil, root).Body.String()
			if !strings.Contains(body, "Voided on its own") || strings.Contains(body, "Voided with its sale") {
				t.Errorf("refund %d%s of a live sale does not read as voided on its own: %s", id, suffix, plainText(body))
			}
		}
	}

	// The sale's second void takes the refund still live.
	s.mustVoidSale(t, sale.ID, s.mustGetSale(t, sale.ID).Version)
	for _, suffix := range []string{"", "?paper=58"} {
		body := s.do(t, http.MethodGet, refundPath(sale.ID, taken.ID)+suffix, nil, root).Body.String()
		if !strings.Contains(plainText(body), "Voided with its sale Sale #0001") {
			t.Errorf("refund %d%s does not say the sale voided it: %s", taken.ID, suffix, plainText(body))
		}
		for _, id := range []int64{before.ID, after.ID} {
			body := s.do(t, http.MethodGet, refundPath(sale.ID, id)+suffix, nil, root).Body.String()
			if strings.Contains(body, "Voided with its sale") {
				t.Errorf("refund %d%s, voided on its own, says the sale voided it", id, suffix)
			}
		}
	}
}
