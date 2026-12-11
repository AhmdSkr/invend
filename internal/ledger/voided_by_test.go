package ledger

import "testing"

func TestSaleAndItsRefundsNameWhoVoidedThem(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	r := NewRefunds(d)
	a, b, c := addUser(t, d, 2, "alice"), addUser(t, d, 3, "bob"), addUser(t, d, 4, "carol")

	if got := mustLoadSale(t, d, rs.second); got.VoidedByID != 0 || got.VoidedByName != "" {
		t.Errorf("live sale voided by %d %q, want no one", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadRefund(t, d, rs.live.ID); got.VoidedByID != 0 || got.VoidedByName != "" {
		t.Errorf("live refund voided by %d %q, want no one", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadRefund(t, d, rs.own.ID); got.VoidedByID != actor.UserID || got.VoidedByName != "root" {
		t.Errorf("refund voided on its own voided by %d %q, want 1 root", got.VoidedByID, got.VoidedByName)
	}

	// Alice voids the sale: the refund voided with it is hers too, though
	// root made it.
	if _, err := s.Void(t.Context(), a, rs.second, 4); err != nil {
		t.Fatal(err)
	}
	if got := mustLoadSale(t, d, rs.second); got.VoidedByID != 2 || got.VoidedByName != "alice" {
		t.Errorf("sale voided by %d %q, want 2 alice", got.VoidedByID, got.VoidedByName)
	}
	got := mustLoadRefund(t, d, rs.live.ID)
	if got.VoidedByID != 2 || got.VoidedByName != "alice" || got.MadeByID != actor.UserID {
		t.Errorf("refund voided with the sale voided by %d %q, made by %d, want 2 alice, made by 1", got.VoidedByID, got.VoidedByName, got.MadeByID)
	}
	if got := mustLoadRefund(t, d, rs.own.ID); got.VoidedByID != actor.UserID {
		t.Errorf("refund voided on its own voided by %d, want 1: not the sale's void", got.VoidedByID)
	}

	// Bob restores the sale and voids its refund on its own; Carol voids the
	// sale again.
	if _, err := s.Restore(t.Context(), b, rs.second, 5); err != nil {
		t.Fatal(err)
	}
	if got := mustLoadSale(t, d, rs.second); got.VoidedByID != 0 || got.VoidedByName != "" {
		t.Errorf("restored sale voided by %d %q, want no one", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadRefund(t, d, rs.live.ID); got.VoidedByID != 0 {
		t.Errorf("restored refund voided by %d, want no one", got.VoidedByID)
	}
	if _, err := r.Void(t.Context(), b, rs.live.ID, mustLoadRefund(t, d, rs.live.ID).Version); err != nil {
		t.Fatal(err)
	}
	if got := mustLoadRefund(t, d, rs.live.ID); got.VoidedByID != 3 || got.VoidedByName != "bob" {
		t.Errorf("refund voided on its own voided by %d %q, want 3 bob", got.VoidedByID, got.VoidedByName)
	}
	if _, err := s.Void(t.Context(), c, rs.second, mustLoadSale(t, d, rs.second).Version); err != nil {
		t.Fatal(err)
	}
	if got := mustLoadSale(t, d, rs.second); got.VoidedByID != 4 || got.VoidedByName != "carol" {
		t.Errorf("sale voided again voided by %d %q, want 4 carol", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadRefund(t, d, rs.live.ID); got.VoidedByID != 3 {
		t.Errorf("refund voided on its own voided by %d, want 3: not the sale's second void", got.VoidedByID)
	}
}

func TestPurchaseAndItsReturnsNameWhoVoidedThem(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	r := NewPurchaseReturns(d)
	a, b, c := addUser(t, d, 2, "alice"), addUser(t, d, 3, "bob"), addUser(t, d, 4, "carol")

	if got := mustLoad(t, d, rp.p1); got.VoidedByID != 0 || got.VoidedByName != "" {
		t.Errorf("live purchase voided by %d %q, want no one", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.live.ID); got.VoidedByID != 0 || got.VoidedByName != "" {
		t.Errorf("live return voided by %d %q, want no one", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.own.ID); got.VoidedByID != actor.UserID || got.VoidedByName != "root" {
		t.Errorf("return voided on its own voided by %d %q, want 1 root", got.VoidedByID, got.VoidedByName)
	}

	if _, err := p.Void(t.Context(), a, rp.p1, 4); err != nil {
		t.Fatal(err)
	}
	if got := mustLoad(t, d, rp.p1); got.VoidedByID != 2 || got.VoidedByName != "alice" {
		t.Errorf("purchase voided by %d %q, want 2 alice", got.VoidedByID, got.VoidedByName)
	}
	got := mustLoadPurchaseReturn(t, d, rp.live.ID)
	if got.VoidedByID != 2 || got.VoidedByName != "alice" || got.MadeByID != actor.UserID {
		t.Errorf("return voided with the purchase voided by %d %q, made by %d, want 2 alice, made by 1", got.VoidedByID, got.VoidedByName, got.MadeByID)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.own.ID); got.VoidedByID != actor.UserID {
		t.Errorf("return voided on its own voided by %d, want 1: not the purchase's void", got.VoidedByID)
	}

	if _, err := p.Restore(t.Context(), b, rp.p1, 5); err != nil {
		t.Fatal(err)
	}
	if got := mustLoad(t, d, rp.p1); got.VoidedByID != 0 || got.VoidedByName != "" {
		t.Errorf("restored purchase voided by %d %q, want no one", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.live.ID); got.VoidedByID != 0 {
		t.Errorf("restored return voided by %d, want no one", got.VoidedByID)
	}
	if _, err := r.Void(t.Context(), b, rp.live.ID, mustLoadPurchaseReturn(t, d, rp.live.ID).Version); err != nil {
		t.Fatal(err)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.live.ID); got.VoidedByID != 3 || got.VoidedByName != "bob" {
		t.Errorf("return voided on its own voided by %d %q, want 3 bob", got.VoidedByID, got.VoidedByName)
	}
	if _, err := p.Void(t.Context(), c, rp.p1, mustLoad(t, d, rp.p1).Version); err != nil {
		t.Fatal(err)
	}
	if got := mustLoad(t, d, rp.p1); got.VoidedByID != 4 || got.VoidedByName != "carol" {
		t.Errorf("purchase voided again voided by %d %q, want 4 carol", got.VoidedByID, got.VoidedByName)
	}
	if got := mustLoadPurchaseReturn(t, d, rp.live.ID); got.VoidedByID != 3 {
		t.Errorf("return voided on its own voided by %d, want 3: not the purchase's second void", got.VoidedByID)
	}
}
