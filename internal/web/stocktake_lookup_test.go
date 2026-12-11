package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
)

func TestTheStocktakeEditLookupAnswersWithTheStockBeforeTheStocktake(t *testing.T) {
	t.Parallel()
	s := newStocktakeSite(t)
	_, root := s.setUp(t)
	_, ink, made := s.shelfCount(t)
	// Stock that arrives after the stocktake is not what a line added to it expected.
	time.Sleep(2 * time.Millisecond)
	s.stock(t, ink, 4)
	empty := s.addItem(t, catalog.NewItem{SKU: "EMP", Name: "Empty ink"})
	path := stocktakeLookupPathOf(made.ID)

	t.Run("an item not on the stocktake gets the stock before it", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=black", nil, root))
		if len(items) != 1 || items[0].SKU != "INK" || items[0].Quantity != 5 {
			t.Errorf("found %+v, want the ink with 5, the 4 stocked after the stocktake not counting", items)
		}
	})
	t.Run("an item with no stock before it gets 0", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=empty", nil, root))
		if len(items) != 1 || items[0].ID != empty.ID || items[0].Quantity != 0 {
			t.Errorf("found %+v, want the empty ink with 0", items)
		}
	})
	t.Run("a SKU is answered the same way", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path+"?sku=ink", nil, root)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"quantity":5`) {
			t.Errorf("got %d %s, want the ink with 5", rec.Code, rec.Body.String())
		}
	})
	t.Run("an archived item is marked", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=old", nil, root))
		if len(items) != 1 || items[0].SKU != "OLD" || !items[0].Archived {
			t.Errorf("found %+v, want the archived old thing, marked archived", items)
		}
	})
	t.Run("an unknown stocktake is not found", func(t *testing.T) {
		for _, target := range []string{stocktakeLookupPathOf(99), "/stocktakes/02/edit/lookup"} {
			if rec := s.do(t, http.MethodGet, target+"?q=ink", nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
	})
	t.Run("a voided stocktake is refused", func(t *testing.T) {
		if _, err := s.site.stocktakes.Void(t.Context(), s.actor(t), made.ID, made.Version); err != nil {
			t.Fatal(err)
		}
		if rec := s.do(t, http.MethodGet, path+"?q=ink", nil, root); rec.Code != http.StatusConflict {
			t.Errorf("a voided stocktake = %d, want 409", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, path+"?q=ink", nil, ""), "/sign-in")
	})
}
