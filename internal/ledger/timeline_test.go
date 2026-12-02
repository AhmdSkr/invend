package ledger

import (
	"errors"
	"slices"
	"testing"
)

func TestCompareTimelineOrdersLikeTheTimelineQuery(t *testing.T) {
	d, _, _ := openStore(t)
	// Rows of one moment, stored so that neither the IDs nor the order of
	// storing agree with the order the query gives: sales first, then
	// purchases, and a purchase of a lower ID after one of a higher.
	boughtAt(t, d, 90, 2, 1, 100)
	s1 := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 1, cost: 100})
	s2 := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 2, cost: 200})
	soldAt(t, d, 40, soldLine{itemID: 1, quantity: 1, cost: 100})
	p1 := boughtAt(t, d, 50, 1, 9, 1000)
	p2 := boughtAt(t, d, 50, 1, 8, 1100)
	soldAt(t, d, 60, soldLine{itemID: 1, quantity: 1, cost: 100})
	boughtAt(t, d, 70, 1, 1, 1200)

	want, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 7 {
		t.Fatalf("timeline has %d rows, want 7", len(want))
	}
	// At 50: the purchases by ID, then the sales by ID.
	at50 := []int64{want[1].DocumentID, want[2].DocumentID, want[3].DocumentID, want[4].DocumentID}
	if !slices.Equal(at50, []int64{p1, p2, s1, s2}) {
		t.Fatalf("documents at 50 = %v, want %v", at50, []int64{p1, p2, s1, s2})
	}

	shuffles := map[string][]timelineRow{
		"reversed": reversed(want),
		"rotated":  append(slices.Clone(want[3:]), want[:3]...),
	}
	for name, rows := range shuffles {
		t.Run(name, func(t *testing.T) {
			slices.SortFunc(rows, compareTimeline)
			if !slices.Equal(rows, want) {
				t.Errorf("sorted = %+v, want %+v", rows, want)
			}
		})
	}
}

func TestCompareTimelineRanksTheKinds(t *testing.T) {
	kinds := []string{"purchase", "stocktake", "sale", "refund", "return", "other"}
	for i, a := range kinds {
		for j, b := range kinds {
			got := compareTimeline(timelineRow{Kind: a, At: 1}, timelineRow{Kind: b, At: 1})
			if (got < 0) != (i < j) || (got == 0) != (i == j) {
				t.Errorf("compare(%s, %s) = %d", a, b, got)
			}
		}
	}
	if compareTimeline(timelineRow{Kind: kindSale, At: 2}, timelineRow{Kind: kindPurchase, At: 3}) >= 0 {
		t.Errorf("a sale at 2 sorts after a purchase at 3; want it before")
	}
	if compareTimeline(timelineRow{DocumentID: 1, LineNo: 2}, timelineRow{DocumentID: 2, LineNo: 1}) >= 0 {
		t.Errorf("line 2 of document 1 sorts after line 1 of document 2; want it before")
	}
}

func TestPatchTimeline(t *testing.T) {
	p1 := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 1000}
	p2 := timelineRow{Kind: kindPurchase, DocumentID: 2, LineNo: 1, At: 20, Quantity: 4, UnitCost: 1100}
	s1 := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2, LineCost: 2114}
	s2 := timelineRow{Kind: kindSale, DocumentID: 6, LineNo: 1, At: 30, Quantity: 3, LineCost: 3172}
	s3 := timelineRow{Kind: kindSale, DocumentID: 7, LineNo: 1, At: 40, Quantity: 2, LineCost: 2114}
	rows := []timelineRow{p1, p2, s1, s2, s3}
	added := func(documentID int64, lineNo int, at, quantity int64) timelineRow {
		return timelineRow{Kind: kindSale, DocumentID: documentID, LineNo: lineNo, At: at, Quantity: quantity}
	}
	change := func(r timelineRow, quantity int64) timelineRow {
		r.Quantity = quantity
		return r
	}

	tests := []struct {
		name    string
		changes []saleChange
		want    []timelineRow
	}{
		{name: "no change", want: rows},
		{
			name:    "a quantity set",
			changes: []saleChange{{Op: setQuantity, DocumentID: 5, LineNo: 1, Quantity: 1}},
			want:    []timelineRow{p1, p2, change(s1, 1), s2, s3},
		},
		{
			name:    "a line removed",
			changes: []saleChange{{Op: removeLine, DocumentID: 6, LineNo: 1}},
			want:    []timelineRow{p1, p2, s1, s3},
		},
		{
			name:    "a line added after the same sale's line at the same time",
			changes: []saleChange{{Op: addLine, DocumentID: 5, LineNo: 2, At: 30, Quantity: 4}},
			want:    []timelineRow{p1, p2, s1, added(5, 2, 30, 4), s2, s3},
		},
		{
			name:    "a line added between two sales of one time",
			changes: []saleChange{{Op: addLine, DocumentID: 5, LineNo: 3, At: 30, Quantity: 1}},
			want:    []timelineRow{p1, p2, s1, added(5, 3, 30, 1), s2, s3},
		},
		{
			name:    "a line added at the time of a purchase lands after it",
			changes: []saleChange{{Op: addLine, DocumentID: 4, LineNo: 1, At: 20, Quantity: 1}},
			want:    []timelineRow{p1, p2, added(4, 1, 20, 1), s1, s2, s3},
		},
		{
			name:    "a line added at the time of a sale with a lower ID lands before it",
			changes: []saleChange{{Op: addLine, DocumentID: 4, LineNo: 1, At: 30, Quantity: 1}},
			want:    []timelineRow{p1, p2, added(4, 1, 30, 1), s1, s2, s3},
		},
		{
			name:    "a line added after every row",
			changes: []saleChange{{Op: addLine, DocumentID: 8, LineNo: 1, At: 50, Quantity: 1}},
			want:    []timelineRow{p1, p2, s1, s2, s3, added(8, 1, 50, 1)},
		},
		{
			name:    "a line added before every row",
			changes: []saleChange{{Op: addLine, DocumentID: 8, LineNo: 1, At: 5, Quantity: 1}},
			want:    []timelineRow{added(8, 1, 5, 1), p1, p2, s1, s2, s3},
		},
		{
			name: "several changes in order",
			changes: []saleChange{
				{Op: addLine, DocumentID: 8, LineNo: 1, At: 5, Quantity: 1},
				{Op: setQuantity, DocumentID: 8, LineNo: 1, Quantity: 2},
				{Op: removeLine, DocumentID: 7, LineNo: 1},
			},
			want: []timelineRow{added(8, 1, 5, 2), p1, p2, s1, s2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := slices.Clone(rows)
			got, err := patchTimeline(input, tt.changes...)
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
			if !slices.Equal(input, rows) {
				t.Errorf("rows = %+v after the patch; want them unchanged", input)
			}
			if len(got) > 0 && len(input) > 0 && &got[0] == &input[0] {
				t.Errorf("patchTimeline shares its rows with the input")
			}
		})
	}
}

func TestPatchTimelineRefusesAnUnknownOrDuplicateLine(t *testing.T) {
	rows := []timelineRow{
		{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 1000},
		{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2},
	}
	tests := []struct {
		name   string
		change saleChange
	}{
		{name: "set on an unknown line", change: saleChange{Op: setQuantity, DocumentID: 5, LineNo: 2, Quantity: 1}},
		{name: "remove of an unknown line", change: saleChange{Op: removeLine, DocumentID: 6, LineNo: 1}},
		{name: "set on a purchase line", change: saleChange{Op: setQuantity, DocumentID: 1, LineNo: 1, Quantity: 1}},
		{name: "add of a line already there", change: saleChange{Op: addLine, DocumentID: 5, LineNo: 1, At: 30, Quantity: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := patchTimeline(rows, tt.change)
			if !errors.Is(err, errNoTimelineRow) {
				t.Errorf("patchTimeline error = %v; want errNoTimelineRow", err)
			}
			if got != nil {
				t.Errorf("patchTimeline = %+v; want no rows", got)
			}
		})
	}
}

// reversed is a copy of rows in the opposite order.
func reversed(rows []timelineRow) []timelineRow {
	out := slices.Clone(rows)
	slices.Reverse(out)
	return out
}
