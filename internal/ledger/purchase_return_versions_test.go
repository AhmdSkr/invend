package ledger

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// purchaseReturnVersionNumbers are the versions' numbers, in order.
func purchaseReturnVersionNumbers(versions []PurchaseReturnVersion) []int64 {
	out := []int64{}
	for _, v := range versions {
		out = append(out, v.PurchaseReturn.Version)
	}
	return out
}

// returnEditedAndVoided stores the returns' worked example and a return of 1
// unit of its first purchase with a note, made by the actor, raised to 2
// units by bob, user 3, and voided by the actor. It returns the return's ID.
func returnEditedAndVoided(t *testing.T) (*PurchaseReturns, int64) {
	t.Helper()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)
	p1, _, _ := returnExample(t, d)
	created, _, err := r.Create(t.Context(), actor, "", NewPurchaseReturn{
		PurchaseID: p1, Note: "damaged", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bob := addUser(t, d, 3, "bob")
	edit := EditPurchaseReturn{Note: "damaged", Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 2}}}
	if _, err := r.Edit(t.Context(), bob, created.ID, 1, edit); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Void(t.Context(), actor, created.ID, 2); err != nil {
		t.Fatal(err)
	}
	return r, created.ID
}

func TestPurchaseReturnVersionsShowACreateAnEditAndAVoid(t *testing.T) {
	t.Parallel()
	r, id := returnEditedAndVoided(t)

	got, total, err := r.Versions(t.Context(), id, 0, 10)
	if err != nil || total != 3 || !slices.Equal(purchaseReturnVersionNumbers(got), []int64{3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 3, 2, 1 of 3", purchaseReturnVersionNumbers(got), total, err)
	}
	for _, v := range got {
		if v.By != nil || v.PurchaseReturn.ID != id || v.PurchaseReturn.Note != "damaged" || v.PurchaseReturn.MadeByID != actor.UserID {
			t.Errorf("version %d = %+v, by %+v; want return %d noted damaged, made by %d, by no purchase",
				v.PurchaseReturn.Version, v.PurchaseReturn, v.By, id, actor.UserID)
		}
	}

	t.Run("void", func(t *testing.T) {
		voided := got[0]
		if voided.Action == nil || voided.Action.UserID != actor.UserID || voided.Action.Name != "return.void" {
			t.Errorf("version 3 action = %+v, want return.void by %d", voided.Action, actor.UserID)
		}
		if voided.PurchaseReturn.VoidedAt.IsZero() || len(voided.PurchaseReturn.Lines) != 0 || voided.PurchaseReturn.Total != 0 {
			t.Errorf("version 3 return = %+v, want it voided with no live line and no total", voided.PurchaseReturn)
		}
		if len(voided.Header) != 1 || voided.Header[0].Field != "voided_at" || voided.Header[0].Old != "" || voided.Header[0].New == "" {
			t.Errorf("version 3 header changes = %+v, want voided_at set", voided.Header)
		}
		wantLines := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineRemoved, Fields: []FieldChange{}}}
		if !reflect.DeepEqual(voided.Lines, wantLines) {
			t.Errorf("version 3 line changes = %+v, want %+v", voided.Lines, wantLines)
		}
	})

	t.Run("edit", func(t *testing.T) {
		edited := got[1]
		if edited.Action == nil || edited.Action.UserID != 3 || edited.Action.Name != "return.edit" {
			t.Errorf("version 2 action = %+v, want return.edit by 3", edited.Action)
		}
		wantLine := PurchaseReturnLine{LineNo: 1, PurchaseLineNo: 1, ItemID: 1, Quantity: 2, UnitCost: 10, LineTotal: 20, Version: 2}
		if !edited.PurchaseReturn.VoidedAt.IsZero() || edited.PurchaseReturn.Total != 20 ||
			!slices.Equal(edited.PurchaseReturn.Lines, []PurchaseReturnLine{wantLine}) {
			t.Errorf("version 2 return = %+v, want it live with 2 units at 10", edited.PurchaseReturn)
		}
		if len(edited.Header) != 0 {
			t.Errorf("version 2 header changes = %+v, want none", edited.Header)
		}
		wantLines := []LineChange{{
			LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged,
			Fields: []FieldChange{{Field: "quantity", Old: "1", New: "2"}},
		}}
		if !reflect.DeepEqual(edited.Lines, wantLines) {
			t.Errorf("version 2 line changes = %+v, want %+v", edited.Lines, wantLines)
		}
	})

	t.Run("create", func(t *testing.T) {
		made := got[2]
		if made.Action == nil || made.Action.UserID != actor.UserID || made.Action.Name != "return.create" {
			t.Errorf("version 1 action = %+v, want return.create by %d", made.Action, actor.UserID)
		}
		wantLine := PurchaseReturnLine{LineNo: 1, PurchaseLineNo: 1, ItemID: 1, Quantity: 1, UnitCost: 10, LineTotal: 10, Version: 1}
		if made.PurchaseReturn.Total != 10 || !slices.Equal(made.PurchaseReturn.Lines, []PurchaseReturnLine{wantLine}) || len(made.Header) != 0 {
			t.Errorf("version 1 return = %+v, header changes %+v; want 1 unit at 10 and no change", made.PurchaseReturn, made.Header)
		}
		wantLines := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineAdded, Fields: []FieldChange{}}}
		if !reflect.DeepEqual(made.Lines, wantLines) {
			t.Errorf("version 1 line changes = %+v, want %+v", made.Lines, wantLines)
		}
	})
}

func TestPurchaseReturnVersionsPage(t *testing.T) {
	t.Parallel()
	r, id := returnEditedAndVoided(t)

	t.Run("by offset", func(t *testing.T) {
		got, total, err := r.Versions(t.Context(), id, 1, 1)
		if err != nil || total != 3 || !slices.Equal(purchaseReturnVersionNumbers(got), []int64{2}) {
			t.Errorf("Versions = %v of %d, %v; want version 2 of 3", purchaseReturnVersionNumbers(got), total, err)
		}
	})
	t.Run("before a version", func(t *testing.T) {
		got, err := r.VersionsBefore(t.Context(), id, 3, 10)
		if err != nil || !slices.Equal(purchaseReturnVersionNumbers(got), []int64{2, 1}) {
			t.Errorf("VersionsBefore 3 = %v, %v; want versions 2, 1", purchaseReturnVersionNumbers(got), err)
		}
	})
	t.Run("from the newest", func(t *testing.T) {
		got, err := r.VersionsBefore(t.Context(), id, 0, 1)
		if err != nil || !slices.Equal(purchaseReturnVersionNumbers(got), []int64{3}) {
			t.Errorf("VersionsBefore 0 = %v, %v; want version 3", purchaseReturnVersionNumbers(got), err)
		}
	})
}

func TestPurchaseReturnVersionReadsAVersionAndTheOneBefore(t *testing.T) {
	t.Parallel()
	r, id := returnEditedAndVoided(t)

	t.Run("a later version", func(t *testing.T) {
		cur, prev, latest, err := r.Version(t.Context(), id, 2)
		if err != nil || cur.PurchaseReturn.Version != 2 || prev == nil || prev.PurchaseReturn.Version != 1 || latest != 3 {
			t.Errorf("Version 2 = %+v, previous %+v, latest %d, %v; want 2, 1 before it, latest 3", cur.PurchaseReturn, prev, latest, err)
		}
	})
	t.Run("the first version", func(t *testing.T) {
		cur, prev, latest, err := r.Version(t.Context(), id, 1)
		if err != nil || cur.PurchaseReturn.Version != 1 || prev != nil || latest != 3 {
			t.Errorf("Version 1 = %+v, previous %+v, latest %d, %v; want 1, none before it, latest 3", cur.PurchaseReturn, prev, latest, err)
		}
	})
	for _, n := range []int64{0, 4} {
		if _, _, _, err := r.Version(t.Context(), id, n); !errors.Is(err, ErrNoVersion) {
			t.Errorf("Version %d = %v, want ErrNoVersion", n, err)
		}
	}
}

func TestPurchaseReturnVersionsOfAnUnknownReturnAreErrNoPurchaseReturn(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewPurchaseReturns(d)

	t.Run("versions", func(t *testing.T) {
		if _, _, err := r.Versions(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoPurchaseReturn) {
			t.Errorf("Versions = %v, want ErrNoPurchaseReturn", err)
		}
	})
	t.Run("versions before", func(t *testing.T) {
		if _, err := r.VersionsBefore(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoPurchaseReturn) {
			t.Errorf("VersionsBefore = %v, want ErrNoPurchaseReturn", err)
		}
	})
	t.Run("version", func(t *testing.T) {
		if _, _, _, err := r.Version(t.Context(), 99, 1); !errors.Is(err, ErrNoPurchaseReturn) {
			t.Errorf("Version = %v, want ErrNoPurchaseReturn", err)
		}
	})
}

func TestPurchaseReturnVersionsNameThePurchaseVoidAndRestoreBehindThem(t *testing.T) {
	t.Parallel()
	d, p, _ := openStore(t)
	rp := returnFirstPurchase(t, d)
	r := NewPurchaseReturns(d)
	bob := addUser(t, d, 3, "bob")
	if _, err := p.Void(t.Context(), bob, rp.p1, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Restore(t.Context(), bob, rp.p1, 5); err != nil {
		t.Fatal(err)
	}

	got, total, err := r.Versions(t.Context(), rp.live.ID, 0, 10)
	if err != nil || total != 3 || !slices.Equal(purchaseReturnVersionNumbers(got), []int64{3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 3, 2, 1 of 3", purchaseReturnVersionNumbers(got), total, err)
	}
	tests := []struct {
		name     string
		v        PurchaseReturnVersion
		wantBy   *RecostBy
		isVoided bool
		wantKind string
	}{
		{
			name:     "restored by the purchase's restore",
			v:        got[0],
			wantBy:   &RecostBy{Resource: "purchases", ResourceID: rp.p1, Version: 6, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "purchase.restore"}},
			wantKind: LineChanged,
		},
		{
			name:     "voided by the purchase's void",
			v:        got[1],
			wantBy:   &RecostBy{Resource: "purchases", ResourceID: rp.p1, Version: 5, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "purchase.void"}},
			isVoided: true,
			wantKind: LineRemoved,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.v.By != nil {
				tt.v.By.Action.At = tt.wantBy.Action.At
			}
			if tt.v.Action != nil || !reflect.DeepEqual(tt.v.By, tt.wantBy) {
				t.Errorf("action %+v, by %+v; want none, %+v", tt.v.Action, tt.v.By, tt.wantBy)
			}
			if !tt.v.PurchaseReturn.VoidedAt.IsZero() != tt.isVoided {
				t.Errorf("return voided at %v, want voided %t", tt.v.PurchaseReturn.VoidedAt, tt.isVoided)
			}
			if len(tt.v.Header) != 1 || tt.v.Header[0].Field != "voided_at" {
				t.Errorf("header changes = %+v, want voided_at", tt.v.Header)
			}
			wantLines := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: tt.wantKind, Fields: []FieldChange{}}}
			if !reflect.DeepEqual(tt.v.Lines, wantLines) {
				t.Errorf("line changes = %+v, want %+v", tt.v.Lines, wantLines)
			}
		})
	}

	made := got[2]
	if made.Action == nil || made.Action.Name != "return.create" || made.By != nil {
		t.Errorf("version 1 action %+v, by %+v; want return.create and no purchase", made.Action, made.By)
	}
}

func TestAPurchaseReturnVersionChangesNoCost(t *testing.T) {
	t.Parallel()
	r, id := returnEditedAndVoided(t)

	got, _, err := r.Versions(t.Context(), id, 0, 10)
	if err != nil {
		t.Fatalf("Versions = %v", err)
	}
	for _, v := range got {
		changes := slices.Clone(v.Header)
		for _, c := range v.Lines {
			changes = append(changes, c.Fields...)
		}
		for _, f := range changes {
			if strings.Contains(f.Field, "cost") {
				t.Errorf("version %d shows the field %+v", v.PurchaseReturn.Version, f)
			}
		}
	}
}
