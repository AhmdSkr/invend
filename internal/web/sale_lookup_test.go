package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

func TestTheSaleEditLookupAnswersWithWhatTheSaleCouldTake(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	lamp, _, sales := s.workedExample(t)
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.stock(t, bulb, 6)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old bulb"})
	s.stock(t, old, 2)
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	early := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(bulb, 3, "1.00")}})
	s.moveTo(t, early.ID, time.Now().Add(-time.Hour))
	path := saleLookupPathOf(sales[0].ID)

	t.Run("an item not on the sale gets what a new line could take", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=blb", nil, root))
		if len(items) != 1 || items[0].SKU != "BLB" || items[0].Unit != "box" || items[0].Quantity != 3 {
			t.Errorf("found %+v, want the bulb in box with 3, the 6 bought after the sale not counting", items)
		}
	})
	t.Run("an item already on the sale gets its line's limit", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=lmp", nil, root))
		if len(items) != 1 || items[0].ID != lamp.ID || items[0].Quantity != 2 {
			t.Errorf("found %+v, want the lamp with 2", items)
		}
	})
	t.Run("a SKU is answered the same way", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path+"?sku=lmp", nil, root)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"quantity":2`) {
			t.Errorf("got %d %s, want the lamp with 2", rec.Code, rec.Body.String())
		}
	})
	t.Run("archived items are listed after the active ones, marked", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=bulb", nil, root))
		if len(items) != 2 || items[0].SKU != "BLB" || items[0].Archived || items[1].SKU != "OLD" || !items[1].Archived {
			t.Errorf("found %+v, want the bulb, then the archived old bulb marked archived", items)
		}
		rec := s.do(t, http.MethodGet, path+"?sku=old", nil, root)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"archived":true`) {
			t.Errorf("an archived SKU = %d %s, want 200 marked archived", rec.Code, rec.Body.String())
		}
	})
	t.Run("an unknown sale is not found", func(t *testing.T) {
		for _, target := range []string{saleLookupPathOf(99), "/sales/02/edit/lookup"} {
			if rec := s.do(t, http.MethodGet, target+"?q=lmp", nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
	})
	t.Run("a voided sale is refused", func(t *testing.T) {
		s.voidSale(t, sales[2].ID)
		if rec := s.do(t, http.MethodGet, saleLookupPathOf(sales[2].ID)+"?q=lmp", nil, root); rec.Code != http.StatusConflict {
			t.Errorf("a voided sale = %d, want 409", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, path+"?q=lmp", nil, ""), "/sign-in")
	})
}
