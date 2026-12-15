package catalog

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// skus returns the SKU of each item, in order.
func skus(items []Item) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.SKU)
	}
	return out
}

func mustList(t *testing.T, s *Items, f Filter, offset, limit int) ([]Item, int) {
	t.Helper()
	items, total, err := s.List(t.Context(), f, offset, limit)
	if err != nil {
		t.Fatalf("List(%+v, %d, %d): %v", f, offset, limit, err)
	}
	return items, total
}

func mustArchive(t *testing.T, s *Items, id int64) {
	t.Helper()
	if _, err := s.Archive(t.Context(), actor, id); err != nil {
		t.Fatalf("Archive(%d): %v", id, err)
	}
}

func TestListSearchesSKUAndNameIgnoringCase(t *testing.T) {
	s := NewItems(openDB(t))
	mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	mustCreate(t, s, NewItem{SKU: "bolt-9", Name: "Bolt"})
	mustCreate(t, s, NewItem{SKU: "X-1", Name: "Red Hammer"})

	tests := []struct {
		name string
		q    string
		want []string
	}{
		{"no search lists all", "", []string{"bolt-9", "KIT-1", "X-1"}},
		{"sku in lower case", "kit-", []string{"KIT-1"}},
		{"sku in upper case", "BOLT-", []string{"bolt-9"}},
		{"name in mixed case", "hAMMER", []string{"X-1"}},
		{"a substring of either", "-1", []string{"KIT-1", "X-1"}},
		{"trimmed", "  hammer ", []string{"X-1"}},
		{"nothing matches", "nail", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, total := mustList(t, s, Filter{Q: tt.q}, 0, 10)
			if got := skus(items); !slices.Equal(got, tt.want) || total != len(tt.want) {
				t.Errorf("List(%q) = %q of %d, want %q", tt.q, got, total, tt.want)
			}
		})
	}
}

func TestListSearchMatchesLikeWildcardsLiterally(t *testing.T) {
	s := NewItems(openDB(t))
	for i, name := range []string{"100%", "1000", "a_b", "axb", `a\b`, "ab"} {
		mustCreate(t, s, NewItem{SKU: "L" + string(rune('a'+i)), Name: name})
	}

	tests := []struct {
		q    string
		want []string
	}{
		{"100%", []string{"100%"}},
		{"a_b", []string{"a_b"}},
		{`a\b`, []string{`a\b`}},
		{"%", []string{"100%"}},
		{"_", []string{"a_b"}},
	}
	for _, tt := range tests {
		t.Run(tt.q, func(t *testing.T) {
			items, _ := mustList(t, s, Filter{Q: tt.q}, 0, 10)
			var got []string
			for _, it := range items {
				got = append(got, it.Name)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("List(%q) names %q, want %q", tt.q, got, tt.want)
			}
		})
	}
}

func TestListFiltersByCategoryExactly(t *testing.T) {
	s := NewItems(openDB(t))
	mustCreate(t, s, NewItem{SKU: "A", Name: "A", Category: "Tools"})
	mustCreate(t, s, NewItem{SKU: "B", Name: "B", Category: "tools"})
	mustCreate(t, s, NewItem{SKU: "C", Name: "C", Category: "Power Tools"})
	mustCreate(t, s, NewItem{SKU: "D", Name: "D"})

	tests := []struct {
		name     string
		category string
		want     []string
	}{
		{"exact", "Tools", []string{"A"}},
		{"trimmed", " tools ", []string{"B"}},
		{"empty is any", "", []string{"A", "B", "C", "D"}},
		{"unused", "Tool", []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, total := mustList(t, s, Filter{Category: tt.category}, 0, 10)
			if got := skus(items); !slices.Equal(got, tt.want) || total != len(tt.want) {
				t.Errorf("List(category %q) = %q of %d, want %q", tt.category, got, total, tt.want)
			}
		})
	}

	items, _ := mustList(t, s, Filter{Q: "a", Category: "Tools"}, 0, 10)
	if got := skus(items); !slices.Equal(got, []string{"A"}) {
		t.Errorf("List with a search and a category = %q, want [A]", got)
	}
}

func TestListHidesArchivedItemsUnlessAsked(t *testing.T) {
	s := NewItems(openDB(t))
	mustCreate(t, s, NewItem{SKU: "A", Name: "A"})
	b := mustCreate(t, s, NewItem{SKU: "B", Name: "B"})
	mustArchive(t, s, b.ID)

	items, total := mustList(t, s, Filter{}, 0, 10)
	if got := skus(items); !slices.Equal(got, []string{"A"}) || total != 1 {
		t.Errorf("List = %q of %d, want [A] of 1", got, total)
	}
	items, total = mustList(t, s, Filter{IncludeArchived: true}, 0, 10)
	if got := skus(items); !slices.Equal(got, []string{"A", "B"}) || total != 2 {
		t.Errorf("List including archived = %q of %d, want [A B] of 2", got, total)
	}
	if !items[1].IsArchived() {
		t.Errorf("listed %+v, want it archived", items[1])
	}
}

func TestListOrdersByNameIgnoringCaseThenID(t *testing.T) {
	s := NewItems(openDB(t))
	mustCreate(t, s, NewItem{SKU: "1", Name: "banana"})
	mustCreate(t, s, NewItem{SKU: "2", Name: "apple"})
	mustCreate(t, s, NewItem{SKU: "3", Name: "Cherry"})
	mustCreate(t, s, NewItem{SKU: "4", Name: "Apple"})

	items, _ := mustList(t, s, Filter{}, 0, 10)
	if got, want := skus(items), []string{"2", "4", "1", "3"}; !slices.Equal(got, want) {
		t.Errorf("List = %q, want %q", got, want)
	}
}

func TestListPagesByOffsetWithTheTotal(t *testing.T) {
	s := NewItems(openDB(t))
	for _, sku := range []string{"A", "B", "C", "D", "E"} {
		mustCreate(t, s, NewItem{SKU: sku, Name: sku})
	}

	tests := []struct {
		offset, limit int
		want          []string
	}{
		{0, 2, []string{"A", "B"}},
		{2, 2, []string{"C", "D"}},
		{4, 2, []string{"E"}},
		{10, 2, []string{}},
	}
	for _, tt := range tests {
		items, total := mustList(t, s, Filter{}, tt.offset, tt.limit)
		if got := skus(items); !slices.Equal(got, tt.want) || total != 5 {
			t.Errorf("List(%d, %d) = %q of %d, want %q of 5", tt.offset, tt.limit, got, total, tt.want)
		}
		if items == nil {
			t.Errorf("List(%d, %d) is nil, want an empty list", tt.offset, tt.limit)
		}
	}

	for _, r := range [][2]int{{-1, 2}, {0, 0}} {
		if _, _, err := s.List(t.Context(), Filter{}, r[0], r[1]); err == nil {
			t.Errorf("List(%d, %d) succeeded, want an error", r[0], r[1])
		}
	}
}

func TestListedItemsCarryTheirTagsAndImage(t *testing.T) {
	s := NewItems(openDB(t))
	a := mustCreate(t, s, NewItem{SKU: "A", Name: "A", Tags: []string{"red", "Blue"}})
	b := mustCreate(t, s, NewItem{SKU: "B", Name: "B"})
	c := mustCreate(t, s, NewItem{SKU: "C", Name: "C", Tags: []string{"x"}})
	b = mustSetImage(t, s, b, pngBytes)
	want := []Item{a, b, c}

	items, _ := mustList(t, s, Filter{}, 0, 10)
	if !reflect.DeepEqual(items, want) {
		t.Errorf("List = %+v, want %+v", items, want)
	}
	after, err := s.ListAfter(t.Context(), Filter{}, 0, 10)
	if err != nil {
		t.Fatalf("ListAfter: %v", err)
	}
	if !reflect.DeepEqual(after, want) {
		t.Errorf("ListAfter = %+v, want %+v", after, want)
	}
}

func TestListAfterPagesByIDWithTheFilter(t *testing.T) {
	s := NewItems(openDB(t))
	var ids []int64
	for _, name := range []string{"e", "d", "c", "b", "a"} {
		ids = append(ids, mustCreate(t, s, NewItem{SKU: "kit-" + name, Name: name}).ID)
	}
	mustCreate(t, s, NewItem{SKU: "other", Name: "other"})
	mustArchive(t, s, ids[2])

	var got []int64
	after := int64(0)
	for range 10 {
		page, err := s.ListAfter(t.Context(), Filter{Q: "KIT"}, after, 2)
		if err != nil {
			t.Fatalf("ListAfter(%d): %v", after, err)
		}
		if page == nil {
			t.Fatalf("ListAfter(%d) is nil, want a list", after)
		}
		if len(page) == 0 {
			break
		}
		for _, it := range page {
			got = append(got, it.ID)
		}
		after = page[len(page)-1].ID
	}
	if want := []int64{ids[0], ids[1], ids[3], ids[4]}; !slices.Equal(got, want) {
		t.Errorf("paged IDs %v, want %v", got, want)
	}

	all, err := s.ListAfter(t.Context(), Filter{Q: "kit", IncludeArchived: true}, ids[1], 10)
	if err != nil {
		t.Fatalf("ListAfter: %v", err)
	}
	if got := skus(all); !slices.Equal(got, []string{"kit-c", "kit-b", "kit-a"}) {
		t.Errorf("ListAfter including archived = %q, want [kit-c kit-b kit-a]", got)
	}

	for _, r := range [][2]int64{{-1, 2}, {0, 0}} {
		if _, err := s.ListAfter(t.Context(), Filter{}, r[0], int(r[1])); err == nil {
			t.Errorf("ListAfter(%d, %d) succeeded, want an error", r[0], r[1])
		}
	}
}

func TestListRefusesASearchOver200Characters(t *testing.T) {
	s := NewItems(openDB(t))
	mustCreate(t, s, NewItem{SKU: "A", Name: "A"})
	tooLong := Filter{Q: strings.Repeat("é", 201)}
	if _, _, err := s.List(t.Context(), tooLong, 0, 10); !errors.Is(err, ErrSearchTooLong) {
		t.Errorf("List = %v, want ErrSearchTooLong", err)
	}
	if _, err := s.ListAfter(t.Context(), tooLong, 0, 10); !errors.Is(err, ErrSearchTooLong) {
		t.Errorf("ListAfter = %v, want ErrSearchTooLong", err)
	}
	if _, _, err := s.List(t.Context(), Filter{Q: " " + strings.Repeat("é", 200) + " "}, 0, 10); err != nil {
		t.Errorf("List with 200 characters and spaces around = %v, want no error", err)
	}
}

func TestValuesInUseOnActiveItems(t *testing.T) {
	s := NewItems(openDB(t))
	mustCreate(t, s, NewItem{SKU: "A", Name: "A", Category: "tools", Unit: "Box", Tags: []string{"red", "Big"}})
	mustCreate(t, s, NewItem{SKU: "B", Name: "B", Category: "Parts", Unit: "box", Tags: []string{"red"}})
	mustCreate(t, s, NewItem{SKU: "C", Name: "C", Category: "tools", Unit: "box"})
	old := mustCreate(t, s, NewItem{SKU: "D", Name: "D", Category: "Old", Unit: "crate", Tags: []string{"gone"}})
	mustArchive(t, s, old.ID)

	tests := []struct {
		name string
		f    func(*Items, context.Context) ([]string, error)
		want []string
	}{
		{"categories", (*Items).Categories, []string{"Parts", "tools"}},
		{"units", (*Items).Units, []string{"Box", "box"}},
		{"tags", (*Items).Tags, []string{"Big", "red"}},
	}
	empty := NewItems(openDB(t))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.f(s, t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			none, err := tt.f(empty, t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if none == nil || len(none) != 0 {
				t.Errorf("with no items got %#v, want an empty list", none)
			}
		})
	}
}

func TestAllCategoriesIncludeArchivedItems(t *testing.T) {
	s := NewItems(openDB(t))
	none, err := s.AllCategories(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if none == nil || len(none) != 0 {
		t.Errorf("with no items got %#v, want an empty list", none)
	}
	mustCreate(t, s, NewItem{SKU: "A", Name: "A", Category: "tools"})
	mustCreate(t, s, NewItem{SKU: "B", Name: "B", Category: "Parts"})
	mustCreate(t, s, NewItem{SKU: "C", Name: "C"})
	old := mustCreate(t, s, NewItem{SKU: "D", Name: "D", Category: "Old"})
	mustArchive(t, s, old.ID)
	both := mustCreate(t, s, NewItem{SKU: "E", Name: "E", Category: "tools"})
	mustArchive(t, s, both.ID)

	got, err := s.AllCategories(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Old", "Parts", "tools"}; !slices.Equal(got, want) {
		t.Errorf("AllCategories = %q, want %q", got, want)
	}
}

func TestAPageOfItemsAndTheirTagsIsOneStatement(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	mustCreate(t, s, NewItem{SKU: "A", Name: "A", Tags: []string{"red", "Blue", "apple"}})
	mustCreate(t, s, NewItem{SKU: "B", Name: "B"})
	mustCreate(t, s, NewItem{SKU: "C", Name: "C", Tags: []string{"x", "Y"}})
	wantTags := [][]string{{"apple", "Blue", "red"}, {}, {"x", "Y"}}

	for _, tt := range []struct {
		name  string
		query string
		args  []any
	}{
		{"by name", listItemsSQL, []any{nil, nil, false, false, 10, 0}},
		{"by ID", listItemsAfterSQL, []any{nil, nil, false, false, 0, 10}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := &countingQuerier{Querier: d}
			items, err := listPage(t.Context(), q, tt.query, tt.args...)
			if err != nil {
				t.Fatalf("listPage: %v", err)
			}
			if len(items) != len(wantTags) {
				t.Fatalf("got %d items, want %d", len(items), len(wantTags))
			}
			for i, item := range items {
				if item.Tags == nil || !slices.Equal(item.Tags, wantTags[i]) {
					t.Errorf("item %q Tags = %#v, want %#v", item.SKU, item.Tags, wantTags[i])
				}
			}
			if q.statements != 1 {
				t.Errorf("listPage sent %d statements, want 1", q.statements)
			}
		})
	}
}
