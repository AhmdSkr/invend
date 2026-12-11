package ledger

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// wasteVersionNumbers are the versions' numbers, in order.
func wasteVersionNumbers(versions []WasteVersion) []int64 {
	out := []int64{}
	for _, v := range versions {
		out = append(out, v.Waste.Version)
	}
	return out
}

// wasteHistory is a waste with five versions and the purchase behind its cost.
type wasteHistory struct {
	waste, purchase int64
	bob, carol      audit.Actor
}

// makeWasteHistory buys 10 of item A at 10.00 and writes 2 of it off, then:
// bob edits the waste to 3 (version 2); carol edits the purchase to 12.00,
// which re-costs the waste (version 3); bob voids the waste (version 4); carol
// edits the purchase to 14.00, which leaves the voided waste alone; and bob
// restores it, costing it at its place at 14.00 (version 5).
func makeWasteHistory(t *testing.T, ws *Wastes, p *Purchases, addUserAs func(id int64, name string) audit.Actor) wasteHistory {
	t.Helper()
	h := wasteHistory{bob: addUserAs(3, "bob"), carol: addUserAs(4, "carol")}
	h.purchase = mustBuy(t, p, buy(1, 10, "10.00"))
	created, _, err := ws.Create(t.Context(), actor, "", NewWaste{Note: "spoiled", Lines: []NewWasteLine{discard(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	h.waste = created.ID
	steps := []struct {
		name string
		do   func() error
	}{
		{"edit waste", func() error {
			_, err := ws.Edit(t.Context(), h.bob, h.waste, editWaste(1, "spoiled", discard(1, 3)))
			return err
		}},
		{"edit purchase", func() error {
			_, err := p.Edit(t.Context(), h.carol, h.purchase, edit(1, buy(1, 10, "12.00")))
			return err
		}},
		{"void waste", func() error { _, err := ws.Void(t.Context(), h.bob, h.waste, 3); return err }},
		{"edit purchase again", func() error {
			_, err := p.Edit(t.Context(), h.carol, h.purchase, edit(2, buy(1, 10, "14.00")))
			return err
		}},
		{"restore waste", func() error { _, err := ws.Restore(t.Context(), h.bob, h.waste, 4); return err }},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
	}
	return h
}

func TestWasteVersionsShowEachVersionWithItsActionAndCosts(t *testing.T) {
	t.Parallel()
	d, p, ws := openWasteStore(t)
	h := makeWasteHistory(t, ws, p, func(id int64, name string) audit.Actor { return addUser(t, d, id, name) })

	got, total, err := ws.Versions(t.Context(), h.waste, 0, 10)
	if err != nil || total != 5 || !slices.Equal(wasteVersionNumbers(got), []int64{5, 4, 3, 2, 1}) {
		t.Fatalf("Versions = %v of %d, %v; want versions 5 to 1 of 5", wasteVersionNumbers(got), total, err)
	}
	line := func(kind string, fields []FieldChange, oldCost, newCost string) []WasteLineChange {
		return []WasteLineChange{{
			LineChange: LineChange{LineNo: 1, ItemID: 1, ItemSKU: "A", ItemName: "Item A", Kind: kind, Fields: fields},
			OldCost:    oldCost, NewCost: newCost,
		}}
	}
	tests := []struct {
		name       string
		v          WasteVersion
		action     string
		by         int64
		recostBy   *RecostBy
		header     []string
		isVoided   bool
		liveLines  int
		totalCost  int64
		lineChange []WasteLineChange
	}{
		{
			name: "restore", v: got[0], action: "waste.restore", by: 3, header: []string{"voided_at"},
			liveLines: 1, totalCost: 4200, lineChange: line(LineChanged, []FieldChange{}, "36.00", "42.00"),
		},
		{
			name: "void", v: got[1], action: "waste.void", by: 3, header: []string{"voided_at"}, isVoided: true,
			lineChange: line(LineRemoved, []FieldChange{}, "36.00", ""),
		},
		{
			name: "recost by a purchase edit", v: got[2], by: 0, liveLines: 1, totalCost: 3600,
			recostBy: &RecostBy{
				Resource: "purchases", ResourceID: h.purchase, Version: 2,
				Action: catalog.VersionAction{UserID: 4, Via: "session", Name: "purchase.edit"}, IsCascade: true,
			},
			lineChange: line(LineChanged, []FieldChange{}, "30.00", "36.00"),
		},
		{
			name: "edit", v: got[3], action: "waste.edit", by: 3, liveLines: 1, totalCost: 3000,
			lineChange: line(LineChanged, []FieldChange{{Field: "quantity", Old: "2", New: "3"}}, "20.00", "30.00"),
		},
		{
			name: "create", v: got[4], action: "waste.create", by: actor.UserID, liveLines: 1, totalCost: 2000,
			lineChange: line(LineAdded, []FieldChange{}, "", "20.00"),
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
			if v.Waste.LastChangedByID != tt.by || v.Waste.MadeByID != actor.UserID {
				t.Errorf("last changed by %d, made by %d; want %d, %d", v.Waste.LastChangedByID, v.Waste.MadeByID, tt.by, actor.UserID)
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
			if v.Waste.VoidedAt.IsZero() == tt.isVoided || len(v.Waste.Lines) != tt.liveLines || v.Waste.TotalCost != tt.totalCost {
				t.Errorf("waste = %+v, want voided %t, %d live lines, total cost %d", v.Waste, tt.isVoided, tt.liveLines, tt.totalCost)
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
	t.Run("a waste's re-costing version names the purchase and not the waste's own actions", func(t *testing.T) {
		for _, v := range []WasteVersion{got[0], got[1], got[3], got[4]} {
			if v.RecostBy != nil {
				t.Errorf("version %d re-costed by %+v, want none", v.Waste.Version, v.RecostBy)
			}
		}
	})
}

func TestWasteVersionsShowTheNoteChange(t *testing.T) {
	t.Parallel()
	d, _, ws := openWasteStore(t)
	w, _ := wastedBeforeASale(t, d)
	if _, err := ws.Edit(t.Context(), actor, w, editWaste(1, "lost", discard(1, 1))); err != nil {
		t.Fatal(err)
	}

	got, total, err := ws.Versions(t.Context(), w, 0, 10)
	if err != nil || total != 2 {
		t.Fatalf("Versions = %d versions of %d, %v; want 2 of 2", len(got), total, err)
	}
	if want := []FieldChange{{Field: "note", Old: "spoiled", New: "lost"}}; !reflect.DeepEqual(got[0].Header, want) {
		t.Errorf("version 2 header changes = %+v, want %+v", got[0].Header, want)
	}
	if got[0].Waste.Note != "lost" || got[1].Waste.Note != "spoiled" || len(got[0].Lines) != 0 {
		t.Errorf("notes %q, %q and %d line changes; want lost, spoiled and none", got[0].Waste.Note, got[1].Waste.Note, len(got[0].Lines))
	}
}

func TestWasteVersionsPageByOffsetAndByCursor(t *testing.T) {
	t.Parallel()
	d, p, ws := openWasteStore(t)
	h := makeWasteHistory(t, ws, p, func(id int64, name string) audit.Actor { return addUser(t, d, id, name) })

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
				got, total, err := ws.Versions(t.Context(), h.waste, tt.offset, tt.limit)
				if err != nil || total != 5 || !slices.Equal(wasteVersionNumbers(got), tt.want) {
					t.Errorf("Versions = %v of %d, %v; want %v of 5", wasteVersionNumbers(got), total, err, tt.want)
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
				got, err := ws.VersionsBefore(t.Context(), h.waste, tt.before, int(tt.limit))
				if err != nil || !slices.Equal(wasteVersionNumbers(got), tt.want) {
					t.Errorf("VersionsBefore = %v, %v; want %v", wasteVersionNumbers(got), err, tt.want)
				}
			})
		}
	})

	t.Run("refusals", func(t *testing.T) {
		if _, _, err := ws.Versions(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoWaste) {
			t.Errorf("Versions of an unknown waste = %v, want ErrNoWaste", err)
		}
		if _, err := ws.VersionsBefore(t.Context(), 99, 0, 10); !errors.Is(err, ErrNoWaste) {
			t.Errorf("VersionsBefore of an unknown waste = %v, want ErrNoWaste", err)
		}
		if _, err := ws.VersionsBefore(t.Context(), 99, 1, 10); !errors.Is(err, ErrNoWaste) {
			t.Errorf("VersionsBefore below the first of an unknown waste = %v, want ErrNoWaste", err)
		}
		if _, _, err := ws.Versions(t.Context(), h.waste, -1, 10); err == nil {
			t.Error("Versions at offset -1 = nil, want an error")
		}
		if _, _, err := ws.Versions(t.Context(), h.waste, 0, 0); err == nil {
			t.Error("Versions with limit 0 = nil, want an error")
		}
		if _, err := ws.VersionsBefore(t.Context(), h.waste, -1, 10); err == nil {
			t.Error("VersionsBefore -1 = nil, want an error")
		}
	})
}

func TestWasteVersionReturnsAVersionWithTheOneBefore(t *testing.T) {
	t.Parallel()
	d, p, ws := openWasteStore(t)
	h := makeWasteHistory(t, ws, p, func(id int64, name string) audit.Actor { return addUser(t, d, id, name) })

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
			cur, prev, latest, err := ws.Version(t.Context(), h.waste, tt.n)
			if err != nil || cur.Waste.Version != tt.n || latest != 5 {
				t.Fatalf("Version = %d, latest %d, %v; want version %d, latest 5", cur.Waste.Version, latest, err, tt.n)
			}
			if tt.wantPrev == 0 {
				if prev != nil {
					t.Errorf("previous = %+v, want none", prev)
				}
				return
			}
			if prev == nil || prev.Waste.Version != tt.wantPrev {
				t.Errorf("previous = %+v, want version %d", prev, tt.wantPrev)
			}
		})
	}

	t.Run("a version that does not exist", func(t *testing.T) {
		for _, n := range []int64{0, -1, 6} {
			if _, _, _, err := ws.Version(t.Context(), h.waste, n); !errors.Is(err, ErrNoVersion) {
				t.Errorf("Version %d = %v, want ErrNoVersion", n, err)
			}
		}
		if _, _, _, err := ws.Version(t.Context(), 99, 1); !errors.Is(err, ErrNoWaste) {
			t.Errorf("Version of an unknown waste = %v, want ErrNoWaste", err)
		}
	})
}
