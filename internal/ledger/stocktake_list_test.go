package ledger

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// setStocktakeCreated dates a stocktake, as an edit that raises its version.
func setStocktakeCreated(t *testing.T, d *db.DB, id int64, at time.Time) {
	t.Helper()
	exec(t, d, "UPDATE stocktakes SET created_at = ?, version = version + 1 WHERE id = ?", at.UnixMilli(), id)
}

func stocktakeIDs(rows []StocktakeRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// stocktakeListShop is a shop with four stocktakes, oldest first, each item
// holding 100:
//
//	w1 by root, note "50%_off", A counted 98, 1 Mar 12:00 UTC
//	w2 by alice, note "Dropped", B counted 99 and C counted 96, 2 Mar 01:00
//	w3 by root, note `back\slash`, A counted 97, 3 Mar 23:59:59.999
//	w4 by root, note "Old", C counted 95, 4 Mar 00:00, voided
type stocktakeListShop struct {
	d              *db.DB
	w              *Stocktakes
	w1, w2, w3, w4 int64
}

func openStocktakeListShop(t *testing.T) stocktakeListShop {
	t.Helper()
	d, _, _, w := openStocktakeStore(t)
	for id := range int64(3) {
		stock(t, d, id+1, costing.Stock{Quantity: 100, Value: 10000})
	}
	alice := addUser(t, d, 2, "alice")
	make := func(who int, in NewStocktake, at time.Time) int64 {
		t.Helper()
		a := actor
		if who == 2 {
			a = alice
		}
		stocktake, _, err := w.Create(t.Context(), a, "", in)
		if err != nil {
			t.Fatal(err)
		}
		setStocktakeCreated(t, d, stocktake.ID, at)
		return stocktake.ID
	}
	l := stocktakeListShop{d: d, w: w}
	l.w1 = make(1, NewStocktake{Note: "50%_off", Lines: []NewStocktakeLine{tally(1, 100, 98, "")}}, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	l.w2 = make(2, NewStocktake{Note: "Dropped", Lines: []NewStocktakeLine{tally(2, 100, 99, ""), tally(3, 100, 96, "")}},
		time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC))
	l.w3 = make(1, NewStocktake{Note: `back\slash`, Lines: []NewStocktakeLine{tally(1, 98, 97, "")}}, time.Date(2026, 3, 3, 23, 59, 59, 999e6, time.UTC))
	l.w4 = make(1, NewStocktake{Note: "Old", Lines: []NewStocktakeLine{tally(3, 96, 95, "")}}, time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC))
	exec(t, d, "UPDATE stocktakes SET voided_at = ?, version = version + 1 WHERE id = ?",
		time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC).UnixMilli(), l.w4)
	return l
}

func TestListStocktakesFilters(t *testing.T) {
	t.Parallel()
	l := openStocktakeListShop(t)
	day := func(n, h int) time.Time { return time.Date(2026, 3, n, h, 0, 0, 0, time.UTC) }
	tests := []struct {
		name   string
		filter Filter
		want   []int64
	}{
		{"none hides the voided", Filter{}, []int64{l.w3, l.w2, l.w1}},
		{"voided included", Filter{IncludeVoided: true}, []int64{l.w4, l.w3, l.w2, l.w1}},
		{"note ignoring case", Filter{Q: "DROPPED"}, []int64{l.w2}},
		{"item name", Filter{Q: "item b"}, []int64{l.w2}},
		{"item SKU", Filter{Q: "c"}, []int64{l.w3, l.w2}},
		{"percent matches itself", Filter{Q: "%"}, []int64{l.w1}},
		{"backslash matches itself", Filter{Q: `\`}, []int64{l.w3}},
		{"nothing found", Filter{Q: "nowhere"}, []int64{}},
		{"item", Filter{ItemID: 1}, []int64{l.w3, l.w1}},
		{"item, voided included", Filter{ItemID: 3, IncludeVoided: true}, []int64{l.w4, l.w2}},
		{"from the first day, both included", Filter{From: day(2, 15)}, []int64{l.w3, l.w2}},
		{"to the last day, both included", Filter{To: day(2, 15)}, []int64{l.w2, l.w1}},
		{"a single day", Filter{From: day(3, 12), To: day(3, 1)}, []int64{l.w3}},
		{"made by root", Filter{MadeBy: 1}, []int64{l.w3, l.w1}},
		{"made by alice", Filter{MadeBy: 2}, []int64{l.w2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, total, err := l.w.List(t.Context(), tt.filter, 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			if got := stocktakeIDs(rows); !reflect.DeepEqual(got, tt.want) || total != len(tt.want) {
				t.Errorf("List = %v of %d, want %v of %d", got, total, tt.want, len(tt.want))
			}
		})
	}
}

func TestListStocktakesRowsCarryTheFieldsARowShows(t *testing.T) {
	t.Parallel()
	l := openStocktakeListShop(t)
	// A removed line does not count.
	exec(t, l.d, "UPDATE stocktake_lines SET removed_at = 9, version = 2 WHERE stocktake_id = ? AND line_no = 2", l.w2)
	// A void removes the lines the stocktake held, at the version it makes; the row keeps them.
	exec(t, l.d, "UPDATE stocktake_lines SET removed_at = 9, version = (SELECT version FROM stocktakes WHERE id = ?) WHERE stocktake_id = ?",
		l.w4, l.w4)

	rows, _, err := l.w.List(t.Context(), Filter{IncludeVoided: true}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	want := []StocktakeRow{
		{ID: l.w4, Note: "Old", Lines: 1, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), VoidedAt: time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)},
		{ID: l.w3, Note: `back\slash`, Lines: 1, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 3, 23, 59, 59, 999e6, time.UTC)},
		{ID: l.w2, Note: "Dropped", Lines: 1, MadeByID: 2, MadeByName: "alice",
			CreatedAt: time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC)},
		{ID: l.w1, Note: "50%_off", Lines: 1, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
	}
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for i := range want {
		g := rows[i]
		if g.ID != want[i].ID || g.Note != want[i].Note || g.Lines != want[i].Lines ||
			g.MadeByID != want[i].MadeByID || g.MadeByName != want[i].MadeByName ||
			!g.CreatedAt.Equal(want[i].CreatedAt) || !g.VoidedAt.Equal(want[i].VoidedAt) {
			t.Errorf("row %d = %+v, want %+v", i, g, want[i])
		}
	}
}

func TestListStocktakesRefusesALongSearchAndRangesThatMeanNothing(t *testing.T) {
	t.Parallel()
	l := openStocktakeListShop(t)
	if _, _, err := l.w.List(t.Context(), Filter{Q: strings.Repeat("a", 201)}, 0, 10); !errors.Is(err, ErrSearchTooLong) {
		t.Errorf("List error = %v, want ErrSearchTooLong", err)
	}
	if _, err := l.w.ListAfter(t.Context(), Filter{Q: strings.Repeat("a", 201)}, Cursor{}, 10); !errors.Is(err, ErrSearchTooLong) {
		t.Errorf("ListAfter error = %v, want ErrSearchTooLong", err)
	}
	if _, _, err := l.w.List(t.Context(), Filter{}, -1, 10); err == nil {
		t.Error("List accepted a negative offset")
	}
	if _, err := l.w.ListAfter(t.Context(), Filter{}, Cursor{}, 0); err == nil {
		t.Error("ListAfter accepted a limit of 0")
	}
}

func TestListStocktakesPagesAndCursorsAgree(t *testing.T) {
	t.Parallel()
	l := openStocktakeListShop(t)
	// Two stocktakes at one instant are told apart by ID.
	at := time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC).UnixMilli()
	exec(t, l.d, "INSERT INTO stocktakes (id, note, version, created_at, updated_at) VALUES (60, 'n', 1, ?, 0), (61, 'n', 1, ?, 0)", at, at)
	filter := Filter{IncludeVoided: true}
	want := []int64{l.w4, l.w3, 61, 60, l.w2, l.w1}

	for _, size := range []int{1, 2, 4, 6, 7} {
		var byOffset, byCursor []int64
		for offset := 0; ; offset += size {
			rows, n, err := l.w.List(t.Context(), filter, offset, size)
			if err != nil || n != 6 {
				t.Fatalf("List(offset %d, limit %d) = %d, total %d, %v", offset, size, len(rows), n, err)
			}
			if len(rows) == 0 {
				break
			}
			byOffset = append(byOffset, stocktakeIDs(rows)...)
		}
		after := Cursor{}
		for {
			rows, err := l.w.ListAfter(t.Context(), filter, after, size)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) == 0 {
				break
			}
			byCursor = append(byCursor, stocktakeIDs(rows)...)
			last := rows[len(rows)-1]
			after = Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
		}
		if !reflect.DeepEqual(byOffset, want) || !reflect.DeepEqual(byCursor, want) {
			t.Errorf("pages of %d: by offset %v, by cursor %v; want %v", size, byOffset, byCursor, want)
		}
	}
}
