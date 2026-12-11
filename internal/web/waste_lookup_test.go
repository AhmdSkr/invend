package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

func TestTheWasteEditLookupAnswersWithWhatTheWasteCouldTake(t *testing.T) {
	t.Parallel()
	s := newWasteSite(t)
	_, root := s.setUp(t)
	lamp, first, later, _, _ := s.wasteRecosting(t)
	bulb := s.addItem(t, catalog.NewItem{SKU: "BLB", Name: "Bulb", Unit: "box"})
	s.stock(t, bulb, 6)
	old := s.addItem(t, catalog.NewItem{SKU: "OLD", Name: "Old bulb"})
	s.stock(t, old, 2)
	if _, err := s.items.Archive(t.Context(), s.actor(t), old.ID); err != nil {
		t.Fatal(err)
	}
	early := s.buy(t, s.actor(t), ledger.NewPurchase{Lines: []ledger.NewLine{line(bulb, 3, "1.00")}})
	s.moveTo(t, early.ID, time.Now().Add(-time.Hour))
	path := wasteLookupPathOf(first.ID)

	t.Run("an item not on the waste gets what a new line could take", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=blb", nil, root))
		if len(items) != 1 || items[0].SKU != "BLB" || items[0].Unit != "box" || items[0].Quantity != 3 {
			t.Errorf("found %+v, want the bulb in box with 3, the 6 stocked after the waste not counting", items)
		}
	})
	t.Run("an item already on the waste gets its line's limit", func(t *testing.T) {
		for _, tt := range []struct {
			id   int64
			want int64
		}{{first.ID, 10}, {later.ID, 9}} {
			items := itemsFound(t, s.do(t, http.MethodGet, wasteLookupPathOf(tt.id)+"?q=lmp", nil, root))
			if len(items) != 1 || items[0].ID != lamp.ID || items[0].Quantity != tt.want {
				t.Errorf("waste %d: found %+v, want the lamp with %d", tt.id, items, tt.want)
			}
		}
	})
	t.Run("a SKU is answered the same way", func(t *testing.T) {
		rec := s.do(t, http.MethodGet, path+"?sku=lmp", nil, root)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"quantity":10`) {
			t.Errorf("got %d %s, want the lamp with 10", rec.Code, rec.Body.String())
		}
	})
	t.Run("archived items are listed after the active ones, marked", func(t *testing.T) {
		items := itemsFound(t, s.do(t, http.MethodGet, path+"?q=bulb", nil, root))
		if len(items) != 2 || items[0].SKU != "BLB" || items[0].Archived || items[1].SKU != "OLD" || !items[1].Archived {
			t.Errorf("found %+v, want the bulb, then the archived old bulb marked archived", items)
		}
	})
	t.Run("an unknown waste is not found", func(t *testing.T) {
		for _, target := range []string{wasteLookupPathOf(99), "/waste/02/edit/lookup"} {
			if rec := s.do(t, http.MethodGet, target+"?q=lmp", nil, root); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", target, rec.Code)
			}
		}
	})
	t.Run("a voided waste is refused", func(t *testing.T) {
		s.voidedWaste(t, later)
		if rec := s.do(t, http.MethodGet, wasteLookupPathOf(later.ID)+"?q=lmp", nil, root); rec.Code != http.StatusConflict {
			t.Errorf("a voided waste = %d, want 409", rec.Code)
		}
	})
	t.Run("it is for signed in users", func(t *testing.T) {
		wantRedirect(t, s.do(t, http.MethodGet, path+"?q=lmp", nil, ""), "/sign-in")
	})
}
