package ledger

import (
	"errors"
	"slices"
	"testing"
)

func TestGetOfAnUnknownRefundIsErrNoRefund(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	if _, err := NewRefunds(d).Get(t.Context(), 42); !errors.Is(err, ErrNoRefund) {
		t.Errorf("Get = %v, want ErrNoRefund", err)
	}
}

func TestGetReturnsTheRefundItsTotalAndWhoMadeIt(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	r := NewRefunds(d)
	mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "1.00"), buy(3, 5, "1.00"))
	sale := mustSell(t, s, sell(1, 3, "15.00"), sell(2, 4, "2.50"), sell(3, 2, "1.25"))
	alice := addUser(t, d, 2, "alice")
	made, _, err := r.Create(t.Context(), alice, "", NewRefund{SaleID: sale.ID, Note: "torn", Lines: []NewRefundLine{
		{SaleLineNo: 2, Quantity: 3}, {SaleLineNo: 1, Quantity: 2}, {SaleLineNo: 3, Quantity: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// Removing a line takes it out of the total.
	exec(t, d, "UPDATE refund_lines SET removed_at = 9, cause = 'edit', version = 2 WHERE refund_id = ? AND line_no = 3", made.ID)

	got, err := r.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != made.ID || got.SaleID != sale.ID || got.Note != "torn" || got.Version != 2 || !got.VoidedAt.IsZero() {
		t.Errorf("refund = %+v, want refund %d of sale %d, noted torn, at version 2", got, made.ID, sale.ID)
	}
	if got.Total != 3750 {
		t.Errorf("total = %d, want 3750: 3 at 2.50 and 2 at 15.00", got.Total)
	}
	if got.MadeByID != 2 || got.MadeByName != "alice" {
		t.Errorf("made by %d %q, want 2 alice", got.MadeByID, got.MadeByName)
	}
	want := []RefundLine{
		{LineNo: 1, SaleLineNo: 2, ItemID: 2, Quantity: 3, UnitPrice: 250, LineTotal: 750, Version: 1},
		{LineNo: 2, SaleLineNo: 1, ItemID: 1, Quantity: 2, UnitPrice: 1500, LineTotal: 3000, Version: 1},
		{LineNo: 3, SaleLineNo: 3, ItemID: 3, Quantity: 1, UnitPrice: 125, LineTotal: 125, Version: 2, RemovedAt: got.Lines[2].RemovedAt},
	}
	if !slices.Equal(got.Lines, want) {
		t.Errorf("lines = %+v, want %+v", got.Lines, want)
	}
	if got.Lines[2].RemovedAt.IsZero() {
		t.Error("line 3 reads as live, want it removed")
	}
}
