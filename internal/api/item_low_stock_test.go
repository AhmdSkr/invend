package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// wantThresholdField checks an item body holds low_stock_threshold as want,
// which is nil for null.
func wantThresholdField(t *testing.T, body map[string]any, want any) {
	t.Helper()
	got, ok := body["low_stock_threshold"]
	if !ok || got != want {
		t.Errorf("low_stock_threshold = %v (present: %v), want %v", got, ok, want)
	}
}

func TestCreateItemTakesALowStockThreshold(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)

	tests := []struct {
		name  string
		field string
		want  any
	}{
		{"absent", ``, nil},
		{"null", `,"low_stock_threshold":null`, nil},
		{"zero", `,"low_stock_threshold":0`, float64(0)},
		{"the largest", `,"low_stock_threshold":1000000000`, float64(1_000_000_000)},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"sku":"A-` + strconv.Itoa(i) + `","name":"Apple","unit":"pcs"` + tt.field + `}`
			rec := f.sendJSON(http.MethodPost, "/api/v1/items", secret, body, "")
			if rec.Code != http.StatusCreated {
				t.Fatalf("status = %d, want 201 (body %q)", rec.Code, rec.Body)
			}
			var created map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
				t.Fatal(err)
			}
			wantThresholdField(t, created, tt.want)
			id := int64(created["id"].(float64))
			wantThresholdField(t, readJSON(t, f.get(itemPath(id), secret)), tt.want)
		})
	}
}

func TestPatchItemSetsKeepsAndClearsTheLowStockThreshold(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	tests := []struct {
		name string
		body string
		want any
	}{
		{"a value sets it", `{"low_stock_threshold":5}`, float64(5)},
		{"an absent field is kept", `{"name":"Green apple"}`, float64(5)},
		{"null clears it", `{"low_stock_threshold":null}`, nil},
	}
	version := it.Version
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := readJSON(t, f.sendJSON(http.MethodPatch, itemPath(it.ID), secret, tt.body, etag(version)))
			version++
			wantThresholdField(t, body, tt.want)
			wantThresholdField(t, readJSON(t, f.get(itemPath(it.ID), secret)), tt.want)
		})
	}
}

func TestItemWritesRefuseABadLowStockThreshold(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple"})

	for _, value := range []string{"-1", "1000000001", "99999999999999999999", "-99999999999999999999", "9223372036854775808", "10000000000"} {
		t.Run("out of range "+value, func(t *testing.T) {
			create := `{"sku":"B-2","name":"Banana","unit":"pcs","low_stock_threshold":` + value + `}`
			patch := `{"low_stock_threshold":` + value + `}`
			for _, got := range []map[string]string{
				readFieldErrors(t, f.sendJSON(http.MethodPost, "/api/v1/items", secret, create, "")),
				readFieldErrors(t, f.sendJSON(http.MethodPatch, itemPath(it.ID), secret, patch, `"1"`)),
			} {
				if len(got) != 1 || got["/low_stock_threshold"] == "" {
					t.Errorf("errors = %v, want one on /low_stock_threshold", got)
				}
			}
		})
	}
	for _, value := range []string{`"5"`, `1.5`, `true`, `"many"`} {
		t.Run("wrong type "+value, func(t *testing.T) {
			create := `{"sku":"B-2","name":"Banana","unit":"pcs","low_stock_threshold":` + value + `}`
			patch := `{"low_stock_threshold":` + value + `}`
			readProblem(t, f.sendJSON(http.MethodPost, "/api/v1/items", secret, create, ""), http.StatusBadRequest)
			readProblem(t, f.sendJSON(http.MethodPatch, itemPath(it.ID), secret, patch, `"1"`), http.StatusBadRequest)
		})
	}

	items, err := f.items.ListAfter(t.Context(), catalog.Filter{}, 0, 10)
	if err != nil || len(items) != 1 || items[0].Version != 1 {
		t.Errorf("items = %+v, %v; want only the one, unchanged", items, err)
	}
}

func TestItemVersionsShowTheLowStockThresholdEachHeld(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	threshold := int64(3)
	it := f.item(catalog.NewItem{SKU: "A-1", Name: "Apple", LowStockThreshold: &threshold})
	patch := catalog.Patch{LowStockThreshold: catalog.Clear[int64]()}
	if _, err := f.items.Patch(t.Context(), f.actor(), it.ID, patch, it.Version); err != nil {
		t.Fatal(err)
	}

	p := readVersionPage(t, f, versionsPath(it.ID), secret)
	if len(p.Items) != 2 {
		t.Fatalf("versions = %d, want 2", len(p.Items))
	}
	wantThresholdField(t, p.Items[0], nil)
	wantThresholdField(t, p.Items[1], float64(3))
	wantThresholdField(t, readJSON(t, f.get(versionsPath(it.ID)+"/1", secret)), float64(3))
	wantThresholdField(t, readJSON(t, f.get(versionsPath(it.ID)+"/2", secret)), nil)
}

func TestListItemsKeepsOnlyTheLowOnes(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	f.setCurrency("USD")
	threshold := int64(2)
	add := func(sku, category string, low *int64, stock int64) catalog.Item {
		t.Helper()
		it := f.item(catalog.NewItem{SKU: sku, Name: sku, Category: category, LowStockThreshold: low})
		if stock > 0 {
			lines := []ledger.NewLine{{ItemID: it.ID, Quantity: stock, UnitCost: "1.00"}}
			if _, _, err := f.purchases.Create(t.Context(), f.actor(), "", ledger.NewPurchase{Lines: lines}); err != nil {
				t.Fatalf("buy %s: %v", sku, err)
			}
		}
		return it
	}
	add("a-none-held", "tools", &threshold, 0)
	add("b-at", "parts", &threshold, 2)
	add("c-above", "tools", &threshold, 3)
	add("d-no-threshold", "tools", nil, 0)
	add("e-below", "tools", &threshold, 1)
	archived := add("f-archived", "tools", &threshold, 0)
	if _, err := f.items.Archive(t.Context(), f.actor(), archived.ID); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		query     string
		want      []string
		wantPages int
	}{
		{"low only", "low_stock=true", []string{"a-none-held", "b-at", "e-below"}, 1},
		{"carried to the next page", "low_stock=true&limit=1", []string{"a-none-held", "b-at", "e-below"}, 3},
		{"with a search", "low_stock=true&q=BEL", []string{"e-below"}, 1},
		{"with a category", "low_stock=true&category=parts", []string{"b-at"}, 1},
		{"archived are never low", "low_stock=true&archived=include", []string{"a-none-held", "b-at", "e-below"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			pages := 0
			for target := "/api/v1/items?" + tt.query; target != ""; pages++ {
				if pages > 6 {
					t.Fatal("the pages never end")
				}
				body := readJSON(t, f.get(target, secret))
				items, _ := body["items"].([]any)
				for _, item := range items {
					got = append(got, item.(map[string]any)["sku"].(string))
				}
				target, _ = body["next"].(string)
			}
			if !slices.Equal(got, tt.want) || pages != tt.wantPages {
				t.Errorf("skus = %v in %d pages, want %v in %d", got, pages, tt.want, tt.wantPages)
			}
		})
	}

	for _, query := range []string{
		"low_stock=false",
		"low_stock=1",
		"low_stock=",
		"low_stock=true&low_stock=true",
	} {
		t.Run("refuses "+query, func(t *testing.T) {
			readProblem(t, f.get("/api/v1/items?"+query, secret), http.StatusBadRequest)
		})
	}
}
