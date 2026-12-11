package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

func TestAVoidOfAPurchaseReturnThatRecostsNothingVoidsDirectly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	path := purchaseReturnVoidPath(p.ID, made.ID)

	wantRedirect(t, s.do(t, http.MethodPost, path, voidForm(made.Version), root), purchaseReturnPath(p.ID, made.ID))
	got, err := s.purchaseReturns.Get(t.Context(), made.ID)
	if err != nil || got.VoidedAt.IsZero() {
		t.Fatalf("the return is not voided: %+v, %v", got, err)
	}
	body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, made.ID), nil, root).Body.String()
	want := `<span class="font-semibold">Voided</span> <time datetime="` + got.VoidedAt.UTC().Format(time.RFC3339) + `">` + when(got.VoidedAt) + `</time>`
	if !strings.Contains(body, want) {
		t.Errorf("the page does not say it was voided, and when: want %q", want)
	}
	for _, unwanted := range []string{">Edit</a>", ">Void</button>", "confirm-void", "Voided with its purchase"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the voided return's page has %q", unwanted)
		}
	}
	if text := plainText(body); !strings.Contains(text, "2 pcs") || !strings.Contains(text, "$ 20.00") {
		t.Errorf("the voided return does not show what it held: %s", text)
	}
	if line := s.mustGetPurchase(t, p.ID).Lines[0]; line.Returned != 0 {
		t.Errorf("the purchase line is still returned %d", line.Returned)
	}

	t.Run("voiding it again is refused", func(t *testing.T) {
		rec := s.do(t, http.MethodPost, path, voidForm(got.Version), root)
		s.wantRefusedTo(t, rec, root, purchaseReturnPath(p.ID, made.ID), returnVoidedAlready)
	})
	t.Run("an unknown return is not found", func(t *testing.T) {
		for _, target := range []string{purchaseReturnVoidPath(p.ID, 99), purchaseReturnVoidPath(99, made.ID)} {
			if rec := s.do(t, http.MethodPost, target, voidForm(1), root); rec.Code != http.StatusNotFound {
				t.Errorf("POST %s = %d, want 404", target, rec.Code)
			}
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodPost, path, voidForm(1), ""), "/sign-in")
	})
}

func TestAPurchaseReturnVoidThatRecostsSalesIsConfirmedFirst(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	_, purchases, _ := s.recostedReturnExample(t)
	made := s.returnGoods(t, purchases[0].ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 5})
	target := purchaseReturnVoidPath(purchases[0].ID, made.ID)
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, target, voidForm(made.Version), root)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		"Void return #0001 · Invend", `action="/purchases/1/returns/1/void"`, `<input type="hidden" name="version" value="1">`,
		`<li><a href="/purchases/1">Purchase #0001</a></li>`, `<li><a href="/purchases/1/returns/1">Return #0001</a></li>`, "<li>Void</li>",
		"Voiding Return\u00a0#0001 re-costs 1 later sale.", `href="/sales/1" class="link">Sale&nbsp;#0001</a>`,
		`href="/purchases/1/returns/1" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the confirmation is missing %q", want)
		}
	}
	if s.actionCount(t) != actions {
		t.Fatal("asking to confirm wrote something")
	}

	wantRedirect(t, s.do(t, http.MethodPost, target, confirmed(voidForm(made.Version)), root), purchaseReturnPath(purchases[0].ID, made.ID))
	if got, err := s.purchaseReturns.Get(t.Context(), made.ID); err != nil || got.VoidedAt.IsZero() {
		t.Errorf("the confirmed void did not void the return: %+v, %v", got, err)
	}
}

func TestAStalePurchaseReturnVoidIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	if _, err := s.purchaseReturns.Edit(t.Context(), s.actor(t), made.ID, made.Version, ledger.EditPurchaseReturn{
		Note: "changed", Lines: []ledger.NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}},
	}); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseReturnVoidPath(p.ID, made.ID), voidForm(made.Version), root)
	s.wantRefusedTo(t, rec, root, purchaseReturnPath(p.ID, made.ID), returnVoidStale)
	if s.actionCount(t) != actions {
		t.Error("a stale void wrote something")
	}
}

func TestAVoidOfAPurchaseReturnOfAnArchivedItemIsRefused(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(old, 3, "4.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	actions := s.actionCount(t)

	rec := s.do(t, http.MethodPost, purchaseReturnVoidPath(p.ID, made.ID), voidForm(made.Version), root)
	body := s.wantRefusedTo(t, rec, root, purchaseReturnPath(p.ID, made.ID), returnNotVoided)
	if want := " Old lamp (OLD) is archived; unarchive it to void this return."; !strings.Contains(body, want) {
		t.Errorf("the toast does not say %q", want)
	}
	if got, err := s.purchaseReturns.Get(t.Context(), made.ID); err != nil || !got.VoidedAt.IsZero() || s.actionCount(t) != actions {
		t.Error("a refused void wrote something")
	}
}

func TestAVoidedPurchaseReturnShowsOnlyTheLinesItsVoidRemoved(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	clock := s.addItem(t, catalog.NewItem{SKU: "CLK", Name: "Wall clock", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00"), line(clock, 5, "10.00")}})
	made := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, ledger.NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	// The edit removes the clock line, then the void removes the lamp line.
	edited, err := s.purchaseReturns.Edit(t.Context(), s.actor(t), made.ID, made.Version, ledger.EditPurchaseReturn{Lines: []ledger.NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), made.ID, edited.Version); err != nil {
		t.Fatal(err)
	}
	// Both removals land in the same millisecond.
	for _, q := range []string{
		"DROP TRIGGER purchase_return_lines_version_must_rise",
		"UPDATE purchase_return_lines SET removed_at = (SELECT voided_at FROM purchase_returns WHERE id = purchase_return_id)",
	} {
		if _, err := s.db.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}

	text := plainText(s.do(t, http.MethodGet, purchaseReturnPath(p.ID, made.ID), nil, root).Body.String())
	if !strings.Contains(text, "Desk lamp") || strings.Contains(text, "Wall clock") || !strings.Contains(text, "$ 20.00") {
		t.Errorf("the voided return does not show only the lamp line it held: %s", text)
	}
}

func TestAPurchaseReturnVoidedWithItsPurchaseSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	alone := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	with := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), alone.ID, alone.Version); err != nil {
		t.Fatal(err)
	}
	s.mustVoidPurchase(t, p.ID, s.mustGetPurchase(t, p.ID).Version)
	// Both voids land in the same millisecond.
	if _, err := s.db.ExecContext(t.Context(), "UPDATE purchase_returns SET version = version + 1, voided_at = (SELECT voided_at FROM purchase_returns WHERE id = ?) WHERE id = ?", with.ID, alone.ID); err != nil {
		t.Fatal(err)
	}

	body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, with.ID), nil, root).Body.String()
	if !strings.Contains(plainText(body), "Voided with its purchase Purchase #0001") || !strings.Contains(body, `href="/purchases/1" class="link">Purchase #0001</a></p>`) {
		t.Errorf("the page does not say the purchase voided it: %s", plainText(body))
	}
	for _, want := range []string{"This return is voided.", "Restore the purchase to bring this return back.", "which " + rootName + " voided on", `badge-error badge-soft h-auto whitespace-normal py-1 text-left">Voided with <a href="/purchases/1" class="link">Purchase&nbsp;#0001</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page is missing %q", want)
		}
	}
	if strings.Contains(body, ">Edit</a>") || strings.Contains(body, "confirm-void") || strings.Contains(body, ">Restore</button>") {
		t.Error("the page offers a change to a voided return")
	}
	if body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, alone.ID), nil, root).Body.String(); !strings.Contains(body, "Voided") ||
		strings.Contains(body, "Voided with its purchase") {
		t.Error("a return voided on its own says its purchase voided it")
	}
}

func TestAPurchaseReturnSaysItsPurchaseVoidedItOnlyWhenThatVoidTookIt(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
	p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 5, "10.00")}})
	before := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	after := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	taken := s.returnGoods(t, p.ID, "", ledger.NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), before.ID, before.Version); err != nil {
		t.Fatal(err)
	}

	// The void takes the other two returns, the restore brings them back, and
	// one is then voided by hand.
	voided := s.mustVoidPurchase(t, p.ID, s.mustGetPurchase(t, p.ID).Version)
	if _, err := s.purchases.Restore(t.Context(), s.actor(t), p.ID, voided.Version); err != nil {
		t.Fatal(err)
	}
	got, err := s.purchaseReturns.Get(t.Context(), after.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.purchaseReturns.Void(t.Context(), s.actor(t), after.ID, got.Version); err != nil {
		t.Fatal(err)
	}

	for _, suffix := range []string{"", "?paper=58"} {
		for _, id := range []int64{before.ID, after.ID} {
			body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, id)+suffix, nil, root).Body.String()
			if !strings.Contains(body, "Voided on its own") || strings.Contains(body, "Voided with its purchase") {
				t.Errorf("return %d%s of a live purchase does not read as voided on its own: %s", id, suffix, plainText(body))
			}
		}
	}

	// The purchase's second void takes the return still live.
	s.mustVoidPurchase(t, p.ID, s.mustGetPurchase(t, p.ID).Version)
	for _, suffix := range []string{"", "?paper=58"} {
		body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, taken.ID)+suffix, nil, root).Body.String()
		if !strings.Contains(plainText(body), "Voided with its purchase Purchase #0001") {
			t.Errorf("return %d%s does not say the purchase voided it: %s", taken.ID, suffix, plainText(body))
		}
		for _, id := range []int64{before.ID, after.ID} {
			body := s.do(t, http.MethodGet, purchaseReturnPath(p.ID, id)+suffix, nil, root).Body.String()
			if strings.Contains(body, "Voided with its purchase") {
				t.Errorf("return %d%s, voided on its own, says the purchase voided it", id, suffix)
			}
		}
	}
}
