package api

import (
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// recost changes purchase p's one line to cost through the store, at its
// current version, and returns it.
func (s shop) recost(p ledger.Purchase, cost string) ledger.Purchase {
	s.t.Helper()
	cur, err := s.purchases.Get(s.t.Context(), p.ID)
	if err != nil {
		s.t.Fatal(err)
	}
	l := cur.Lines[0]
	edited, err := s.purchases.Edit(s.t.Context(), s.actor(), p.ID, ledger.PurchaseEdit{
		Version: cur.Version,
		Purchase: ledger.NewPurchase{
			Lines: []ledger.NewLine{{ItemID: l.ItemID, Quantity: l.Quantity, UnitCost: cost}},
		},
	})
	if err != nil {
		s.t.Fatalf("edit purchase: %v", err)
	}
	return edited
}

func TestPurchaseVersionsShowCreateEditAndVoid(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 3, "10.00")
	readJSON(t, s.sendJSON(http.MethodPut, purchasePath(p.ID), s.secret, oneLine(s.a, 3, "12.00"), `"1"`))
	readJSON(t, s.sendJSON(http.MethodPost, purchasePath(p.ID)+"/void", s.secret, "", `"2"`))

	page := readVersionPage(t, s.fixture, purchasePath(p.ID)+"/versions", s.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Fatalf("versions = %v, want [3 2 1]", got)
	}
	wantActions := []string{"purchase.void", "purchase.edit", "purchase.create"}
	wantTotals := []string{"0.00", "36.00", "30.00"}
	for i, v := range page.Items {
		action, _ := v["action"].(map[string]any)
		if action["action"] != wantActions[i] || action["user_id"] != float64(s.root().ID) {
			t.Errorf("version %v: action = %v, want %s by root", v["version"], v["action"], wantActions[i])
		}
		if v["recost_by"] != nil || v["total"] != wantTotals[i] || v["id"] != float64(p.ID) || v["updated_at"] == nil {
			t.Errorf("version %v = %v, want recost_by null and total %s", v["version"], v, wantTotals[i])
		}
	}

	line := map[string]any{"line_no": 1.0, "item_id": float64(s.a.ID), "item_sku": "A-1", "item_name": "Apple"}
	with := func(extra map[string]any) map[string]any {
		out := maps.Clone(line)
		maps.Copy(out, extra)
		return out
	}
	wantChanges := []map[string]any{
		{
			"header": []any{map[string]any{"field": "voided_at", "old": nil, "new": page.Items[0]["voided_at"]}},
			"lines":  []any{with(map[string]any{"kind": "removed", "fields": []any{}})},
		},
		{
			"header": []any{},
			"lines": []any{with(map[string]any{"kind": "changed", "fields": []any{
				map[string]any{"field": "unit_cost", "old": "10.00", "new": "12.00"},
			}})},
		},
		{
			"header": []any{},
			"lines":  []any{with(map[string]any{"kind": "added", "fields": []any{}})},
		},
	}
	for i, v := range page.Items {
		if !reflect.DeepEqual(v["changes"], wantChanges[i]) {
			t.Errorf("version %v changes = %v, want %v", v["version"], v["changes"], wantChanges[i])
		}
	}

	one := readJSON(t, s.get(purchasePath(p.ID)+"/versions/2", s.secret))
	if fmt.Sprint(one) != fmt.Sprint(page.Items[1]) {
		t.Errorf("version 2 = %v, want what the list shows, %v", one, page.Items[1])
	}
}

func TestPurchaseVersionsPageByTheLastVersionSeen(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 3, "1.00")
	for _, cost := range []string{"2.00", "3.00", "4.00", "5.00"} {
		s.recost(p, cost)
	}

	var got []int64
	target := purchasePath(p.ID) + "/versions?limit=2"
	for pages := 0; target != ""; pages++ {
		if pages > 5 {
			t.Fatal("the pages never end")
		}
		page := readVersionPage(t, s.fixture, target, s.secret)
		if len(page.Items) > 2 {
			t.Fatalf("page of %d, want at most 2", len(page.Items))
		}
		got = append(got, versionNumbers(page.Items)...)
		target = page.Next
		if pages == 0 {
			// A version recorded between pages is above the cursor, so it
			// shifts nothing.
			s.recost(p, "6.00")
		}
	}
	if !slices.Equal(got, []int64{5, 4, 3, 2, 1}) {
		t.Errorf("versions over every page = %v, want [5 4 3 2 1]", got)
	}
}

func TestPurchaseVersionsAnswer404ForAnythingUnknown(t *testing.T) {
	s := newShop(t)
	p := s.buy(s.a, 1, "1.00")

	for _, target := range []string{
		"/api/v1/purchases/99/versions",
		"/api/v1/purchases/01/versions",
		"/api/v1/purchases/99/versions/1",
		purchasePath(p.ID) + "/versions/2",
		purchasePath(p.ID) + "/versions/0",
		purchasePath(p.ID) + "/versions/01",
		purchasePath(p.ID) + "/versions/x",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}
