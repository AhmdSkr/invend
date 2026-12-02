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
			wantBy := &RecostBy{Resource: "purchases", ResourceID: p2, Version: 2, Action: catalog.VersionAction{UserID: 3, Via: "session", Name: "purchase.edit"}}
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
