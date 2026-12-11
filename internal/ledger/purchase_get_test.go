package ledger

import (
	"errors"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

// addUser adds a user and returns an actor that acts as them.
func addUser(t *testing.T, d *db.DB, id int64, name string) audit.Actor {
	t.Helper()
	exec(t, d, "INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (?, ?, randomblob(32), 0, 0, 0)", id, name)
	return audit.Actor{UserID: id, Via: audit.ViaSession, SessionID: ptr(20 + id), Address: "203.0.113.6"}
}

// editAs records an action by userID that made the purchase's version, and
// raises the purchase to it, as an edit would.
func editAs(t *testing.T, d *db.DB, userID, purchaseID, version int64) {
	t.Helper()
	exec(t, d, "UPDATE purchases SET version = ?, updated_at = updated_at + 1 WHERE id = ?", version, purchaseID)
	exec(t, d, `INSERT INTO action_audit (at, user_id, via, session_id, action, resource, resource_id, version)
		VALUES (0, ?, 'session', 1, 'purchase.edit', 'purchases', ?, ?)`, userID, purchaseID, version)
}

func TestGetOfAnUnknownPurchaseIsErrNoPurchase(t *testing.T) {
	t.Parallel()
	_, s := openShop(t)
	if _, err := s.Get(t.Context(), 42); !errors.Is(err, ErrNoPurchase) {
		t.Errorf("Get = %v, want ErrNoPurchase", err)
	}
}

func TestGetReturnsThePurchaseItsTotalAndWhoMadeIt(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	alice := addUser(t, d, 2, "alice")
	made, _, err := s.Create(t.Context(), alice, "", NewPurchase{
		Supplier: "Acme", Lines: []NewLine{buy(1, 3, "10.00"), buy(2, 5, "0.50"), buy(3, 2, "1.25")},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Removing a line takes it out of the total.
	exec(t, d, "UPDATE purchase_lines SET removed_at = 9, cause = 'edit', version = 2 WHERE purchase_id = ? AND line_no = 3", made.ID)

	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != made.ID || got.Supplier != "Acme" || len(got.Lines) != 3 || got.Version != 2 {
		t.Errorf("purchase = %+v, want purchase %d of Acme with 3 lines at version 2", got, made.ID)
	}
	if got.Total != 3250 {
		t.Errorf("total = %d, want 3250: 3 at 10.00 and 5 at 0.50", got.Total)
	}
	if got.MadeByID != 2 || got.MadeByName != "alice" {
		t.Errorf("made by %d %q, want 2 alice", got.MadeByID, got.MadeByName)
	}
}

func TestGetShowsTheNameAsItIsNow(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	alice := addUser(t, d, 2, "alice")
	made, _, err := s.Create(t.Context(), alice, "", NewPurchase{Lines: []NewLine{buy(1, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE users SET name = 'alicia' WHERE id = 2")
	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.MadeByName != "alicia" {
		t.Errorf("made by %q, want alicia", got.MadeByName)
	}
}

func TestGetReadsLastChangedByFromTheLatestVersionsAction(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		version      int64 // the purchase's version after the setup; 1 is untouched
		wantLastByID int64
	}{
		{"untouched is the maker", 1, 1},
		{"edited by another user", 2, 2},
		{"edited twice, the latest wins", 3, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, s := openShop(t)
			addUser(t, d, 2, "alice")
			made, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, "1")}})
			if err != nil {
				t.Fatal(err)
			}
			if tt.version >= 2 {
				editAs(t, d, 2, made.ID, 2)
			}
			if tt.version >= 3 {
				editAs(t, d, 1, made.ID, 3)
			}
			got, err := s.Get(t.Context(), made.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.MadeByID != 1 || got.LastChangedByID != tt.wantLastByID {
				t.Errorf("made by %d, last changed by %d; want 1 and %d", got.MadeByID, got.LastChangedByID, tt.wantLastByID)
			}
		})
	}
}

func TestGetOfAPurchaseWithNoActionHasNoMaker(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "INSERT INTO purchases (id, version, created_at, updated_at) VALUES (7, 1, 5, 5)")
	got, err := s.Get(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.MadeByID != 0 || got.MadeByName != "" || got.LastChangedByID != 0 {
		t.Errorf("maker = %d %q, last %d; want none", got.MadeByID, got.MadeByName, got.LastChangedByID)
	}
}

func TestCreateReturnsWhoMadeIt(t *testing.T) {
	t.Parallel()
	_, s := openShop(t)
	made, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	if made.MadeByID != 1 || made.MadeByName != "root" || made.LastChangedByID != 1 {
		t.Errorf("made by %d %q, last changed by %d; want 1 root and 1", made.MadeByID, made.MadeByName, made.LastChangedByID)
	}
}

func TestGetShowsEachLinesItemAsItIsNow(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	made, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(2, 1, "1"), buy(1, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE items SET sku = 'B2', name = 'Renamed' WHERE id = 2")
	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(got.Lines))
	}
	for i, want := range []struct{ sku, name string }{{"B2", "Renamed"}, {"A", "Item A"}} {
		if l := got.Lines[i]; l.ItemSKU != want.sku || l.ItemName != want.name {
			t.Errorf("line %d item = %q %q, want %q %q", i+1, l.ItemSKU, l.ItemName, want.sku, want.name)
		}
	}
}

func TestGetShowsEachLinesItemUnitAsItIsNow(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "UPDATE items SET unit = 'pcs' WHERE id = 1")
	made, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, "1"), buy(2, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE items SET unit = 'box' WHERE id = 1")
	got, err := s.Get(t.Context(), made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lines) != 2 || got.Lines[0].ItemUnit != "box" {
		t.Errorf("units = %+v, want box for the changed unit", got.Lines)
	}
}

// A purchase's updated_at is the latest of its header's and its lines', as a
// line edit or a re-cost writes only lines.
func TestGetReportsThePurchasesNewestUpdateAcrossHeaderAndLines(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	made, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, "1"), buy(2, 1, "1")}})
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
		{"a line-only edit", "UPDATE purchase_lines SET quantity = 2, version = 2, updated_at = ?1 WHERE purchase_id = ?2 AND line_no = 1", 1000},
		{"a re-cost", "UPDATE purchase_lines SET version = 3, updated_at = ?1 WHERE purchase_id = ?2 AND line_no = 2", 2000},
		{"a header edit", "UPDATE purchases SET version = 4, updated_at = ?1 WHERE id = ?2", 3000},
		{"a removed line", "UPDATE purchase_lines SET removed_at = ?1, cause = 'edit', version = 5, updated_at = ?1 WHERE purchase_id = ?2 AND line_no = 2", 4000},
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
