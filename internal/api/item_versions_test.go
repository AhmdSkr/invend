package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// versionPage is a page of an item's versions, each kept as a map so a
// field's absence and its null can be told apart.
type versionPage struct {
	Items []map[string]any `json:"items"`
	Next  string           `json:"next"`
}

func readVersionPage(t *testing.T, f *fixture, target, secret string) versionPage {
	t.Helper()
	rec := f.get(target, secret)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200 (body %q)", target, rec.Code, rec.Body)
	}
	var p versionPage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return p
}

// rename changes item id's name through the store, at its current version.
func (f *fixture) rename(id int64, name string) catalog.Item {
	f.t.Helper()
	cur, err := f.items.Get(f.t.Context(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	item, err := f.items.Patch(f.t.Context(), f.actor(), id, catalog.Patch{Name: catalog.Set(name)}, cur.Version)
	if err != nil {
		f.t.Fatalf("rename: %v", err)
	}
	return item
}

func versionsPath(id int64) string {
	return itemPath(id) + "/versions"
}

func versionNumbers(items []map[string]any) []int64 {
	out := []int64{}
	for _, it := range items {
		out = append(out, int64(it["version"].(float64)))
	}
	return out
}

func TestItemVersionsListEveryVersionWithItsAction(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	item := f.item(catalog.NewItem{SKU: "A", Name: "Lamp", Tags: []string{"red"}})
	f.rename(item.ID, "Lamp two")
	f.rename(item.ID, "Lamp three")

	p := readVersionPage(t, f, versionsPath(item.ID), secret)
	if got := versionNumbers(p.Items); !slices.Equal(got, []int64{3, 2, 1}) {
		t.Fatalf("versions = %v, want [3 2 1]", got)
	}
	if p.Next != "" {
		t.Errorf("next = %q on the only page", p.Next)
	}
	wantNames := []string{"Lamp three", "Lamp two", "Lamp"}
	wantActions := []string{"item.edit", "item.edit", "item.create"}
	for i, v := range p.Items {
		if v["name"] != wantNames[i] || v["sku"] != "A" || v["id"] != float64(item.ID) {
			t.Errorf("version %v: id %v, sku %v, name %v; want %d, A, %s",
				v["version"], v["id"], v["sku"], v["name"], item.ID, wantNames[i])
		}
		action, ok := v["action"].(map[string]any)
		if !ok {
			t.Fatalf("version %v: action = %v, want one", v["version"], v["action"])
		}
		if action["action"] != wantActions[i] || action["user_id"] != float64(f.root().ID) ||
			action["via"] != "session" || action["at"] == "" {
			t.Errorf("version %v: action = %v, want %s by root through a session", v["version"], action, wantActions[i])
		}
		if v["updated_at"] == nil {
			t.Errorf("version %v has no updated_at", v["version"])
		}
	}
}

func TestItemVersionsPageByTheLastVersionSeen(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	item := f.item(catalog.NewItem{SKU: "A", Name: "v1"})
	for _, name := range []string{"v2", "v3", "v4", "v5"} {
		f.rename(item.ID, name)
	}

	var got []int64
	target := versionsPath(item.ID) + "?limit=2"
	for pages := 0; target != ""; pages++ {
		if pages > 5 {
			t.Fatal("the pages never end")
		}
		p := readVersionPage(t, f, target, secret)
		got = append(got, versionNumbers(p.Items)...)
		target = p.Next
		if pages == 0 {
			// Versions recorded between pages are above the cursor, so
			// they shift nothing.
			f.rename(item.ID, "v6")
			f.rename(item.ID, "v7")
		}
	}
	if !slices.Equal(got, []int64{5, 4, 3, 2, 1}) {
		t.Errorf("versions over every page = %v, want [5 4 3 2 1]", got)
	}
}

func TestItemVersionsCarryNoAddressSessionOrToken(t *testing.T) {
	f := newFixture(t)
	secret, tok := f.token(f.root(), auth.ScopeReadWrite)
	item := f.item(catalog.NewItem{SKU: "A", Name: "Lamp"})
	rec := f.sendJSON(http.MethodPatch, itemPath(item.ID), secret, `{"name":"Lamp two"}`, etag(1))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: status = %d (body %q)", rec.Code, rec.Body)
	}

	wantKeys := []string{"action", "archived_at", "category", "created_at", "currency", "description",
		"has_image", "id", "image_id", "low_stock_threshold", "name", "selling_price", "sku", "tags", "unit",
		"updated_at", "version"}
	wantActionKeys := []string{"action", "at", "user_id", "via"}
	check := func(t *testing.T, raw string, v map[string]any) {
		t.Helper()
		if got := slices.Sorted(maps.Keys(v)); !slices.Equal(got, wantKeys) {
			t.Errorf("keys = %v, want %v", got, wantKeys)
		}
		action := v["action"].(map[string]any)
		if got := slices.Sorted(maps.Keys(action)); !slices.Equal(got, wantActionKeys) {
			t.Errorf("action keys = %v, want %v", got, wantActionKeys)
		}
		for _, leak := range []string{`"address"`, `"session_id"`, `"token_id"`, `"token_label"`, tok.Label, "192.0.2.1"} {
			if strings.Contains(raw, leak) {
				t.Errorf("body %s holds %q", raw, leak)
			}
		}
	}

	list := f.get(versionsPath(item.ID), secret)
	var p versionPage
	if err := json.Unmarshal(list.Body.Bytes(), &p); err != nil || len(p.Items) != 2 {
		t.Fatalf("list = %q, want two versions", list.Body)
	}
	for _, v := range p.Items {
		check(t, list.Body.String(), v)
	}
	one := f.get(versionsPath(item.ID)+"/2", secret)
	check(t, one.Body.String(), readJSON(t, one))
}

func TestItemVersionsOfAnUnknownItemAreNotFound(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	f.item(catalog.NewItem{SKU: "A", Name: "Lamp"})

	for _, target := range []string{
		"/api/v1/items/999/versions",
		"/api/v1/items/999/versions?cursor=" + encodeCursor(1),
		"/api/v1/items/0/versions",
		"/api/v1/items/01/versions",
		"/api/v1/items/abc/versions",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, f.get(target, secret), http.StatusNotFound)
		})
	}
}

func TestItemVersionReturnsOneVersionOrNotFound(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	item := f.item(catalog.NewItem{SKU: "A", Name: "Lamp"})
	f.rename(item.ID, "Lamp two")

	for _, tt := range []struct {
		n    int64
		name string
	}{
		{1, "Lamp"},
		{2, "Lamp two"},
	} {
		t.Run("version "+itoa(tt.n), func(t *testing.T) {
			v := readJSON(t, f.get(versionsPath(item.ID)+"/"+itoa(tt.n), secret))
			if v["version"] != float64(tt.n) || v["name"] != tt.name {
				t.Errorf("version = %v, name = %v; want %d, %s", v["version"], v["name"], tt.n, tt.name)
			}
		})
	}

	for _, target := range []string{
		versionsPath(item.ID) + "/3",
		versionsPath(item.ID) + "/0",
		versionsPath(item.ID) + "/01",
		versionsPath(item.ID) + "/+1",
		versionsPath(item.ID) + "/-1",
		versionsPath(item.ID) + "/abc",
		"/api/v1/items/999/versions/1",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, f.get(target, secret), http.StatusNotFound)
		})
	}
}
