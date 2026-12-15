package catalog

import (
	"slices"
	"strconv"
	"testing"
)

// wantThreshold fails unless got holds what want does.
func wantThreshold(t *testing.T, got, want *int64) {
	t.Helper()
	if (got == nil) != (want == nil) || (got != nil && *got != *want) {
		t.Errorf("LowStockThreshold = %s, want %s", thresholdText(got), thresholdText(want))
	}
}

func thresholdText(n *int64) string {
	if n == nil {
		return "none"
	}
	return strconv.FormatInt(*n, 10)
}

func TestCreateKeepsTheLowStockThreshold(t *testing.T) {
	s := NewItems(openDB(t))
	for i, threshold := range []*int64{nil, ptr[int64](0), ptr[int64](1_000_000_000)} {
		item := mustCreate(t, s, NewItem{SKU: "KIT-" + strconv.Itoa(i), Name: "Kit", LowStockThreshold: threshold})
		wantThreshold(t, item.LowStockThreshold, threshold)
		wantItem(t, s, item)
	}
}

func TestALowStockThresholdOutOfRangeIsRefused(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	for _, n := range []int64{-1, 1_000_000_001} {
		_, err := s.Create(t.Context(), actor, NewItem{SKU: "KIT-2", Name: "Kit", Unit: "pcs", LowStockThreshold: &n})
		wantFields(t, err, FieldLowStockThreshold)

		_, err = s.Patch(t.Context(), actor, item.ID, Patch{LowStockThreshold: Set(n)}, item.Version)
		wantFields(t, err, FieldLowStockThreshold)
	}
	if got := countItems(t, d); got != 1 {
		t.Errorf("%d items stored, want 1", got)
	}
	wantItem(t, s, item)
}

func TestPatchSetsKeepsAndClearsTheLowStockThreshold(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	v1 := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})

	v2 := mustPatch(t, s, v1, Patch{LowStockThreshold: Set[int64](0)})
	wantThreshold(t, v2.LowStockThreshold, ptr[int64](0))

	v3 := mustPatch(t, s, v2, Patch{LowStockThreshold: Set[int64](5)})
	wantThreshold(t, v3.LowStockThreshold, ptr[int64](5))

	for name, p := range map[string]Patch{
		"the same threshold": {LowStockThreshold: Set[int64](5)},
		"other fields only":  {Name: Set("Kit")},
	} {
		same := mustPatch(t, s, v3, p)
		if same.Version != v3.Version {
			t.Errorf("patching %s: Version = %d, want %d", name, same.Version, v3.Version)
		}
		wantThreshold(t, same.LowStockThreshold, ptr[int64](5))
	}

	v4 := mustPatch(t, s, v3, Patch{LowStockThreshold: Clear[int64]()})
	wantThreshold(t, v4.LowStockThreshold, nil)
	if v4.Version != 4 {
		t.Errorf("Version = %d, want 4", v4.Version)
	}
	wantItem(t, s, v4)

	same := mustPatch(t, s, v4, Patch{LowStockThreshold: Clear[int64]()})
	if same.Version != v4.Version {
		t.Errorf("clearing no threshold: Version = %d, want %d", same.Version, v4.Version)
	}

	var recorded int
	err := d.QueryRowContext(t.Context(),
		"SELECT count(*) FROM action_audit WHERE resource = 'items' AND resource_id = ? AND action = 'item.edit'",
		v1.ID).Scan(&recorded)
	if err != nil {
		t.Fatal(err)
	}
	if recorded != 3 {
		t.Errorf("%d edits recorded, want 3", recorded)
	}
}

func TestEveryReadOfAVersionHoldsItsLowStockThreshold(t *testing.T) {
	s := NewItems(openDB(t))
	v1 := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", LowStockThreshold: ptr[int64](3)})
	v2 := mustPatch(t, s, v1, Patch{LowStockThreshold: Clear[int64]()})
	v3 := mustPatch(t, s, v2, Patch{LowStockThreshold: Set[int64](7)})
	want := []*int64{ptr[int64](7), nil, ptr[int64](3)}

	check := func(name string, versions []ItemVersion) {
		t.Helper()
		if len(versions) != len(want) {
			t.Fatalf("%s returned %d versions, want %d", name, len(versions), len(want))
		}
		for i, v := range versions {
			wantThreshold(t, v.Item.LowStockThreshold, want[i])
		}
	}
	page, _ := mustVersions(t, s, v1.ID, 0, 10)
	check("Versions", page)
	before, err := s.VersionsBefore(t.Context(), v1.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	check("VersionsBefore", before)

	cur, prev, _, err := s.Version(t.Context(), v1.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	wantThreshold(t, cur.Item.LowStockThreshold, nil)
	wantThreshold(t, prev.Item.LowStockThreshold, ptr[int64](3))

	ref := VersionRef{ID: v1.ID, Version: v3.Version}
	pairs, err := s.VersionPairs(t.Context(), []VersionRef{ref})
	if err != nil {
		t.Fatal(err)
	}
	wantThreshold(t, pairs[ref][0].LowStockThreshold, nil)
	wantThreshold(t, pairs[ref][1].LowStockThreshold, ptr[int64](7))
}

func TestListFiltersToLowItems(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	add := func(sku, category string, threshold *int64, onHand int64) Item {
		t.Helper()
		item := mustCreate(t, s, NewItem{SKU: sku, Name: sku, Category: category, LowStockThreshold: threshold})
		// A negative amount leaves the item with no stock row.
		if onHand >= 0 {
			_, err := d.ExecContext(t.Context(),
				"INSERT INTO item_stock (item_id, quantity, value) VALUES (?, ?, 0)", item.ID, onHand)
			if err != nil {
				t.Fatal(err)
			}
		}
		return item
	}
	add("a-below", "tools", ptr[int64](5), 4)
	add("b-at", "parts", ptr[int64](5), 5)
	add("c-above", "tools", ptr[int64](5), 6)
	add("d-no-row", "tools", ptr[int64](0), -1)
	add("e-none-at-zero", "tools", ptr[int64](0), 0)
	add("f-no-threshold", "tools", nil, 0)
	add("g-no-threshold-no-row", "tools", nil, -1)
	mustArchive(t, s, add("h-archived", "tools", ptr[int64](5), 1).ID)

	tests := []struct {
		name string
		f    Filter
		want []string
	}{
		{"low only", Filter{LowStock: true}, []string{"a-below", "b-at", "d-no-row", "e-none-at-zero"}},
		{"archived are never low", Filter{LowStock: true, IncludeArchived: true},
			[]string{"a-below", "b-at", "d-no-row", "e-none-at-zero"}},
		{"with a search", Filter{LowStock: true, Q: "NO"}, []string{"d-no-row", "e-none-at-zero"}},
		{"with a category", Filter{LowStock: true, Category: "parts"}, []string{"b-at"}},
		{"with both", Filter{LowStock: true, Category: "tools", Q: "below"}, []string{"a-below"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, total := mustList(t, s, tt.f, 0, 10)
			if got := skus(items); !slices.Equal(got, tt.want) || total != len(tt.want) {
				t.Errorf("List = %q of %d, want %q", got, total, tt.want)
			}
			after, err := s.ListAfter(t.Context(), tt.f, 0, 10)
			if err != nil {
				t.Fatalf("ListAfter: %v", err)
			}
			if got := skus(after); !slices.Equal(got, tt.want) {
				t.Errorf("ListAfter = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("paged", func(t *testing.T) {
		items, total := mustList(t, s, Filter{LowStock: true}, 2, 1)
		if got := skus(items); !slices.Equal(got, []string{"d-no-row"}) || total != 4 {
			t.Errorf("List = %q of %d, want [d-no-row] of 4", got, total)
		}
		after, err := s.ListAfter(t.Context(), Filter{LowStock: true}, items[0].ID, 10)
		if err != nil {
			t.Fatalf("ListAfter: %v", err)
		}
		if got := skus(after); !slices.Equal(got, []string{"e-none-at-zero"}) {
			t.Errorf("ListAfter = %q, want [e-none-at-zero]", got)
		}
	})
}
