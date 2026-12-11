package ledger

import (
	"errors"
	"reflect"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

// workedSales stores 3 at 10.00 and 4 at 11.00 of item 1, then three sales of
// it dated 30, 40 and 50, of 2, 3 and 2, which sell it all, and returns the
// sales' IDs.
func workedSales(t *testing.T, d *db.DB) [3]int64 {
	t.Helper()
	boughtAt(t, d, 10, 1, 3, 1000)
	boughtAt(t, d, 20, 1, 4, 1100)
	return [3]int64{
		soldAt(t, d, 30, soldLine{itemID: 1, quantity: 2, cost: 2114}),
		soldAt(t, d, 40, soldLine{itemID: 1, quantity: 3, cost: 3172}),
		soldAt(t, d, 50, soldLine{itemID: 1, quantity: 2, cost: 2114}),
	}
}

func TestLimitsOfASaleThatSoldEverythingAreItsOwnQuantities(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	sales := workedSales(t, d)

	for i, want := range []int64{2, 3, 2} {
		got, err := s.Limits(t.Context(), sales[i], nil)
		if err != nil {
			t.Fatalf("Limits of sale %d = %v", i+1, err)
		}
		wantLimits := SaleLimits{Lines: []LineLimit{{LineNo: 1, ItemID: 1, Units: want}}, Extra: []ItemLimit{}}
		if !reflect.DeepEqual(got, wantLimits) {
			t.Errorf("Limits of sale %d = %+v, want %+v", i+1, got, wantLimits)
		}
	}
}

func TestLimitsGrowWithAPurchaseBeforeTheSalesButNotAfterThem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		at   int64
		want []int64
	}{
		{name: "5 more bought before all the sales", at: 5, want: []int64{7, 8, 7}},
		{name: "5 more bought after all the sales", at: 60, want: []int64{2, 3, 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, _, s := openStore(t)
			sales := workedSales(t, d)
			boughtAt(t, d, tt.at, 1, 5, 1200)

			for i, want := range tt.want {
				got, err := s.Limits(t.Context(), sales[i], nil)
				if err != nil {
					t.Fatalf("Limits of sale %d = %v", i+1, err)
				}
				if len(got.Lines) != 1 || got.Lines[0].Units != want {
					t.Errorf("Limits of sale %d = %+v, want one line of %d units", i+1, got, want)
				}
			}
		})
	}
}

func TestLimitsCountTheUnitsARefundBringsBack(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	sales := workedSales(t, d)
	// A refund of 2 of the second sale's 3 units, dated 45, between the
	// second and the third sale. Units left after each row: the purchases Q 3
	// then 7; sale 1 Q 5; sale 2 Q 2; the refund Q 4; sale 3 Q 2.
	refundedAt(t, d, 45, sales[1], 1, 2)

	tests := []struct {
		name string
		sale int
		want int64
	}{
		// 2 + min(5, 2, 4, 2) = 4.
		{name: "the first sale", sale: 0, want: 4},
		// 3 + min(2, 4, 2) = 5: the refund's 2 units count.
		{name: "the second sale", sale: 1, want: 5},
		// 2 + min(2) = 4: nothing after it but itself.
		{name: "the third sale", sale: 2, want: 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.Limits(t.Context(), sales[tt.sale], nil)
			if err != nil {
				t.Fatalf("Limits = %v", err)
			}
			if len(got.Lines) != 1 || got.Lines[0].Units != tt.want {
				t.Errorf("Limits = %+v, want one line of %d units", got, tt.want)
			}
		})
	}
}

func TestLimitsOfExtraItemsAreWhatCouldBeTakenAtTheSalesPlace(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	sales := workedSales(t, d)
	// Item 2 has 6 from date 10, of which a later sale takes 4: 2 are left
	// from date 40 on, so a sale at 30 can take 2.
	boughtAt(t, d, 10, 2, 6, 500)
	soldAt(t, d, 40, soldLine{itemID: 2, quantity: 4, cost: 2000})
	// Item 3 has 5 from date 10 and nothing after, so it can give all 5.
	boughtAt(t, d, 10, 3, 5, 500)

	got, err := s.Limits(t.Context(), sales[0], []int64{2, 3, 2, 99})
	if err != nil {
		t.Fatalf("Limits = %v", err)
	}
	want := SaleLimits{
		Lines: []LineLimit{{LineNo: 1, ItemID: 1, Units: 2}},
		Extra: []ItemLimit{{ItemID: 2, Units: 2}, {ItemID: 3, Units: 5}, {ItemID: 99, Units: 0}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Limits = %+v, want %+v", got, want)
	}
}

func TestLimitsOfAnExtraItemCountStockBeforeTheSalesPlace(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	sales := workedSales(t, d)
	// Item 2 has 2 on hand at date 30 and 10 more from date 35: a sale at 30
	// can take 2, not the 12 that are left later.
	boughtAt(t, d, 10, 2, 2, 500)
	boughtAt(t, d, 35, 2, 10, 500)

	got, err := s.Limits(t.Context(), sales[0], []int64{2})
	if err != nil {
		t.Fatalf("Limits = %v", err)
	}
	if want := []ItemLimit{{ItemID: 2, Units: 2}}; !reflect.DeepEqual(got.Extra, want) {
		t.Errorf("extra limits = %+v, want %+v", got.Extra, want)
	}
}

func TestLimitsLeaveOutARemovedLine(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	boughtAt(t, d, 10, 1, 5, 1000)
	boughtAt(t, d, 10, 2, 5, 1000)
	saleID := soldAt(t, d, 30, soldLine{itemID: 1, quantity: 2, cost: 2000}, soldLine{itemID: 2, quantity: 3, cost: 3000})
	exec(t, d, "UPDATE sale_lines SET removed_at = 40, cause = 'edit', version = 2, updated_at = 40 WHERE sale_id = ? AND line_no = 2", saleID)

	got, err := s.Limits(t.Context(), saleID, []int64{2})
	if err != nil {
		t.Fatalf("Limits = %v", err)
	}
	want := SaleLimits{
		Lines: []LineLimit{{LineNo: 1, ItemID: 1, Units: 5}},
		Extra: []ItemLimit{{ItemID: 2, Units: 5}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Limits = %+v, want %+v", got, want)
	}
}

func TestLimitsRefuseAnUnknownAndAVoidedSale(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	sales := workedSales(t, d)
	exec(t, d, "UPDATE sales SET voided_at = 60, version = 2, updated_at = 60 WHERE id = ?", sales[2])

	tests := []struct {
		name    string
		saleID  int64
		wantErr error
	}{
		{name: "an unknown sale", saleID: 42, wantErr: ErrNoSale},
		{name: "a voided sale", saleID: sales[2], wantErr: ErrSaleVoided},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.Limits(t.Context(), tt.saleID, []int64{1})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Limits error = %v, want %v", err, tt.wantErr)
			}
			if got.Lines == nil || got.Extra == nil || len(got.Lines) != 0 || len(got.Extra) != 0 {
				t.Errorf("Limits = %+v, want empty limits", got)
			}
		})
	}
}
