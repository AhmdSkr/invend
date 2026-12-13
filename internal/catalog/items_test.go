package catalog

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func ptr[T any](v T) *T { return &v }

// mustCreate creates in, with the unit pcs when it names none, and returns
// the stored item.
func mustCreate(t *testing.T, s *Items, in NewItem) Item {
	t.Helper()
	if in.Unit == "" {
		in.Unit = "pcs"
	}
	item, err := s.Create(t.Context(), actor, in)
	if err != nil {
		t.Fatalf("Create(%+v): %v", in, err)
	}
	return item
}

// wantItem fails unless the item stored under want.ID is want.
func wantItem(t *testing.T, s *Items, want Item) {
	t.Helper()
	got, err := s.Get(t.Context(), want.ID)
	if err != nil {
		t.Fatalf("Get(%d): %v", want.ID, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("stored %+v, want %+v", got, want)
	}
}

// wantFields fails unless err is a *ValidationError naming exactly fields.
func wantFields(t *testing.T, err error, fields ...string) {
	t.Helper()
	ve, ok := errors.AsType[*ValidationError](err)
	if !ok {
		t.Fatalf("err = %v, want a *ValidationError", err)
	}
	var got []string
	for _, f := range ve.Fields {
		if f.Reason == "" {
			t.Errorf("field %s has no reason", f.Field)
		}
		got = append(got, f.Field)
	}
	if !slices.Equal(got, fields) {
		t.Errorf("refused fields %q, want %q", got, fields)
	}
}

func countItems(t *testing.T, d *db.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreateAndGetRoundTrip(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	item := mustCreate(t, s, NewItem{SKU: " kit-1 ", Name: " Kit ", Description: "  ", Unit: " box ", Tags: []string{"red", "Blue", " apple"}})

	want := Item{
		ID: item.ID, SKU: "kit-1", Name: "Kit", Unit: "box", Tags: []string{"apple", "Blue", "red"},
		Version: 1, CreatedAt: item.CreatedAt, UpdatedAt: item.CreatedAt,
	}
	if !reflect.DeepEqual(item, want) {
		t.Errorf("Create = %+v, want %+v", item, want)
	}
	if item.CreatedAt.IsZero() || item.IsArchived() || item.HasImage {
		t.Errorf("Create = %+v, want a creation time, active and no image", item)
	}
	wantItem(t, s, want)

	var nulls int
	err := d.QueryRowContext(t.Context(),
		"SELECT (description IS NULL) + (unit IS NULL) + (category IS NULL) + (selling_price IS NULL) FROM items WHERE id = ?",
		item.ID).Scan(&nulls)
	if err != nil {
		t.Fatal(err)
	}
	if nulls != 3 {
		t.Errorf("%d of the columns are NULL, want 3: every optional one and not the unit", nulls)
	}
}

func TestCreateWithNoTagsHasAnEmptyList(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	if item.Tags == nil || len(item.Tags) != 0 {
		t.Errorf("Tags = %#v, want an empty list", item.Tags)
	}
}

func TestCreateReportsEveryBadField(t *testing.T) {
	d := openDB(t)
	_, err := NewItems(d).Create(t.Context(), actor, NewItem{
		SKU: " ", Name: "", Description: "a\x00", Unit: "\x01", Category: "\x02",
		Tags: []string{"a", "A"}, SellingPrice: ptr("12"),
	})
	wantFields(t, err, FieldSKU, FieldName, FieldDescription, FieldUnit, FieldCategory, FieldTags, FieldSellingPrice)
	if n := countItems(t, d); n != 0 {
		t.Errorf("%d items stored after a refusal, want 0", n)
	}
}

func TestCreateRefusesABadUnit(t *testing.T) {
	tests := []struct {
		name string
		unit string
	}{
		{"no unit", ""},
		{"a blank unit", "  "},
		{"a unit of 51", strings.Repeat("a", 51)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			_, err := NewItems(d).Create(t.Context(), actor, NewItem{SKU: "KIT-1", Name: "Kit", Unit: tt.unit})
			wantFields(t, err, FieldUnit)
			if n := countItems(t, d); n != 0 {
				t.Errorf("%d items stored after a refusal, want 0", n)
			}
		})
	}
}

func TestCreateWithAPrice(t *testing.T) {
	d := openDB(t)
	mustSetCode(t, NewCurrency(d), "USD", 0)
	s := NewItems(d)

	tests := []struct {
		name  string
		price string
		want  int64
	}{
		{"cents", "12.50", 1250},
		{"zero is a price", "0", 0},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := mustCreate(t, s, NewItem{SKU: "KIT-" + string(rune('a'+i)), Name: "Kit", SellingPrice: ptr(tt.price)})
			if item.SellingPrice == nil || *item.SellingPrice != tt.want {
				t.Errorf("SellingPrice = %v, want %d", item.SellingPrice, tt.want)
			}
			wantItem(t, s, item)
		})
	}

	_, err := s.Create(t.Context(), actor, NewItem{SKU: "KIT-z", Name: "Kit", Unit: "pcs", SellingPrice: ptr("1.234")})
	wantFields(t, err, FieldSellingPrice)
}

func TestCreateWithAPriceBeforeTheCurrencyIsSet(t *testing.T) {
	d := openDB(t)
	_, err := NewItems(d).Create(t.Context(), actor, NewItem{SKU: "KIT-1", Name: "Kit", Unit: "pcs", SellingPrice: ptr("12")})
	wantFields(t, err, FieldSellingPrice)
	if n := countItems(t, d); n != 0 {
		t.Errorf("%d items stored after a refusal, want 0", n)
	}
}

func TestCreateRefusesASKUTakenIgnoringCase(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	if _, err := s.Create(t.Context(), actor, NewItem{SKU: "kit-1", Name: "Other", Unit: "pcs", Tags: []string{"x"}}); !errors.Is(err, ErrSKUTaken) {
		t.Errorf("Create = %v, want ErrSKUTaken", err)
	}
	if n := countItems(t, d); n != 1 {
		t.Errorf("%d items stored, want 1", n)
	}
}

func TestGetAMissingItem(t *testing.T) {
	if _, err := NewItems(openDB(t)).Get(t.Context(), 42); !errors.Is(err, ErrNoItem) {
		t.Errorf("Get = %v, want ErrNoItem", err)
	}
}

func TestPatchKeepsClearsAndSets(t *testing.T) {
	d := openDB(t)
	mustSetCode(t, NewCurrency(d), "USD", 0)
	s := NewItems(d)
	item := mustCreate(t, s, NewItem{
		SKU: "KIT-1", Name: "Kit", Description: "old", Unit: "box", Category: "tools",
		Tags: []string{"a", "b"}, SellingPrice: ptr("1.00"),
	})

	got, err := s.Patch(t.Context(), actor, item.ID, Patch{
		Name:        Set(" New kit "),
		Description: Clear[string](),
		Unit:        Set(" crate "),
		Category:    Set("parts"),
	}, item.Version)
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	want := item
	want.Name, want.Description, want.Unit, want.Category = "New kit", "", "crate", "parts"
	want.Version, want.UpdatedAt = item.Version+1, got.UpdatedAt
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Patch = %+v, want %+v", got, want)
	}
	if got.UpdatedAt.Before(item.UpdatedAt) {
		t.Errorf("UpdatedAt went back from %v to %v", item.UpdatedAt, got.UpdatedAt)
	}
	wantItem(t, s, want)

	var nulls int
	err = d.QueryRowContext(t.Context(),
		"SELECT (description IS NULL) + (unit IS NULL) FROM items WHERE id = ?", item.ID).Scan(&nulls)
	if err != nil {
		t.Fatal(err)
	}
	if nulls != 1 {
		t.Errorf("%d of description and unit are NULL, want only the cleared description", nulls)
	}
}

func TestPatchWithNothingChangesNothing(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	got, err := s.Patch(t.Context(), actor, item.ID, Patch{}, item.Version)
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if !reflect.DeepEqual(got, item) {
		t.Errorf("Patch = %+v, want the item as it was, %+v", got, item)
	}
	wantItem(t, s, item)
}

func TestPatchRefusesClearingARequiredField(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	_, err := s.Patch(t.Context(), actor, item.ID, Patch{SKU: Clear[string](), Name: Set("  "), Unit: Clear[string](), Category: Set("box")}, item.Version)
	wantFields(t, err, FieldSKU, FieldName, FieldUnit)
	wantItem(t, s, item)
}

func TestPatchRefusesABadUnit(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Unit: "box"})

	tests := []struct {
		name string
		unit Change[string]
	}{
		{"cleared", Clear[string]()},
		{"blank", Set("  ")},
		{"of 51", Set(strings.Repeat("a", 51))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.Patch(t.Context(), actor, item.ID, Patch{Unit: tt.unit}, item.Version)
			wantFields(t, err, FieldUnit)
			wantItem(t, s, item)
		})
	}
}

func TestPatchReplacesTags(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Tags: []string{"a", "b"}})

	tests := []struct {
		name string
		tags Change[[]string]
		want []string
	}{
		{"absent keeps them", Change[[]string]{}, []string{"a", "b"}},
		{"a list replaces them", Set([]string{"Z", "c"}), []string{"c", "Z"}},
		{"an empty list clears them", Set([]string{}), []string{}},
		{"a list again", Set([]string{"x"}), []string{"x"}},
		{"null clears them", Clear[[]string](), []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.Patch(t.Context(), actor, item.ID, Patch{Tags: tt.tags}, item.Version)
			if err != nil {
				t.Fatalf("Patch: %v", err)
			}
			if got.Tags == nil || !slices.Equal(got.Tags, tt.want) {
				t.Errorf("Tags = %#v, want %#v", got.Tags, tt.want)
			}
			wantItem(t, s, got)
			item = got
		})
	}

	_, err := s.Patch(t.Context(), actor, item.ID, Patch{Tags: Set([]string{"a", "A"})}, item.Version)
	wantFields(t, err, FieldTags)
	wantItem(t, s, item)
}

func TestPatchSetsAndClearsThePrice(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})

	_, err := s.Patch(t.Context(), actor, item.ID, Patch{SellingPrice: Set("5")}, item.Version)
	wantFields(t, err, FieldSellingPrice)
	wantItem(t, s, item)

	mustSetCode(t, NewCurrency(d), "JPY", 0)
	got, err := s.Patch(t.Context(), actor, item.ID, Patch{SellingPrice: Set("1250")}, item.Version)
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if got.SellingPrice == nil || *got.SellingPrice != 1250 {
		t.Errorf("SellingPrice = %v, want 1250", got.SellingPrice)
	}

	_, err = s.Patch(t.Context(), actor, item.ID, Patch{SellingPrice: Set("12.5")}, got.Version)
	wantFields(t, err, FieldSellingPrice)
	wantItem(t, s, got)

	cleared, err := s.Patch(t.Context(), actor, item.ID, Patch{SellingPrice: Clear[string]()}, got.Version)
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if cleared.SellingPrice != nil {
		t.Errorf("SellingPrice = %d, want none", *cleared.SellingPrice)
	}
}

func TestPatchRefusesAStaleVersion(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	for _, version := range []int64{item.Version - 1, item.Version + 1} {
		if _, err := s.Patch(t.Context(), actor, item.ID, Patch{Name: Set("New")}, version); !errors.Is(err, ErrStale) {
			t.Errorf("Patch at version %d = %v, want ErrStale", version, err)
		}
	}
	wantItem(t, s, item)
}

func TestPatchChecksInOrder(t *testing.T) {
	s := NewItems(openDB(t))
	mustCreate(t, s, NewItem{SKU: "TAKEN", Name: "Other"})
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	archived, err := s.Archive(t.Context(), actor, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	bad := Patch{SKU: Set("taken"), Name: Clear[string]()}
	taken := Patch{SKU: Set("taken")}

	tests := []struct {
		name    string
		id      int64
		patch   Patch
		version int64
		want    error
	}{
		{"a missing item beats a stale version", 999, bad, 0, ErrNoItem},
		{"a stale version beats archived", item.ID, bad, item.Version, ErrStale},
		{"archived beats bad fields", item.ID, bad, archived.Version, ErrArchived},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.Patch(t.Context(), actor, tt.id, tt.patch, tt.version); !errors.Is(err, tt.want) {
				t.Errorf("Patch = %v, want %v", err, tt.want)
			}
			wantItem(t, s, archived)
		})
	}

	active, err := s.Unarchive(t.Context(), actor, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Patch(t.Context(), actor, item.ID, bad, active.Version)
	wantFields(t, err, FieldName)
	if _, err := s.Patch(t.Context(), actor, item.ID, taken, active.Version); !errors.Is(err, ErrSKUTaken) {
		t.Errorf("Patch to a taken SKU = %v, want ErrSKUTaken", err)
	}
	wantItem(t, s, active)
}

func TestPatchMayChangeTheCaseOfItsOwnSKU(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
	got, err := s.Patch(t.Context(), actor, item.ID, Patch{SKU: Set("kit-1")}, item.Version)
	if err != nil {
		t.Fatalf("Patch: %v", err)
	}
	if got.SKU != "kit-1" {
		t.Errorf("SKU = %q, want kit-1", got.SKU)
	}
}

func TestArchiveAndUnarchive(t *testing.T) {
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})

	if _, err := s.Unarchive(t.Context(), actor, item.ID); !errors.Is(err, ErrWrongState) {
		t.Errorf("Unarchive of an active item = %v, want ErrWrongState", err)
	}
	wantItem(t, s, item)

	archived, err := s.Archive(t.Context(), actor, item.ID)
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	if !archived.IsArchived() || archived.Version != item.Version+1 || archived.UpdatedAt != archived.ArchivedAt {
		t.Errorf("Archive = %+v, want archived at version %d, updated when archived", archived, item.Version+1)
	}
	if archived.SKU != item.SKU {
		t.Errorf("SKU = %q after archiving, want %q kept", archived.SKU, item.SKU)
	}
	wantItem(t, s, archived)

	if _, err := s.Archive(t.Context(), actor, item.ID); !errors.Is(err, ErrWrongState) {
		t.Errorf("Archive of an archived item = %v, want ErrWrongState", err)
	}
	wantItem(t, s, archived)

	active, err := s.Unarchive(t.Context(), actor, item.ID)
	if err != nil {
		t.Fatalf("Unarchive: %v", err)
	}
	if active.IsArchived() || active.Version != archived.Version+1 {
		t.Errorf("Unarchive = %+v, want active at version %d", active, archived.Version+1)
	}
	wantItem(t, s, active)
}

func TestArchiveAndUnarchiveAMissingItem(t *testing.T) {
	s := NewItems(openDB(t))
	if _, err := s.Archive(t.Context(), actor, 42); !errors.Is(err, ErrNoItem) {
		t.Errorf("Archive = %v, want ErrNoItem", err)
	}
	if _, err := s.Unarchive(t.Context(), actor, 42); !errors.Is(err, ErrNoItem) {
		t.Errorf("Unarchive = %v, want ErrNoItem", err)
	}
}

func TestSchemaRefusalsMapToTheirErrors(t *testing.T) {
	d := openDB(t)
	_, err := d.ExecContext(t.Context(),
		"INSERT INTO items (sku, name, selling_price, created_at, updated_at) VALUES ('KIT-1', 'Kit', 5, 0, 0)")
	wantFields(t, writeRefusal(err), FieldSellingPrice)

	mustCreate(t, NewItems(d), NewItem{SKU: "KIT-1", Name: "Kit"})
	_, err = d.ExecContext(t.Context(), "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('kit-1', 'Kit', 0, 0)")
	if got := writeRefusal(err); !errors.Is(got, ErrSKUTaken) {
		t.Errorf("a taken sku maps to %v, want ErrSKUTaken", got)
	}
}

// countingQuerier counts the statements sent through it.
type countingQuerier struct {
	db.Querier
	statements int
}

func (c *countingQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.statements++
	return c.Querier.QueryContext(ctx, query, args...)
}

func (c *countingQuerier) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.statements++
	return c.Querier.QueryRowContext(ctx, query, args...)
}

func TestGetReadsTheItemAndItsTagsInOneStatement(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	tagged := mustCreate(t, s, NewItem{SKU: "A", Name: "A", Tags: []string{"red", "Blue", "apple", "Cherry"}})
	plain := mustCreate(t, s, NewItem{SKU: "B", Name: "B"})

	for _, tt := range []struct {
		name string
		id   int64
		tags []string
	}{
		{"tags in order ignoring case", tagged.ID, []string{"apple", "Blue", "Cherry", "red"}},
		{"no tags", plain.ID, []string{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := &countingQuerier{Querier: d}
			item, err := getItem(t.Context(), q, tt.id)
			if err != nil {
				t.Fatalf("getItem: %v", err)
			}
			if item.Tags == nil || !slices.Equal(item.Tags, tt.tags) {
				t.Errorf("Tags = %#v, want %#v", item.Tags, tt.tags)
			}
			if q.statements != 1 {
				t.Errorf("getItem sent %d statements, want 1", q.statements)
			}
		})
	}
}

func TestPatchOfTagsComparesThemExactly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		from, to    []string
		wantVersion bool
		wantTags    []string
	}{
		{"a change of case only is stored", []string{"red"}, []string{"Red"}, true, []string{"Red"}},
		{"the same tags in another order are no change", []string{"a", "b"}, []string{"b", "a"}, false,
			[]string{"a", "b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := NewItems(openDB(t))
			item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Tags: tt.from})
			got, err := s.Patch(t.Context(), actor, item.ID, Patch{Tags: Set(tt.to)}, item.Version)
			if err != nil {
				t.Fatalf("Patch: %v", err)
			}
			if rose := got.Version == item.Version+1; rose != tt.wantVersion {
				t.Errorf("Version = %d from %d, want raised = %v", got.Version, item.Version, tt.wantVersion)
			}
			if !slices.Equal(got.Tags, tt.wantTags) {
				t.Errorf("Tags = %#v, want %#v", got.Tags, tt.wantTags)
			}
			wantItem(t, s, got)
			if !tt.wantVersion {
				return
			}
			versions, _ := mustVersions(t, s, item.ID, 0, 10)
			if len(versions) != 2 || !slices.Equal(versions[1].Item.Tags, tt.from) {
				t.Errorf("versions = %+v, want the old spelling %#v kept", versions, tt.from)
			}
		})
	}
}

func TestPatchRefusesTagsThatDifferOnlyInCase(t *testing.T) {
	t.Parallel()
	s := NewItems(openDB(t))
	item := mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit", Tags: []string{"x"}})
	_, err := s.Patch(t.Context(), actor, item.ID, Patch{Tags: Set([]string{"red", "Red"})}, item.Version)
	wantFields(t, err, FieldTags)
	wantItem(t, s, item)
}
