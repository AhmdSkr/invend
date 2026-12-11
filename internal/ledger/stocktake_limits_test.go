package ledger

import (
	"errors"
	"reflect"
	"testing"
)

func TestStocktakeExpectedBefore(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	// Item 1: 4 bought, then line 1 of the stocktake takes 1 away at date 20,
	// so 3 are on hand before a line added to the stocktake.
	st, _ := stocktakeBeforeASale(t, d)
	// Item 2: 5 bought at 10, 1 sold at 15, 2 sold at 30, after the
	// stocktake's date: 4 are on hand before it.
	boughtAt(t, d, 10, 2, 5, 500)
	soldAt(t, d, 15, soldLine{itemID: 2, quantity: 1, cost: 500})
	soldAt(t, d, 30, soldLine{itemID: 2, quantity: 2, cost: 1000})
	// Item 3: 5 bought at 25, after the stocktake's date: none are on hand
	// before it.
	boughtAt(t, d, 25, 3, 5, 500)

	got, err := s.ExpectedBefore(t.Context(), st, []int64{2, 3, 2, 1, 99})
	if err != nil {
		t.Fatalf("ExpectedBefore = %v", err)
	}
	want := map[int64]int64{1: 3, 2: 4, 3: 0, 99: 0}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ExpectedBefore = %v, want %v", got, want)
	}

	none, err := s.ExpectedBefore(t.Context(), st, nil)
	if err != nil || none == nil || len(none) != 0 {
		t.Errorf("ExpectedBefore of no items = %v, %v; want an empty map", none, err)
	}
}

func TestStocktakeExpectedBeforeCountsOnlyLiveLines(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	st, _ := stocktakeBeforeASale(t, d)
	exec(t, d, "UPDATE stocktake_lines SET removed_at = 60, cause = 'edit', version = 2 WHERE stocktake_id = ?", st)

	got, err := s.ExpectedBefore(t.Context(), st, []int64{1})
	if err != nil {
		t.Fatalf("ExpectedBefore = %v", err)
	}
	if want := map[int64]int64{1: 4}; !reflect.DeepEqual(got, want) {
		t.Errorf("ExpectedBefore = %v, want %v: the removed line takes nothing", got, want)
	}
}

func TestStocktakeExpectedBeforeRefusesAnUnknownAndAVoidedStocktake(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stocktakeBeforeASale(t, d)
	voided := countedAt(t, d, 20, 1, 4, 3, nil, 1000)
	exec(t, d, "UPDATE stocktakes SET voided_at = 50, version = 2 WHERE id = ?", voided)

	tests := []struct {
		name    string
		id      int64
		wantErr error
	}{
		{"an unknown stocktake", 99, ErrNoStocktake},
		{"a voided stocktake", voided, ErrStocktakeVoided},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.ExpectedBefore(t.Context(), tt.id, []int64{1})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ExpectedBefore error = %v, want %v", err, tt.wantErr)
			}
			if got == nil || len(got) != 0 {
				t.Errorf("ExpectedBefore = %v, want an empty map", got)
			}
		})
	}
}
