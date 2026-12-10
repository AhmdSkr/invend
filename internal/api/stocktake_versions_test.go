package api

import (
	"net/http"
	"slices"
	"testing"
)

func TestStocktakeVersionsListEveryVersionWithItsActionAndCounts(t *testing.T) {
	s := newStocktakeShop(t)
	stocktake := s.stocktake(s.a, 0, 10, "5.00", "x")
	readJSON(t, s.sendJSON(http.MethodPut, stocktakePath(stocktake.ID), s.secret,
		oneStocktakeLine(s.a, 0, 11, "6.00", "x"), `"1"`))
	readJSON(t, s.sendJSON(http.MethodPost, stocktakePath(stocktake.ID)+"/void", s.secret, "", `"2"`))

	page := readVersionPage(t, s.fixture, stocktakePath(stocktake.ID)+"/versions", s.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Fatalf("versions = %v, want [3 2 1]", got)
	}
	tests := []struct {
		name                 string
		version              map[string]any
		action               string
		lineKind             string
		oldCounted, newCount any
		oldCost, newCost     any
	}{
		{"create", page.Items[2], "stocktake.create", "added", nil, 10.0, nil, "5.00"},
		{"edit", page.Items[1], "stocktake.edit", "changed", 10.0, 11.0, "5.00", "6.00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			action, _ := tt.version["action"].(map[string]any)
			if action["action"] != tt.action || tt.version["recost_by"] != nil {
				t.Errorf("version = %v, want action %s and no recost_by", tt.version, tt.action)
			}
			changes, _ := tt.version["changes"].(map[string]any)
			lines, _ := changes["lines"].([]any)
			if len(lines) != 1 {
				t.Fatalf("changed lines = %v, want one", changes["lines"])
			}
			line := lines[0].(map[string]any)
			if line["kind"] != tt.lineKind || line["expected"] != 0.0 ||
				line["old_counted"] != tt.oldCounted || line["new_counted"] != tt.newCount ||
				line["old_unit_cost"] != tt.oldCost || line["new_unit_cost"] != tt.newCost {
				t.Errorf("line change = %v", line)
			}
		})
	}

	t.Run("the edit changes the counted number and the unit cost, and the note stays", func(t *testing.T) {
		changes, _ := page.Items[1]["changes"].(map[string]any)
		line := changes["lines"].([]any)[0].(map[string]any)
		fields, _ := line["fields"].([]any)
		if len(fields) != 2 || fields[0].(map[string]any)["field"] != "counted" ||
			fields[1].(map[string]any)["field"] != "unit_cost" {
			t.Errorf("fields = %v, want the counted number and the unit cost", fields)
		}
		if header, _ := changes["header"].([]any); len(header) != 0 {
			t.Errorf("header = %v, want no change", header)
		}
	})
	t.Run("the void removes the line", func(t *testing.T) {
		changes, _ := page.Items[0]["changes"].(map[string]any)
		lines, _ := changes["lines"].([]any)
		if len(lines) != 1 {
			t.Fatalf("changed lines = %v, want one", changes["lines"])
		}
		line := lines[0].(map[string]any)
		if line["kind"] != "removed" || line["old_counted"] != 11.0 || line["new_counted"] != nil ||
			line["old_unit_cost"] != "6.00" || line["new_unit_cost"] != nil {
			t.Errorf("line change = %v, want the line removed from 11 at 6.00", line)
		}
	})
	t.Run("one version reads as the list shows it", func(t *testing.T) {
		one := readJSON(t, s.get(stocktakePath(stocktake.ID)+"/versions/2", s.secret))
		if one["version"] != 2.0 || one["voided_at"] != nil {
			t.Errorf("version 2 = %v", one)
		}
		voided := readJSON(t, s.get(stocktakePath(stocktake.ID)+"/versions/3", s.secret))
		if voided["voided_at"] == nil {
			t.Errorf("version 3 = %v, want it voided", voided)
		}
	})
}

func TestStocktakeVersionsNameTheActionBehindAReCost(t *testing.T) {
	s := newStocktakeShop(t)
	p := s.buy(s.a, 10, "5.00")
	stocktake := s.stocktake(s.a, 10, 12, "", "x")
	readJSON(t, s.sendJSON(http.MethodPut, purchasePath(p.ID), s.secret, oneLine(s.a, 10, "6.00"), `"1"`))

	page := readVersionPage(t, s.fixture, stocktakePath(stocktake.ID)+"/versions", s.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	recosted := page.Items[0]
	by, _ := recosted["recost_by"].(map[string]any)
	if recosted["action"] != nil || by["resource"] != "purchases" || by["resource_id"] != float64(p.ID) {
		t.Errorf("version 2 = %v, want no action and a re-cost by purchase %d", recosted, p.ID)
	}
	changes, _ := recosted["changes"].(map[string]any)
	if lines, _ := changes["lines"].([]any); len(lines) != 0 {
		t.Errorf("changed lines = %v, want none: the re-cost shows no cost", lines)
	}
}

func TestStocktakeVersionsPageBackwards(t *testing.T) {
	s := newStocktakeShop(t)
	stocktake := s.stocktake(s.a, 0, 1, "1.00", "x")
	readJSON(t, s.sendJSON(http.MethodPut, stocktakePath(stocktake.ID), s.secret,
		oneStocktakeLine(s.a, 0, 2, "1.00", "x"), `"1"`))
	readJSON(t, s.sendJSON(http.MethodPut, stocktakePath(stocktake.ID), s.secret,
		oneStocktakeLine(s.a, 0, 3, "1.00", "x"), `"2"`))

	got := []int64{}
	target := stocktakePath(stocktake.ID) + "/versions?limit=2"
	for pages := 0; target != ""; pages++ {
		if pages > 5 {
			t.Fatal("the pages never end")
		}
		page := readVersionPage(t, s.fixture, target, s.secret)
		got = append(got, versionNumbers(page.Items)...)
		target = page.Next
	}
	if !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("versions = %v, want [3 2 1]", got)
	}
}

func TestStocktakeVersionsAnswer404ForAnythingUnknown(t *testing.T) {
	s := newStocktakeShop(t)
	stocktake := s.stocktake(s.a, 0, 1, "1.00", "x")

	for _, target := range []string{
		"/api/v1/stocktakes/99/versions",
		"/api/v1/stocktakes/01/versions",
		"/api/v1/stocktakes/99/versions/1",
		stocktakePath(stocktake.ID) + "/versions/2",
		stocktakePath(stocktake.ID) + "/versions/0",
		stocktakePath(stocktake.ID) + "/versions/x",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}
