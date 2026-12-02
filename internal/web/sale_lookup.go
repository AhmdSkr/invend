package web

import (
	"context"
	"net/http"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// saleLookupPathOf is the endpoint the edit form of sale id finds items with.
func saleLookupPathOf(id int64) string {
	return saleEditPath(id) + "/lookup"
}

// lookupSaleItems finds items for the script of the edit form of the sale in
// the path, as lookupCartItems does, except that each item's quantity is the
// most units it could take on that sale: its line's own limit when the sale
// has a live line of it, otherwise the limit of a new line.
func (s *site) lookupSaleItems(w http.ResponseWriter, r *http.Request) {
	id, ok := s.saleID(w, r)
	if !ok {
		return
	}
	s.answerLookup(w, r, func(ctx context.Context, items []ledger.CartItem) error {
		ids := make([]int64, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		limits, err := s.sales.Limits(ctx, id, ids)
		if err != nil {
			return err
		}
		units := saleLimitsByItem(limits)
		for i := range items {
			items[i].Quantity = units[items[i].ID]
		}
		return nil
	})
}

// saleLimitsByItem maps each item of limits to the most units it could take:
// that of its live line when it has one, else of a new line.
func saleLimitsByItem(limits ledger.SaleLimits) map[int64]int64 {
	units := make(map[int64]int64, len(limits.Lines)+len(limits.Extra))
	for _, l := range limits.Extra {
		units[l.ItemID] = l.Units
	}
	for _, l := range limits.Lines {
		units[l.ItemID] = l.Units
	}
	return units
}
