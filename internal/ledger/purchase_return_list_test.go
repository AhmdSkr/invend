package ledger

import (
	"reflect"
	"testing"
)

func purchaseReturnIDs(rows []PurchaseReturnRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// purchaseReturnRowOf is the row a list shows for the return, holding lines
// lines of units units worth total.
func purchaseReturnRowOf(ret PurchaseReturn, lines int, units, total int64) PurchaseReturnRow {
	return PurchaseReturnRow{
		ID: ret.ID, PurchaseID: ret.PurchaseID, Note: ret.Note, Lines: lines, Units: units, Total: total,
		MadeByID: 1, MadeByName: "root", CreatedAt: ret.CreatedAt, VoidedAt: ret.VoidedAt, Version: ret.Version,
	}
}

func TestListPurchaseReturnsForPurchase(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	r := NewPurchaseReturns(d)
	purchaseID := mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "10.00"))
	// 2 of A and 1 of B, at 10.00 each, then voided; then 1 of A.
	first := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	voided, err := r.Void(t.Context(), actor, first.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{
		PurchaseID: purchaseID, Note: "torn", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	other := mustBuy(t, p, buy(1, 1, "10.00"))
	mustReturn(t, r, other, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})

	t.Run("voided ones too, oldest first, as held", func(t *testing.T) {
		got, err := r.ListForPurchase(t.Context(), purchaseID)
		want := []PurchaseReturnRow{purchaseReturnRowOf(voided, 2, 3, 3000), purchaseReturnRowOf(second, 1, 1, 1000)}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ListForPurchase = %+v, %v; want %+v", got, err, want)
		}
	})
	t.Run("a purchase with no return has none", func(t *testing.T) {
		got, err := r.ListForPurchase(t.Context(), other+100)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("ListForPurchase = %+v, %v; want none", got, err)
		}
	})
}

func TestListPurchaseReturns(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	r := NewPurchaseReturns(d)
	purchaseID := mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "10.00"))
	other := mustBuy(t, p, buy(1, 1, "10.00"))
	r1 := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	r2 := mustReturn(t, r, other, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	r3 := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 2})
	if _, err := r.Void(t.Context(), actor, r1.ID, 1); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		filter PurchaseReturnFilter
		want   []int64
	}{
		{name: "voided ones hidden", filter: PurchaseReturnFilter{}, want: []int64{r3.ID, r2.ID}},
		{name: "voided ones shown", filter: PurchaseReturnFilter{IncludeVoided: true}, want: []int64{r3.ID, r2.ID, r1.ID}},
		{name: "of one purchase", filter: PurchaseReturnFilter{PurchaseID: purchaseID, IncludeVoided: true}, want: []int64{r3.ID, r1.ID}},
		{name: "of one purchase, voided ones hidden", filter: PurchaseReturnFilter{PurchaseID: other}, want: []int64{r2.ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.List(t.Context(), tt.filter, Cursor{}, 10)
			if err != nil || !reflect.DeepEqual(purchaseReturnIDs(got), tt.want) {
				t.Errorf("List = %v, %v; want %v", purchaseReturnIDs(got), err, tt.want)
			}
		})
	}

	t.Run("two pages by cursor", func(t *testing.T) {
		f := PurchaseReturnFilter{IncludeVoided: true}
		first, err := r.List(t.Context(), f, Cursor{}, 2)
		if err != nil || !reflect.DeepEqual(purchaseReturnIDs(first), []int64{r3.ID, r2.ID}) {
			t.Fatalf("first page = %v, %v; want %v", purchaseReturnIDs(first), err, []int64{r3.ID, r2.ID})
		}
		last := first[len(first)-1]
		second, err := r.List(t.Context(), f, Cursor{CreatedAt: last.CreatedAt, ID: last.ID}, 2)
		if err != nil || !reflect.DeepEqual(purchaseReturnIDs(second), []int64{r1.ID}) {
			t.Fatalf("second page = %v, %v; want %v", purchaseReturnIDs(second), err, []int64{r1.ID})
		}
		// 1 unit of A at 10.00 is 1000.
		if second[0].Lines != 1 || second[0].Units != 1 || second[0].Total != 1000 || second[0].VoidedAt.IsZero() {
			t.Errorf("voided row = %+v, want 1 line of 1 unit worth 1000 as held", second[0])
		}
	})
	t.Run("a limit of 0", func(t *testing.T) {
		if _, err := r.List(t.Context(), PurchaseReturnFilter{}, Cursor{}, 0); err == nil {
			t.Error("List accepted a limit of 0")
		}
	})
}

func TestLinesOfPurchaseAreEveryReturnsLinesRemovedOnesToo(t *testing.T) {
	t.Parallel()
	d, r, purchaseID := returnShop(t)
	// The first return loses its second line to an edit; the second is voided.
	first := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 1})
	first, err := r.Edit(t.Context(), actor, first.ID, first.Version, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	second := mustReturn(t, r, purchaseID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})
	if second, err = r.Void(t.Context(), actor, second.ID, second.Version); err != nil {
		t.Fatal(err)
	}
	otherID := mustBuy(t, NewPurchases(d), buy(1, 2, "10.00"))
	mustReturn(t, r, otherID, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 1})

	t.Run("each return's lines as Get reads them", func(t *testing.T) {
		got, err := r.LinesOfPurchase(t.Context(), purchaseID)
		if err != nil {
			t.Fatal(err)
		}
		want := map[int64][]PurchaseReturnLine{first.ID: first.Lines, second.ID: second.Lines}
		if len(first.Lines) != 2 || first.Lines[1].RemovedAt.IsZero() {
			t.Fatalf("first return's lines = %+v, want the second removed", first.Lines)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("LinesOfPurchase = %+v; want %+v", got, want)
		}
	})
	t.Run("a purchase with no return has none", func(t *testing.T) {
		got, err := r.LinesOfPurchase(t.Context(), purchaseID+100)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("LinesOfPurchase = %+v, %v; want none", got, err)
		}
	})
}
