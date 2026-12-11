package ledger

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

func TestLineErrorsFindsEveryLineRefusalInLineOrder(t *testing.T) {
	t.Parallel()
	archived0 := &ArchivedError{Line: 0, ItemID: 1, SKU: "A"}
	limit0 := &LimitError{Line: 0, ItemID: 1, SKU: "A", Limit: LimitQuantity}
	stock2 := &StockError{Line: 2, ItemID: 3, SKU: "C", Unit: "pcs", OnHand: 1}
	archived5 := &ArchivedError{Line: 5, ItemID: 6, SKU: "F"}

	tests := []struct {
		name string
		err  error
		want []LineError
	}{
		{"no error", nil, []LineError{}},
		{"an error with no line", errors.New("disk full"), []LineError{}},
		{"one refusal", archived0, []LineError{archived0}},
		{"one refusal wrapped", fmt.Errorf("create sale: %w", stock2), []LineError{stock2}},
		{
			"a joined refusal wrapped",
			fmt.Errorf("create purchase: %w", errors.Join(archived0, limit0, archived5)),
			[]LineError{archived0, limit0, archived5},
		},
		{
			"refusals out of order",
			errors.Join(archived5, errors.Join(stock2, archived0)),
			[]LineError{archived0, stock2, archived5},
		},
		{
			"two reasons for one line keep their order",
			errors.Join(limit0, archived0),
			[]LineError{limit0, archived0},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := LineErrors(tt.err)
			if got == nil || !slices.Equal(got, tt.want) {
				t.Errorf("LineErrors = %v, want %v", got, tt.want)
			}
		})
	}
}
