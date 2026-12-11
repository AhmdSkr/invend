package ledger

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// refundVersionNumbers are the versions' numbers, in order.
func refundVersionNumbers(versions []RefundVersion) []int64 {
	out := []int64{}
	for _, v := range versions {
		out = append(out, v.Refund.Version)
	}
	return out
}

// refundEditedAndVoided stores the refunds' worked example and a refund of 1
// unit of its second sale with a note, made by the actor, raised to 2 units
// by bob, user 3, and voided by the actor. It returns the refund's ID.
func refundEditedAndVoided(t *testing.T) (*Refunds, int64) {
	t.Helper()
	d, _, _ := openStore(t)
	r := NewRefunds(d)
	second, _, _ := refundWorkedExample(t, d)
	created, _, err := r.Create(t.Context(), actor, "", NewRefund{
		SaleID: second, Note: "damaged", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	bob := addUser(t, d, 3, "bob")
	if _, err := r.Edit(t.Context(), bob, created.ID, 1, EditRefund{Note: "damaged", Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Void(t.Context(), actor, created.ID, 2); err != nil {
		t.Fatal(err)
	}
	return r, created.ID
}

func TestRefundVersionsShowACreateAnEditAndAVoid(t *testing.T) {
	t.Parallel()
	r, id := refundEditedAndVoided(t)

	got, total, err := r.Versions(t.Context(), id, 0, 10)
	if err != nil || total != 3 || !slices.Equal(refundVersionNumbers(got), []int64{3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 3, 2, 1 of 3", refundVersionNumbers(got), total, err)
	}
	for _, v := range got {
		if v.By != nil || v.Refund.ID != id || v.Refund.Note != "damaged" || v.Refund.MadeByID != actor.UserID {
			t.Errorf("version %d = %+v, by %+v; want refund %d noted damaged, made by %d, by no sale",
				v.Refund.Version, v.Refund, v.By, id, actor.UserID)
		}
	}

	t.Run("void", func(t *testing.T) {
		voided := got[0]
		if voided.Action == nil || voided.Action.UserID != actor.UserID || voided.Action.Name != "refund.void" {
			t.Errorf("version 3 action = %+v, want refund.void by %d", voided.Action, actor.UserID)
		}
		if voided.Refund.VoidedAt.IsZero() || len(voided.Refund.Lines) != 0 || voided.Refund.Total != 0 {
			t.Errorf("version 3 refund = %+v, want it voided with no live line and no total", voided.Refund)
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
		if edited.Action == nil || edited.Action.UserID != 3 || edited.Action.Name != "refund.edit" {
			t.Errorf("version 2 action = %+v, want refund.edit by 3", edited.Action)
		}
		wantLine := RefundLine{LineNo: 1, SaleLineNo: 1, ItemID: 1, Quantity: 2, UnitPrice: 1500, LineTotal: 3000, Version: 2}
		if !edited.Refund.VoidedAt.IsZero() || edited.Refund.Total != 3000 || !slices.Equal(edited.Refund.Lines, []RefundLine{wantLine}) {
			t.Errorf("version 2 refund = %+v, want it live with 2 units at 1500", edited.Refund)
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
		if made.Action == nil || made.Action.UserID != actor.UserID || made.Action.Name != "refund.create" {
			t.Errorf("version 1 action = %+v, want refund.create by %d", made.Action, actor.UserID)
		}
		wantLine := RefundLine{LineNo: 1, SaleLineNo: 1, ItemID: 1, Quantity: 1, UnitPrice: 1500, LineTotal: 1500, Version: 1}
		if made.Refund.Total != 1500 || !slices.Equal(made.Refund.Lines, []RefundLine{wantLine}) || len(made.Header) != 0 {
			t.Errorf("version 1 refund = %+v, header changes %+v; want 1 unit at 1500 and no change", made.Refund, made.Header)
		}
		wantLines := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineAdded, Fields: []FieldChange{}}}
		if !reflect.DeepEqual(made.Lines, wantLines) {
			t.Errorf("version 1 line changes = %+v, want %+v", made.Lines, wantLines)
		}
	})
}

func TestRefundVersionsPage(t *testing.T) {
	t.Parallel()
	r, id := refundEditedAndVoided(t)

	t.Run("by offset", func(t *testing.T) {
		got, total, err := r.Versions(t.Context(), id, 1, 1)
		if err != nil || total != 3 || !slices.Equal(refundVersionNumbers(got), []int64{2}) {
			t.Errorf("Versions = %v of %d, %v; want version 2 of 3", refundVersionNumbers(got), total, err)
		}
	})
	t.Run("before a version", func(t *testing.T) {
		got, err := r.VersionsBefore(t.Context(), id, 3, 10)
		if err != nil || !slices.Equal(refundVersionNumbers(got), []int64{2, 1}) {
			t.Errorf("VersionsBefore 3 = %v, %v; want versions 2, 1", refundVersionNumbers(got), err)
		}
	})
	t.Run("from the newest", func(t *testing.T) {
		got, err := r.VersionsBefore(t.Context(), id, 0, 1)
		if err != nil || !slices.Equal(refundVersionNumbers(got), []int64{3}) {
			t.Errorf("VersionsBefore 0 = %v, %v; want version 3", refundVersionNumbers(got), err)
		}
	})
}

func TestRefundVersionReadsAVersionAndTheOneBefore(t *testing.T) {
	t.Parallel()
	r, id := refundEditedAndVoided(t)

	t.Run("a later version", func(t *testing.T) {
		cur, prev, latest, err := r.Version(t.Context(), id, 2)
		if err != nil || cur.Refund.Version != 2 || prev == nil || prev.Refund.Version != 1 || latest != 3 {
			t.Errorf("Version 2 = %+v, previous %+v, latest %d, %v; want 2, 1 before it, latest 3", cur.Refund, prev, latest, err)
		}
	})
	t.Run("the first version", func(t *testing.T) {
		cur, prev, latest, err := r.Version(t.Context(), id, 1)
		if err != nil || cur.Refund.Version != 1 || prev != nil || latest != 3 {
			t.Errorf("Version 1 = %+v, previous %+v, latest %d, %v; want 1, none before it, latest 3", cur.Refund, prev, latest, err)
		}
	})
	for _, n := range []int64{0, 4} {
		if _, _, _, err := r.Version(t.Context(), id, n); !errors.Is(err, ErrNoVersion) {
			t.Errorf("Version %d = %v, want ErrNoVersion", n, err)
		}
	}
}

func TestRefundVersionsOfAnUnknownRefundAreErrNoRefund(t *testing.T) {
	t.Parallel()
	d, _, _ := openStore(t)
	r := NewRefunds(d)

	t.Run("versions", func(t *testing.T) {
		if _, _, err := r.Versions(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoRefund) {
			t.Errorf("Versions = %v, want ErrNoRefund", err)
		}
	})
	t.Run("versions before", func(t *testing.T) {
		if _, err := r.VersionsBefore(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoRefund) {
			t.Errorf("VersionsBefore = %v, want ErrNoRefund", err)
		}
	})
	t.Run("version", func(t *testing.T) {
		if _, _, _, err := r.Version(t.Context(), 99, 1); !errors.Is(err, ErrNoRefund) {
			t.Errorf("Version = %v, want ErrNoRefund", err)
		}
	})
}

func TestRefundVersionsNameTheSaleVoidAndRestoreBehindThem(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	rs := refundSecondSale(t, d)
	r := NewRefunds(d)
	bob := addUser(t, d, 3, "bob")
	if _, err := s.Void(t.Context(), bob, rs.second, 4); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Restore(t.Context(), bob, rs.second, 5); err != nil {
		t.Fatal(err)
	}

	got, total, err := r.Versions(t.Context(), rs.live.ID, 0, 10)
	if err != nil || total != 3 || !slices.Equal(refundVersionNumbers(got), []int64{3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 3, 2, 1 of 3", refundVersionNumbers(got), total, err)
	}
	tests := []struct {
		name       string
		v          RefundVersion
		wantBy     *RecostBy
		isVoided   bool
		wantHeader []string
		wantKind   string
	}{
		{
			name:     "restored by the sale's restore",
			v:        got[0],
			wantBy:   &RecostBy{Resource: "sales", ResourceID: rs.second, Version: 6, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "sale.restore"}},
			wantKind: LineChanged,
		},
		{
			name:     "voided by the sale's void",
			v:        got[1],
			wantBy:   &RecostBy{Resource: "sales", ResourceID: rs.second, Version: 5, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "sale.void"}},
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
			if !tt.v.Refund.VoidedAt.IsZero() != tt.isVoided {
				t.Errorf("refund voided at %v, want voided %t", tt.v.Refund.VoidedAt, tt.isVoided)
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
	if made.Action == nil || made.Action.Name != "refund.create" || made.By != nil {
		t.Errorf("version 1 action %+v, by %+v; want refund.create and no sale", made.Action, made.By)
	}
}

func TestARefundVersionCarriesNoCost(t *testing.T) {
	t.Parallel()
	r, id := refundEditedAndVoided(t)

	got, _, err := r.Versions(t.Context(), id, 0, 10)
	if err != nil {
		t.Fatalf("Versions = %v", err)
	}
	for _, v := range got {
		for _, c := range v.Lines {
			for _, f := range c.Fields {
				if strings.Contains(f.Field, "cost") {
					t.Errorf("version %d shows the field %+v", v.Refund.Version, f)
				}
			}
		}
	}
	types := []reflect.Type{reflect.TypeFor[RefundVersion](), reflect.TypeFor[Refund](), reflect.TypeFor[RefundLine]()}
	for _, typ := range types {
		for f := range typ.Fields() {
			if strings.Contains(strings.ToLower(f.Name), "cost") {
				t.Errorf("%s has a field %s", typ.Name(), f.Name)
			}
		}
	}
	if _, columns, _ := strings.Cut(refundVersionsSQL, "SELECT page.n"); strings.Contains(columns, "cost") {
		t.Error("refund_versions.sql reads a cost out")
	}
}
