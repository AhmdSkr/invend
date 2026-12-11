package ledger

import (
	"errors"
	"slices"
	"testing"
)

func TestCompareTimelineOrdersLikeTheTimelineQuery(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestPatchTimelineKeepsRefundRows(t *testing.T) {
	t.Parallel()
	p := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 1000}
	s := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2, LineCost: 2000}
	r := timelineRow{Kind: kindRefund, DocumentID: 9, LineNo: 1, At: 30, Quantity: 1, TargetDocumentID: 5, TargetLineNo: 1}
	rows := []timelineRow{p, s, r}

	tests := []struct {
		name   string
		change saleChange
		want   []timelineRow
	}{
		{
			name:   "a quantity set on the sale the refund names",
			change: saleChange{Op: setQuantity, DocumentID: 5, LineNo: 1, Quantity: 3},
			want:   []timelineRow{p, {Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 3, LineCost: 2000}, r},
		},
		{
			name:   "a line added at the refund's time lands before it",
			change: saleChange{Op: addLine, DocumentID: 6, LineNo: 1, At: 30, Quantity: 1},
			want:   []timelineRow{p, s, {Kind: kindSale, DocumentID: 6, LineNo: 1, At: 30, Quantity: 1}, r},
		},
		{
			name:   "a change naming the refund's own line refused",
			change: saleChange{Op: setQuantity, DocumentID: 9, LineNo: 1, Quantity: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := patchTimeline(rows, tt.change)
			if tt.want == nil {
				if !errors.Is(err, errNoTimelineRow) {
					t.Errorf("patchTimeline error = %v; want errNoTimelineRow", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
		})
	}
}

func TestPatchTimelineAddsARefund(t *testing.T) {
	t.Parallel()
	p := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 1000}
	s1 := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2, LineCost: 2000}
	stored := timelineRow{Kind: kindRefund, DocumentID: 9, LineNo: 1, At: 40, Quantity: 1, TargetDocumentID: 5, TargetLineNo: 1}
	s2 := timelineRow{Kind: kindSale, DocumentID: 6, LineNo: 1, At: 50, Quantity: 1, LineCost: 1000}
	rows := []timelineRow{p, s1, stored, s2}
	pending := func(at, quantity int64) timelineRow {
		return timelineRow{Kind: kindRefund, DocumentID: pendingRefundID, At: at, Quantity: quantity, TargetDocumentID: 5, TargetLineNo: 1}
	}

	tests := []struct {
		name   string
		change saleChange
		want   []timelineRow
	}{
		{
			name:   "a refund added between two rows",
			change: saleChange{Op: addRefund, DocumentID: 5, LineNo: 1, At: 35, Quantity: 1},
			want:   []timelineRow{p, s1, pending(35, 1), stored, s2},
		},
		{
			name:   "a refund added at a stored refund's time lands after it",
			change: saleChange{Op: addRefund, DocumentID: 5, LineNo: 1, At: 40, Quantity: 1},
			want:   []timelineRow{p, s1, stored, pending(40, 1), s2},
		},
		{
			name:   "a refund added at a sale's time lands after it",
			change: saleChange{Op: addRefund, DocumentID: 5, LineNo: 1, At: 50, Quantity: 1},
			want:   []timelineRow{p, s1, stored, s2, pending(50, 1)},
		},
		{
			name:   "a refund of an unknown line refused",
			change: saleChange{Op: addRefund, DocumentID: 5, LineNo: 2, At: 60, Quantity: 1},
		},
		{
			name:   "a refund of a purchase line refused",
			change: saleChange{Op: addRefund, DocumentID: 1, LineNo: 1, At: 60, Quantity: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := slices.Clone(rows)
			got, err := patchTimeline(input, tt.change)
			if tt.want == nil {
				if !errors.Is(err, errNoTimelineRow) {
					t.Errorf("patchTimeline error = %v; want errNoTimelineRow", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
			if !slices.Equal(input, rows) {
				t.Errorf("rows = %+v after the patch; want them unchanged", input)
			}
		})
	}
}

func TestPatchTimelinePutsBackAStoredRefund(t *testing.T) {
	t.Parallel()
	p := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 1000}
	s1 := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2, LineCost: 2000}
	stored := timelineRow{Kind: kindRefund, DocumentID: 9, LineNo: 2, At: 40, Quantity: 1, TargetDocumentID: 5, TargetLineNo: 1}
	s2 := timelineRow{Kind: kindSale, DocumentID: 6, LineNo: 1, At: 50, Quantity: 1, LineCost: 1000}
	rows := []timelineRow{p, s1, s2}

	tests := []struct {
		name    string
		changes []saleChange
		want    []timelineRow
	}{
		{
			name:    "a stored refund line put back under its own number at its date",
			changes: []saleChange{{Op: addRefund, DocumentID: 5, LineNo: 1, At: 40, Quantity: 1, RefundID: 9, RefundLineNo: 2}},
			want:    []timelineRow{p, s1, stored, s2},
		},
		{
			name: "a stored refund line the rows hold refused",
			changes: []saleChange{
				{Op: addRefund, DocumentID: 5, LineNo: 1, At: 40, Quantity: 1, RefundID: 9, RefundLineNo: 2},
				{Op: addRefund, DocumentID: 5, LineNo: 1, At: 40, Quantity: 1, RefundID: 9, RefundLineNo: 2},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := slices.Clone(rows)
			got, err := patchTimeline(input, tt.changes...)
			if tt.want == nil {
				if !errors.Is(err, errNoTimelineRow) {
					t.Errorf("patchTimeline error = %v; want errNoTimelineRow", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
			if !slices.Equal(input, rows) {
				t.Errorf("rows = %+v after the patch; want them unchanged", input)
			}
		})
	}
}

func TestPatchTimelineChangesARefund(t *testing.T) {
	t.Parallel()
	p := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 1000}
	s1 := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2, LineCost: 2000}
	r1 := timelineRow{Kind: kindRefund, DocumentID: 9, LineNo: 1, At: 40, Quantity: 2, TargetDocumentID: 5, TargetLineNo: 1}
	r2 := timelineRow{Kind: kindRefund, DocumentID: 9, LineNo: 2, At: 40, Quantity: 1, TargetDocumentID: 5, TargetLineNo: 1}
	s2 := timelineRow{Kind: kindSale, DocumentID: 6, LineNo: 1, At: 50, Quantity: 1, LineCost: 1000}
	rows := []timelineRow{p, s1, r1, r2, s2}
	change := func(r timelineRow, quantity int64) timelineRow {
		r.Quantity = quantity
		return r
	}

	tests := []struct {
		name    string
		changes []saleChange
		want    []timelineRow
	}{
		{
			name:    "a refund's quantity set",
			changes: []saleChange{{Op: setRefundQuantity, DocumentID: 9, LineNo: 1, Quantity: 1}},
			want:    []timelineRow{p, s1, change(r1, 1), r2, s2},
		},
		{
			name:    "a refund's line removed",
			changes: []saleChange{{Op: removeRefund, DocumentID: 9, LineNo: 2}},
			want:    []timelineRow{p, s1, r1, s2},
		},
		{
			name: "a refund's line removed and one added at its time",
			changes: []saleChange{
				{Op: removeRefund, DocumentID: 9, LineNo: 1},
				{Op: addRefund, DocumentID: 5, LineNo: 1, At: 40, Quantity: 1},
			},
			want: []timelineRow{p, s1, r2, {Kind: kindRefund, DocumentID: pendingRefundID, At: 40, Quantity: 1, TargetDocumentID: 5, TargetLineNo: 1}, s2},
		},
		{
			name:    "an unknown refund line refused",
			changes: []saleChange{{Op: setRefundQuantity, DocumentID: 9, LineNo: 3, Quantity: 1}},
		},
		{
			name:    "a sale line named as a refund's refused",
			changes: []saleChange{{Op: removeRefund, DocumentID: 5, LineNo: 1}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := slices.Clone(rows)
			got, err := patchTimeline(input, tt.changes...)
			if tt.want == nil {
				if !errors.Is(err, errNoTimelineRow) {
					t.Errorf("patchTimeline error = %v; want errNoTimelineRow", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
			if !slices.Equal(input, rows) {
				t.Errorf("rows = %+v after the patch; want them unchanged", input)
			}
		})
	}
}

func TestPatchTimelineReturnsUnitsOfAPurchase(t *testing.T) {
	t.Parallel()
	p1 := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 5, UnitCost: 10}
	p2 := timelineRow{Kind: kindPurchase, DocumentID: 2, LineNo: 1, At: 20, Quantity: 5, UnitCost: 2}
	s := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 5, LineCost: 30}
	rows := []timelineRow{p1, p2, s}

	tests := []struct {
		name    string
		changes []saleChange
		want    []timelineRow
		wantErr error
	}{
		{
			name:    "part of a line returned",
			changes: []saleChange{{Op: addReturn, DocumentID: 1, LineNo: 1, Quantity: 2}},
			want:    []timelineRow{{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 10}, p2, s},
		},
		{
			name:    "all of a line returned",
			changes: []saleChange{{Op: addReturn, DocumentID: 1, LineNo: 1, Quantity: 5}},
			want:    []timelineRow{p2, s},
		},
		{
			name: "a line returned in two parts",
			changes: []saleChange{
				{Op: addReturn, DocumentID: 2, LineNo: 1, Quantity: 1},
				{Op: addReturn, DocumentID: 2, LineNo: 1, Quantity: 4},
			},
			want: []timelineRow{p1, s},
		},
		{
			name:    "an unknown purchase line refused",
			changes: []saleChange{{Op: addReturn, DocumentID: 1, LineNo: 2, Quantity: 1}},
			wantErr: errNoTimelineRow,
		},
		{
			name:    "a sale line named as a purchase's refused",
			changes: []saleChange{{Op: addReturn, DocumentID: 5, LineNo: 1, Quantity: 1}},
			wantErr: errNoTimelineRow,
		},
		{
			name:    "more than the line holds refused",
			changes: []saleChange{{Op: addReturn, DocumentID: 1, LineNo: 1, Quantity: 6}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := slices.Clone(rows)
			got, err := patchTimeline(input, tt.changes...)
			if tt.want == nil {
				if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
					t.Errorf("patchTimeline error = %v; want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
			if !slices.Equal(input, rows) {
				t.Errorf("rows = %+v after the patch; want them unchanged", input)
			}
		})
	}
}

func TestPatchTimelinePutsBackUnitsOfAPurchase(t *testing.T) {
	t.Parallel()
	p1 := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 10}
	s := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 5, LineCost: 30}
	// The line 1 of purchase 2 is all returned, so it is not a row.
	rows := []timelineRow{p1, s}

	tests := []struct {
		name    string
		changes []saleChange
		want    []timelineRow
	}{
		{
			name:    "units put back on a row",
			changes: []saleChange{{Op: undoReturn, DocumentID: 1, LineNo: 1, At: 10, Quantity: 2, UnitCost: 10}},
			want:    []timelineRow{{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 5, UnitCost: 10}, s},
		},
		{
			name:    "units put back on a line with none left",
			changes: []saleChange{{Op: undoReturn, DocumentID: 2, LineNo: 1, At: 20, Quantity: 4, UnitCost: 2}},
			want:    []timelineRow{p1, {Kind: kindPurchase, DocumentID: 2, LineNo: 1, At: 20, Quantity: 4, UnitCost: 2}, s},
		},
		{
			name: "units taken out and put back",
			changes: []saleChange{
				{Op: addReturn, DocumentID: 1, LineNo: 1, Quantity: 3},
				{Op: undoReturn, DocumentID: 1, LineNo: 1, At: 10, Quantity: 1, UnitCost: 10},
			},
			want: []timelineRow{{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 1, UnitCost: 10}, s},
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
		})
	}
}

// reversed is a copy of rows in the opposite order.
func reversed(rows []timelineRow) []timelineRow {
	out := slices.Clone(rows)
	slices.Reverse(out)
	return out
}

func TestLoadTimelineReadsWasteAndStocktakeLines(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	// Rows of one moment: the stocktake line comes before the sale.
	sale := soldAt(t, d, 50, soldLine{itemID: 1, quantity: 1, cost: 100})
	up := countedAt(t, d, 50, 1, 4, 9, 30, 150)
	down := countedAt(t, d, 60, 1, 9, 6, nil, 90)
	countedAt(t, d, 70, 1, 6, 6, nil, 0)
	waste := wastedAt(t, d, 80, 1, 2, 60)

	got, err := loadTimeline(t.Context(), d, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []timelineRow{
		{Kind: kindStocktake, DocumentID: up, LineNo: 1, At: 50, Quantity: 5, UnitCost: 30, LineCost: 150, Up: true, Typed: true},
		{Kind: kindSale, DocumentID: sale, LineNo: 1, At: 50, Quantity: 1, LineCost: 100},
		{Kind: kindStocktake, DocumentID: down, LineNo: 1, At: 60, Quantity: 3, LineCost: 90},
		{Kind: kindWaste, DocumentID: waste, LineNo: 1, At: 80, Quantity: 2, LineCost: 60},
	}
	if !slices.Equal(got, want) {
		t.Errorf("timeline = %+v, want %+v", got, want)
	}
}

func TestCompareTimelineSortsWasteAfterReturns(t *testing.T) {
	t.Parallel()
	if compareTimeline(timelineRow{Kind: "return", At: 1}, timelineRow{Kind: kindWaste, At: 1}) >= 0 {
		t.Errorf("a return sorts after waste of the same moment; want it before")
	}
	if compareTimeline(timelineRow{Kind: kindStocktake, At: 1}, timelineRow{Kind: kindSale, At: 1}) >= 0 {
		t.Errorf("a stocktake sorts after a sale of the same moment; want it before")
	}
}

func TestPatchTimelineActsOnTheRowOfTheChangesKind(t *testing.T) {
	t.Parallel()
	p := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 9, UnitCost: 1000}
	s := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2, LineCost: 2000}
	w := timelineRow{Kind: kindWaste, DocumentID: 5, LineNo: 1, At: 30, Quantity: 3, LineCost: 3000}
	rows := []timelineRow{p, s, w}
	withQuantity := func(r timelineRow, quantity int64) timelineRow {
		r.Quantity = quantity
		return r
	}

	tests := []struct {
		name    string
		changes []saleChange
		want    []timelineRow
	}{
		{
			name:    "a waste quantity set leaves the sale of the same ID",
			changes: []saleChange{{Kind: kindWaste, Op: setQuantity, DocumentID: 5, LineNo: 1, Quantity: 1}},
			want:    []timelineRow{p, s, withQuantity(w, 1)},
		},
		{
			name:    "an empty kind is a sale",
			changes: []saleChange{{Op: setQuantity, DocumentID: 5, LineNo: 1, Quantity: 1}},
			want:    []timelineRow{p, withQuantity(s, 1), w},
		},
		{
			name:    "a waste line removed leaves the sale of the same ID",
			changes: []saleChange{{Kind: kindWaste, Op: removeLine, DocumentID: 5, LineNo: 1}},
			want:    []timelineRow{p, s},
		},
		{
			name:    "a waste line added is a waste row with no cost",
			changes: []saleChange{{Kind: kindWaste, Op: addLine, DocumentID: 6, LineNo: 1, At: 30, Quantity: 4}},
			want: []timelineRow{
				p, s, w, {Kind: kindWaste, DocumentID: 6, LineNo: 1, At: 30, Quantity: 4},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := patchTimeline(rows, tt.changes...)
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
		})
	}
}

func TestPatchTimelineRefusesAnUnknownWasteLineOrKind(t *testing.T) {
	t.Parallel()
	rows := []timelineRow{
		{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2},
		{Kind: kindWaste, DocumentID: 7, LineNo: 1, At: 40, Quantity: 1},
	}
	tests := []struct {
		name   string
		change saleChange
	}{
		{name: "set on an unknown waste line", change: saleChange{Kind: kindWaste, Op: setQuantity, DocumentID: 7, LineNo: 2, Quantity: 1}},
		{name: "remove of a waste line the sale ID has", change: saleChange{Kind: kindWaste, Op: removeLine, DocumentID: 5, LineNo: 1}},
		{name: "add of a waste line already there", change: saleChange{Kind: kindWaste, Op: addLine, DocumentID: 7, LineNo: 1, At: 40, Quantity: 1}},
		{name: "set on another kind", change: saleChange{Kind: kindRefund, Op: setQuantity, DocumentID: 7, LineNo: 1, Quantity: 1}},
		{name: "add of another kind", change: saleChange{Kind: kindPurchase, Op: addLine, DocumentID: 9, LineNo: 1, At: 40, Quantity: 1}},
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

func TestPatchTimelineStocktake(t *testing.T) {
	t.Parallel()
	p := timelineRow{Kind: kindPurchase, DocumentID: 1, LineNo: 1, At: 10, Quantity: 3, UnitCost: 1000}
	up := timelineRow{
		Kind: kindStocktake, DocumentID: 4, LineNo: 1, At: 20, Quantity: 2, UnitCost: 1100, LineCost: 2200, Up: true, Typed: true,
	}
	down := timelineRow{Kind: kindStocktake, DocumentID: 4, LineNo: 2, At: 20, Quantity: 1, LineCost: 1000}
	s := timelineRow{Kind: kindSale, DocumentID: 5, LineNo: 1, At: 30, Quantity: 2, LineCost: 2000}
	rows := []timelineRow{p, up, down, s}

	tests := []struct {
		name    string
		changes []saleChange
		want    []timelineRow
	}{
		{
			name: "a line set to new values",
			changes: []saleChange{{
				Kind: kindStocktake, Op: setQuantity, DocumentID: 4, LineNo: 1, Quantity: 5, Up: true,
			}},
			want: []timelineRow{
				p, {Kind: kindStocktake, DocumentID: 4, LineNo: 1, At: 20, Quantity: 5, LineCost: 2200, Up: true}, down, s,
			},
		},
		{
			name:    "a typed line set to a plain loss",
			changes: []saleChange{{Kind: kindStocktake, Op: setQuantity, DocumentID: 4, LineNo: 1, Quantity: 1}},
			want:    []timelineRow{p, {Kind: kindStocktake, DocumentID: 4, LineNo: 1, At: 20, Quantity: 1, LineCost: 2200}, down, s},
		},
		{
			name:    "a line removed",
			changes: []saleChange{{Kind: kindStocktake, Op: removeLine, DocumentID: 4, LineNo: 2}},
			want:    []timelineRow{p, up, s},
		},
		{
			name: "a line added at the stocktake's date",
			changes: []saleChange{{
				Kind: kindStocktake, Op: addLine, DocumentID: 4, LineNo: 3, At: 20, Quantity: 4, UnitCost: 900, Up: true, Typed: true,
			}},
			want: []timelineRow{
				p, up, down, {Kind: kindStocktake, DocumentID: 4, LineNo: 3, At: 20, Quantity: 4, UnitCost: 900, Up: true, Typed: true}, s,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := patchTimeline(rows, tt.changes...)
			if err != nil {
				t.Fatalf("patchTimeline error = %v; want none", err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("patchTimeline = %+v; want %+v", got, tt.want)
			}
		})
	}

	refused := []struct {
		name   string
		change saleChange
	}{
		{name: "set on an unknown line", change: saleChange{Kind: kindStocktake, Op: setQuantity, DocumentID: 4, LineNo: 9, Quantity: 1}},
		{name: "remove of an unknown line", change: saleChange{Kind: kindStocktake, Op: removeLine, DocumentID: 8, LineNo: 1}},
		{name: "remove of a line of another kind", change: saleChange{Kind: kindStocktake, Op: removeLine, DocumentID: 5, LineNo: 1}},
		{name: "add of a line already there", change: saleChange{Kind: kindStocktake, Op: addLine, DocumentID: 4, LineNo: 1, At: 20, Quantity: 1}},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			got, err := patchTimeline(rows, tt.change)
			if !errors.Is(err, errNoTimelineRow) || got != nil {
				t.Errorf("patchTimeline = %+v, %v; want errNoTimelineRow and no rows", got, err)
			}
		})
	}
}
