package api

import (
	"net/http"
	"slices"
	"testing"
)

func TestWasteVersionsListEveryVersionWithItsActionAndLineCosts(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 10, "5.00")
	waste := s.waste(s.a, 2, "x")
	readJSON(t, s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.a, 3, "x"), `"1"`))
	readJSON(t, s.sendJSON(http.MethodPost, wastePath(waste.ID)+"/void", s.secret, "", `"2"`))

	page := readVersionPage(t, s.fixture, wastePath(waste.ID)+"/versions", s.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Fatalf("versions = %v, want [3 2 1]", got)
	}
	tests := []struct {
		name      string
		version   map[string]any
		action    string
		total     string
		lineKind  string
		old, next any
	}{
		{"create", page.Items[2], "waste.create", "10.00", "added", nil, "10.00"},
		{"edit", page.Items[1], "waste.edit", "15.00", "changed", "10.00", "15.00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			action, _ := tt.version["action"].(map[string]any)
			if action["action"] != tt.action || tt.version["recost_by"] != nil || tt.version["total_cost"] != tt.total {
				t.Errorf("version = %v, want action %s, no recost_by and total_cost %s", tt.version, tt.action, tt.total)
			}
			changes, _ := tt.version["changes"].(map[string]any)
			lines, _ := changes["lines"].([]any)
			if len(lines) != 1 {
				t.Fatalf("changed lines = %v, want one", changes["lines"])
			}
			line := lines[0].(map[string]any)
			if line["kind"] != tt.lineKind || line["old_cost"] != tt.old || line["new_cost"] != tt.next {
				t.Errorf("line change = %v, want %s from %v to %v", line, tt.lineKind, tt.old, tt.next)
			}
		})
	}

	t.Run("the edit changes the quantity and the note stays", func(t *testing.T) {
		changes, _ := page.Items[1]["changes"].(map[string]any)
		line := changes["lines"].([]any)[0].(map[string]any)
		fields, _ := line["fields"].([]any)
		if len(fields) != 1 || fields[0].(map[string]any)["field"] != "quantity" {
			t.Errorf("fields = %v, want the quantity", fields)
		}
		if header, _ := changes["header"].([]any); len(header) != 0 {
			t.Errorf("header = %v, want no change", header)
		}
	})
	t.Run("one version reads as the list shows it", func(t *testing.T) {
		one := readJSON(t, s.get(wastePath(waste.ID)+"/versions/2", s.secret))
		if one["version"] != 2.0 || one["total_cost"] != "15.00" || one["voided_at"] != nil {
			t.Errorf("version 2 = %v", one)
		}
		voided := readJSON(t, s.get(wastePath(waste.ID)+"/versions/3", s.secret))
		if voided["voided_at"] == nil {
			t.Errorf("version 3 = %v, want it voided", voided)
		}
	})
}

func TestWasteVersionsNameTheActionBehindAReCost(t *testing.T) {
	s := newWasteShop(t)
	p := s.buy(s.a, 10, "5.00")
	waste := s.waste(s.a, 2, "x")
	readJSON(t, s.sendJSON(http.MethodPut, purchasePath(p.ID), s.secret, oneLine(s.a, 10, "6.00"), `"1"`))

	page := readVersionPage(t, s.fixture, wastePath(waste.ID)+"/versions", s.secret)
	if got := versionNumbers(page.Items); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("versions = %v, want [2 1]", got)
	}
	recosted := page.Items[0]
	by, _ := recosted["recost_by"].(map[string]any)
	if recosted["action"] != nil || by["resource"] != "purchases" || by["resource_id"] != float64(p.ID) {
		t.Errorf("version 2 = %v, want no action and a re-cost by purchase %d", recosted, p.ID)
	}
	changes, _ := recosted["changes"].(map[string]any)
	lines, _ := changes["lines"].([]any)
	if len(lines) != 1 {
		t.Fatalf("changed lines = %v, want one", changes["lines"])
	}
	line := lines[0].(map[string]any)
	if line["kind"] != "changed" || line["old_cost"] != "10.00" || line["new_cost"] != "12.00" || recosted["total_cost"] != "12.00" {
		t.Errorf("line change = %v and total %v, want the cost from 10.00 to 12.00", line, recosted["total_cost"])
	}
}

func TestWasteVersionsPageBackwards(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 10, "5.00")
	waste := s.waste(s.a, 1, "x")
	readJSON(t, s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.a, 2, "x"), `"1"`))
	readJSON(t, s.sendJSON(http.MethodPut, wastePath(waste.ID), s.secret, oneWasteLine(s.a, 3, "x"), `"2"`))

	got := []int64{}
	target := wastePath(waste.ID) + "/versions?limit=2"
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

func TestWasteVersionsAnswer404ForAnythingUnknown(t *testing.T) {
	s := newWasteShop(t)
	s.buy(s.a, 1, "1.00")
	waste := s.waste(s.a, 1, "x")

	for _, target := range []string{
		"/api/v1/waste/99/versions",
		"/api/v1/waste/01/versions",
		"/api/v1/waste/99/versions/1",
		wastePath(waste.ID) + "/versions/2",
		wastePath(waste.ID) + "/versions/0",
		wastePath(waste.ID) + "/versions/x",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}
