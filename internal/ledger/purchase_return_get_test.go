package ledger

import (
	"errors"
	"slices"
	"testing"
)

func TestGetOfAnUnknownPurchaseReturnIsErrNoPurchaseReturn(t *testing.T) {
	t.Parallel()
	d, _ := openShop(t)
	if _, err := NewPurchaseReturns(d).Get(t.Context(), 42); !errors.Is(err, ErrNoPurchaseReturn) {
		t.Errorf("Get = %v, want ErrNoPurchaseReturn", err)
	}
}

func TestGetReturnsThePurchaseReturnItsTotalAndWhoMadeIt(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	r := NewPurchaseReturns(d)
	purchaseID := mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "2.50"), buy(3, 5, "1.25"))
	alice := addUser(t, d, 2, "alice")
	made, _, err := r.Create(t.Context(), alice, "", NewPurchaseReturn{PurchaseID: purchaseID, Note: "torn", Lines: []NewPurchaseReturnLine{
		{PurchaseLineNo: 2, Quantity: 3}, {PurchaseLineNo: 1, Quantity: 2}, {PurchaseLineNo: 3, Quantity: 1},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// Removing a line takes it out of the total.
	exec(t, d, "UPDATE purchase_return_lines SET removed_at = 9, cause = 'edit', version = 2 WHERE purchase_return_id = ? AND line_no = 3", made.ID)

	got, err := r.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != made.ID || got.PurchaseID != purchaseID || got.Note != "torn" || got.Version != 2 || !got.VoidedAt.IsZero() {
		t.Errorf("return = %+v, want return %d of purchase %d, noted torn, at version 2", got, made.ID, purchaseID)
	}
	if got.Total != 2750 {
		t.Errorf("total = %d, want 2750: 3 at 2.50 and 2 at 10.00", got.Total)
	}
	if got.MadeByID != 2 || got.MadeByName != "alice" {
		t.Errorf("made by %d %q, want 2 alice", got.MadeByID, got.MadeByName)
	}
	want := []PurchaseReturnLine{
		{LineNo: 1, PurchaseLineNo: 2, ItemID: 2, Quantity: 3, UnitCost: 250, LineTotal: 750, Version: 1},
		{LineNo: 2, PurchaseLineNo: 1, ItemID: 1, Quantity: 2, UnitCost: 1000, LineTotal: 2000, Version: 1},
		{LineNo: 3, PurchaseLineNo: 3, ItemID: 3, Quantity: 1, UnitCost: 125, LineTotal: 125, Version: 2, RemovedAt: got.Lines[2].RemovedAt},
	}
	if !slices.Equal(got.Lines, want) {
		t.Errorf("lines = %+v, want %+v", got.Lines, want)
	}
	if got.Lines[2].RemovedAt.IsZero() {
		t.Error("line 3 reads as live, want it removed")
	}
}
