package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// A change to an earlier document that leaves a later stocktake line, which
// found units and has no unit cost, with no stock to value them at is a 409
// that names the item, the stocktake line and its date, not a 500.
func TestChangesLeavingUnitsWithNothingToValueThemAtAreRefusedWithA409(t *testing.T) {
	tests := []struct {
		name string
		// change books item A and a later stocktake of it that found 2 more
		// than the books held, sends the change and returns the answer and
		// the stocktake.
		change func(s stocktakeShop) (*httptest.ResponseRecorder, ledger.Stocktake)
	}{
		{"a purchase voided", func(s stocktakeShop) (*httptest.ResponseRecorder, ledger.Stocktake) {
			p := s.buy(s.a, 10, "10.00")
			later := s.stocktake(s.a, 10, 12, "", "later")
			return s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/void", s.secret, "", `"1"`), later
		}},
		{"a sale edited to take more", func(s stocktakeShop) (*httptest.ResponseRecorder, ledger.Stocktake) {
			s.buy(s.a, 10, "10.00")
			sale := s.sell(s.a, 3, "20.00")
			later := s.stocktake(s.a, 7, 9, "", "later")
			body := fmt.Sprintf(`{"lines":[{"item_id":%d,"quantity":10,"unit_price":"20.00"}]}`, s.a.ID)
			return s.sendJSON(http.MethodPut, salePath(sale.ID), s.secret, body, `"1"`), later
		}},
		{"a refund voided", func(s stocktakeShop) (*httptest.ResponseRecorder, ledger.Stocktake) {
			s.buy(s.a, 10, "10.00")
			sale := s.sell(s.a, 10, "20.00")
			refund := s.refundUnits(sale, 2)
			later := s.stocktake(s.a, 2, 4, "", "later")
			return s.sendJSON(http.MethodPost, refundPath(refund.ID)+"/void", s.secret, "", `"1"`), later
		}},
		{"a waste edited to take more", func(s stocktakeShop) (*httptest.ResponseRecorder, ledger.Stocktake) {
			s.buy(s.a, 10, "10.00")
			w := wasteShop{shop: s.shop, wastes: s.wastes}
			waste := w.waste(s.a, 3, "spoiled")
			later := s.stocktake(s.a, 7, 9, "", "later")
			return s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.a, 10, "spoiled"), `"1"`), later
		}},
		{"a waste restored", func(s stocktakeShop) (*httptest.ResponseRecorder, ledger.Stocktake) {
			s.buy(s.a, 10, "10.00")
			w := wasteShop{shop: s.shop, wastes: s.wastes}
			waste := w.waste(s.a, 10, "spoiled")
			w.voidWasteDirect(waste)
			later := s.stocktake(s.a, 10, 12, "", "later")
			return s.sendJSON(http.MethodPost, wastePath(waste.ID)+"/restore", s.secret, "", `"2"`), later
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStocktakeShop(t)
			rec, later := tt.change(s)
			got := readLineErrors(t, rec, "Some lines can't be changed; errors says which and why.")
			want := []string{fmt.Sprintf(
				"/lines: Item %d (A-1) has no stock to value the units found at stocktake %d line 1 on %s; "+
					"give that stocktake a unit cost, or leave stock before it.", s.a.ID, later.ID, later.CreatedAt.UTC().Format(time.RFC3339))}
			if !slices.Equal(got, want) {
				t.Errorf("errors = %q, want %q", got, want)
			}
		})
	}
}
