package ledger

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestItemStockOfTheWorkedExample(t *testing.T) {
	t.Parallel()
	_, s := openShop(t)
	for _, in := range []NewPurchase{
		{Lines: []NewLine{buy(1, 3, "10.00")}},
		{Lines: []NewLine{buy(1, 4, "11.00")}},
	} {
		if _, _, err := s.Create(t.Context(), actor, "", in); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ItemStock(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Quantity != 7 || got.Value != 7400 || got.LatestCost == nil || *got.LatestCost != 1100 {
		t.Errorf("ItemStock = %+v, want 7 worth 7400 and a latest cost of 1100", got)
	}
}

func TestItemStockOfUnusualItems(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	if _, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 2, "0"), buy(3, 1, "4.00")}}); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE id = 3")

	tests := []struct {
		name       string
		itemID     int64
		want       ItemStockInfo // without LatestCost
		wantLatest *int64
		wantErr    error
	}{
		{"never bought has no stock row and no latest cost", 2, ItemStockInfo{}, nil, nil},
		{"a cost of 0 is a latest cost", 1, ItemStockInfo{Quantity: 2}, ptr(int64(0)), nil},
		{"an archived item is read", 3, ItemStockInfo{Quantity: 1, Value: 400}, ptr(int64(400)), nil},
		{"an unknown item", 99, ItemStockInfo{}, nil, ErrNoItem},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.ItemStock(t.Context(), tt.itemID)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("ItemStock error = %v, want %v", err, tt.wantErr)
			}
			if (got.LatestCost == nil) != (tt.wantLatest == nil) || (got.LatestCost != nil && *got.LatestCost != *tt.wantLatest) {
				t.Errorf("latest cost = %v, want %v", got.LatestCost, tt.wantLatest)
			}
			got.LatestCost = nil
			if got != tt.want {
				t.Errorf("ItemStock = %+v, want %+v", got, tt.want)
			}
		})
	}
	if n := count(t, d, "item_stock"); n != 2 {
		t.Errorf("%d stock rows, want 2: reading makes none", n)
	}
}

func TestItemStockLatestCostIsTheLastLiveLineInLedgerOrder(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	var made []Purchase
	for _, cost := range []string{"1.00", "2.00", "3.00"} {
		p, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, cost)}})
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, p)
	}
	latest := func() int64 {
		t.Helper()
		got, err := s.ItemStock(t.Context(), 1)
		if err != nil || got.LatestCost == nil {
			t.Fatalf("ItemStock = %+v, %v", got, err)
		}
		return *got.LatestCost
	}
	if got := latest(); got != 300 {
		t.Errorf("latest cost = %d, want 300", got)
	}
	// The newest by date counts, not the newest to be entered.
	setCreated(t, d, made[2].ID, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	if got := latest(); got != 200 {
		t.Errorf("latest cost with the 3.00 purchase dated first = %d, want 200", got)
	}
	// A removed line does not count.
	exec(t, d, "UPDATE purchase_lines SET removed_at = 9, version = 2 WHERE purchase_id = ?", made[1].ID)
	if got := latest(); got != 100 {
		t.Errorf("latest cost with the 2.00 line removed = %d, want 100", got)
	}
}

// ledgerShop has item A bought three times, the second purchase dated first:
// 4 at 11.00 (made second), 3 at 10.00 and 2 at 12.00. Item B has one more.
func ledgerShop(t *testing.T) (*Purchases, []int64) {
	t.Helper()
	d, s := openShop(t)
	var idList []int64
	for _, in := range []NewPurchase{
		{Lines: []NewLine{buy(1, 3, "10.00")}},
		{Lines: []NewLine{buy(1, 4, "11.00"), buy(2, 9, "1.00")}},
		{Lines: []NewLine{buy(1, 2, "12.00")}},
	} {
		p, _, err := s.Create(t.Context(), actor, "", in)
		if err != nil {
			t.Fatal(err)
		}
		idList = append(idList, p.ID)
	}
	setCreated(t, d, idList[0], time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC))
	setCreated(t, d, idList[1], time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	setCreated(t, d, idList[2], time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC))
	return s, idList
}

type wantRow struct {
	doc, quantity, balance int64
	cost                   int64
}

func checkRows(t *testing.T, got []LedgerRow, want []wantRow) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%d rows, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Kind != "purchase" || g.DocumentID != w.doc || g.LineNo != 1 || g.Version != 1 ||
			g.Quantity != w.quantity || g.Balance != w.balance || g.UnitCost == nil || *g.UnitCost != w.cost {
			t.Errorf("row %d = %+v (cost %v), want purchase %d line 1 version 1, quantity %d, balance %d, cost %d",
				i, g, g.UnitCost, w.doc, w.quantity, w.balance, w.cost)
		}
	}
}

func TestLedgerRowsOfBothViewsWithBalancesAndCosts(t *testing.T) {
	t.Parallel()
	s, p := ledgerShop(t)

	// Corrected is in the order of the purchases' dates: p[1], p[0], p[2].
	rows, total, err := s.LedgerRows(t.Context(), 1, Corrected, 0, 10)
	if err != nil || total != 3 {
		t.Fatalf("LedgerRows(corrected) = %d rows of %d, %v", len(rows), total, err)
	}
	checkRows(t, rows, []wantRow{{p[2], 2, 9, 1200}, {p[0], 3, 7, 1000}, {p[1], 4, 4, 1100}})

	// Recorded is in the order the lines were written: p[0], p[1], p[2].
	rows, total, err = s.LedgerRows(t.Context(), 1, Recorded, 0, 10)
	if err != nil || total != 3 {
		t.Fatalf("LedgerRows(recorded) = %d rows of %d, %v", len(rows), total, err)
	}
	checkRows(t, rows, []wantRow{{p[2], 2, 9, 1200}, {p[1], 4, 7, 1100}, {p[0], 3, 3, 1000}})
}

func TestLedgerRowsOfOneItemLeaveOutTheOthers(t *testing.T) {
	t.Parallel()
	s, p := ledgerShop(t)
	rows, total, err := s.LedgerRows(t.Context(), 2, Recorded, 0, 10)
	if err != nil || total != 1 {
		t.Fatalf("LedgerRows = %d rows of %d, %v", len(rows), total, err)
	}
	if r := rows[0]; r.DocumentID != p[1] || r.LineNo != 2 || r.Quantity != 9 || r.Balance != 9 || r.UnitCost == nil || *r.UnitCost != 100 {
		t.Errorf("row = %+v, want item B's 9 at 1.00, line 2 of purchase %d", r, p[1])
	}
}

func TestLedgerRowsWithNothingToShow(t *testing.T) {
	t.Parallel()
	s, _ := ledgerShop(t)
	for _, itemID := range []int64{3, 99} {
		for _, view := range []View{Recorded, Corrected} {
			rows, total, err := s.LedgerRows(t.Context(), itemID, view, 0, 10)
			if err != nil || rows == nil || len(rows) != 0 || total != 0 {
				t.Errorf("LedgerRows(item %d, %s) = %#v of %d, %v; want an empty page", itemID, view, rows, total, err)
			}
		}
	}
}

func TestLedgerRowsRefuseAnUnknownView(t *testing.T) {
	t.Parallel()
	s, _ := ledgerShop(t)
	if _, _, err := s.LedgerRows(t.Context(), 1, "purchases; DROP TABLE items", 0, 10); !errors.Is(err, ErrBadView) {
		t.Errorf("LedgerRows error = %v, want ErrBadView", err)
	}
	if _, err := s.LedgerRowsAfter(t.Context(), 1, "", LedgerCursor{}, 10); !errors.Is(err, ErrBadView) {
		t.Errorf("LedgerRowsAfter error = %v, want ErrBadView", err)
	}
	if _, _, err := s.LedgerRows(t.Context(), 1, Recorded, -1, 10); err == nil {
		t.Error("LedgerRows accepted a negative offset")
	}
	if _, err := s.LedgerRowsAfter(t.Context(), 1, Recorded, LedgerCursor{}, 0); err == nil {
		t.Error("LedgerRowsAfter accepted a limit of 0")
	}
}

func TestLedgerPagesAndCursorsAgreeAndKeepTheirBalances(t *testing.T) {
	t.Parallel()
	s, _ := ledgerShop(t)
	for _, view := range []View{Recorded, Corrected} {
		t.Run(string(view), func(t *testing.T) {
			all, _, err := s.LedgerRows(t.Context(), 1, view, 0, 10)
			if err != nil || len(all) != 3 {
				t.Fatalf("LedgerRows = %d rows, %v", len(all), err)
			}
			for _, size := range []int{1, 2, 3, 5} {
				var byOffset, byCursor []LedgerRow
				for offset := 0; ; offset += size {
					rows, total, err := s.LedgerRows(t.Context(), 1, view, offset, size)
					if err != nil || total != 3 {
						t.Fatalf("LedgerRows(offset %d, limit %d) = %d rows of %d, %v", offset, size, len(rows), total, err)
					}
					if len(rows) == 0 {
						break
					}
					byOffset = append(byOffset, rows...)
				}
				after := LedgerCursor{}
				for {
					rows, err := s.LedgerRowsAfter(t.Context(), 1, view, after, size)
					if err != nil {
						t.Fatal(err)
					}
					if len(rows) == 0 {
						break
					}
					byCursor = append(byCursor, rows...)
					after = CursorOf(rows[len(rows)-1])
				}
				if !reflect.DeepEqual(byOffset, all) || !reflect.DeepEqual(byCursor, all) {
					t.Errorf("pages of %d: by offset %+v, by cursor %+v; want %+v", size, byOffset, byCursor, all)
				}
			}
		})
	}
}

func TestLedgerSumsAndNewestBalanceEqualTheStock(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	for _, in := range []NewPurchase{
		{Lines: []NewLine{buy(1, 3, "10.00"), buy(2, 1, "1.00")}},
		{Lines: []NewLine{buy(1, 4, "11.00")}},
		{Lines: []NewLine{buy(2, 6, "2.50"), buy(1, 1, "0")}},
	} {
		if _, _, err := s.Create(t.Context(), actor, "", in); err != nil {
			t.Fatal(err)
		}
	}
	for _, itemID := range []int64{1, 2, 3} {
		stock := stockOf(t, d, itemID).Quantity
		for _, view := range []View{Recorded, Corrected} {
			var sum int64
			err := d.QueryRowContext(t.Context(), "SELECT coalesce(sum(quantity), 0) FROM "+string(view)+" WHERE item_id = ?", itemID).Scan(&sum)
			if err != nil || sum != stock {
				t.Errorf("item %d: sum of %s = %d, %v; want the stock, %d", itemID, view, sum, err, stock)
			}
			rows, _, err := s.LedgerRows(t.Context(), itemID, view, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			var newest int64
			if len(rows) > 0 {
				newest = rows[0].Balance
			}
			if newest != stock {
				t.Errorf("item %d: newest balance in %s = %d, want the stock, %d", itemID, view, newest, stock)
			}
		}
	}
}

func TestLedgerRecordedFollowsALineThroughItsVersions(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	p, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 5, "10.00")}})
	if err != nil {
		t.Fatal(err)
	}
	// Version 2 changes the quantity and the cost, version 3 only the cost,
	// version 4 removes the line.
	steps := []string{
		"UPDATE purchase_lines SET quantity = 3, unit_cost = 1500, version = 2, updated_at = updated_at + 10",
		"UPDATE purchase_lines SET unit_cost = 1600, version = 3, updated_at = updated_at + 10",
		"UPDATE purchase_lines SET removed_at = updated_at + 10, version = 4, updated_at = updated_at + 10",
	}
	for _, step := range steps {
		exec(t, d, step+" WHERE purchase_id = ? AND line_no = 1", p.ID)
	}

	rows, total, err := s.LedgerRows(t.Context(), 1, Recorded, 0, 10)
	if err != nil || total != 3 {
		t.Fatalf("LedgerRows = %d rows of %d, %v; want 3: a cost-only version has none", len(rows), total, err)
	}
	want := []struct{ version, quantity, balance, cost int64 }{
		{4, -3, 0, 1600}, // the removal takes back what the line held, at the cost it had
		{2, -2, 3, 1500},
		{1, 5, 5, 1000},
	}
	for i, w := range want {
		g := rows[i]
		if g.Version != w.version || g.Quantity != w.quantity || g.Balance != w.balance || g.UnitCost == nil || *g.UnitCost != w.cost {
			t.Errorf("row %d = %+v (cost %v), want version %d, quantity %d, balance %d, cost %d", i, g, g.UnitCost, w.version, w.quantity, w.balance, w.cost)
		}
	}
	rows, total, err = s.LedgerRows(t.Context(), 1, Corrected, 0, 10)
	if err != nil || total != 0 || len(rows) != 0 {
		t.Errorf("corrected = %d rows of %d, %v; want none: the line is removed", len(rows), total, err)
	}
}

func TestLedgerTotalIsTheWholeCountOnEveryPageEvenPastTheEnd(t *testing.T) {
	t.Parallel()
	s, _ := ledgerShop(t)
	tests := []struct {
		name      string
		itemID    int64
		wantTotal int
	}{
		{"an item with rows", 1, 3},
		{"an item with one row", 2, 1},
		{"an item with none", 3, 0},
	}
	for _, view := range []View{Recorded, Corrected} {
		for _, tt := range tests {
			t.Run(string(view)+" "+tt.name, func(t *testing.T) {
				for _, offset := range []int{0, 1, 2, 3, 10} {
					rows, total, err := s.LedgerRows(t.Context(), tt.itemID, view, offset, 1)
					if err != nil {
						t.Fatal(err)
					}
					wantRows := 0
					if offset < tt.wantTotal {
						wantRows = 1
					}
					if total != tt.wantTotal || len(rows) != wantRows {
						t.Errorf("offset %d: %d rows of %d, want %d rows of %d", offset, len(rows), total, wantRows, tt.wantTotal)
					}
				}
			})
		}
	}
}

func TestLedgerRowsShowASaleWithItsUnitPriceAndNoCost(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	bought, _, err := p.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 5, "10.00")}})
	if err != nil {
		t.Fatal(err)
	}
	sold, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, 2, "15.00")}})
	if err != nil {
		t.Fatal(err)
	}
	setCreated(t, d, bought.ID, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	setSaleCreated(t, d, sold.ID, time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC))

	for _, view := range []View{Recorded, Corrected} {
		t.Run(string(view), func(t *testing.T) {
			rows, total, err := p.LedgerRows(t.Context(), 1, view, 0, 10)
			if err != nil || total != 2 || len(rows) != 2 {
				t.Fatalf("LedgerRows = %+v of %d, %v; want 2 rows", rows, total, err)
			}
			sale, purchase := rows[0], rows[1]
			if sale.Kind != "sale" || sale.DocumentID != sold.ID || sale.Quantity != -2 || sale.Balance != 3 ||
				sale.UnitCost != nil || sale.UnitPrice == nil || *sale.UnitPrice != 1500 {
				t.Errorf("sale row = %+v (cost %v, price %v), want -2 to 3 at a price of 1500 and no cost", sale, sale.UnitCost, sale.UnitPrice)
			}
			if purchase.Kind != "purchase" || purchase.UnitPrice != nil || purchase.UnitCost == nil || *purchase.UnitCost != 1000 {
				t.Errorf("purchase row = %+v (cost %v, price %v), want a cost of 1000 and no price", purchase, purchase.UnitCost, purchase.UnitPrice)
			}
			after, err := p.LedgerRowsAfter(t.Context(), 1, view, LedgerCursor{}, 1)
			if err != nil || len(after) != 1 || after[0].UnitPrice == nil || *after[0].UnitPrice != 1500 || after[0].UnitCost != nil {
				t.Errorf("LedgerRowsAfter = %+v, %v; want the sale row with its price", after, err)
			}
		})
	}
}

func TestLedgerRecordedShowsTheUnitPriceASaleLineHadAtEachVersion(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	sold, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, 2, "15.00")}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE sale_lines SET quantity = 1, unit_price = 1700, version = 2, updated_at = updated_at + 10 WHERE sale_id = ?", sold.ID)

	rows, _, err := p.LedgerRows(t.Context(), 1, Recorded, 0, 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("LedgerRows = %+v, %v; want 2 rows", rows, err)
	}
	for i, w := range []struct{ version, quantity, price int64 }{{2, 1, 1700}, {1, -2, 1500}} {
		g := rows[i]
		if g.Version != w.version || g.Quantity != w.quantity || g.UnitPrice == nil || *g.UnitPrice != w.price || g.UnitCost != nil {
			t.Errorf("row %d = %+v (price %v), want version %d, quantity %d, price %d", i, g, g.UnitPrice, w.version, w.quantity, w.price)
		}
	}
}

func TestLedgerSumsEqualTheStockAfterPurchasesAndSales(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	for _, in := range []NewPurchase{
		{Lines: []NewLine{buy(1, 3, "10.00"), buy(2, 1, "1.00")}},
		{Lines: []NewLine{buy(1, 4, "11.00"), buy(2, 6, "2.50")}},
	} {
		if _, _, err := p.Create(t.Context(), actor, "", in); err != nil {
			t.Fatal(err)
		}
	}
	for _, in := range []NewSale{
		{Lines: []NewSaleLine{sell(1, 2, "15.00"), sell(2, 7, "3.00")}},
		{Lines: []NewSaleLine{sell(1, 3, "15.00")}},
	} {
		if _, _, err := s.Create(t.Context(), actor, "", in); err != nil {
			t.Fatal(err)
		}
	}
	for _, itemID := range []int64{1, 2, 3} {
		onHand := stockOf(t, d, itemID).Quantity
		for _, view := range []View{Recorded, Corrected} {
			var sum int64
			err := d.QueryRowContext(t.Context(), "SELECT coalesce(sum(quantity), 0) FROM "+string(view)+" WHERE item_id = ?", itemID).Scan(&sum)
			if err != nil || sum != onHand {
				t.Errorf("item %d: sum of %s = %d, %v; want the stock, %d", itemID, view, sum, err, onHand)
			}
			rows, _, err := p.LedgerRows(t.Context(), itemID, view, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			var newest int64
			if len(rows) > 0 {
				newest = rows[0].Balance
			}
			if newest != onHand {
				t.Errorf("item %d: newest balance in %s = %d, want the stock, %d", itemID, view, newest, onHand)
			}
		}
	}
	if got := stockOf(t, d, 1).Quantity; got != 2 {
		t.Errorf("item 1 holds %d, want 2", got)
	}
}

// refundReturnShop buys 3 at 10.00 and 4 at 11.00 of item 1, sells 2, 3 and 2
// of it at 15.00, refunds 2 of the second sale before the third is made, and
// returns 1 of the first purchase. In the corrected view the documents are
// dated one day apart in that order. It returns the store, the two purchases,
// the sales, the refund and the return.
func refundReturnShop(t *testing.T) (*Purchases, []int64, []int64, Refund, PurchaseReturn) {
	t.Helper()
	d, p, s := openStore(t)
	bought := []int64{
		mustBuy(t, p, buy(1, 3, "10.00")),
		mustBuy(t, p, buy(1, 4, "11.00")),
	}
	sold := []int64{
		mustSell(t, s, sell(1, 2, "15.00")).ID,
		mustSell(t, s, sell(1, 3, "15.00")).ID,
	}
	refund, _, err := NewRefunds(d).Create(t.Context(), actor, "", refundOf(sold[1], 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	sold = append(sold, mustSell(t, s, sell(1, 2, "15.00")).ID)
	back, _, err := NewPurchaseReturns(d).Create(t.Context(), actor, "", returnOf(bought[0], 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	day := func(n int) time.Time { return time.Date(2026, 3, n, 0, 0, 0, 0, time.UTC) }
	for i, id := range bought {
		setCreated(t, d, id, day(1+i))
	}
	for i, id := range sold {
		setSaleCreated(t, d, id, day([]int{3, 4, 6}[i]))
	}
	exec(t, d, "UPDATE refunds SET created_at = ?, version = version + 1 WHERE id = ?", day(5).UnixMilli(), refund.ID)
	exec(t, d, "UPDATE purchase_returns SET created_at = ?, version = version + 1 WHERE id = ?", day(7).UnixMilli(), back.ID)
	return p, bought, sold, refund, back
}

func TestLedgerRowsShowARefundAndAReturnWithTheirParentAndPriceOrCost(t *testing.T) {
	t.Parallel()
	p, bought, sold, refund, back := refundReturnShop(t)

	rows, total, err := p.LedgerRows(t.Context(), 1, Corrected, 0, 10)
	if err != nil || total != 7 || len(rows) != 7 {
		t.Fatalf("LedgerRows = %d rows of %d, %v; want 7", len(rows), total, err)
	}
	wantKinds := []string{"return", "sale", "refund", "sale", "sale", "purchase", "purchase"}
	wantBalances := []int64{1, 2, 4, 2, 5, 7, 3}
	for i, r := range rows {
		if r.Kind != wantKinds[i] || r.Balance != wantBalances[i] {
			t.Errorf("row %d = %s balance %d, want %s balance %d", i, r.Kind, r.Balance, wantKinds[i], wantBalances[i])
		}
	}
	returned, refunded := rows[0], rows[2]
	if returned.DocumentID != back.ID || returned.Quantity != -1 || returned.ParentID != bought[0] ||
		returned.UnitCost == nil || *returned.UnitCost != 1000 || returned.UnitPrice != nil {
		t.Errorf("return row = %+v (cost %v, price %v), want -1 of purchase %d at a cost of 1000 and no price",
			returned, returned.UnitCost, returned.UnitPrice, bought[0])
	}
	if refunded.DocumentID != refund.ID || refunded.Quantity != 2 || refunded.ParentID != sold[1] ||
		refunded.UnitPrice == nil || *refunded.UnitPrice != 1500 || refunded.UnitCost != nil {
		t.Errorf("refund row = %+v (cost %v, price %v), want +2 of sale %d at a price of 1500 and no cost",
			refunded, refunded.UnitCost, refunded.UnitPrice, sold[1])
	}
	for _, r := range slices.Concat(rows[1:2], rows[3:]) {
		if r.ParentID != 0 {
			t.Errorf("%s row has parent %d, want none", r.Kind, r.ParentID)
		}
		if r.Kind == "sale" && (r.UnitCost != nil || r.UnitPrice == nil || *r.UnitPrice != 1500) {
			t.Errorf("sale row = %+v (cost %v, price %v), want a price of 1500 and no cost", r, r.UnitCost, r.UnitPrice)
		}
		if r.Kind == "purchase" && (r.UnitPrice != nil || r.UnitCost == nil) {
			t.Errorf("purchase row = %+v (cost %v, price %v), want a cost and no price", r, r.UnitCost, r.UnitPrice)
		}
	}
	if got := stockOf(t, p.db, 1).Quantity; got != rows[0].Balance {
		t.Errorf("newest balance = %d, want the stock, %d", rows[0].Balance, got)
	}

	for _, size := range []int{1, 2, 3, 7} {
		var byOffset, byCursor []LedgerRow
		for offset := 0; ; offset += size {
			page, _, err := p.LedgerRows(t.Context(), 1, Corrected, offset, size)
			if err != nil {
				t.Fatal(err)
			}
			if len(page) == 0 {
				break
			}
			byOffset = append(byOffset, page...)
		}
		after := LedgerCursor{}
		for {
			page, err := p.LedgerRowsAfter(t.Context(), 1, Corrected, after, size)
			if err != nil {
				t.Fatal(err)
			}
			if len(page) == 0 {
				break
			}
			byCursor = append(byCursor, page...)
			after = CursorOf(page[len(page)-1])
		}
		if !reflect.DeepEqual(byOffset, rows) || !reflect.DeepEqual(byCursor, rows) {
			t.Errorf("pages of %d: by offset %+v, by cursor %+v; want %+v", size, byOffset, byCursor, rows)
		}
	}
}

func TestLedgerRecordedShowsAVoidedRefundsReversalWithTheSameParentAndPrice(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	mustBuy(t, p, buy(1, 5, "10.00"))
	sold := mustSell(t, s, sell(1, 3, "15.00"))
	refunds := NewRefunds(d)
	refund, _, err := refunds.Create(t.Context(), actor, "", refundOf(sold.ID, 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := refunds.Void(t.Context(), actor, refund.ID, refund.Version); err != nil {
		t.Fatal(err)
	}

	rows, _, err := p.LedgerRows(t.Context(), 1, Recorded, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	var quantities []int64
	for _, r := range rows {
		if r.Kind != "refund" {
			continue
		}
		quantities = append(quantities, r.Quantity)
		if r.DocumentID != refund.ID || r.ParentID != sold.ID || r.UnitPrice == nil || *r.UnitPrice != 1500 {
			t.Errorf("refund row = %+v (price %v), want refund %d of sale %d at a price of 1500", r, r.UnitPrice, refund.ID, sold.ID)
		}
	}
	if !reflect.DeepEqual(quantities, []int64{-2, 2}) {
		t.Errorf("refund rows have quantities %v, want the reversal -2 then the refund +2", quantities)
	}
}
