package ledger

import (
	"errors"
	"testing"
)

func TestLoadOfAMissingPurchaseIsErrNoPurchase(t *testing.T) {
	t.Parallel()
	d, _ := openShop(t)
	if _, err := load(t.Context(), d, 42); !errors.Is(err, ErrNoPurchase) {
		t.Errorf("load = %v, want ErrNoPurchase", err)
	}
}

func TestLoadReadsEveryLineAndTheHighestVersion(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	p, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 5, "2"), buy(2, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE purchase_lines SET returned = 2, cause = 'return', version = 2, updated_at = 9 WHERE purchase_id = ? AND line_no = 1", p.ID)
	exec(t, d, "UPDATE purchase_lines SET removed_at = 9, cause = 'edit', version = 2, updated_at = 9 WHERE purchase_id = ? AND line_no = 2", p.ID)

	got, err := load(t.Context(), d, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 1000 {
		t.Errorf("total = %d, want 1000: 5 at 2.00 less the removed line", got.Total)
	}
	if got.Version != 2 || len(got.Lines) != 2 {
		t.Fatalf("purchase = %+v, want version 2 with both lines", got)
	}
	if l := got.Lines[0]; l.Returned != 2 || l.Cause != "return" || l.Version != 2 || !l.RemovedAt.IsZero() {
		t.Errorf("line 1 = %+v, want 2 returned by a return at version 2", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" {
		t.Errorf("line 2 = %+v, want it removed by an edit", l)
	}
}

func TestLoadOfAPurchaseWithNoLinesComesBack(t *testing.T) {
	t.Parallel()
	d, _ := openShop(t)
	exec(t, d, "INSERT INTO purchases (id, supplier, version, created_at, updated_at) VALUES (7, 'Acme', 1, 5, 5)")
	got, err := load(t.Context(), d, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 7 || got.Supplier != "Acme" || got.Version != 1 || len(got.Lines) != 0 || got.Total != 0 {
		t.Errorf("purchase = %+v, want purchase 7 of Acme with no lines and no total", got)
	}
}
