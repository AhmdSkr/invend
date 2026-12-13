package ledger

import (
	"context"
	"fmt"
)

// TotalsAmount is a number of units and the money they come to, in minor
// units.
type TotalsAmount struct {
	Units int64
	Money int64
}

// Totals are an item's figures over its whole life. The money of Bought,
// Returned and Wasted is cost, that of Sold and Refunded is price. Stocktake
// is the net of the units and cost that stocktakes found, negative when they
// took more out than they put in. CostOfGoodsSold is net of refunds, and
// GrossProfit is sales money less refunded money less it.
type Totals struct {
	Bought          TotalsAmount
	Returned        TotalsAmount
	Sold            TotalsAmount
	Refunded        TotalsAmount
	CostOfGoodsSold int64
	Wasted          TotalsAmount
	Stocktake       TotalsAmount
	GrossProfit     int64
}

// Totals returns the item's totals. Voided documents and removed lines count
// nowhere. An unknown item has totals of zero rather than an error.
func (s *Purchases) Totals(ctx context.Context, itemID int64) (Totals, error) {
	rows, err := correctedFigures(ctx, s.db, itemID)
	if err != nil {
		return Totals{}, fmt.Errorf("read totals of item %d: %w", itemID, err)
	}
	return totalsOf(rows), nil
}

// totalsOf adds up an item's corrected rows.
func totalsOf(rows []figureRow) Totals {
	var t Totals
	for _, r := range rows {
		switch r.Kind {
		case kindPurchase:
			t.Bought.Units += r.Quantity
			t.Bought.Money += r.Value
		case "return":
			t.Returned.Units -= r.Quantity
			t.Returned.Money -= r.Value
		case kindSale:
			t.Sold.Units -= r.Quantity
			t.Sold.Money -= r.Quantity * r.UnitAmount
			t.CostOfGoodsSold -= r.Value
		case kindRefund:
			t.Refunded.Units += r.Quantity
			t.Refunded.Money += r.Quantity * r.UnitAmount
			t.CostOfGoodsSold -= r.Value
		case kindWaste:
			t.Wasted.Units -= r.Quantity
			t.Wasted.Money -= r.Value
		case kindStocktake:
			t.Stocktake.Units += r.Quantity
			t.Stocktake.Money += r.Value
		}
	}
	t.GrossProfit = t.Sold.Money - t.Refunded.Money - t.CostOfGoodsSold
	return t
}
