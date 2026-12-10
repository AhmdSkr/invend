package web

import (
	"context"
	"net/http"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// wasteLookupPathOf is the endpoint the edit form of waste id finds items with.
func wasteLookupPathOf(id int64) string {
	return wasteEditPath(id) + "/lookup"
}

// lookupWasteItems finds items for the script of the edit form of the waste in
// the path, as lookupSaleItems does for a sale: each item's quantity is the
// most units it could take on that waste, its line's own limit when the waste
// has a live line of it, otherwise the limit of a new line.
func (s *site) lookupWasteItems(w http.ResponseWriter, r *http.Request) {
	id, ok := s.wasteID(w, r)
	if !ok {
		return
	}
	s.answerLookup(w, r, func(ctx context.Context, items []ledger.CartItem) error {
		ids := make([]int64, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		limits, err := s.wastes.Limits(ctx, id, ids)
		if err != nil {
			return err
		}
		units := wasteLimitsByItem(limits)
		for i := range items {
			items[i].Quantity = units[items[i].ID]
		}
		return nil
	})
}

// wasteLimitsByItem maps each item of limits to the most units it could take:
// that of its live line when it has one, else of a new line.
func wasteLimitsByItem(limits ledger.WasteLimits) map[int64]int64 {
	units := make(map[int64]int64, len(limits.Lines)+len(limits.Extra))
	for _, l := range limits.Extra {
		units[l.ItemID] = l.Units
	}
	for _, l := range limits.Lines {
		units[l.ItemID] = l.Units
	}
	return units
}
