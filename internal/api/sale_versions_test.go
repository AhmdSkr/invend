package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// changedCostFields returns every changed field v names, at any depth, that
// speaks of a cost.
func changedCostFields(v any) []string {
	found := []string{}
	switch v := v.(type) {
	case map[string]any:
		for key, child := range v {
			if field, ok := child.(string); ok && key == "field" && strings.Contains(field, "cost") {
				found = append(found, field)
			}
			found = append(found, changedCostFields(child)...)
		}
	case []any:
		for _, child := range v {
			found = append(found, changedCostFields(child)...)
		}
	}
	return found
}

func TestSaleVersionsNameTheActionBehindAReCost(t *testing.T) {
	w := newWorked(t)
	sale := w.sales[2]
	readJSON(t, w.sendJSON(http.MethodPut, purchasePath(w.p2.ID), w.secret, oneLine(w.a, 4, "12.00"), `"1"`))

	page := readVersionPage(t, w.fixture, salePath(sale.ID)+"/versions", w.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	recosted := page.Items[0]
	if recosted["action"] != nil {
		t.Errorf("action = %v, want null on a re-cost", recosted["action"])
	}
	by, _ := recosted["recost_by"].(map[string]any)
	byAction, _ := by["action"].(map[string]any)
	isP2Edit := by["resource"] == "purchases" && by["resource_id"] == float64(w.p2.ID) && by["version"] == 2.0
	if !isP2Edit || byAction["action"] != "purchase.edit" || byAction["user_id"] != float64(w.root().ID) {
		t.Errorf("recost_by = %v, want purchase %d's edit at version 2", recosted["recost_by"], w.p2.ID)
	}
	changes, _ := recosted["changes"].(map[string]any)
	lines, _ := changes["lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("changed lines = %v, want one", changes["lines"])
	}
	line := lines[0].(map[string]any)
	fields, _ := line["fields"].([]any)
	if line["kind"] != "changed" || line["cost_changed"] != true || len(fields) != 0 {
		t.Errorf("line change = %v, want changed, cost_changed and no fields", line)
	}
	if recosted["total"] != "40.00" || recosted["version"] != 2.0 {
		t.Errorf("version 2 = %v, want the sale's total and version 2", recosted)
	}

	created := page.Items[1]
	createdAction, _ := created["action"].(map[string]any)
	if createdAction["action"] != "sale.create" || created["recost_by"] != nil {
		t.Errorf("version 1: action %v and recost_by %v, want sale.create and null", created["action"], created["recost_by"])
	}

	one := readJSON(t, w.get(salePath(sale.ID)+"/versions/2", w.secret))
	if one["recost_by"] == nil || one["action"] != nil {
		t.Errorf("version 2 = %v, want it as the list shows it", one)
	}
}

func TestSaleVersionsNeverShowACost(t *testing.T) {
	w := newWorked(t)
	readJSON(t, w.sendJSON(http.MethodPut, purchasePath(w.p2.ID), w.secret, oneLine(w.a, 4, "12.00"), `"1"`))

	for _, sale := range w.sales {
		page := readVersionPage(t, w.fixture, salePath(sale.ID)+"/versions", w.secret)
		bodies := []any{}
		for _, v := range page.Items {
			bodies = append(bodies, v)
		}
		bodies = append(bodies, readJSON(t, w.get(salePath(sale.ID)+"/versions/1", w.secret)))
		// cost_changed says only that a cost changed, and recost_by who
		// changed it.
		keys := slices.DeleteFunc(costKeys(bodies), func(key string) bool {
			return key == "cost_changed" || key == "recost_by"
		})
		if got := append(keys, changedCostFields(bodies)...); len(got) != 0 {
			t.Errorf("sale %d versions carry %v", sale.ID, got)
		}
	}
}

func TestSaleVersionsAnswer404ForAnythingUnknown(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 1, "1.00")
	sale := s.sell(s.a, 1, "2.00")

	for _, target := range []string{
		"/api/v1/sales/99/versions",
		"/api/v1/sales/01/versions",
		"/api/v1/sales/99/versions/1",
		salePath(sale.ID) + "/versions/2",
		salePath(sale.ID) + "/versions/0",
		salePath(sale.ID) + "/versions/x",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}
