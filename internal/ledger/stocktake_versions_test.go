package ledger

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// stocktakeVersionNumbers are the versions' numbers, in order.
func stocktakeVersionNumbers(versions []StocktakeVersion) []int64 {
	out := []int64{}
	for _, v := range versions {
		out = append(out, v.Stocktake.Version)
	}
	return out
}

// stocktakeHistory is a stocktake with five versions and the purchase behind
// its cost.
type stocktakeHistory struct {
	stocktake, purchase int64
	bob, carol          audit.Actor
}

// makeStocktakeHistory buys 10 of item A at 10.00 and counts 8 of them, then:
// bob edits the count to 7 (version 2); carol edits the purchase to 12.00,
// which re-costs the stocktake (version 3); bob voids the stocktake
// (version 4); carol edits the purchase to 14.00, which leaves the voided
// stocktake alone; and bob restores it (version 5).
func makeStocktakeHistory(
	t *testing.T, s *Stocktakes, p *Purchases, addUserAs func(id int64, name string) audit.Actor,
) stocktakeHistory {
	t.Helper()
	h := stocktakeHistory{bob: addUserAs(3, "bob"), carol: addUserAs(4, "carol")}
	h.purchase = mustBuy(t, p, buy(1, 10, "10.00"))
	created, _, err := s.Create(t.Context(), actor, "", NewStocktake{Note: "counted", Lines: []NewStocktakeLine{tally(1, 10, 8, "")}})
	if err != nil {
		t.Fatal(err)
	}
	h.stocktake = created.ID
	steps := []struct {
		name string
		do   func() error
	}{
		{"edit stocktake", func() error {
			_, err := s.Edit(t.Context(), h.bob, h.stocktake, editStocktake(1, "counted", tally(1, 10, 7, "")))
			return err
		}},
		{"edit purchase", func() error {
			_, err := p.Edit(t.Context(), h.carol, h.purchase, edit(1, buy(1, 10, "12.00")))
			return err
		}},
		{"void stocktake", func() error { _, err := s.Void(t.Context(), h.bob, h.stocktake, 3); return err }},
		{"edit purchase again", func() error {
			_, err := p.Edit(t.Context(), h.carol, h.purchase, edit(2, buy(1, 10, "14.00")))
			return err
		}},
		{"restore stocktake", func() error { _, err := s.Restore(t.Context(), h.bob, h.stocktake, 4); return err }},
	}
	for _, step := range steps {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}
	return h
}

func TestStocktakeVersionsShowEachVersionWithItsActionAndCounts(t *testing.T) {
	t.Parallel()
	d, p, _, s := openStocktakeStore(t)
	h := makeStocktakeHistory(t, s, p, func(id int64, name string) audit.Actor { return addUser(t, d, id, name) })

	got, total, err := s.Versions(t.Context(), h.stocktake, 0, 10)
	if err != nil || total != 5 || !slices.Equal(stocktakeVersionNumbers(got), []int64{5, 4, 3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 5 to 1 of 5", stocktakeVersionNumbers(got), total, err)
	}
	line := func(kind string, fields []FieldChange, oldCounted, newCounted int64) []StocktakeLineChange {
		return []StocktakeLineChange{{
			LineChange: LineChange{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: kind, Fields: fields},
			Expected:   10, OldCounted: oldCounted, NewCounted: newCounted,
		}}
	}
	tests := []struct {
		name       string
		v          StocktakeVersion
		action     string
		by         int64
		recostBy   *RecostBy
		header     []string
		isVoided   bool
		liveLines  int
		lineChange []StocktakeLineChange
	}{
		{
			name: "restore", v: got[0], action: "stocktake.restore", by: 3, header: []string{"voided_at"},
			liveLines: 1, lineChange: line(LineChanged, []FieldChange{}, 7, 7),
		},
		{
			name: "void", v: got[1], action: "stocktake.void", by: 3, header: []string{"voided_at"}, isVoided: true,
			lineChange: line(LineRemoved, []FieldChange{}, 7, 0),
		},
		{
			name: "recost by a purchase edit", v: got[2], by: 0, liveLines: 1,
			recostBy: &RecostBy{
				Resource: "purchases", ResourceID: h.purchase, Version: 2,
				Action: catalog.VersionAction{UserID: 4, Via: "session", Name: "purchase.edit"}, IsCascade: true,
			},
			lineChange: []StocktakeLineChange{},
		},
		{
			name: "edit", v: got[3], action: "stocktake.edit", by: 3, liveLines: 1,
			lineChange: line(LineChanged, []FieldChange{{Field: "counted", Old: "8", New: "7"}}, 8, 7),
		},
		{
			name: "create", v: got[4], action: "stocktake.create", by: actor.UserID, liveLines: 1,
			lineChange: line(LineAdded, []FieldChange{}, 0, 8),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := tt.v
			if tt.action == "" && v.Action != nil {
				t.Errorf("action = %+v, want none", v.Action)
			}
			if tt.action != "" && (v.Action == nil || v.Action.Name != tt.action || v.Action.UserID != tt.by) {
				t.Errorf("action = %+v, want %s by %d", v.Action, tt.action, tt.by)
			}
			if v.Stocktake.LastChangedByID != tt.by || v.Stocktake.MadeByID != actor.UserID {
				t.Errorf("last changed by %d, made by %d; want %d, %d",
					v.Stocktake.LastChangedByID, v.Stocktake.MadeByID, tt.by, actor.UserID)
			}
			if tt.recostBy == nil && v.RecostBy != nil {
				t.Errorf("re-costed by %+v, want none", v.RecostBy)
			}
			if tt.recostBy != nil {
				if v.RecostBy == nil {
					t.Fatal("re-costed by nobody, want the purchase edit")
				}
				v.RecostBy.Action.At = tt.recostBy.Action.At
				if !reflect.DeepEqual(v.RecostBy, tt.recostBy) {
					t.Errorf("re-costed by %+v, want %+v", v.RecostBy, tt.recostBy)
				}
			}
			fields := []string{}
			for _, f := range v.Header {
				fields = append(fields, f.Field)
			}
			if !slices.Equal(fields, tt.header) {
				t.Errorf("header changes %v, want %v", fields, tt.header)
			}
			if v.Stocktake.VoidedAt.IsZero() == tt.isVoided || len(v.Stocktake.Lines) != tt.liveLines {
				t.Errorf("stocktake = %+v, want voided %t and %d live lines", v.Stocktake, tt.isVoided, tt.liveLines)
			}
			if !reflect.DeepEqual(v.Lines, tt.lineChange) {
				t.Errorf("line changes = %+v, want %+v", v.Lines, tt.lineChange)
			}
		})
	}

	t.Run("a void sets voided_at and a restore clears it", func(t *testing.T) {
		if f := got[1].Header[0]; f.Old != "" || f.New == "" {
			t.Errorf("void header change = %+v, want voided_at set", f)
		}
		if f := got[0].Header[0]; f.Old == "" || f.New != "" {
			t.Errorf("restore header change = %+v, want voided_at cleared", f)
		}
	})
	t.Run("only the re-costing version names the purchase", func(t *testing.T) {
		for _, v := range []StocktakeVersion{got[0], got[1], got[3], got[4]} {
			if v.RecostBy != nil {
				t.Errorf("version %d re-costed by %+v, want none", v.Stocktake.Version, v.RecostBy)
			}
		}
	})
	t.Run("a re-costing version changes no visible field", func(t *testing.T) {
		v := got[2]
		if len(v.Header) != 0 || len(v.Lines) != 0 || v.Stocktake.Lines[0].Counted != 7 {
			t.Errorf("version 3 = %+v, want no header or line change and the line still counting 7", v)
		}
	})
}

func TestStocktakeVersionsShowTheCountsAndTypedUnitCostBeforeAndAfter(t *testing.T) {
	t.Parallel()
	_, p, _, s := openStocktakeStore(t)
	mustBuy(t, p, buy(1, 10, "10.00"))
	made, _, err := s.Create(t.Context(), actor, "", NewStocktake{
		Note: "counted", Lines: []NewStocktakeLine{tally(1, 10, 12, "15.00"), tally(2, 0, 0, "")},
	})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := s.Edit(t.Context(), actor, made.ID, editStocktake(1, "recounted", tally(1, 10, 13, "16.00"), tally(2, 0, 0, "")))
	if err != nil {
		t.Fatal(err)
	}
	if edited.Version != 2 {
		t.Fatalf("version = %d, want 2", edited.Version)
	}

	got, total, err := s.Versions(t.Context(), made.ID, 0, 10)
	if err != nil || total != 2 {
		t.Fatalf("Versions = %d versions of %d, %v; want 2 of 2", len(got), total, err)
	}
	wantEdit := []StocktakeLineChange{{
		LineChange: LineChange{
			LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: LineChanged,
			Fields: []FieldChange{{Field: "counted", Old: "12", New: "13"}, {Field: "unit_cost", Old: "15.00", New: "16.00"}},
		},
		Expected: 10, OldCounted: 12, NewCounted: 13, OldUnitCost: "15.00", NewUnitCost: "16.00",
	}}
	if !reflect.DeepEqual(got[0].Lines, wantEdit) {
		t.Errorf("version 2 line changes = %+v, want %+v", got[0].Lines, wantEdit)
	}
	if want := []FieldChange{{Field: "note", Old: "counted", New: "recounted"}}; !reflect.DeepEqual(got[0].Header, want) {
		t.Errorf("version 2 header changes = %+v, want %+v", got[0].Header, want)
	}
	if l := got[0].Stocktake.Lines[0]; l.UnitCost != "16.00" || l.Counted != 13 || l.Change != 3 {
		t.Errorf("version 2 line = %+v, want 13 counted, a change of 3 and unit cost 16.00", l)
	}
	if l := got[1].Lines[0]; l.NewUnitCost != "15.00" || l.OldUnitCost != "" || l.Kind != LineAdded {
		t.Errorf("version 1 line change = %+v, want it added with unit cost 15.00", l)
	}
}

func TestStocktakeVersionsNeverShowACost(t *testing.T) {
	t.Parallel()
	var walk func(t *testing.T, typ reflect.Type, seen map[reflect.Type]bool)
	walk = func(t *testing.T, typ reflect.Type, seen map[reflect.Type]bool) {
		t.Helper()
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for i := range typ.NumField() {
			f := typ.Field(i)
			isCostField := strings.Contains(strings.ToLower(f.Name), "cost")
			isUnitCost := strings.HasSuffix(f.Name, "UnitCost")
			isMarker := f.Name == "RecostBy" || f.Name == "CostChanged"
			if isCostField && !isUnitCost && !isMarker {
				t.Errorf("%s.%s shows a cost", typ.Name(), f.Name)
			}
			walk(t, f.Type, seen)
		}
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[StocktakeVersion](), reflect.TypeFor[StocktakeLineChange]()} {
		t.Run(typ.Name(), func(t *testing.T) { walk(t, typ, map[reflect.Type]bool{}) })
	}

	t.Run("the version query reads no line cost", func(t *testing.T) {
		if strings.Contains(stocktakeVersionsSQL, "line_cost") {
			t.Error("stocktake_versions.sql names line_cost")
		}
	})
}

func TestStocktakeVersionsPageByOffsetAndByCursor(t *testing.T) {
	t.Parallel()
	d, p, _, s := openStocktakeStore(t)
	h := makeStocktakeHistory(t, s, p, func(id int64, name string) audit.Actor { return addUser(t, d, id, name) })

	t.Run("by offset", func(t *testing.T) {
		tests := []struct {
			name          string
			offset, limit int
			want          []int64
		}{
			{"the first page", 0, 2, []int64{5, 4}},
			{"the middle", 2, 2, []int64{3, 2}},
			{"a short last page", 4, 2, []int64{1}},
			{"past the end", 5, 2, []int64{}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, total, err := s.Versions(t.Context(), h.stocktake, tt.offset, tt.limit)
				if err != nil || total != 5 || !slices.Equal(stocktakeVersionNumbers(got), tt.want) {
					t.Errorf("Versions = %v of %d, %v; want %v of 5", stocktakeVersionNumbers(got), total, err, tt.want)
				}
			})
		}
	})

	t.Run("by cursor", func(t *testing.T) {
		tests := []struct {
			name          string
			before, limit int64
			want          []int64
		}{
			{"from the newest", 0, 2, []int64{5, 4}},
			{"below a version", 4, 2, []int64{3, 2}},
			{"the last", 2, 5, []int64{1}},
			{"below the first", 1, 2, []int64{}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, err := s.VersionsBefore(t.Context(), h.stocktake, tt.before, int(tt.limit))
				if err != nil || !slices.Equal(stocktakeVersionNumbers(got), tt.want) {
					t.Errorf("VersionsBefore = %v, %v; want %v", stocktakeVersionNumbers(got), err, tt.want)
				}
			})
		}
	})

	t.Run("refusals", func(t *testing.T) {
		if _, _, err := s.Versions(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoStocktake) {
			t.Errorf("Versions of an unknown stocktake = %v, want ErrNoStocktake", err)
		}
		if _, err := s.VersionsBefore(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoStocktake) {
			t.Errorf("VersionsBefore of an unknown stocktake = %v, want ErrNoStocktake", err)
		}
		if _, err := s.VersionsBefore(t.Context(), 99, 1, 10); !errors.Is(err, ErrNoStocktake) {
			t.Errorf("VersionsBefore below the first of an unknown stocktake = %v, want ErrNoStocktake", err)
		}
		if _, _, err := s.Versions(t.Context(), h.stocktake, -1, 10); err == nil {
			t.Error("Versions at offset -1 = nil, want an error")
		}
		if _, _, err := s.Versions(t.Context(), h.stocktake, 0, 0); err == nil {
			t.Error("Versions with limit 0 = nil, want an error")
		}
		if _, err := s.VersionsBefore(t.Context(), h.stocktake, -1, 10); err == nil {
			t.Error("VersionsBefore -1 = nil, want an error")
		}
	})
}

func TestStocktakeVersionReturnsAVersionWithTheOneBefore(t *testing.T) {
	t.Parallel()
	d, p, _, s := openStocktakeStore(t)
	h := makeStocktakeHistory(t, s, p, func(id int64, name string) audit.Actor { return addUser(t, d, id, name) })

	tests := []struct {
		name     string
		n        int64
		wantPrev int64
	}{
		{"the current version", 5, 4},
		{"a middle version", 3, 2},
		{"the first version", 1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cur, prev, latest, err := s.Version(t.Context(), h.stocktake, tt.n)
			if err != nil || cur.Stocktake.Version != tt.n || latest != 5 {
				t.Fatalf("Version = %d, latest %d, %v; want version %d, latest 5", cur.Stocktake.Version, latest, err, tt.n)
			}
			if tt.wantPrev == 0 {
				if prev != nil {
					t.Errorf("previous = %+v, want none", prev)
				}
				return
			}
			if prev == nil || prev.Stocktake.Version != tt.wantPrev {
				t.Errorf("previous = %+v, want version %d", prev, tt.wantPrev)
			}
		})
	}

	t.Run("a version that does not exist", func(t *testing.T) {
		for _, n := range []int64{0, -1, 6} {
			if _, _, _, err := s.Version(t.Context(), h.stocktake, n); !errors.Is(err, ErrNoVersion) {
				t.Errorf("Version %d = %v, want ErrNoVersion", n, err)
			}
		}
		if _, _, _, err := s.Version(t.Context(), 99, 1); !errors.Is(err, ErrNoStocktake) {
			t.Errorf("Version of an unknown stocktake = %v, want ErrNoStocktake", err)
		}
	})
}
