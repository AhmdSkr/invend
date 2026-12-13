package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// A change to an earlier document that leaves a later stocktake line, which
// found units and has no unit cost, with no stock to value them at is refused
// with the same words the waste and stocktake pages use, not the error page.
func TestChangesLeavingAStocktakeLineWithNoStockToValueItsUnitsAreRefused(t *testing.T) {
	t.Parallel()
	const (
		named   = "Desk lamp (LMP) has no stock at "
		advice  = "to value the units a stocktake found; give that stocktake a cost, or leave stock before it."
		pending = time.Millisecond * 2
	)
	// each sets up lamps bought and a later count that found 2 more than the
	// books held, and returns what makes the change.
	tests := []struct {
		name string
		// change makes the change and returns the page that says it was
		// refused.
		change func(t *testing.T, s *testSite, root string, lamp catalog.Item) string
	}{
		{"a purchase voided", func(t *testing.T, s *testSite, root string, lamp catalog.Item) string {
			p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
			time.Sleep(pending)
			s.countStock(t, lamp, 10, 12)
			rec := s.do(t, http.MethodPost, purchaseVoidPath(p.ID), voidForm(p.Version), root)
			return s.wantRefusedTo(t, rec, root, purchasePath(p.ID), purchaseNotVoided)
		}},
		{"a purchase edited to drop its line", func(t *testing.T, s *testSite, root string, lamp catalog.Item) string {
			bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
			p := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00"), line(bulb, 1, "1.00")}})
			time.Sleep(pending)
			s.countStock(t, lamp, 10, 12)
			rec := s.do(t, http.MethodPost, purchaseEditPath(p.ID), editForm(p.Version, at(bulb, "1", "1.00")), root)
			return conflictPage(t, rec, purchaseNotSaved)
		}},
		{"a sale edited to take more", func(t *testing.T, s *testSite, root string, lamp catalog.Item) string {
			s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
			time.Sleep(pending)
			sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 3, "15.00")}})
			time.Sleep(pending)
			s.countStock(t, lamp, 7, 9)
			rec := s.do(t, http.MethodPost, saleEditPath(sale.ID), saleEditForm(sale.Version, at(lamp, "10", "15.00")), root)
			return conflictPage(t, rec, saleNotSaved)
		}},
		{"a refund voided", func(t *testing.T, s *testSite, root string, lamp catalog.Item) string {
			s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(lamp, 10, "10.00")}})
			time.Sleep(pending)
			sale := s.sell(t, s.actor(t), ledger.NewSale{Lines: []ledger.NewSaleLine{saleLine(lamp, 10, "15.00")}})
			time.Sleep(pending)
			refund := s.refund(t, sale.ID, "Damaged", ledger.NewRefundLine{SaleLineNo: 1, Quantity: 2})
			time.Sleep(pending)
			s.countStock(t, lamp, 2, 4)
			rec := s.do(t, http.MethodPost, refundVoidPath(sale.ID, refund.ID), voidForm(refund.Version), root)
			return s.wantRefusedTo(t, rec, root, refundPath(sale.ID, refund.ID), refundNotVoided)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newSite(t)
			_, root := s.setUp(t)
			lamp := s.addItem(t, catalog.NewItem{SKU: "LMP", Name: "Desk lamp", Unit: "pcs"})
			actions := s.actionCount(t)
			body := tt.change(t, s, root, lamp)
			text := plainText(body)
			for _, want := range []string{named, advice} {
				if !strings.Contains(text, want) {
					t.Errorf("the page does not say %q: %s", want, text)
				}
			}
			if s.actionCount(t) <= actions {
				t.Fatal("the setup wrote nothing")
			}
		})
	}
}

// conflictPage is the body of rec, which must be a 409 with message in its
// error toast.
func conflictPage(t *testing.T, rec *httptest.ResponseRecorder, message string) string {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusConflict || !inErrorToast(body, message) {
		t.Fatalf("got %d, want 409 with a toast saying %q: %s", rec.Code, message, body)
	}
	return body
}
