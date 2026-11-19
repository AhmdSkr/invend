package catalog

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

// mustPatch applies p to item and returns the stored item.
func mustPatch(t *testing.T, s *Items, item Item, p Patch) Item {
	t.Helper()
	got, err := s.Patch(t.Context(), actor, item.ID, p, item.Version)
	if err != nil {
		t.Fatalf("Patch(%d): %v", item.ID, err)
	}
	return got
}

// threeVersions creates an item and edits it twice, returning each version.
func threeVersions(t *testing.T, s *Items) []Item {
	t.Helper()
	one := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "One", Tags: []string{"b", "A"}})
	two := mustPatch(t, s, one, Patch{Name: Set("Two")})
	three := mustPatch(t, s, two, Patch{Name: Set("Three"), Tags: Clear[[]string]()})
	return []Item{one, two, three}
}

// insertItemAt stores an item straight into the database at version, with no
// action recorded, and returns its ID.
func insertItemAt(t *testing.T, d *db.DB, version int64) int64 {
	t.Helper()
	var id int64
	err := d.QueryRowContext(t.Context(),
		"INSERT INTO items (sku, name, version, created_at, updated_at) VALUES ('OLD-1', 'Old', ?, 0, 0) RETURNING id",
		version).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustVersions(t *testing.T, s *Items, id int64, offset, limit int) ([]ItemVersion, int) {
	t.Helper()
	got, total, err := s.Versions(t.Context(), id, offset, limit)
	if err != nil {
		t.Fatalf("Versions(%d, %d, %d): %v", id, offset, limit, err)
	}
	return got, total
}

func TestVersionsListEveryRecordedVersionNewestFirstWithItsAction(t *testing.T) {
	s := NewItems(openDB(t))
	want := threeVersions(t, s)
	slices.Reverse(want)
	names := []string{"item.edit", "item.edit", "item.create"}

	got, total := mustVersions(t, s, want[0].ID, 0, 10)
	if total != 3 || len(got) != 3 {
		t.Fatalf("got %d versions of %d, want 3 of 3", len(got), total)
	}
	for i, v := range got {
		if !reflect.DeepEqual(v.Item, want[i]) {
			t.Errorf("version %d = %+v, want %+v", i, v.Item, want[i])
		}
		a := v.Action
		if a == nil || a.UserID != actor.UserID || a.Via != actor.Via || a.Name != names[i] || a.At.IsZero() {
			t.Errorf("version %d action = %+v, want %s by user %d via %s", want[i].Version, a, names[i], actor.UserID, actor.Via)
		}
	}

	t.Run("a page", func(t *testing.T) {
		page, total := mustVersions(t, s, want[0].ID, 1, 1)
		if total != 3 || len(page) != 1 || page[0].Item.Version != 2 {
			t.Errorf("page = %d versions of %d, want version 2 of 3", len(page), total)
		}
	})
}

func TestVersionsReadTheLiveRowAsTheNewest(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Tags: []string{"x"}})

	got, total := mustVersions(t, s, item.ID, 0, 10)
	if total != 1 || len(got) != 1 || !reflect.DeepEqual(got[0].Item, item) {
		t.Fatalf("versions = %+v of %d, want only %+v", got, total, item)
	}
}

func TestVersionsKeepTheTagsEachVersionHad(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	item = mustPatch(t, s, item, Patch{Tags: Set([]string{"b", "A"})})
	item = mustPatch(t, s, item, Patch{Tags: Set([]string{"c"})})

	got, _ := mustVersions(t, s, item.ID, 0, 10)
	want := [][]string{{"c"}, {"A", "b"}, {}}
	for i, v := range got {
		if !reflect.DeepEqual(v.Item.Tags, want[i]) {
			t.Errorf("version %d tags = %#v, want %#v", v.Item.Version, v.Item.Tags, want[i])
		}
	}
}

func TestAVersionWithNoActionHasNone(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	id := insertItemAt(t, d, 1)
	item, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	mustPatch(t, s, item, Patch{Name: Set("New")})

	got, _ := mustVersions(t, s, id, 0, 10)
	if len(got) != 2 || got[0].Action == nil || got[1].Action != nil {
		t.Fatalf("actions = %+v, want one on version 2 and none on version 1", got)
	}
	cur, prev, _, err := s.Version(t.Context(), id, 1)
	if err != nil || cur.Action != nil || prev != nil {
		t.Errorf("Version(1) = %+v, %+v, %v, want no action and no earlier version", cur, prev, err)
	}
}

func TestVersionsOfAnUnknownItem(t *testing.T) {
	s := NewItems(openDB(t))
	if _, _, err := s.Versions(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoItem) {
		t.Errorf("Versions err = %v, want ErrNoItem", err)
	}
	if _, _, _, err := s.Version(t.Context(), 99, 1); !errors.Is(err, ErrNoItem) {
		t.Errorf("Version err = %v, want ErrNoItem", err)
	}
}

func TestVersionReadsAVersionAndTheOneBefore(t *testing.T) {
	s := NewItems(openDB(t))
	want := threeVersions(t, s)
	id := want[0].ID
	for _, n := range []int64{2, 3} {
		cur, prev, latest, err := s.Version(t.Context(), id, n)
		if err != nil {
			t.Fatalf("Version(%d): %v", n, err)
		}
		if latest != 3 || !reflect.DeepEqual(cur.Item, want[n-1]) || prev == nil || !reflect.DeepEqual(prev.Item, want[n-2]) {
			t.Errorf("Version(%d) = %+v, %+v, latest %d", n, cur.Item, prev, latest)
		}
		if cur.Action == nil || cur.Action.Name != "item.edit" {
			t.Errorf("Version(%d) action = %+v, want item.edit", n, cur.Action)
		}
	}
}

func TestVersionRefusesAnUnrecordedVersion(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	// The item starts at version 5, as if versions 1 to 4 were never kept.
	id := insertItemAt(t, d, 5)
	tests := []struct {
		name string
		n    int64
	}{
		{"zero", 0},
		{"below the oldest kept", 4},
		{"above the current", 6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, _, err := s.Version(t.Context(), id, tt.n); !errors.Is(err, ErrNoVersion) {
				t.Errorf("Version(%d) err = %v, want ErrNoVersion", tt.n, err)
			}
		})
	}
}

func TestTheFirstKeptVersionHasNoEarlierOne(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	id := insertItemAt(t, d, 5)
	item, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	mustPatch(t, s, item, Patch{Name: Set("New")})

	cur, prev, latest, err := s.Version(t.Context(), id, 5)
	if err != nil || prev != nil || latest != 6 || !reflect.DeepEqual(cur.Item, item) {
		t.Errorf("Version(5) = %+v, %+v, latest %d, %v; want %+v with no earlier one at latest 6", cur.Item, prev, latest, err, item)
	}
	pairs, err := s.VersionPairs(t.Context(), []VersionRef{{ID: id, Version: 5}})
	if err != nil {
		t.Fatal(err)
	}
	if p := pairs[VersionRef{ID: id, Version: 5}]; p[0] != nil || p[1] == nil || !reflect.DeepEqual(*p[1], item) {
		t.Errorf("pair of version 5 = %+v, want no earlier one and %+v", p, item)
	}
}

func TestVersionPairsReadBothSidesOfEachChange(t *testing.T) {
	s := NewItems(openDB(t))
	first := threeVersions(t, s)
	other := mustCreate(t, s, NewItem{SKU: "KIT-2", Name: "Other"})
	other2 := mustPatch(t, s, other, Patch{Name: Set("Other two")})
	id := first[0].ID

	refs := []VersionRef{
		{ID: id, Version: 3}, {ID: id, Version: 2}, {ID: id, Version: 1},
		{ID: other.ID, Version: 2}, {ID: id, Version: 9}, {ID: 99, Version: 1},
	}
	got, err := s.VersionPairs(t.Context(), refs)
	if err != nil {
		t.Fatal(err)
	}
	want := map[VersionRef][2]*Item{
		{ID: id, Version: 3}:       {&first[1], &first[2]},
		{ID: id, Version: 2}:       {&first[0], &first[1]},
		{ID: id, Version: 1}:       {nil, &first[0]},
		{ID: other.ID, Version: 2}: {&other, &other2},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pairs = %v, want %v", got, want)
	}

	t.Run("no refs", func(t *testing.T) {
		got, err := s.VersionPairs(t.Context(), nil)
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("VersionPairs(nil) = %v, %v, want an empty map", got, err)
		}
	})
}

func TestNamesReadTheCurrentNameOfEachItem(t *testing.T) {
	s := NewItems(openDB(t))
	one := threeVersions(t, s)[2]
	two := mustCreate(t, s, NewItem{SKU: "KIT-2", Name: "Other"})

	got, err := s.Names(t.Context(), []int64{one.ID, two.ID, 99})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]string{one.ID: "Three", two.ID: "Other"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Names = %v, want %v", got, want)
	}
}

func versionNumbersOf(versions []ItemVersion) []int64 {
	out := []int64{}
	for _, v := range versions {
		out = append(out, v.Item.Version)
	}
	return out
}

func TestVersionsBeforeReadsOnlyVersionsBelowTheCursor(t *testing.T) {
	s := NewItems(openDB(t))
	items := threeVersions(t, s)
	id := items[0].ID

	tests := []struct {
		name     string
		before   int64
		limit    int
		expected []int64
	}{
		{"zero starts at the newest", 0, 10, []int64{3, 2, 1}},
		{"zero within the limit", 0, 2, []int64{3, 2}},
		{"below the newest", 3, 10, []int64{2, 1}},
		{"below the oldest", 1, 10, []int64{}},
		{"above the newest", 9, 10, []int64{3, 2, 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.VersionsBefore(t.Context(), id, tt.before, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(versionNumbersOf(got), tt.expected) {
				t.Errorf("versions = %v, want %v", versionNumbersOf(got), tt.expected)
			}
		})
	}

	got, err := s.VersionsBefore(t.Context(), id, 0, 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("VersionsBefore(0, 1) = %v, %v", got, err)
	}
	if got[0].Action == nil || got[0].Action.Name != "item.edit" || !reflect.DeepEqual(got[0].Item.Tags, []string{}) {
		t.Errorf("newest = %+v, want the edit with no tags", got[0])
	}
	got, err = s.VersionsBefore(t.Context(), id, 2, 1)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Item.Tags, []string{"A", "b"}) {
		t.Errorf("version 1 = %+v, %v, want the tags it had", got, err)
	}
}

func TestVersionsBeforeOfAnUnknownItem(t *testing.T) {
	s := NewItems(openDB(t))
	for _, before := range []int64{0, 5} {
		if _, err := s.VersionsBefore(t.Context(), 99, before, 10); !errors.Is(err, ErrNoItem) {
			t.Errorf("VersionsBefore(99, %d) err = %v, want ErrNoItem", before, err)
		}
	}
}

func TestVersionsBeforeIgnoresAVersionRecordedBetweenPages(t *testing.T) {
	s := NewItems(openDB(t))
	items := threeVersions(t, s)

	first, err := s.VersionsBefore(t.Context(), items[0].ID, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	mustPatch(t, s, items[2], Patch{Name: Set("Four")})
	next, err := s.VersionsBefore(t.Context(), items[0].ID, first[len(first)-1].Item.Version, 2)
	if err != nil {
		t.Fatal(err)
	}
	got := append(versionNumbersOf(first), versionNumbersOf(next)...)
	if !slices.Equal(got, []int64{3, 2, 1}) {
		t.Errorf("versions over both pages = %v, want [3 2 1]", got)
	}
}
