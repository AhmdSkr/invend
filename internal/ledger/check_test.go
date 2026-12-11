package ledger

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
)

// checkedShop is openShop with a ledger of item A that holds every kind of
// document, each stored as the replay gives it:
//
//	at 10  purchase 1:   10 bought at 10.00
//	at 15  return 1:     2 of them sent back            Q 8, V 8000
//	at 20  sale 1:       4 sold, costing 4000           Q 4, V 4000
//	at 30  refund 1:     1 of them brought back         Q 5, V 5000
//	at 40  waste 1:      1 wasted, costing 1000         Q 4, V 4000
//	at 50  stocktake 1:  2 found at 7.00, costing 1400  Q 6, V 5400
//	at 60  stocktake 2:  6 expected and counted, costing 0
//	at 70  sale 2:       3 sold, costing 2700           Q 3, V 2700
func checkedShop(t *testing.T) *db.DB {
	t.Helper()
	d, _ := openShop(t)
	p := boughtAt(t, d, 10, 1, 10, 1000)
	returnedAt(t, d, 15, p, 2)
	s := soldAt(t, d, 20, soldLine{itemID: 1, quantity: 4, cost: 4000})
	refundedAt(t, d, 30, s, 1, 1)
	wastedAt(t, d, 40, 1, 1, 1000)
	countedAt(t, d, 50, 1, 4, 6, 700, 1400)
	countedAt(t, d, 60, 1, 6, 6, nil, 0)
	soldAt(t, d, 70, soldLine{itemID: 1, quantity: 3, cost: 2700})
	exec(t, d, "UPDATE purchase_lines SET returned = 2, version = version + 1 WHERE purchase_id = ?", p)
	exec(t, d, "UPDATE sale_lines SET refunded = 1, version = version + 1 WHERE sale_id = ?", s)
	stock(t, d, 1, costing.Stock{Quantity: 3, Value: 2700})
	return d
}

// ofItemA is m as a mismatch of item A of openShop.
func ofItemA(m Mismatch) Mismatch {
	m.ItemID, m.SKU, m.Name = 1, "A", "Item A"
	m.Unit = "pcs"
	return m
}

// onLine is a mismatch of line 1 of the document of kind and id, dated at.
func onLine(c Comparison, kind string, id, at int64) Mismatch {
	return Mismatch{Comparison: c, DocumentKind: kind, DocumentID: id, LineNo: 1, At: time.UnixMilli(at)}
}

func differing(m Mismatch, stored, expected int64) Mismatch {
	m.Stored, m.Expected = stored, expected
	return m
}

func mustCheck(t *testing.T, d *db.DB) Report {
	t.Helper()
	got, err := Check(t.Context(), d)
	if err != nil {
		t.Fatalf("Check = %v", err)
	}
	return got
}

func TestCheckReportsWhatIsStoredDifferently(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		corrupt string
		want    []Mismatch
	}{
		{name: "nothing is wrong", want: []Mismatch{}},
		{
			name:    "the stored quantity",
			corrupt: "UPDATE item_stock SET quantity = 4 WHERE item_id = 1",
			want: []Mismatch{
				ofItemA(Mismatch{Comparison: ComparisonQuantity, Stored: 4, Expected: 3}),
				ofItemA(Mismatch{Comparison: ComparisonCorrectedSum, Stored: 4, Expected: 3}),
				ofItemA(Mismatch{Comparison: ComparisonRecordedSum, Stored: 4, Expected: 3}),
			},
		},
		{
			name:    "the stored value",
			corrupt: "UPDATE item_stock SET value = 2701 WHERE item_id = 1",
			want:    []Mismatch{ofItemA(Mismatch{Comparison: ComparisonValue, Stored: 2701, Expected: 2700})},
		},
		{
			name:    "a sale line's cost",
			corrupt: "UPDATE sale_lines SET line_cost = 4001, version = version + 1 WHERE sale_id = 1",
			want:    []Mismatch{ofItemA(differing(onLine(ComparisonLineCost, kindSale, 1, 20), 4001, 4000))},
		},
		{
			name:    "a waste line's cost",
			corrupt: "UPDATE waste_lines SET line_cost = 999, version = version + 1 WHERE waste_id = 1",
			want:    []Mismatch{ofItemA(differing(onLine(ComparisonLineCost, kindWaste, 1, 40), 999, 1000))},
		},
		{
			name:    "a stocktake line's cost at a typed unit cost",
			corrupt: "UPDATE stocktake_lines SET line_cost = 1401, version = version + 1 WHERE stocktake_id = 1",
			want:    []Mismatch{ofItemA(differing(onLine(ComparisonLineCost, kindStocktake, 1, 50), 1401, 1400))},
		},
		{
			name:    "a cost on a stocktake line with no change",
			corrupt: "UPDATE stocktake_lines SET line_cost = 5, version = version + 1 WHERE stocktake_id = 2",
			want:    []Mismatch{ofItemA(differing(onLine(ComparisonLineCost, kindStocktake, 2, 60), 5, 0))},
		},
		{
			name:    "a sale line's refunded count",
			corrupt: "UPDATE sale_lines SET refunded = 2, version = version + 1 WHERE sale_id = 1",
			want:    []Mismatch{ofItemA(differing(onLine(ComparisonRefunded, kindSale, 1, 20), 2, 1))},
		},
		{
			name:    "a purchase line's returned count",
			corrupt: "UPDATE purchase_lines SET returned = 3, version = version + 1 WHERE purchase_id = 1",
			want:    []Mismatch{ofItemA(differing(onLine(ComparisonReturned, kindPurchase, 1, 10), 3, 2))},
		},
		{
			// A kept version above the line's own is read as its latest, and
			// only the recorded ledger reads it.
			name: "the recorded ledger's sum",
			corrupt: `INSERT INTO waste_lines_history (id, waste_id, line_no, item_id, quantity, line_cost, version,
				created_at, updated_at) VALUES (1, 1, 1, 1, 3, 1000, 99, 40, 40)`,
			want: []Mismatch{ofItemA(Mismatch{Comparison: ComparisonRecordedSum, Stored: 3, Expected: 1})},
		},
		{
			name: "line mismatches come in document date order",
			corrupt: `UPDATE sale_lines SET line_cost = line_cost + 1, version = version + 1;
				UPDATE purchase_lines SET returned = 3, version = version + 1;
				UPDATE waste_lines SET line_cost = 999, version = version + 1`,
			want: []Mismatch{
				ofItemA(differing(onLine(ComparisonReturned, kindPurchase, 1, 10), 3, 2)),
				ofItemA(differing(onLine(ComparisonLineCost, kindSale, 1, 20), 4001, 4000)),
				ofItemA(differing(onLine(ComparisonLineCost, kindWaste, 1, 40), 999, 1000)),
				ofItemA(differing(onLine(ComparisonLineCost, kindSale, 2, 70), 2701, 2700)),
			},
		},
		{
			name:    "stock of an archived item with no line",
			corrupt: "UPDATE items SET archived_at = 5 WHERE id = 2; INSERT INTO item_stock VALUES (2, 5, 100)",
			want: []Mismatch{
				{ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Comparison: ComparisonQuantity, Stored: 5},
				{ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Comparison: ComparisonValue, Stored: 100},
				{ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Comparison: ComparisonCorrectedSum, Stored: 5},
				{ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Comparison: ComparisonRecordedSum, Stored: 5},
			},
		},
		{
			name:    "no stock row for an item with lines",
			corrupt: "DELETE FROM item_stock WHERE item_id = 1",
			want: []Mismatch{
				ofItemA(Mismatch{Comparison: ComparisonQuantity, Expected: 3}),
				ofItemA(Mismatch{Comparison: ComparisonValue, Expected: 2700}),
				ofItemA(Mismatch{Comparison: ComparisonCorrectedSum, Expected: 3}),
				ofItemA(Mismatch{Comparison: ComparisonRecordedSum, Expected: 3}),
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := checkedShop(t)
			if tt.corrupt != "" {
				exec(t, d, tt.corrupt)
			}

			got := mustCheck(t, d)

			want := Report{
				ItemsChecked: 3, Currency: currency.Currency{Code: "USD", Exponent: 2}, HasCurrency: true,
				Mismatches: tt.want,
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Check =\n%+v\nwant\n%+v", got, want)
			}
		})
	}
}

func TestCheckReportsARefusedRowAndGoesOn(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		corrupt string
		// want holds the mismatches without their reasons.
		want    []Mismatch
		wantErr error
	}{
		{
			// The waste takes 100 of 5. The sale before it is still compared,
			// the one after it and the stored value are not, and the counts,
			// the sums and item B are.
			name: "stock below zero",
			corrupt: `UPDATE waste_lines SET quantity = 100, version = version + 1;
				UPDATE sale_lines SET line_cost = line_cost + 1, version = version + 1;
				UPDATE purchase_lines SET returned = 3, version = version + 1;
				UPDATE item_stock SET value = 1;
				INSERT INTO item_stock VALUES (2, 1, 0)`,
			want: []Mismatch{
				ofItemA(Mismatch{Comparison: ComparisonCorrectedSum, Stored: 3, Expected: -96}),
				ofItemA(Mismatch{Comparison: ComparisonRecordedSum, Stored: 3, Expected: -96}),
				ofItemA(differing(onLine(ComparisonReturned, kindPurchase, 1, 10), 3, 2)),
				ofItemA(differing(onLine(ComparisonLineCost, kindSale, 1, 20), 4001, 4000)),
				ofItemA(onLine(ComparisonRefusedRow, kindWaste, 1, 40)),
				{ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Comparison: ComparisonQuantity, Stored: 1},
				{ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Comparison: ComparisonCorrectedSum, Stored: 1},
				{ItemID: 2, SKU: "B", Name: "Item B", Unit: "pcs", Comparison: ComparisonRecordedSum, Stored: 1},
			},
			wantErr: ErrNotEnoughStock,
		},
		{
			name: "a refund dated before its sale",
			corrupt: `UPDATE refunds SET created_at = 18, version = version + 1;
				UPDATE sale_lines SET line_cost = 1, version = version + 1 WHERE sale_id = 2`,
			want:    []Mismatch{ofItemA(onLine(ComparisonRefusedRow, kindRefund, 1, 18))},
			wantErr: costing.ErrRefundTarget,
		},
		{
			name: "stock below zero before a refund dated before its sale",
			corrupt: `UPDATE refunds SET created_at = 65, version = version + 1;
				UPDATE sales SET created_at = 67, version = version + 1 WHERE id = 1;
				UPDATE waste_lines SET quantity = 100, version = version + 1`,
			want: []Mismatch{
				ofItemA(Mismatch{Comparison: ComparisonCorrectedSum, Stored: 3, Expected: -96}),
				ofItemA(Mismatch{Comparison: ComparisonRecordedSum, Stored: 3, Expected: -96}),
				ofItemA(onLine(ComparisonRefusedRow, kindWaste, 1, 40)),
			},
			wantErr: ErrNotEnoughStock,
		},
		{
			name: "units found with no stock to value them at",
			corrupt: "UPDATE stocktakes SET created_at = 5, version = version + 1 WHERE id = 1; " +
				"UPDATE stocktake_lines SET unit_cost = NULL, version = version + 1 WHERE stocktake_id = 1",
			want:    []Mismatch{ofItemA(onLine(ComparisonRefusedRow, kindStocktake, 1, 5))},
			wantErr: costing.ErrNoAverage,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := checkedShop(t)
			exec(t, d, tt.corrupt)

			got := mustCheck(t, d).Mismatches

			for i, m := range got {
				isRefused := m.Comparison == ComparisonRefusedRow
				if isRefused != (m.Reason != nil) || (isRefused && !errors.Is(m.Reason, tt.wantErr)) {
					t.Errorf("%s reason = %v, want %v on the refused row alone", m.Comparison, m.Reason, tt.wantErr)
				}
				got[i].Reason = nil
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("mismatches =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

// everyDocument writes, through the stores, every kind of document, with an
// edit, a void and a restore among them.
func everyDocument(t *testing.T, d *db.DB) {
	t.Helper()
	p, s := NewPurchases(d), NewSales(d)
	bought := mustBuy(t, p, buy(1, 20, "10.00"), buy(2, 20, "5.00"))
	mustBuy(t, p, buy(1, 5, "13.00"))
	sold := mustSell(t, s, sell(1, 6, "15.00"), sell(2, 2, "9.00"))
	mustRefund(t, NewRefunds(d), sold.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2})
	mustReturn(t, NewPurchaseReturns(d), bought, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 3})
	wasted := NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 1)}}
	if _, _, err := NewWastes(d).Create(t.Context(), actor, "", wasted); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewStocktakes(d).Create(t.Context(), actor, "", NewStocktake{Note: "x", Lines: []NewStocktakeLine{
		tally(1, stockOf(t, d, 1).Quantity, stockOf(t, d, 1).Quantity+2, "11.00"),
		tally(2, stockOf(t, d, 2).Quantity, stockOf(t, d, 2).Quantity, ""),
	}})
	if err != nil {
		t.Fatal(err)
	}
	dearer := edit(mustLoad(t, d, bought).Version, buy(1, 20, "12.00"), buy(2, 20, "5.00"))
	if _, err := p.Edit(t.Context(), actor, bought, dearer); err != nil {
		t.Fatalf("Edit = %v", err)
	}
	other := mustSell(t, s, sell(2, 3, "9.00"))
	voided, err := s.Void(t.Context(), actor, other.ID, other.Version)
	if err != nil {
		t.Fatalf("Void = %v", err)
	}
	if _, err := s.Restore(t.Context(), actor, other.ID, voided.Version); err != nil {
		t.Fatalf("Restore = %v", err)
	}
	last := mustSell(t, s, sell(2, 1, "9.00"))
	if _, err := s.Void(t.Context(), actor, last.ID, last.Version); err != nil {
		t.Fatalf("Void = %v", err)
	}
}

func TestCheckFindsNothingInALedgerTheStoresWrote(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		write func(t *testing.T, d *db.DB)
	}{
		{"an empty ledger", func(*testing.T, *db.DB) {}},
		{"every kind of document with an edit, a void and a restore", everyDocument},
		{"a voided sale that keeps its refunded count", func(t *testing.T, d *db.DB) {
			s := NewSales(d)
			mustBuy(t, NewPurchases(d), buy(1, 5, "10.00"))
			sold := mustSell(t, s, sell(1, 3, "15.00"))
			mustRefund(t, NewRefunds(d), sold.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2})
			if _, err := s.Void(t.Context(), actor, sold.ID, mustLoadSale(t, d, sold.ID).Version); err != nil {
				t.Fatalf("Void = %v", err)
			}
			var refunded int64
			err := d.QueryRowContext(t.Context(), "SELECT refunded FROM sale_lines WHERE sale_id = ?", sold.ID).Scan(&refunded)
			if err != nil || refunded != 2 {
				t.Fatalf("refunded = %d, %v; want the voided line to keep 2", refunded, err)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _ := openShop(t)
			tt.write(t, d)
			got := mustCheck(t, d)
			if got.ItemsChecked != 3 || got.Mismatches == nil || len(got.Mismatches) != 0 {
				t.Errorf("Check = %+v, want 3 items and no mismatch", got)
			}
		})
	}
}

func TestCheckSaysWhenNoCurrencyIsSet(t *testing.T) {
	t.Parallel()
	got := mustCheck(t, openDB(t))
	want := Report{Mismatches: []Mismatch{}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Check = %+v, want %+v", got, want)
	}
}

func TestCheckWritesNothing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "invend.db")
	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	exec(t, d, "INSERT INTO currency (id, code, exponent, symbol) VALUES (1, 'USD', 2, '$')")
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('A', 'Item A', 0, 0)")
	boughtAt(t, d, 10, 1, 4, 1000)
	soldAt(t, d, 20, soldLine{itemID: 1, quantity: 1, cost: 7})
	// Any write through a read-only database is an error.
	reader, err := db.OpenCurrentReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	before := []int{count(t, d, "action_audit"), count(t, d, "system_audit"), count(t, d, "sale_lines_history")}

	got := mustCheck(t, reader)

	// The sale's cost, and the stock row that was never stored.
	if len(got.Mismatches) != 5 {
		t.Errorf("mismatches = %+v, want 5", got.Mismatches)
	}
	after := []int{count(t, d, "action_audit"), count(t, d, "system_audit"), count(t, d, "sale_lines_history")}
	if !reflect.DeepEqual(after, before) || count(t, d, "item_stock") != 0 {
		t.Errorf("rows went from %v to %v; Check must write nothing", before, after)
	}
	if cost := saleLine(t, d, 1, 1).cost; cost != 7 {
		t.Errorf("sale cost = %d, want the 7 stored", cost)
	}
}

func TestCheckFailsWhenItCannotFinish(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		prepare func(t *testing.T, d *db.DB) context.Context
		wantErr error
	}{
		{
			name: "a cancelled context",
			prepare: func(t *testing.T, _ *db.DB) context.Context {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				return ctx
			},
			wantErr: context.Canceled,
		},
		{
			name: "a table that cannot be read",
			prepare: func(t *testing.T, d *db.DB) context.Context {
				exec(t, d, "DROP VIEW ledger_recorded")
				return t.Context()
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := checkedShop(t)
			_, err := Check(tt.prepare(t, d), d)
			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Errorf("Check = %v, want an error", err)
			}
		})
	}
}
