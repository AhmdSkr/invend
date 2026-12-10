package web

import (
	"context"
	"net/http"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// stocktakeLookupPathOf is the endpoint the edit form of stocktake id finds
// items with.
func stocktakeLookupPathOf(id int64) string {
	return stocktakeEditPath(id) + "/lookup"
}

// lookupStocktakeItems finds items for the script of the edit form of the
// stocktake in the path, as lookupWasteItems does for a waste: each item's
// quantity is what the books hold just before the stocktake's place, the
// expected number a line added to the stocktake carries.
func (s *site) lookupStocktakeItems(w http.ResponseWriter, r *http.Request) {
	id, ok := s.stocktakeID(w, r)
	if !ok {
		return
	}
	s.answerLookup(w, r, func(ctx context.Context, items []ledger.CartItem) error {
		ids := make([]int64, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		expected, err := s.stocktakes.ExpectedBefore(ctx, id, ids)
		if err != nil {
			return err
		}
		for i := range items {
			items[i].Quantity = expected[items[i].ID]
		}
		return nil
	})
}
