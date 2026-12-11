package ledger

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// saleVersionNumbers are the versions' numbers, in order.
func saleVersionNumbers(versions []SaleVersion) []int64 {
	out := []int64{}
	for _, v := range versions {
		out = append(out, v.Sale.Version)
	}
	return out
}

func TestSaleVersionsNameTheActionBehindEachRecost(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)
	bob := addUser(t, d, 3, "bob")
	if _, err := p.Edit(t.Context(), bob, p2, edit(1, buy(1, 4, "12.00"))); err != nil {
		t.Fatal(err)
	}

	for i, sale := range sales {
		quantity := []int64{2, 3, 2}[i]
		t.Run(fmt.Sprintf("sale %d", i+1), func(t *testing.T) {
			got, total, err := s.Versions(t.Context(), sale.ID, 0, 10)
			if err != nil {
				t.Fatalf("Versions = %v", err)
			}
			if total != 2 || !slices.Equal(saleVersionNumbers(got), []int64{2, 1}) {
				t.Fatalf("versions %v of %d, want 2, 1 of 2", saleVersionNumbers(got), total)
			}
			for _, v := range got {
				if l := v.Sale.Lines; len(l) != 1 || l[0].LineNo != 1 || l[0].Quantity != quantity || l[0].UnitPrice != 1500 {
					t.Errorf("version %d lines = %+v, want line 1 of %d at 1500", v.Sale.Version, l, quantity)
				}
				if v.Sale.Total != quantity*1500 || len(v.Header) != 0 {
					t.Errorf("version %d total %d, header changes %+v; want %d and none", v.Sale.Version, v.Sale.Total, v.Header, quantity*1500)
				}
			}

			recosted := got[0]
			wantBy := &RecostBy{Resource: "purchases", ResourceID: p2, Version: 2, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "purchase.edit"}, IsCascade: true}
			if recosted.RecostBy != nil {
				recosted.RecostBy.Action.At = wantBy.Action.At
			}
			if recosted.Action != nil || !reflect.DeepEqual(recosted.RecostBy, wantBy) || recosted.Sale.LastChangedByID != 0 {
				t.Errorf("version 2 action %+v, re-costed by %+v, last changed by %d; want none, %+v, 0",
					recosted.Action, recosted.RecostBy, recosted.Sale.LastChangedByID, wantBy)
			}
			wantChanges := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged, Fields: []FieldChange{}, CostChanged: true}}
			if !reflect.DeepEqual(recosted.Lines, wantChanges) {
				t.Errorf("version 2 line changes = %+v, want %+v", recosted.Lines, wantChanges)
			}

			made := got[1]
			if made.Action == nil || made.Action.UserID != actor.UserID || made.Action.Name != "sale.create" || made.RecostBy != nil {
				t.Errorf("version 1 action %+v, re-costed by %+v; want sale.create by %d, none", made.Action, made.RecostBy, actor.UserID)
			}
			wantAdded := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineAdded, Fields: []FieldChange{}}}
			if !reflect.DeepEqual(made.Lines, wantAdded) {
				t.Errorf("version 1 line changes = %+v, want %+v", made.Lines, wantAdded)
			}
		})
	}
}

func TestASaleVersionCarriesNoCost(t *testing.T) {
	t.Parallel()
	_, p, s := openStore(t)
	p2, sales := workedExample(t, p, s)
	if _, err := p.Edit(t.Context(), actor, p2, edit(1, buy(1, 4, "12.00"))); err != nil {
		t.Fatal(err)
	}

	first, prev, latest, err := s.Version(t.Context(), sales[0].ID, 1)
	if err != nil || prev != nil || latest != 2 {
		t.Fatalf("Version 1 = previous %+v, latest %d, %v; want none before it, latest 2", prev, latest, err)
	}
	for _, c := range first.Lines {
		if c.CostChanged || len(c.Fields) != 0 {
			t.Errorf("version 1 line change %+v, want an added line with no field", c)
		}
	}
	types := []reflect.Type{
		reflect.TypeFor[SaleVersion](), reflect.TypeFor[Sale](), reflect.TypeFor[SaleLine](),
		reflect.TypeFor[LineChange](), reflect.TypeFor[FieldChange](), reflect.TypeFor[RecostBy](),
	}
	for _, typ := range types {
		for f := range typ.Fields() {
			if strings.Contains(strings.ToLower(f.Name), "cost") && f.Name != "CostChanged" && f.Name != "RecostBy" {
				t.Errorf("%s has a field %s", typ.Name(), f.Name)
			}
		}
	}
	if _, columns, _ := strings.Cut(saleVersionsSQL, "SELECT page.n"); strings.Contains(columns, "line_cost") {
		t.Error("sale_versions.sql reads line_cost out")
	}
}

func TestSaleVersionsShowASaleEditAsAnEditWithNoCost(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	bob := addUser(t, d, 3, "bob")
	if _, err := s.Edit(t.Context(), bob, sales[0].ID, editSale(1, sell(1, 1, "16.00"))); err != nil {
		t.Fatal(err)
	}

	got, total, err := s.Versions(t.Context(), sales[0].ID, 0, 10)
	if err != nil || total != 2 || !slices.Equal(saleVersionNumbers(got), []int64{2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 2, 1 of 2", saleVersionNumbers(got), total, err)
	}
	edited := got[0]
	if edited.Action == nil || edited.Action.UserID != 3 || edited.Action.Name != "sale.edit" || edited.RecostBy != nil {
		t.Errorf("version 2 action %+v, re-costed by %+v; want sale.edit by 3, none", edited.Action, edited.RecostBy)
	}
	if edited.Sale.LastChangedByID != 3 || len(edited.Header) != 0 {
		t.Errorf("version 2 last changed by %d, header changes %+v; want 3 and none", edited.Sale.LastChangedByID, edited.Header)
	}
	if len(edited.Lines) != 1 {
		t.Fatalf("version 2 line changes = %+v, want one", edited.Lines)
	}
	wantFields := []FieldChange{{Field: "quantity", Old: "2", New: "1"}, {Field: "unit_price", Old: "15.00", New: "16.00"}}
	if l := edited.Lines[0]; l.LineNo != 1 || l.ItemSKU != "A" || l.Kind != LineChanged || !reflect.DeepEqual(l.Fields, wantFields) {
		t.Errorf("version 2 line change = %+v, want line 1 of A changed in %+v", l, wantFields)
	}
	for _, v := range got {
		for _, c := range v.Lines {
			for _, f := range c.Fields {
				if strings.Contains(f.Field, "cost") {
					t.Errorf("version %d shows the field %+v", v.Sale.Version, f)
				}
			}
		}
	}
}

func TestARecostedSaleNamesTheSaleEditBehindIt(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	a, b := recostedSales(t, d)
	bob := addUser(t, d, 3, "bob")
	if _, err := s.Edit(t.Context(), bob, a, editSale(1, sell(1, 2, "15.00"))); err != nil {
		t.Fatal(err)
	}

	got, total, err := s.Versions(t.Context(), b, 0, 10)
	if err != nil || total != 2 || !slices.Equal(saleVersionNumbers(got), []int64{2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 2, 1 of 2", saleVersionNumbers(got), total, err)
	}
	recosted := got[0]
	wantBy := &RecostBy{Resource: "sales", ResourceID: a, Version: 2, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "sale.edit"}, IsCascade: true}
	if recosted.RecostBy != nil {
		recosted.RecostBy.Action.At = wantBy.Action.At
	}
	if recosted.Action != nil || !reflect.DeepEqual(recosted.RecostBy, wantBy) {
		t.Errorf("version 2 action %+v, re-costed by %+v; want none, %+v", recosted.Action, recosted.RecostBy, wantBy)
	}
	wantChanges := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged, Fields: []FieldChange{}, CostChanged: true}}
	if !reflect.DeepEqual(recosted.Lines, wantChanges) {
		t.Errorf("version 2 line changes = %+v, want %+v", recosted.Lines, wantChanges)
	}

	own, _, err := s.Versions(t.Context(), a, 0, 10)
	if err != nil || len(own) != 2 || own[0].RecostBy != nil || own[0].Action == nil || own[0].Action.Name != "sale.edit" {
		t.Errorf("the edited sale's versions = %+v, %v; want version 2 made by its own sale.edit and not re-costed", own, err)
	}
}

func TestSaleVersionsShowAVoidAsALastVersionWithNoCost(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	bob := addUser(t, d, 3, "bob")
	if _, err := s.Void(t.Context(), bob, sales[0].ID, 1); err != nil {
		t.Fatal(err)
	}

	got, total, err := s.Versions(t.Context(), sales[0].ID, 0, 10)
	if err != nil || total != 2 || !slices.Equal(saleVersionNumbers(got), []int64{2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 2, 1 of 2", saleVersionNumbers(got), total, err)
	}
	voided := got[0]
	if voided.Action == nil || voided.Action.UserID != 3 || voided.Action.Name != "sale.void" || voided.RecostBy != nil {
		t.Errorf("version 2 action %+v, re-costed by %+v; want sale.void by 3, none", voided.Action, voided.RecostBy)
	}
	if voided.Sale.VoidedAt.IsZero() || voided.Sale.LastChangedByID != 3 || len(voided.Sale.Lines) != 0 || voided.Sale.Total != 0 {
		t.Errorf("version 2 sale = %+v, want it voided by 3 with no live line and no total", voided.Sale)
	}
	if len(voided.Header) != 1 || voided.Header[0].Field != "voided_at" || voided.Header[0].Old != "" || voided.Header[0].New == "" {
		t.Errorf("version 2 header changes = %+v, want voided_at set", voided.Header)
	}
	wantLines := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineRemoved, Fields: []FieldChange{}}}
	if !reflect.DeepEqual(voided.Lines, wantLines) {
		t.Errorf("version 2 line changes = %+v, want %+v: the line removed and its cost not shown", voided.Lines, wantLines)
	}

	made := got[1]
	if !made.Sale.VoidedAt.IsZero() || len(made.Sale.Lines) != 1 || made.Sale.Total != 3000 {
		t.Errorf("version 1 sale = %+v, want it live with its one line, 2 at 1500", made.Sale)
	}
}

func TestASaleRecostedByAVoidNamesTheSaleVoidBehindIt(t *testing.T) {
	t.Parallel()
	d, p, s := openStore(t)
	_, sales := workedExample(t, p, s)
	bob := addUser(t, d, 3, "bob")
	if _, err := s.Void(t.Context(), bob, sales[0].ID, 1); err != nil {
		t.Fatal(err)
	}

	got, total, err := s.Versions(t.Context(), sales[1].ID, 0, 10)
	if err != nil || total != 2 || !slices.Equal(saleVersionNumbers(got), []int64{2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 2, 1 of 2", saleVersionNumbers(got), total, err)
	}
	recosted := got[0]
	wantBy := &RecostBy{Resource: "sales", ResourceID: sales[0].ID, Version: 2, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "sale.void"}, IsCascade: true}
	if recosted.RecostBy != nil {
		recosted.RecostBy.Action.At = wantBy.Action.At
	}
	if recosted.Action != nil || !reflect.DeepEqual(recosted.RecostBy, wantBy) {
		t.Errorf("version 2 action %+v, re-costed by %+v; want none, %+v", recosted.Action, recosted.RecostBy, wantBy)
	}
	wantChanges := []LineChange{{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged, Fields: []FieldChange{}, CostChanged: true}}
	if !reflect.DeepEqual(recosted.Lines, wantChanges) {
		t.Errorf("version 2 line changes = %+v, want %+v", recosted.Lines, wantChanges)
	}
	if !recosted.Sale.VoidedAt.IsZero() || len(recosted.Header) != 0 {
		t.Errorf("version 2 sale = %+v, header changes %+v; want it live with no header change", recosted.Sale, recosted.Header)
	}
}

func TestSaleVersionsNameTheRefundActionBehindThem(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	r := NewRefunds(d)
	second, _, _ := refundWorkedExample(t, d)
	bob := addUser(t, d, 3, "bob")
	created := mustRefund(t, r, second, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if _, err := r.Edit(t.Context(), bob, created.ID, 1, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 3}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Void(t.Context(), bob, created.ID, 2); err != nil {
		t.Fatal(err)
	}

	got, total, err := s.Versions(t.Context(), second, 0, 10)
	if err != nil || total != 4 || !slices.Equal(saleVersionNumbers(got), []int64{4, 3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 4, 3, 2, 1 of 4", saleVersionNumbers(got), total, err)
	}
	tests := []struct {
		name         string
		v            SaleVersion
		wantBy       *RecostBy
		from, to     string
		wantRefunded int64
	}{
		{
			name:   "refund void",
			v:      got[0],
			wantBy: &RecostBy{Resource: "refunds", ResourceID: created.ID, Version: 3, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "refund.void"}, ParentID: second},
			from:   "3", to: "0", wantRefunded: 0,
		},
		{
			name:   "refund edit",
			v:      got[1],
			wantBy: &RecostBy{Resource: "refunds", ResourceID: created.ID, Version: 2, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "refund.edit"}, ParentID: second},
			from:   "1", to: "3", wantRefunded: 3,
		},
		{
			name:   "refund create",
			v:      got[2],
			wantBy: &RecostBy{Resource: "refunds", ResourceID: created.ID, Version: 1, Action: catalog.VersionAction{UserID: actor.UserID, Via: "session", Name: "refund.create"}, ParentID: second},
			from:   "0", to: "1", wantRefunded: 1,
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
			if l := tt.v.Sale.Lines; len(l) != 1 || l[0].Quantity != 3 || l[0].Refunded != tt.wantRefunded || len(tt.v.Header) != 0 {
				t.Errorf("lines %+v, header changes %+v; want 3 units, %d refunded, no header change", l, tt.v.Header, tt.wantRefunded)
			}
			wantLines := []LineChange{{
				LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged,
				Fields: []FieldChange{{Field: "refunded", Old: tt.from, New: tt.to}},
			}}
			if !reflect.DeepEqual(tt.v.Lines, wantLines) {
				t.Errorf("line changes = %+v, want %+v", tt.v.Lines, wantLines)
			}
		})
	}
}

func TestSaleVersionsNameTheRefundThatReCostedALaterSale(t *testing.T) {
	t.Parallel()
	d, _, s := openStore(t)
	r := NewRefunds(d)
	second, third, _ := refundWorkedExample(t, d)
	created := mustRefundNow(t, d, second, NewRefundLine{SaleLineNo: 1, Quantity: 1})
	if _, err := r.Edit(t.Context(), actor, created.ID, 1, EditRefund{Lines: []NewRefundLine{{SaleLineNo: 1, Quantity: 2}}}); err != nil {
		t.Fatal(err)
	}

	got, _, err := s.Versions(t.Context(), third, 0, 10)
	if err != nil || len(got) != 2 {
		t.Fatalf("Versions = %d versions, %v; want 2", len(got), err)
	}
	wantBy := &RecostBy{Resource: "refunds", ResourceID: created.ID, Version: 2, Action: catalog.VersionAction{UserID: actor.UserID, Via: "session", Name: "refund.edit"}, ParentID: second, IsCascade: true}
	if got[0].RecostBy != nil {
		got[0].RecostBy.Action.At = wantBy.Action.At
	}
	if got[0].Action != nil || !reflect.DeepEqual(got[0].RecostBy, wantBy) {
		t.Errorf("version 2 action %+v, by %+v; want none, %+v", got[0].Action, got[0].RecostBy, wantBy)
	}
}
