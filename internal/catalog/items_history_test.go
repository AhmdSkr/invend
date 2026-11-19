package catalog

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

type historyRow struct {
	version int64
	name    string
	tags    string
}

// historyOf returns the history rows of item id, oldest first.
func historyOf(t *testing.T, d *db.DB, id int64) []historyRow {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT version, name, tags FROM items_history WHERE id = ? ORDER BY version", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []historyRow
	for rows.Next() {
		var r historyRow
		if err := rows.Scan(&r.version, &r.name, &r.tags); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCreateStartsAtVersionOneWithNoHistory(t *testing.T) {
	d := openDB(t)
	item := mustCreate(t, NewItems(d), NewItem{SKU: "KIT-1", Name: "Kit", Tags: []string{"a"}})
	if item.Version != 1 {
		t.Errorf("Version = %d, want 1", item.Version)
	}
	if got := historyOf(t, d, item.ID); len(got) != 0 {
		t.Errorf("history = %v, want none", got)
	}
}

func TestEveryWriteRaisesTheVersionByOneAndKeepsTheOldOne(t *testing.T) {
	archive := func(s *Items, it Item) (Item, error) { return s.Archive(t.Context(), actor, it.ID) }
	tests := []struct {
		name string
		// prep brings the item to the state the write starts from.
		prep  func(*Items, Item) Item
		write func(*Items, Item) (Item, error)
	}{
		{"patching fields", nil, func(s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{Name: Set("New"), Category: Set("tools")}, it.Version)
		}},
		{"patching tags only", nil, func(s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{Tags: Set([]string{"c"})}, it.Version)
		}},
		{"patching tags with one added", nil, func(s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{Tags: Set([]string{"A", "B", "extra"})}, it.Version)
		}},
		{"archiving", nil, archive},
		{"unarchiving", func(s *Items, it Item) Item {
			got, err := s.Archive(t.Context(), actor, it.ID)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}, func(s *Items, it Item) (Item, error) { return s.Unarchive(t.Context(), actor, it.ID) }},
		{"setting an image", nil, func(s *Items, it Item) (Item, error) {
			return s.SetImage(t.Context(), actor, it.ID, pngBytes, it.Version)
		}},
		{"removing an image", func(s *Items, it Item) Item { return mustSetImage(t, s, it, pngBytes) },
			func(s *Items, it Item) (Item, error) { return s.RemoveImage(t.Context(), actor, it.ID, it.Version) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			s := NewItems(d)
			before := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Tags: []string{"b", "a"}})
			if tt.prep != nil {
				before = tt.prep(s, before)
			}

			got, err := tt.write(s, before)
			if err != nil {
				t.Fatalf("write: %v", err)
			}
			if got.Version != before.Version+1 {
				t.Errorf("Version = %d, want %d (a raise by two means the trigger fired twice)", got.Version, before.Version+1)
			}
			wantItem(t, s, got)

			// Versions 1 to before.Version are each kept once, and nothing else.
			history := historyOf(t, d, before.ID)
			if int64(len(history)) != before.Version {
				t.Fatalf("history holds %d rows, want %d", len(history), before.Version)
			}
			last := history[len(history)-1]
			wantTags := strings.Join(before.Tags, ",")
			if last.version != before.Version || last.name != before.Name || last.tags != wantTags {
				t.Errorf("last history row = %+v, want version %d, name %q, tags %q", last, before.Version, before.Name, wantTags)
			}
		})
	}
}

func TestAWriteThatChangesNothingWritesNothing(t *testing.T) {
	tests := []struct {
		name  string
		write func(*Items, Item) (Item, error)
		want  error
	}{
		{"an empty patch", func(s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{}, it.Version)
		}, nil},
		{"the same values", func(s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{Name: Set(it.Name), Description: Set(it.Description), SellingPrice: Set("1.00")}, it.Version)
		}, nil},
		{"the same tags in another case and order", func(s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{Tags: Set([]string{"B", "A"})}, it.Version)
		}, nil},
		{"a stale empty patch", func(s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{}, it.Version-1)
		}, ErrStale},
		{"setting the image the item has", func(s *Items, it Item) (Item, error) {
			return s.SetImage(t.Context(), actor, it.ID, pngBytes, it.Version)
		}, nil},
		{"archiving an archived item", func(s *Items, it Item) (Item, error) {
			return s.Archive(t.Context(), actor, it.ID)
		}, ErrWrongState},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			mustSetCode(t, NewCurrency(d), "USD", 0)
			s := NewItems(d)
			item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Tags: []string{"a", "b"}, SellingPrice: ptr("1.00")})
			item = mustSetImage(t, s, item, pngBytes)
			if strings.Contains(tt.name, "archived") {
				var err error
				if item, err = s.Archive(t.Context(), actor, item.ID); err != nil {
					t.Fatal(err)
				}
			}
			rows := len(historyOf(t, d, item.ID))

			got, err := tt.write(s, item)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if err == nil && (got.Version != item.Version || !got.UpdatedAt.Equal(item.UpdatedAt)) {
				t.Errorf("got version %d, want the unchanged %d", got.Version, item.Version)
			}
			wantItem(t, s, item)
			if n := len(historyOf(t, d, item.ID)); n != rows {
				t.Errorf("history grew from %d to %d rows", rows, n)
			}
		})
	}
}

func TestTwoEditsInARowKeepVersionsOneAndTwo(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "One", Tags: []string{"x"}})
	item, err := s.Patch(t.Context(), actor, item.ID, Patch{Name: Set("Two")}, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	item, err = s.Patch(t.Context(), actor, item.ID, Patch{Name: Set("Three"), Tags: Clear[[]string]()}, item.Version)
	if err != nil {
		t.Fatal(err)
	}
	want := []historyRow{{1, "One", "x"}, {2, "Two", "x"}}
	if got := historyOf(t, d, item.ID); !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
	if item.Version != 3 {
		t.Errorf("Version = %d, want 3", item.Version)
	}
}
