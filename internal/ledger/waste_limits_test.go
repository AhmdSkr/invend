package ledger

import (
	"errors"
	"reflect"
	"testing"
)

func TestWasteLimits(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	// Item 1: 4 bought, 1 wasted, 2 more bought, 2 sold: the units left after
	// the waste are 3, 5 and 3, so the waste could take 1 + 3.
	w, _ := wastedBeforeASale(t, d)
	// Item 2 has 6 from date 10, of which a later sale takes 4: 2 are left
	// from date 50 on, so a waste at 20 can take 2.
	boughtAt(t, d, 10, 2, 6, 500)
	soldAt(t, d, 50, soldLine{itemID: 2, quantity: 4, cost: 2000})
	// Item 3 has 5 from date 10 and nothing after, so it can give all 5.
	boughtAt(t, d, 10, 3, 5, 500)

	got, err := ws.Limits(t.Context(), w, []int64{2, 3, 2, 99})
	if err != nil {
		t.Fatalf("Limits = %v", err)
	}
	want := WasteLimits{
		Lines: []LineLimit{{LineNo: 1, ItemID: 1, Units: 4}},
		Extra: []ItemLimit{{ItemID: 2, Units: 2}, {ItemID: 3, Units: 5}, {ItemID: 99, Units: 0}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Limits = %+v, want %+v", got, want)
	}
}

func TestWasteLimitsLeaveOutARemovedLine(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	addWasteLine(t, d, w, 2, 5, 2)
	exec(t, d, "UPDATE waste_lines SET removed_at = 60, cause = 'edit', version = 2 WHERE waste_id = ? AND line_no = 2", w)

	got, err := ws.Limits(t.Context(), w, nil)
	if err != nil {
		t.Fatalf("Limits = %v", err)
	}
	want := WasteLimits{Lines: []LineLimit{{LineNo: 1, ItemID: 1, Units: 4}}, Extra: []ItemLimit{}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Limits = %+v, want %+v", got, want)
	}
}

func TestWasteLimitsRefuseAnUnknownAndAVoidedWaste(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	voided := wastedAt(t, d, 20, 1, 1, 1000)
	exec(t, d, "UPDATE wastes SET voided_at = 50, version = 2 WHERE id = ?", voided)

	tests := []struct {
		name    string
		id      int64
		wantErr error
	}{
		{"an unknown waste", 99, ErrNoWaste},
		{"a voided waste", voided, ErrWasteVoided},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ws.Limits(t.Context(), tt.id, []int64{1})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("Limits = %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(got, WasteLimits{Lines: []LineLimit{}, Extra: []ItemLimit{}}) {
				t.Errorf("limits = %+v, want none", got)
			}
		})
	}
	if _, err := ws.Limits(t.Context(), w, nil); err != nil {
		t.Errorf("Limits of a live waste = %v", err)
	}
}
