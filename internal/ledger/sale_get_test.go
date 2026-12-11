package ledger

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// editSaleAs records an action by userID that made the sale's version, and
// raises the sale to it, as an edit would.
func editSaleAs(t *testing.T, d *db.DB, userID, saleID, version int64) {
	t.Helper()
	exec(t, d, "UPDATE sales SET version = ?, updated_at = updated_at + 1 WHERE id = ?", version, saleID)
	exec(t, d, `INSERT INTO action_audit (at, user_id, via, session_id, action, resource, resource_id, version)
		VALUES (0, ?, 'session', 1, 'sale.create', 'sales', ?, ?)`, userID, saleID, version)
}

func TestGetOfAnUnknownSaleIsErrNoSale(t *testing.T) {
	t.Parallel()
	_, _, s := openStore(t)
	if _, err := s.Get(t.Context(), 42); !errors.Is(err, ErrNoSale) {
		t.Errorf("Get = %v, want ErrNoSale", err)
	}
}

func TestGetReturnsTheSaleItsTotalAndWhoMadeIt(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	for id := range int64(3) {
		stock(t, d, id+1, costing.Stock{Quantity: 10, Value: 1000})
	}
	alice := addUser(t, d, 2, "alice")
	made, _, err := s.Create(t.Context(), alice, "", NewSale{
		Client: "Bob", Lines: []NewSaleLine{sell(1, 3, "10.00"), sell(2, 5, "0.50"), sell(3, 2, "1.25")},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Removing a line takes it out of the total.
	exec(t, d, "UPDATE sale_lines SET removed_at = 9, cause = 'edit', version = 2 WHERE sale_id = ? AND line_no = 3", made.ID)

	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != made.ID || got.Client != "Bob" || len(got.Lines) != 3 || got.Version != 2 {
		t.Errorf("sale = %+v, want sale %d of Bob with 3 lines at version 2", got, made.ID)
	}
	if got.Total != 3250 {
		t.Errorf("total = %d, want 3250: 3 at 10.00 and 5 at 0.50", got.Total)
	}
	if got.MadeByID != 2 || got.MadeByName != "alice" || got.LastChangedByID != 0 {
		t.Errorf("made by %d %q, last changed by %d; want 2 alice and none for version 2", got.MadeByID, got.MadeByName, got.LastChangedByID)
	}
	if got.Lines[0].ItemSKU != "A" || got.Lines[0].ItemName != "Item A" || got.Lines[0].ItemUnit != "pcs" {
		t.Errorf("line 1 item = %+v, want A, Item A in pcs", got.Lines[0])
	}
}

func TestGetReadsTheSalesLastChangedByFromTheLatestVersionsAction(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 1, Value: 100})
	addUser(t, d, 2, "alice")
	made, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	if made.MadeByID != 1 || made.MadeByName != "root" || made.LastChangedByID != 1 {
		t.Errorf("made by %d %q, last changed by %d; want 1 root and 1", made.MadeByID, made.MadeByName, made.LastChangedByID)
	}
	editSaleAs(t, d, 2, made.ID, 2)
	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.MadeByID != 1 || got.LastChangedByID != 2 {
		t.Errorf("made by %d, last changed by %d; want 1 and 2", got.MadeByID, got.LastChangedByID)
	}
}

// A sale's cost is never read: no field of a sale or its lines carries it.
func TestASaleCarriesNoCost(t *testing.T) {
	t.Parallel()
	for _, typ := range []reflect.Type{reflect.TypeFor[Sale](), reflect.TypeFor[SaleLine]()} {
		for f := range typ.Fields() {
			if strings.Contains(strings.ToLower(f.Name), "cost") {
				t.Errorf("%s has a field %s", typ.Name(), f.Name)
			}
		}
	}
	if strings.Contains(saleSQL, "line_cost") {
		t.Error("sale.sql reads line_cost")
	}
}

// A sale's updated_at is the latest of its header's and its lines', as a line
// edit or a re-cost writes only lines.
func TestGetReportsTheSalesNewestUpdateAcrossHeaderAndLines(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	stock(t, d, 1, costing.Stock{Quantity: 10, Value: 1000})
	stock(t, d, 2, costing.Stock{Quantity: 10, Value: 1000})
	made, _, err := s.Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, 1, "1"), sell(2, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	base := made.UpdatedAt.UnixMilli()

	// Each step changes only the rows it names, at a time after the last.
	tests := []struct {
		name  string
		query string
		at    int64
	}{
		{"a line-only edit", "UPDATE sale_lines SET quantity = 2, version = 2, updated_at = ?1 WHERE sale_id = ?2 AND line_no = 1", 1000},
		{"a re-cost", "UPDATE sale_lines SET version = 3, updated_at = ?1 WHERE sale_id = ?2 AND line_no = 2", 2000},
		{"a header edit", "UPDATE sales SET version = 4, updated_at = ?1 WHERE id = ?2", 3000},
		{"a removed line", "UPDATE sale_lines SET removed_at = ?1, cause = 'edit', version = 5, updated_at = ?1 WHERE sale_id = ?2 AND line_no = 2", 4000},
	}
	for _, tc := range tests {
		exec(t, d, tc.query, base+tc.at, made.ID)
		got, err := s.Get(t.Context(), made.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.UpdatedAt.UnixMilli() != base+tc.at {
			t.Errorf("after %s updated_at = %d, want %d", tc.name, got.UpdatedAt.UnixMilli(), base+tc.at)
		}
	}
}
