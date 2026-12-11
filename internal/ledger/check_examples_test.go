package ledger

import (
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// exampleStep is one change to item A and what must be stored after it: the
// item's units and their value in minor units, and the cost of every sale so
// far, in the order the sales were made.
type exampleStep struct {
	do        func(t *testing.T, d *db.DB)
	wantStock costing.Stock
	wantCosts []int64
}

func buying(quantity int64, unitCost string) func(*testing.T, *db.DB) {
	return func(t *testing.T, d *db.DB) {
		t.Helper()
		mustBuy(t, NewPurchases(d), buy(1, quantity, unitCost))
	}
}

func selling(quantity int64) func(*testing.T, *db.DB) {
	return func(t *testing.T, d *db.DB) {
		t.Helper()
		mustSell(t, NewSales(d), sell(1, quantity, "5.00"))
	}
}

func refunding(saleID, quantity int64) func(*testing.T, *db.DB) {
	return func(t *testing.T, d *db.DB) {
		t.Helper()
		mustRefund(t, NewRefunds(d), saleID, NewRefundLine{SaleLineNo: 1, Quantity: quantity})
	}
}

func editingPurchase(id, quantity int64, unitCost string) func(*testing.T, *db.DB) {
	return func(t *testing.T, d *db.DB) {
		t.Helper()
		in := edit(mustLoad(t, d, id).Version, buy(1, quantity, unitCost))
		if _, err := NewPurchases(d).Edit(t.Context(), actor, id, in); err != nil {
			t.Fatalf("edit purchase %d: %v", id, err)
		}
	}
}

func holding(quantity, value int64) costing.Stock {
	return costing.Stock{Quantity: quantity, Value: value}
}

func TestStoredCostsMatchExamplesWorkedByHand(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		steps []exampleStep
	}{
		{
			name: "the moving average rounds half up",
			steps: []exampleStep{
				{buying(1, "1.00"), holding(1, 100), nil},
				{buying(1, "1.01"), holding(2, 201), nil},
				// 1 x 201 / 2 = 100.5, up to 101; 201 - 101 = 100 stays.
				{selling(1), holding(1, 100), []int64{101}},
				// 100 + 3 x 0.07 = 121 in 4 units. 1 x 121 / 4 = 30.25, down
				// to 30.
				{buying(3, "0.07"), holding(4, 121), []int64{101}},
				{selling(1), holding(3, 91), []int64{101, 30}},
			},
		},
		{
			name: "the last unit takes what is left",
			steps: []exampleStep{
				{buying(2, "0.33"), holding(2, 66), nil},
				{buying(1, "0.34"), holding(3, 100), nil},
				// 100 / 3 = 33.33, so 33.
				{selling(1), holding(2, 67), []int64{33}},
				// 67 / 2 = 33.5, so 34.
				{selling(1), holding(1, 33), []int64{33, 34}},
				// All that is left, 33: the three add up to the 100 paid.
				{selling(1), holding(0, 0), []int64{33, 34, 33}},
			},
		},
		{
			name: "a refund brings back its share of the sale's cost",
			steps: []exampleStep{
				{buying(2, "0.33"), holding(2, 66), nil},
				{buying(1, "0.34"), holding(3, 100), nil},
				{selling(3), holding(0, 0), []int64{100}},
				// 100 x 1 / 3 = 33.33, so 33.
				{refunding(1, 1), holding(1, 33), []int64{100}},
				// 100 x 2 / 3 = 66.67, so 67 for both, less the 33: 34.
				{refunding(1, 1), holding(2, 67), []int64{100}},
				// 67 / 2 = 33.5, so 34.
				{selling(1), holding(1, 33), []int64{100, 34}},
				// All three back cost 100, less the 67: 33. 33 + 33 = 66.
				{refunding(1, 1), holding(2, 66), []int64{100, 34}},
			},
		},
		{
			name: "editing an old purchase changes a later sale's cost",
			steps: []exampleStep{
				{buying(4, "10.00"), holding(4, 4000), nil},
				{buying(2, "13.00"), holding(6, 6600), nil},
				// 3 x 6600 / 6 = 3300.
				{selling(3), holding(3, 3300), []int64{3300}},
				// The first purchase becomes 5 at 10.01: 5005 + 2600 = 7605 in
				// 7 units. The sale costs 3 x 7605 / 7 = 3259.29, so 3259, and
				// 7605 - 3259 = 4346 stays.
				{editingPurchase(1, 5, "10.01"), holding(4, 4346), []int64{3259}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, _ := openShop(t)
			for i, step := range tt.steps {
				step.do(t, d)

				if got := stockOf(t, d, 1); got != step.wantStock {
					t.Fatalf("step %d: stock = %+v, want %+v", i+1, got, step.wantStock)
				}
				costs := []int64{}
				for sale := range step.wantCosts {
					costs = append(costs, lineCosts(t, d, int64(sale+1))...)
				}
				if !slices.Equal(costs, step.wantCosts) || count(t, d, "sales") != len(step.wantCosts) {
					t.Fatalf("step %d: sale costs = %v of %d sales, want %v", i+1, costs, count(t, d, "sales"), step.wantCosts)
				}
				if found := mustCheck(t, d).Mismatches; len(found) != 0 {
					t.Fatalf("step %d: Check found %+v", i+1, found)
				}
			}
		})
	}
}
