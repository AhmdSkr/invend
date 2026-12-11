package ledger

import (
	"errors"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestLoadOfAMissingWasteIsErrNoWaste(t *testing.T) {
	t.Parallel()
	d := openDB(t)
	if _, err := loadWaste(t.Context(), d, 42); !errors.Is(err, ErrNoWaste) {
		t.Errorf("loadWaste = %v, want ErrNoWaste", err)
	}
}

func TestLoadWasteReadsEveryLineAndTheHighestVersion(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 10, Value: 2000})
	made, _, err := w.Create(t.Context(), actor, "", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 2), discard(2, 3)}})
	if err != nil {
		t.Fatal(err)
	}
	// A removed line stays among the lines and its version counts.
	exec(t, d, "UPDATE waste_lines SET removed_at = 9, cause = 'edit', version = 3 WHERE waste_id = ? AND line_no = 2", made.ID)

	got, err := loadWaste(t.Context(), d, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 2 || got.Version != 3 || got.Lines[1].RemovedAt.IsZero() || got.Lines[1].Cause != "edit" {
		t.Errorf("waste = %+v, want 2 lines at version 3 with line 2 removed by an edit", got)
	}
	if got.TotalCost != 200 {
		t.Errorf("total cost = %d, want 200: the live line only", got.TotalCost)
	}
}

func TestLoadWasteOfAVoidedWasteKeepsTheLinesAndCostItHeld(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 10, Value: 2000})
	made, _, err := w.Create(t.Context(), actor, "", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 2), discard(2, 3)}})
	if err != nil {
		t.Fatal(err)
	}
	// An earlier edit removed line 2; the void removes line 1 at its own version.
	exec(t, d, "UPDATE waste_lines SET removed_at = 5, cause = 'edit', version = 2 WHERE waste_id = ? AND line_no = 2", made.ID)
	exec(t, d, "UPDATE wastes SET voided_at = 9, version = 3 WHERE id = ?", made.ID)
	exec(t, d, "UPDATE waste_lines SET removed_at = 9, cause = 'void', version = 3 WHERE waste_id = ? AND line_no = 1", made.ID)

	got, err := loadWaste(t.Context(), d, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.VoidedAt.IsZero() || got.Version != 3 || len(got.Lines) != 2 {
		t.Errorf("waste = %+v, want voided at version 3 with both lines", got)
	}
	if got.TotalCost != 200 {
		t.Errorf("total cost = %d, want 200: what the void removed, not the edit's removal", got.TotalCost)
	}
}
