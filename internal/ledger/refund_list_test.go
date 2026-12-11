package ledger

import (
	"reflect"
	"testing"
)

func refundIDs(rows []RefundRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// refundRowOf is the row a list shows for the refund, holding lines lines of
// units units worth total.
func refundRowOf(refund Refund, lines int, units, total int64) RefundRow {
	return RefundRow{
		ID: refund.ID, SaleID: refund.SaleID, Note: refund.Note, Lines: lines, Units: units, Total: total,
		MadeByID: 1, MadeByName: "root", CreatedAt: refund.CreatedAt, VoidedAt: refund.VoidedAt, Version: refund.Version,
	}
}

func TestListRefundsForSale(t *testing.T) {
	t.Parallel()
	_, s, r, sale := refundShop(t)
	// 2 of A and 1 of B, at 15.00 each, then voided; then 1 of A.
	first := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2}, NewRefundLine{SaleLineNo: 2, Quantity: 1})
	voided, err := r.Void(t.Context(), actor, first.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := r.Create(t.Context(), actor, "", NewRefund{SaleID: sale.ID, Note: "torn", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	other := mustSell(t, s, sell(1, 1, "15.00"))
	mustRefund(t, r, other.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})

	t.Run("voided ones too, oldest first, as held", func(t *testing.T) {
		got, err := r.ListForSale(t.Context(), sale.ID)
		want := []RefundRow{refundRowOf(voided, 2, 3, 4500), refundRowOf(second, 1, 1, 1500)}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("ListForSale = %+v, %v; want %+v", got, err, want)
		}
	})
	t.Run("a sale with no refund has none", func(t *testing.T) {
		got, err := r.ListForSale(t.Context(), sale.ID+100)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("ListForSale = %+v, %v; want none", got, err)
		}
	})
}

func TestListRefunds(t *testing.T) {
	t.Parallel()
	_, s, r, sale := refundShop(t)
	other := mustSell(t, s, sell(1, 1, "15.00"))
	r1 := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	r2 := mustRefund(t, r, other.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	r3 := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 2, Quantity: 2})
	if _, err := r.Void(t.Context(), actor, r1.ID, 1); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		filter RefundFilter
		want   []int64
	}{
		{name: "voided ones hidden", filter: RefundFilter{}, want: []int64{r3.ID, r2.ID}},
		{name: "voided ones shown", filter: RefundFilter{IncludeVoided: true}, want: []int64{r3.ID, r2.ID, r1.ID}},
		{name: "of one sale", filter: RefundFilter{SaleID: sale.ID, IncludeVoided: true}, want: []int64{r3.ID, r1.ID}},
		{name: "of one sale, voided ones hidden", filter: RefundFilter{SaleID: other.ID}, want: []int64{r2.ID}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := r.List(t.Context(), tt.filter, Cursor{}, 10)
			if err != nil || !reflect.DeepEqual(refundIDs(got), tt.want) {
				t.Errorf("List = %v, %v; want %v", refundIDs(got), err, tt.want)
			}
		})
	}

	t.Run("two pages by cursor", func(t *testing.T) {
		f := RefundFilter{IncludeVoided: true}
		first, err := r.List(t.Context(), f, Cursor{}, 2)
		if err != nil || !reflect.DeepEqual(refundIDs(first), []int64{r3.ID, r2.ID}) {
			t.Fatalf("first page = %v, %v; want %v", refundIDs(first), err, []int64{r3.ID, r2.ID})
		}
		last := first[len(first)-1]
		second, err := r.List(t.Context(), f, Cursor{CreatedAt: last.CreatedAt, ID: last.ID}, 2)
		if err != nil || !reflect.DeepEqual(refundIDs(second), []int64{r1.ID}) {
			t.Fatalf("second page = %v, %v; want %v", refundIDs(second), err, []int64{r1.ID})
		}
		if second[0].Lines != 1 || second[0].Units != 1 || second[0].Total != 1500 || second[0].VoidedAt.IsZero() {
			t.Errorf("voided row = %+v, want 1 line of 1 unit worth 1500 as held", second[0])
		}
	})
	t.Run("a limit of 0", func(t *testing.T) {
		if _, err := r.List(t.Context(), RefundFilter{}, Cursor{}, 0); err == nil {
			t.Error("List accepted a limit of 0")
		}
	})
}

func TestLinesOfSaleAreEveryRefundsLinesRemovedOnesToo(t *testing.T) {
	t.Parallel()
	_, s, r, sale := refundShop(t)
	// The first refund loses its second line to an edit; the second is voided.
	first := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2}, NewRefundLine{SaleLineNo: 2, Quantity: 1})
	first, err := r.Edit(t.Context(), actor, first.ID, first.Version, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	second := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if second, err = r.Void(t.Context(), actor, second.ID, second.Version); err != nil {
		t.Fatal(err)
	}
	other := mustSell(t, s, sell(1, 1, "15.00"))
	mustRefund(t, r, other.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1})

	t.Run("each refund's lines as Get reads them", func(t *testing.T) {
		got, err := r.LinesOfSale(t.Context(), sale.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := map[int64][]RefundLine{first.ID: first.Lines, second.ID: second.Lines}
		if len(first.Lines) != 2 || first.Lines[1].RemovedAt.IsZero() {
			t.Fatalf("first refund's lines = %+v, want the second removed", first.Lines)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("LinesOfSale = %+v; want %+v", got, want)
		}
	})
	t.Run("a sale with no refund has none", func(t *testing.T) {
		got, err := r.LinesOfSale(t.Context(), sale.ID+100)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("LinesOfSale = %+v, %v; want none", got, err)
		}
	})
}
