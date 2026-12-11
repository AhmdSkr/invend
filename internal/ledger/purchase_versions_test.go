package ledger

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// versionedPurchase stores a purchase through four versions: alice buys 3 of
// A at 10.00 and 5 of B at 2.00 from Acme; bob changes the supplier to Bolt
// and A's cost to 12.00; alice removes B and adds 4 of C at 1.50; bob voids
// it. It returns the store and the purchase as it is now.
func versionedPurchase(t *testing.T) (*Purchases, Purchase) {
	t.Helper()
	d, p := openShop(t)
	alice, bob := addUser(t, d, 2, "alice"), addUser(t, d, 3, "bob")
	made, _, err := p.Create(t.Context(), alice, "", NewPurchase{Supplier: "Acme", Lines: []NewLine{buy(1, 3, "10.00"), buy(2, 5, "2.00")}})
	if err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		who  string
		edit func() (Purchase, error)
	}{
		{"bob", func() (Purchase, error) {
			return p.Edit(t.Context(), bob, made.ID, PurchaseEdit{Version: 1, Purchase: NewPurchase{
				Supplier: "Bolt", Lines: []NewLine{buy(1, 3, "12.00"), buy(2, 5, "2.00")},
			}})
		}},
		{"alice", func() (Purchase, error) {
			return p.Edit(t.Context(), alice, made.ID, PurchaseEdit{Version: 2, Purchase: NewPurchase{
				Supplier: "Bolt", Lines: []NewLine{buy(1, 3, "12.00"), buy(3, 4, "1.50")},
			}})
		}},
		{"bob", func() (Purchase, error) { return p.Void(t.Context(), bob, made.ID, 3) }},
	}
	now := made
	for _, s := range steps {
		if now, err = s.edit(); err != nil {
			t.Fatalf("%s's change: %v", s.who, err)
		}
	}
	return p, now
}

// heldLines writes a purchase's lines as "line_no:SKU quantity@unit_cost".
func heldLines(p Purchase) []string {
	out := []string{}
	for _, l := range p.Lines {
		out = append(out, fmt.Sprintf("%d:%s %d@%d", l.LineNo, l.ItemSKU, l.Quantity, l.UnitCost))
	}
	return out
}

// purchaseVersionNumbers are the versions' numbers, in order.
func purchaseVersionNumbers(versions []PurchaseVersion) []int64 {
	out := []int64{}
	for _, v := range versions {
		out = append(out, v.Purchase.Version)
	}
	return out
}

func TestVersionsListsEachVersionAsItWasWithWhatChangedAndWho(t *testing.T) {
	t.Parallel()
	p, now := versionedPurchase(t)

	got, total, err := p.Versions(t.Context(), now.ID, 0, 10)
	if err != nil {
		t.Fatalf("Versions = %v", err)
	}
	if total != 4 || !slices.Equal(purchaseVersionNumbers(got), []int64{4, 3, 2, 1}) {
		t.Fatalf("versions %v of %d, want 4, 3, 2, 1 of 4", purchaseVersionNumbers(got), total)
	}

	voidedAt := now.VoidedAt.UTC().Format(time.RFC3339)
	want := []struct {
		supplier string
		isVoided bool
		lines    []string
		total    int64
		userID   int64
		action   string
		header   []FieldChange
		changes  []LineChange
	}{
		{
			supplier: "Bolt", isVoided: true, lines: []string{}, total: 0, userID: 3, action: "purchase.void",
			header: []FieldChange{{Field: "voided_at", Old: "", New: voidedAt}},
			changes: []LineChange{
				{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineRemoved, Fields: []FieldChange{}},
				{LineNo: 3, ItemID: 3, ItemSKU: "C", ItemName: "Item C", Kind: LineRemoved, Fields: []FieldChange{}},
			},
		},
		{
			supplier: "Bolt", lines: []string{"1:A 3@1200", "3:C 4@150"}, total: 4200, userID: 2, action: "purchase.edit",
			header: []FieldChange{},
			changes: []LineChange{
				{LineNo: 2, ItemID: 2, ItemSKU: "B", ItemName: "Item B", Kind: LineRemoved, Fields: []FieldChange{}},
				{LineNo: 3, ItemID: 3, ItemSKU: "C", ItemName: "Item C", Kind: LineAdded, Fields: []FieldChange{}},
			},
		},
		{
			supplier: "Bolt", lines: []string{"1:A 3@1200", "2:B 5@200"}, total: 4600, userID: 3, action: "purchase.edit",
			header: []FieldChange{{Field: "supplier", Old: "Acme", New: "Bolt"}},
			changes: []LineChange{{
				LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged,
				Fields: []FieldChange{{Field: "unit_cost", Old: "10.00", New: "12.00"}},
			}},
		},
		{
			supplier: "Acme", lines: []string{"1:A 3@1000", "2:B 5@200"}, total: 4000, userID: 2, action: "purchase.create",
			header: []FieldChange{},
			changes: []LineChange{
				{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineAdded, Fields: []FieldChange{}},
				{LineNo: 2, ItemID: 2, ItemSKU: "B", ItemName: "Item B", Kind: LineAdded, Fields: []FieldChange{}},
			},
		},
	}
	for i, w := range want {
		v := got[i]
		t.Run(fmt.Sprintf("version %d", v.Purchase.Version), func(t *testing.T) {
			held := v.Purchase
			if held.ID != now.ID || held.Supplier != w.supplier || held.VoidedAt.IsZero() == w.isVoided || held.Total != w.total {
				t.Errorf("purchase = %+v, want supplier %s, voided %t, total %d", held, w.supplier, w.isVoided, w.total)
			}
			if got := heldLines(held); !slices.Equal(got, w.lines) {
				t.Errorf("lines = %v, want %v", got, w.lines)
			}
			wantAction := catalog.VersionAction{UserID: w.userID, Via: "session", Name: w.action}
			if v.Action == nil || (catalog.VersionAction{UserID: v.Action.UserID, Via: v.Action.Via, Name: v.Action.Name}) != wantAction {
				t.Errorf("action = %+v, want %+v", v.Action, wantAction)
			}
			if held.LastChangedByID != w.userID || held.MadeByID != 2 || held.MadeByName != "alice" {
				t.Errorf("made by %d %q, last changed by %d; want alice 2, last changed by %d",
					held.MadeByID, held.MadeByName, held.LastChangedByID, w.userID)
			}
			if v.RecostBy != nil {
				t.Errorf("re-costed by %+v, want nil", v.RecostBy)
			}
			if !reflect.DeepEqual(v.Header, w.header) {
				t.Errorf("header changes = %+v, want %+v", v.Header, w.header)
			}
			if !reflect.DeepEqual(v.Lines, w.changes) {
				t.Errorf("line changes = %+v, want %+v", v.Lines, w.changes)
			}
		})
	}
	if got[0].Purchase.UpdatedAt != now.UpdatedAt {
		t.Errorf("version 4 updated at %v, want %v, as the purchase now is", got[0].Purchase.UpdatedAt, now.UpdatedAt)
	}
}

func TestVersionHoldsTheVersionAndTheOneBeforeIt(t *testing.T) {
	t.Parallel()
	p, now := versionedPurchase(t)

	cur, prev, latest, err := p.Version(t.Context(), now.ID, 2)
	if err != nil {
		t.Fatalf("Version = %v", err)
	}
	if latest != 4 {
		t.Errorf("latest = %d, want 4", latest)
	}
	if cur.Purchase.Version != 2 || cur.Purchase.Supplier != "Bolt" || !slices.Equal(heldLines(cur.Purchase), []string{"1:A 3@1200", "2:B 5@200"}) {
		t.Errorf("version = %d of %s with %v, want 2 of Bolt with 1:A 3@1200, 2:B 5@200",
			cur.Purchase.Version, cur.Purchase.Supplier, heldLines(cur.Purchase))
	}
	if prev == nil || prev.Purchase.Version != 1 || prev.Purchase.Supplier != "Acme" || !slices.Equal(heldLines(prev.Purchase), []string{"1:A 3@1000", "2:B 5@200"}) {
		t.Errorf("previous = %+v, want version 1 of Acme with 1:A 3@1000, 2:B 5@200", prev)
	}

	first, prev, _, err := p.Version(t.Context(), now.ID, 1)
	if err != nil || first.Purchase.Version != 1 || prev != nil {
		t.Errorf("Version 1 = %d, previous %+v, %v; want 1 with none before it", first.Purchase.Version, prev, err)
	}
}

func TestVersionPagesAndCursorsAgree(t *testing.T) {
	t.Parallel()
	p, now := versionedPurchase(t)

	byOffset := []int64{}
	for offset := 0; ; offset += 3 {
		page, total, err := p.Versions(t.Context(), now.ID, offset, 3)
		if err != nil || total != 4 {
			t.Fatalf("Versions at %d = %d in all, %v; want 4", offset, total, err)
		}
		if len(page) == 0 {
			break
		}
		byOffset = append(byOffset, purchaseVersionNumbers(page)...)
	}
	byCursor := []int64{}
	var before int64
	for {
		page, err := p.VersionsBefore(t.Context(), now.ID, before, 3)
		if err != nil {
			t.Fatalf("VersionsBefore %d = %v", before, err)
		}
		if len(page) == 0 {
			break
		}
		byCursor = append(byCursor, purchaseVersionNumbers(page)...)
		before = page[len(page)-1].Purchase.Version
	}
	want := []int64{4, 3, 2, 1}
	if !slices.Equal(byOffset, want) || !slices.Equal(byCursor, want) {
		t.Errorf("by offset %v, by cursor %v; want %v each", byOffset, byCursor, want)
	}
}

func TestVersionsOfAnUnknownPurchaseOrVersionAreRefused(t *testing.T) {
	t.Parallel()
	p, now := versionedPurchase(t)

	versions := func(id int64) error { _, _, err := p.Versions(t.Context(), id, 0, 10); return err }
	before := func(id int64) error { _, err := p.VersionsBefore(t.Context(), id, 0, 10); return err }
	version := func(id, n int64) error { _, _, _, err := p.Version(t.Context(), id, n); return err }
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"versions of an unknown purchase", versions(42), ErrNoPurchase},
		{"versions before of an unknown purchase", before(42), ErrNoPurchase},
		{"a version of an unknown purchase", version(42, 1), ErrNoPurchase},
		{"version 0", version(now.ID, 0), ErrNoVersion},
		{"a version below 0", version(now.ID, -1), ErrNoVersion},
		{"a version past the current one", version(now.ID, 5), ErrNoVersion},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !errors.Is(tt.err, tt.want) {
				t.Errorf("error = %v, want %v", tt.err, tt.want)
			}
		})
	}
}

func TestPurchaseVersionsNameTheReturnActionBehindThem(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, _ := returnExample(t, d)
	bob := addUser(t, d, 3, "bob")
	created := mustReturn(t, r, p1, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	if _, err := r.Edit(t.Context(), bob, created.ID, 1, EditPurchaseReturn{Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 3}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Void(t.Context(), bob, created.ID, 2); err != nil {
		t.Fatal(err)
	}

	got, total, err := p.Versions(t.Context(), p1, 0, 10)
	if err != nil || total != 4 || !slices.Equal(purchaseVersionNumbers(got), []int64{4, 3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 4, 3, 2, 1 of 4", purchaseVersionNumbers(got), total, err)
	}
	tests := []struct {
		name         string
		v            PurchaseVersion
		wantBy       *RecostBy
		from, to     string
		wantReturned int64
	}{
		{
			name:   "return void",
			v:      got[0],
			wantBy: &RecostBy{Resource: "returns", ResourceID: created.ID, Version: 3, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "return.void"}},
			from:   "3", to: "0", wantReturned: 0,
		},
		{
			name:   "return edit",
			v:      got[1],
			wantBy: &RecostBy{Resource: "returns", ResourceID: created.ID, Version: 2, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "return.edit"}},
			from:   "2", to: "3", wantReturned: 3,
		},
		{
			name:   "return create",
			v:      got[2],
			wantBy: &RecostBy{Resource: "returns", ResourceID: created.ID, Version: 1, Action: catalog.VersionAction{UserID: actor.UserID, Via: "session", Name: "return.create"}},
			from:   "0", to: "2", wantReturned: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.v.RecostBy != nil {
				tt.v.RecostBy.Action.At = tt.wantBy.Action.At
			}
			if tt.v.Action != nil || !reflect.DeepEqual(tt.v.RecostBy, tt.wantBy) {
				t.Errorf("action %+v, by %+v; want none, %+v", tt.v.Action, tt.v.RecostBy, tt.wantBy)
			}
			if l := tt.v.Purchase.Lines; len(l) != 1 || l[0].Quantity != 5 || l[0].Returned != tt.wantReturned || len(tt.v.Header) != 0 {
				t.Errorf("lines %+v, header changes %+v; want 5 units, %d returned, no header change", l, tt.v.Header, tt.wantReturned)
			}
			wantLines := []LineChange{{
				LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged,
				Fields: []FieldChange{{Field: "returned", Old: tt.from, New: tt.to}},
			}}
			if !reflect.DeepEqual(tt.v.Lines, wantLines) {
				t.Errorf("line changes = %+v, want %+v", tt.v.Lines, wantLines)
			}
		})
	}

	made := got[3]
	if made.RecostBy != nil {
		t.Errorf("version 1 by %+v, want none", made.RecostBy)
	}
}
