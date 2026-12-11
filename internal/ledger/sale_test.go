package ledger

import (
	"errors"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
)

func TestLoadOfAMissingSaleIsErrNoSale(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	if _, err := loadSale(t.Context(), d, 42); !errors.Is(err, ErrNoSale) {
		t.Errorf("loadSale = %v, want ErrNoSale", err)
	}
}

func TestLoadSaleReadsEveryLineAndTheHighestVersion(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 5, Value: 500})
	stock(t, d, 2, costing.Stock{Quantity: 5, Value: 500})
	sale, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, 5, "2"), sell(2, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE sale_lines SET refunded = 2, cause = 'refund', version = 2, updated_at = 9 WHERE sale_id = ? AND line_no = 1", sale.ID)
	exec(t, d, "UPDATE sale_lines SET removed_at = 9, cause = 'edit', version = 2, updated_at = 9 WHERE sale_id = ? AND line_no = 2", sale.ID)

	got, err := loadSale(t.Context(), d, sale.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Total != 1000 {
		t.Errorf("total = %d, want 1000: 5 at 2.00 less the removed line", got.Total)
	}
	if got.Version != 2 || len(got.Lines) != 2 {
		t.Fatalf("sale = %+v, want version 2 with both lines", got)
	}
	if l := got.Lines[0]; l.Refunded != 2 || l.Cause != "refund" || l.Version != 2 || !l.RemovedAt.IsZero() {
		t.Errorf("line 1 = %+v, want 2 refunded by a refund at version 2", l)
	}
	if l := got.Lines[1]; l.RemovedAt.IsZero() || l.Cause != "edit" {
		t.Errorf("line 2 = %+v, want it removed by an edit", l)
	}
}

func TestLoadOfASaleWithNoLinesComesBack(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	exec(t, d, "INSERT INTO sales (id, client, version, created_at, updated_at) VALUES (7, 'Bob', 1, 5, 5)")
	got, err := loadSale(t.Context(), d, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 7 || got.Client != "Bob" || got.Version != 1 || len(got.Lines) != 0 || got.Total != 0 {
		t.Errorf("sale = %+v, want sale 7 of Bob with no lines and no total", got)
	}
}
