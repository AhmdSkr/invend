package audit_test

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

// seed is one action to record, with its effects, then its versioned
// effects, and its subjects.
type seed struct {
	who       audit.Actor
	action    audit.Action
	effects   []audit.Effect
	versioned []audit.VersionedEffect
	subjects  []audit.Subject
}

// record writes s in its own committed transaction and returns its ID.
func record(t *testing.T, d *db.DB, s seed) int64 {
	t.Helper()
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	rec, err := audit.Record(t.Context(), tx, s.who, s.action)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range s.effects {
		if err := rec.Effect(t.Context(), tx, e.Name, e.Resource, e.ResourceID); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range s.versioned {
		if err := rec.VersionedEffect(t.Context(), tx, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, sub := range s.subjects {
		if err := rec.Subject(t.Context(), tx, sub.UserID, sub.Note); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return rec.ID()
}

func ids(entries []audit.Entry) []int64 {
	out := []int64{}
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

func effectIDs(effects []audit.Effect) []int64 {
	out := []int64{}
	for _, e := range effects {
		out = append(out, e.ID)
	}
	return out
}

// effectsOf reads the IDs of every effect of action, oldest first.
func effectsOf(t *testing.T, d *db.DB, action int64) []int64 {
	t.Helper()
	effects, _, err := audit.NewLog(d).Effects(t.Context(), audit.EffectFilter{ActionID: action}, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return effectIDs(effects)
}

// manyEffects returns n effects on sessions 1 to n.
func manyEffects(n int) []audit.Effect {
	out := []audit.Effect{}
	for i := range n {
		out = append(out, audit.Effect{Name: "session.ended", Resource: "sessions", ResourceID: int64(i + 1)})
	}
	return out
}

// addUser adds user id, so it can act or be a subject.
func addUser(t *testing.T, d *db.DB, id int64, name string) {
	t.Helper()
	if _, err := d.ExecContext(t.Context(),
		"INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (?, ?, randomblob(32), 0, 0, 0)", id, name); err != nil {
		t.Fatal(err)
	}
}

var ann = audit.Actor{UserID: 2, Via: audit.ViaSession, SessionID: ptr(12), Address: "198.51.100.7"}

func TestListShowsActionsNewestFirstWithTheirEffectsAndSubjects(t *testing.T) {
	d := openAudit(t)
	first := record(t, d, seed{
		who:      session,
		action:   audit.Action{Name: "user.deactivate", Resource: "users", ResourceID: 2, Version: ptr(3)},
		effects:  []audit.Effect{{Name: "session.ended", Resource: "sessions", ResourceID: 4}, {Name: "token.revoked", Resource: "tokens", ResourceID: 8}},
		subjects: []audit.Subject{{UserID: 2, Note: "deactivated"}},
	})
	second := record(t, d, seed{who: token, action: audit.Action{Name: "token.revoke", Resource: "tokens", ResourceID: 3}})
	third := record(t, d, seed{who: cli, action: editItem})

	entries, total, err := audit.NewLog(d).List(t.Context(), audit.Filter{}, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || !slices.Equal(ids(entries), []int64{third, second, first}) {
		t.Fatalf("got %v of %d, want %v of 3", ids(entries), total, []int64{third, second, first})
	}

	got := entries[2]
	if got.UserID != 1 || got.Via != audit.ViaSession || got.SessionID == nil || *got.SessionID != 10 ||
		got.TokenID != nil || got.TokenLabel != "" || got.Address != "203.0.113.5" ||
		got.Action != "user.deactivate" || got.Resource != "users" || got.ResourceID != 2 ||
		got.Version == nil || *got.Version != 3 || got.At.IsZero() {
		t.Errorf("session action %+v", got)
	}
	wantEffects := []audit.Effect{{Name: "session.ended", Resource: "sessions", ResourceID: 4}, {Name: "token.revoked", Resource: "tokens", ResourceID: 8}}
	gotEffects := []audit.Effect{}
	for _, e := range got.Effects {
		gotEffects = append(gotEffects, audit.Effect{Name: e.Name, Resource: e.Resource, ResourceID: e.ResourceID})
	}
	if !slices.Equal(gotEffects, wantEffects) || got.EffectsCount != 2 {
		t.Errorf("effects %v of %d, want %v of 2", gotEffects, got.EffectsCount, wantEffects)
	}
	if want := []audit.Subject{{UserID: 2, Note: "deactivated"}}; !slices.Equal(got.Subjects, want) {
		t.Errorf("subjects %v, want %v", got.Subjects, want)
	}

	tok := entries[1]
	if tok.Via != audit.ViaToken || tok.TokenID == nil || *tok.TokenID != 20 || tok.TokenLabel != "backup" ||
		tok.SessionID != nil || tok.Address != "" || tok.Version != nil {
		t.Errorf("token action %+v", tok)
	}
	for _, e := range entries[:2] {
		if e.Effects == nil || e.Subjects == nil || len(e.Effects) != 0 || len(e.Subjects) != 0 {
			t.Errorf("action %d: effects %#v and subjects %#v, want both empty and not nil", e.ID, e.Effects, e.Subjects)
		}
	}
}

func TestListCarriesTheFirst20EffectsOfEachActionWithTheirCount(t *testing.T) {
	d := openAudit(t)
	revoked := []audit.Effect{}
	for i := range 3 {
		revoked = append(revoked, audit.Effect{Name: "token.revoked", Resource: "tokens", ResourceID: int64(i + 1)})
	}
	tests := []struct {
		name    string
		effects []audit.Effect
		want    int
		counts  map[string]int
	}{
		{"many effects", manyEffects(25), 20, map[string]int{"session.ended": 25}},
		{"exactly 20", manyEffects(20), 20, map[string]int{"session.ended": 20}},
		{"a few", manyEffects(3), 3, map[string]int{"session.ended": 3}},
		{"none", manyEffects(0), 0, map[string]int{}},
		{"two names", append(manyEffects(15), append(revoked, manyEffects(7)...)...), 20,
			map[string]int{"session.ended": 22, "token.revoked": 3}},
		{"a name only past the first 20", append(manyEffects(22), revoked...), 20,
			map[string]int{"session.ended": 22, "token.revoked": 3}},
	}
	actions := map[string]int64{}
	for _, tt := range tests {
		actions[tt.name] = record(t, d, seed{who: session, action: editItem, effects: tt.effects})
	}
	entries, _, err := audit.NewLog(d).List(t.Context(), audit.Filter{}, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]audit.Entry{}
	for _, e := range entries {
		byID[e.ID] = e
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := byID[actions[tt.name]]
			want := effectsOf(t, d, e.ID)[:tt.want]
			if got := effectIDs(e.Effects); e.Effects == nil || !slices.Equal(got, want) || e.EffectsCount != len(tt.effects) {
				t.Errorf("effects %v of %d, want %v of %d", got, e.EffectsCount, want, len(tt.effects))
			}
			if e.EffectCounts == nil || !maps.Equal(e.EffectCounts, tt.counts) {
				t.Errorf("counts by name %#v, want %v", e.EffectCounts, tt.counts)
			}
		})
	}
}

func TestListReadsTheVersionEachEffectMade(t *testing.T) {
	d := openAudit(t)
	record(t, d, seed{
		who:       session,
		action:    editItem,
		effects:   []audit.Effect{{Name: "session.ended", Resource: "sessions", ResourceID: 4}},
		versioned: []audit.VersionedEffect{{Effect: "item.revalued", Resource: "items", ResourceID: 6, Version: 3}},
	})
	entries, _, err := audit.NewLog(d).List(t.Context(), audit.Filter{}, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	effects := entries[0].Effects
	if len(effects) != 2 {
		t.Fatalf("effects %+v, want 2", effects)
	}
	tests := []struct {
		name string
		got  audit.Effect
		want *int64
	}{
		{"no version", effects[0], nil},
		{"version", effects[1], ptr(3)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bothNil := tt.got.Version == nil && tt.want == nil
			bothEqual := tt.got.Version != nil && tt.want != nil && *tt.got.Version == *tt.want
			if !bothNil && !bothEqual {
				t.Errorf("effect %+v, want version %v", tt.got, tt.want)
			}
		})
	}
}

func TestListOrdersActionsRecordedAtTheSameTimeByID(t *testing.T) {
	d := openAudit(t)
	for range 3 {
		if _, err := d.ExecContext(t.Context(), insertAction+"NULL)"); err != nil {
			t.Fatal(err)
		}
	}
	log := audit.NewLog(d)
	for range 2 {
		entries, _, err := log.List(t.Context(), audit.Filter{}, 0, 20)
		if err != nil {
			t.Fatal(err)
		}
		if got := ids(entries); !slices.Equal(got, []int64{3, 2, 1}) {
			t.Errorf("order %v, want [3 2 1]", got)
		}
	}
}

func TestListFiltersByUserResourceAndID(t *testing.T) {
	d := openAudit(t)
	a := record(t, d, seed{who: session, action: audit.Action{Name: "item.edit", Resource: "items", ResourceID: 5}})
	b := record(t, d, seed{who: session, action: audit.Action{Name: "item.edit", Resource: "items", ResourceID: 6}})
	c := record(t, d, seed{who: ann, action: audit.Action{Name: "item.archive", Resource: "items", ResourceID: 5}})
	e := record(t, d, seed{who: session, action: audit.Action{Name: "user.rename", Resource: "users", ResourceID: 5}})
	f := record(t, d, seed{who: ann, action: audit.Action{Name: "token.create", Resource: "tokens", ResourceID: 5}})

	tests := []struct {
		name   string
		filter audit.Filter
		want   []int64
	}{
		{"none", audit.Filter{}, []int64{f, e, c, b, a}},
		{"user", audit.Filter{UserID: 2}, []int64{f, c}},
		{"resource", audit.Filter{Resource: "items"}, []int64{c, b, a}},
		{"resource ID alone", audit.Filter{ResourceID: ptr(5)}, []int64{f, e, c, a}},
		{"resource and ID", audit.Filter{Resource: "items", ResourceID: ptr(5)}, []int64{c, a}},
		{"user and resource", audit.Filter{UserID: 1, Resource: "items"}, []int64{b, a}},
		{"all three", audit.Filter{UserID: 2, Resource: "items", ResourceID: ptr(5)}, []int64{c}},
		{"no match", audit.Filter{UserID: 2, Resource: "users"}, []int64{}},
		{"unknown resource", audit.Filter{Resource: "nothing"}, []int64{}},
	}
	log := audit.NewLog(d)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries, total, err := log.List(t.Context(), tt.filter, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(entries); !slices.Equal(got, tt.want) || total != len(tt.want) {
				t.Errorf("List got %v of %d, want %v", got, total, tt.want)
			}
			before, err := log.ListBefore(t.Context(), tt.filter, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(before); !slices.Equal(got, tt.want) {
				t.Errorf("ListBefore got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestListCountsEveryMatchingActionAndPagesByOffset(t *testing.T) {
	d := openAudit(t)
	var want []int64
	for range 5 {
		want = append([]int64{record(t, d, seed{who: session, action: editItem})}, want...)
	}
	log := audit.NewLog(d)
	var got []int64
	for offset := 0; offset < 6; offset += 2 {
		entries, total, err := log.List(t.Context(), audit.Filter{}, offset, 2)
		if err != nil {
			t.Fatal(err)
		}
		if total != 5 {
			t.Errorf("offset %d: total %d, want 5", offset, total)
		}
		got = append(got, ids(entries)...)
	}
	if !slices.Equal(got, want) {
		t.Errorf("pages %v, want %v", got, want)
	}
}

func TestListBeforePagesWithoutRepeatsOrGaps(t *testing.T) {
	d := openAudit(t)
	var want []int64
	for range 5 {
		want = append([]int64{record(t, d, seed{who: session, action: editItem})}, want...)
	}
	log := audit.NewLog(d)
	var got []int64
	before := int64(0)
	for page := 0; ; page++ {
		entries, err := log.ListBefore(t.Context(), audit.Filter{}, before, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			break
		}
		got = append(got, ids(entries)...)
		before = entries[len(entries)-1].ID
		if page == 0 {
			// An action arriving between pages must not shift the next one.
			record(t, d, seed{who: session, action: editItem})
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("pages %v, want %v", got, want)
	}
}

func TestAccountListsOwnActionsAndActionsAboutTheUserOnly(t *testing.T) {
	d := openAudit(t)
	addUser(t, d, 3, "bo")
	bo := audit.Actor{UserID: 3, Via: audit.ViaCLI}

	own := record(t, d, seed{who: ann, action: editItem})
	about := record(t, d, seed{
		who:      session,
		action:   audit.Action{Name: "user.reset_key", Resource: "users", ResourceID: 2},
		effects:  []audit.Effect{{Name: "session.ended", Resource: "sessions", ResourceID: 12}},
		subjects: []audit.Subject{{UserID: 2, Note: "key reset"}, {UserID: 3, Note: "watched"}},
	})
	record(t, d, seed{who: session, action: audit.Action{Name: "user.rename", Resource: "users", ResourceID: 3}, subjects: []audit.Subject{{UserID: 3, Note: "renamed"}}})
	record(t, d, seed{who: bo, action: audit.Action{Name: "item.edit", Resource: "items", ResourceID: 2}})
	record(t, d, seed{who: session, action: audit.Action{Name: "item.edit", Resource: "items", ResourceID: 2}})

	entries, total, err := audit.NewLog(d).Account(t.Context(), 2, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(entries); total != 2 || !slices.Equal(got, []int64{about, own}) {
		t.Fatalf("got %v of %d, want %v of 2", got, total, []int64{about, own})
	}
	if e := entries[0]; len(e.Effects) != 1 || len(e.Subjects) != 2 || e.UserID != 1 {
		t.Errorf("action about the user %+v", e)
	}

	page, total, err := audit.NewLog(d).Account(t.Context(), 2, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(page); total != 2 || !slices.Equal(got, []int64{own}) {
		t.Errorf("second page %v of %d, want [%d] of 2", got, total, own)
	}
}

func TestEffectsPagesTheEffectsOfOneActionWithTheirTotal(t *testing.T) {
	d := openAudit(t)
	action := record(t, d, seed{who: session, action: editItem, effects: manyEffects(5)})
	record(t, d, seed{who: session, action: editItem, effects: manyEffects(3)})
	want := effectsOf(t, d, action)
	if len(want) != 5 {
		t.Fatalf("effects %v, want 5", want)
	}
	log := audit.NewLog(d)
	var got []int64
	for offset := 0; offset < 6; offset += 2 {
		effects, total, err := log.Effects(t.Context(), audit.EffectFilter{ActionID: action}, offset, 2)
		if err != nil {
			t.Fatal(err)
		}
		if total != 5 {
			t.Errorf("offset %d: total %d, want 5", offset, total)
		}
		got = append(got, effectIDs(effects)...)
	}
	if !slices.Equal(got, want) || !slices.IsSorted(got) {
		t.Errorf("pages %v, want %v", got, want)
	}
}

func TestEffectsFiltersByResourceAndID(t *testing.T) {
	d := openAudit(t)
	action := record(t, d, seed{
		who:    session,
		action: editItem,
		effects: []audit.Effect{
			{Name: "session.ended", Resource: "sessions", ResourceID: 5},
			{Name: "item.revalued", Resource: "items", ResourceID: 5},
			{Name: "item.revalued", Resource: "items", ResourceID: 6},
			{Name: "token.revoked", Resource: "tokens", ResourceID: 6},
		},
	})
	all := effectsOf(t, d, action)
	tests := []struct {
		name   string
		filter audit.EffectFilter
		want   []int64
	}{
		{"none", audit.EffectFilter{ActionID: action}, all},
		{"resource", audit.EffectFilter{ActionID: action, Resource: "items"}, all[1:3]},
		{"resource ID alone", audit.EffectFilter{ActionID: action, ResourceID: ptr(5)}, all[:2]},
		{"resource and ID", audit.EffectFilter{ActionID: action, Resource: "items", ResourceID: ptr(6)}, all[2:3]},
		{"no match", audit.EffectFilter{ActionID: action, Resource: "users"}, []int64{}},
	}
	log := audit.NewLog(d)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			effects, total, err := log.Effects(t.Context(), tt.filter, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if got := effectIDs(effects); effects == nil || !slices.Equal(got, tt.want) || total != len(tt.want) {
				t.Errorf("Effects got %v of %d, want %v", got, total, tt.want)
			}
			after, err := log.EffectsAfter(t.Context(), tt.filter, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if got := effectIDs(after); after == nil || !slices.Equal(got, tt.want) {
				t.Errorf("EffectsAfter got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestEffectsAfterPagesWithoutRepeatsOrGaps(t *testing.T) {
	d := openAudit(t)
	action := record(t, d, seed{who: session, action: editItem, effects: manyEffects(25)})
	record(t, d, seed{who: session, action: editItem, effects: manyEffects(3)})
	want := effectsOf(t, d, action)
	log := audit.NewLog(d)
	var got []int64
	after := int64(0)
	for {
		effects, err := log.EffectsAfter(t.Context(), audit.EffectFilter{ActionID: action}, after, 7)
		if err != nil {
			t.Fatal(err)
		}
		if len(effects) == 0 {
			break
		}
		got = append(got, effectIDs(effects)...)
		after = effects[len(effects)-1].ID
	}
	if len(got) != 25 || !slices.Equal(got, want) || !slices.IsSorted(got) {
		t.Errorf("pages %v, want %v", got, want)
	}
}

func TestEffectsOfAnUnknownActionIsAnError(t *testing.T) {
	d := openAudit(t)
	record(t, d, seed{who: session, action: editItem, effects: manyEffects(2)})
	log := audit.NewLog(d)
	tests := []struct {
		name   string
		filter audit.EffectFilter
	}{
		{"no filter", audit.EffectFilter{ActionID: 99}},
		{"a filter that matches nothing", audit.EffectFilter{ActionID: 99, Resource: "users"}},
		{"action 0", audit.EffectFilter{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := log.Effects(t.Context(), tt.filter, 0, 20); !errors.Is(err, audit.ErrNoAction) {
				t.Errorf("Effects: %v, want %v", err, audit.ErrNoAction)
			}
			if _, err := log.EffectsAfter(t.Context(), tt.filter, 0, 20); !errors.Is(err, audit.ErrNoAction) {
				t.Errorf("EffectsAfter: %v, want %v", err, audit.ErrNoAction)
			}
		})
	}
}

func TestAPageRunsAFixedNumberOfQueries(t *testing.T) {
	tests := []struct {
		name string
		rows int
	}{
		{"one row", 1},
		{"many rows", 12},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openAudit(t)
			for range tt.rows {
				record(t, d, seed{
					who:      session,
					action:   audit.Action{Name: "user.deactivate", Resource: "users", ResourceID: 2},
					effects:  []audit.Effect{{Name: "session.ended", Resource: "sessions", ResourceID: 1}, {Name: "session.ended", Resource: "sessions", ResourceID: 2}},
					subjects: []audit.Subject{{UserID: 2, Note: "deactivated"}},
				})
			}
			log, n := audit.NewCountingLog(d)
			calls := []struct {
				name string
				want int
				run  func() ([]audit.Entry, error)
			}{
				{"List", 4, func() ([]audit.Entry, error) {
					e, _, err := log.List(t.Context(), audit.Filter{}, 0, 20)
					return e, err
				}},
				{"ListBefore", 3, func() ([]audit.Entry, error) {
					return log.ListBefore(t.Context(), audit.Filter{}, 0, 20)
				}},
				{"Account", 4, func() ([]audit.Entry, error) {
					e, _, err := log.Account(t.Context(), 2, 0, 20)
					return e, err
				}},
			}
			for _, c := range calls {
				*n = 0
				entries, err := c.run()
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != tt.rows {
					t.Errorf("%s: %d rows, want %d", c.name, len(entries), tt.rows)
				}
				for _, e := range entries {
					if len(e.Effects) != 2 || len(e.Subjects) != 1 {
						t.Errorf("%s: action %d has %d effects and %d subjects", c.name, e.ID, len(e.Effects), len(e.Subjects))
					}
				}
				if *n != c.want {
					t.Errorf("%s: %d queries, want %d", c.name, *n, c.want)
				}
			}
		})
	}
}

func TestAnEmptyLogListsNothing(t *testing.T) {
	d := openAudit(t)
	log := audit.NewLog(d)
	entries, total, err := log.List(t.Context(), audit.Filter{}, 0, 20)
	if err != nil || total != 0 || entries == nil || len(entries) != 0 {
		t.Errorf("List %#v of %d, %v", entries, total, err)
	}
	entries, err = log.ListBefore(t.Context(), audit.Filter{}, 0, 20)
	if err != nil || entries == nil || len(entries) != 0 {
		t.Errorf("ListBefore %#v, %v", entries, err)
	}
	entries, total, err = log.Account(t.Context(), 2, 0, 20)
	if err != nil || total != 0 || entries == nil || len(entries) != 0 {
		t.Errorf("Account %#v of %d, %v", entries, total, err)
	}
}

func TestLogRefusesAPageOutOfRange(t *testing.T) {
	log := audit.NewLog(openAudit(t))
	tests := []struct {
		name string
		run  func() error
	}{
		{"List with a negative offset", func() error { _, _, err := log.List(t.Context(), audit.Filter{}, -1, 20); return err }},
		{"List with no limit", func() error { _, _, err := log.List(t.Context(), audit.Filter{}, 0, 0); return err }},
		{"ListBefore a negative ID", func() error { _, err := log.ListBefore(t.Context(), audit.Filter{}, -1, 20); return err }},
		{"ListBefore with no limit", func() error { _, err := log.ListBefore(t.Context(), audit.Filter{}, 0, 0); return err }},
		{"Account with a negative offset", func() error { _, _, err := log.Account(t.Context(), 2, -1, 20); return err }},
		{"Account with no limit", func() error { _, _, err := log.Account(t.Context(), 2, 0, 0); return err }},
		{"Effects with a negative offset", func() error {
			_, _, err := log.Effects(t.Context(), audit.EffectFilter{ActionID: 1}, -1, 20)
			return err
		}},
		{"Effects with no limit", func() error {
			_, _, err := log.Effects(t.Context(), audit.EffectFilter{ActionID: 1}, 0, 0)
			return err
		}},
		{"EffectsAfter a negative ID", func() error {
			_, err := log.EffectsAfter(t.Context(), audit.EffectFilter{ActionID: 1}, -1, 20)
			return err
		}},
		{"EffectsAfter with no limit", func() error {
			_, err := log.EffectsAfter(t.Context(), audit.EffectFilter{ActionID: 1}, 0, 0)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestEveryActionHasAResource(t *testing.T) {
	want := []string{
		"currency.update",
		"item.archive", "item.create", "item.edit", "item.remove_image", "item.set_image", "item.unarchive",
		"purchase.create", "purchase.edit", "purchase.restore", "purchase.void",
		"refund.create", "refund.edit", "refund.void",
		"return.create", "return.edit", "return.void",
		"sale.create", "sale.edit", "sale.restore", "sale.void",
		"session.end", "session.end_others", "session.sign_in", "session.sign_out",
		"setup",
		"stocktake.create", "stocktake.edit", "stocktake.restore", "stocktake.void",
		"token.create", "token.revoke",
		"user.add", "user.deactivate", "user.new_key", "user.reactivate", "user.rename", "user.replace_key", "user.reset_key",
		"waste.create", "waste.edit", "waste.restore", "waste.void",
	}
	if got := audit.ActionNames(); !slices.Equal(got, want) {
		t.Errorf("ActionNames %v, want %v", got, want)
	}
	resources := audit.Resources()
	if want := []string{"currency", "items", "purchases", "refunds", "returns", "sales", "sessions", "stocktakes", "tokens", "users", "waste"}; !slices.Equal(resources, want) {
		t.Errorf("Resources %v, want %v", resources, want)
	}

	d := openAudit(t)
	tx := begin(t, d)
	used := map[string]bool{}
	for _, name := range audit.ActionNames() {
		accepted := 0
		for _, r := range resources {
			_, err := audit.Record(t.Context(), tx, session, audit.Action{Name: name, Resource: r, ResourceID: 1})
			switch {
			case err == nil:
				accepted++
				used[r] = true
			case !errors.Is(err, audit.ErrWrongResource):
				t.Errorf("%s on %s: %v", name, r, err)
			}
		}
		if accepted != 1 {
			t.Errorf("%s is accepted on %d resources, want 1", name, accepted)
		}
	}
	if len(used) != len(resources) {
		t.Errorf("resources acted on %v, want all of %v", used, resources)
	}
}
