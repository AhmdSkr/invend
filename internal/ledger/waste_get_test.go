package ledger

import (
	"errors"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestGetOfAnUnknownWasteIsErrNoWaste(t *testing.T) {
	t.Parallel()
	_, _, w := openWasteStore(t)
	if _, err := w.Get(t.Context(), 42); !errors.Is(err, ErrNoWaste) {
		t.Errorf("Get = %v, want ErrNoWaste", err)
	}
}

func TestGetReturnsTheWasteItsLinesCostsAndWhoMadeIt(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 4, Value: 1000})
	alice := addUser(t, d, 2, "alice")
	made, _, err := w.Create(t.Context(), alice, "", NewWaste{Note: "dropped", Lines: []NewWasteLine{discard(1, 3), discard(2, 2)}})
	if err != nil {
		t.Fatal(err)
	}

	got, err := w.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != made.ID || got.Note != "dropped" || len(got.Lines) != 2 || got.Version != 1 {
		t.Errorf("waste = %+v, want waste %d, note dropped, 2 lines at version 1", got, made.ID)
	}
	if got.TotalCost != 800 || got.Lines[0].LineCost != 300 || got.Lines[1].LineCost != 500 {
		t.Errorf("costs = %d (%d, %d), want 800 (300, 500)", got.TotalCost, got.Lines[0].LineCost, got.Lines[1].LineCost)
	}
	if got.MadeByID != 2 || got.MadeByName != "alice" || got.LastChangedByID != 2 || got.VoidedByID != 0 {
		t.Errorf("made by %d %q, last changed by %d, voided by %d; want 2 alice, 2, none",
			got.MadeByID, got.MadeByName, got.LastChangedByID, got.VoidedByID)
	}
	if l := got.Lines[0]; l.ItemSKU != "A" || l.ItemName != "Item A" || l.ItemUnit != "pcs" || l.Quantity != 3 {
		t.Errorf("line 1 = %+v, want 3 of A, Item A in pcs", l)
	}
}

func TestGetReportsTheWastesNewestUpdateAcrossHeaderAndLines(t *testing.T) {
	t.Parallel()
	d, _, w := openWasteStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	made, _, err := w.Create(t.Context(), actor, "", NewWaste{Note: "x", Lines: []NewWasteLine{discard(1, 1)}})
	if err != nil {
		t.Fatal(err)
	}
	later := made.UpdatedAt.UnixMilli() + 5000
	exec(t, d, "UPDATE waste_lines SET updated_at = ?, cause = 'recost', version = 2 WHERE waste_id = ?", later, made.ID)

	got, err := w.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.UpdatedAt.UnixMilli() != later || got.Version != 2 {
		t.Errorf("updated at %d, version %d; want %d and 2", got.UpdatedAt.UnixMilli(), got.Version, later)
	}
}
