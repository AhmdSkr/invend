package ledger

import (
	"errors"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestLoadOfAMissingStocktakeIsErrNoStocktake(t *testing.T) {
	t.Parallel()
	d := openDB(t)
	if _, err := loadStocktake(t.Context(), d, 42); !errors.Is(err, ErrNoStocktake) {
		t.Errorf("loadStocktake = %v, want ErrNoStocktake", err)
	}
}

func TestLoadStocktakeReadsEveryLineAndTheHighestVersion(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 10, Value: 2000})
	made, _, err := s.Create(t.Context(), actor, "", NewStocktake{
		Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 12, "1.00"), tally(2, 10, 9, "")},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A removed line stays among the lines and its version counts.
	exec(t, d, "UPDATE stocktake_lines SET removed_at = 9, cause = 'edit', version = 3 WHERE stocktake_id = ? AND line_no = 2", made.ID)

	got, err := loadStocktake(t.Context(), d, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 2 || got.Version != 3 || got.Lines[1].RemovedAt.IsZero() || got.Lines[1].Cause != "edit" {
		t.Errorf("stocktake = %+v, want 2 lines at version 3 with line 2 removed by an edit", got)
	}
}

func TestLoadStocktakeOfAVoidedStocktakeKeepsItsLines(t *testing.T) {
	t.Parallel()
	d, _, _, s := openStocktakeStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	made, _, err := s.Create(t.Context(), actor, "", NewStocktake{Note: "x", Lines: []NewStocktakeLine{tally(1, 10, 8, "")}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE stocktakes SET voided_at = 9, version = 2 WHERE id = ?", made.ID)
	exec(t, d, "UPDATE stocktake_lines SET removed_at = 9, cause = 'void', version = 2 WHERE stocktake_id = ?", made.ID)

	got, err := loadStocktake(t.Context(), d, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.VoidedAt.IsZero() || got.Version != 2 || len(got.Lines) != 1 || got.Lines[0].Change != -2 {
		t.Errorf("stocktake = %+v, want voided at version 2 with its line", got)
	}
}
