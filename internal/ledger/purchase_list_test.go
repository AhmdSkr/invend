package ledger

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

// setCreated dates a purchase, as an edit that raises its version.
func setCreated(t *testing.T, d *db.DB, id int64, at time.Time) {
	t.Helper()
	exec(t, d, "UPDATE purchases SET created_at = ?, version = version + 1 WHERE id = ?", at.UnixMilli(), id)
}

// void voids a purchase, as no route does yet.
func void(t *testing.T, d *db.DB, id int64, at time.Time) {
	t.Helper()
	exec(t, d, "UPDATE purchases SET voided_at = ?, version = version + 1 WHERE id = ?", at.UnixMilli(), id)
}

func ids(rows []PurchaseRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// listShop is a shop with four purchases, oldest first:
//
//	p1 by root, Acme, reference INV-1, note "50%_off", 2 of A at 3.00, 1 Mar 12:00 UTC
//	p2 by alice, acme, 1 of B at 5.00 and 4 of C at 1.50, 2 Mar 01:00
//	p3 by root, Zed Co, note `back\slash`, 1 of A at 2.00, 3 Mar 23:59:59.999
//	p4 by root, Beta, 1 of C at 1.00, 4 Mar 00:00, voided
type listShop struct {
	d              *db.DB
	s              *Purchases
	p1, p2, p3, p4 int64
}

func openListShop(t *testing.T) listShop {
	t.Helper()
	d, s := openShop(t)
	alice := addUser(t, d, 2, "alice")
	make := func(who int, in NewPurchase, at time.Time) int64 {
		t.Helper()
		a := actor
		if who == 2 {
			a = alice
		}
		p, _, err := s.Create(t.Context(), a, "", in)
		if err != nil {
			t.Fatal(err)
		}
		setCreated(t, d, p.ID, at)
		return p.ID
	}
	l := listShop{d: d, s: s}
	l.p1 = make(1, NewPurchase{Supplier: "Acme", Reference: "INV-1", Note: "50%_off", Lines: []NewLine{buy(1, 2, "3.00")}},
		time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	l.p2 = make(2, NewPurchase{Supplier: "acme", Lines: []NewLine{buy(2, 1, "5.00"), buy(3, 4, "1.50")}},
		time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC))
	l.p3 = make(1, NewPurchase{Supplier: "Zed Co", Note: `back\slash`, Lines: []NewLine{buy(1, 1, "2.00")}},
		time.Date(2026, 3, 3, 23, 59, 59, 999e6, time.UTC))
	l.p4 = make(1, NewPurchase{Supplier: "Beta", Lines: []NewLine{buy(3, 1, "1.00")}},
		time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC))
	void(t, d, l.p4, time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC))
	return l
}

func TestListFiltersAlone(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	day := func(n, h int) time.Time { return time.Date(2026, 3, n, h, 0, 0, 0, time.UTC) }
	plus5 := time.FixedZone("+5", 5*3600)
	tests := []struct {
		name   string
		filter Filter
		want   []int64
	}{
		{"none hides the voided", Filter{}, []int64{l.p3, l.p2, l.p1}},
		{"voided included", Filter{IncludeVoided: true}, []int64{l.p4, l.p3, l.p2, l.p1}},
		{"supplier ignoring case", Filter{Q: "ACME"}, []int64{l.p2, l.p1}},
		{"reference", Filter{Q: "inv-1"}, []int64{l.p1}},
		{"note", Filter{Q: "back"}, []int64{l.p3}},
		{"item name", Filter{Q: "item b"}, []int64{l.p2}},
		{"one letter finds every field that has it", Filter{Q: "c"}, []int64{l.p3, l.p2, l.p1}},
		{"search is trimmed", Filter{Q: "  zed  "}, []int64{l.p3}},
		{"nothing found", Filter{Q: "nowhere"}, []int64{}},
		{"percent matches itself", Filter{Q: "%"}, []int64{l.p1}},
		{"underscore matches itself", Filter{Q: "_"}, []int64{l.p1}},
		{"backslash matches itself", Filter{Q: `\`}, []int64{l.p3}},
		{"percent is no wildcard", Filter{Q: "a%e"}, []int64{}},
		{"underscore is no wildcard", Filter{Q: "o_f"}, []int64{}},
		{"item", Filter{ItemID: 1}, []int64{l.p3, l.p1}},
		{"item on a voided purchase", Filter{ItemID: 3}, []int64{l.p2}},
		{"item, voided included", Filter{ItemID: 3, IncludeVoided: true}, []int64{l.p4, l.p2}},
		{"from the first day, both included", Filter{From: day(2, 15)}, []int64{l.p3, l.p2}},
		{"to the last day, both included", Filter{To: day(2, 15)}, []int64{l.p2, l.p1}},
		{"a day ends at its last millisecond", Filter{To: day(3, 0)}, []int64{l.p3, l.p2, l.p1}},
		{"a single day", Filter{From: day(3, 12), To: day(3, 1)}, []int64{l.p3}},
		{"days are UTC", Filter{From: time.Date(2026, 3, 3, 2, 0, 0, 0, plus5), To: time.Date(2026, 3, 3, 2, 0, 0, 0, plus5)}, []int64{l.p2}},
		{"made by root", Filter{MadeBy: 1}, []int64{l.p3, l.p1}},
		{"made by alice", Filter{MadeBy: 2}, []int64{l.p2}},
		{"made by nobody", Filter{MadeBy: 9}, []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, total, err := l.s.List(t.Context(), tt.filter, 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(rows); !reflect.DeepEqual(got, tt.want) || total != len(tt.want) {
				t.Errorf("List = %v of %d, want %v of %d", got, total, tt.want, len(tt.want))
			}
		})
	}
}

func TestListSearchesTheSKUOfAnItem(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	exec(t, l.d, "INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (9, 'ZX-9', 'Gizmo', 0, 0)")
	p, _, err := l.s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(9, 1, "1")}})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"zx-9", "GIZ"} {
		rows, _, err := l.s.List(t.Context(), Filter{Q: q}, 0, 10)
		if err != nil || !reflect.DeepEqual(ids(rows), []int64{p.ID}) {
			t.Errorf("List(%q) = %v, %v; want purchase %d", q, ids(rows), err, p.ID)
		}
	}
}

func TestListCombinesFilters(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	day := func(n int) time.Time { return time.Date(2026, 3, n, 0, 0, 0, 0, time.UTC) }
	tests := []struct {
		name   string
		filter Filter
		want   []int64
	}{
		{"search and item", Filter{Q: "acme", ItemID: 3}, []int64{l.p2}},
		{"search, item and maker", Filter{Q: "acme", ItemID: 3, MadeBy: 1}, []int64{}},
		{"item and dates", Filter{ItemID: 1, From: day(2)}, []int64{l.p3}},
		{"maker and dates", Filter{MadeBy: 1, To: day(3), IncludeVoided: true}, []int64{l.p3, l.p1}},
		{"everything", Filter{Q: "item", ItemID: 3, From: day(1), To: day(4), MadeBy: 1, IncludeVoided: true}, []int64{l.p4}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, total, err := l.s.List(t.Context(), tt.filter, 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			if got := ids(rows); !reflect.DeepEqual(got, tt.want) || total != len(tt.want) {
				t.Errorf("List = %v of %d, want %v of %d", got, total, tt.want, len(tt.want))
			}
		})
	}
}

func TestListRowsCarryTheFieldsALineShows(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	// A removed line neither counts nor adds to the total.
	exec(t, l.d, "UPDATE purchase_lines SET removed_at = 9, version = 2 WHERE purchase_id = ? AND line_no = 2", l.p2)
	// A void removes the lines the purchase held, at the version it makes; the row keeps them.
	exec(t, l.d, "UPDATE purchase_lines SET removed_at = 9, version = (SELECT version FROM purchases WHERE id = ?) WHERE purchase_id = ?", l.p4, l.p4)

	rows, _, err := l.s.List(t.Context(), Filter{IncludeVoided: true}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	want := []PurchaseRow{
		{ID: l.p4, Supplier: "Beta", Lines: 1, Total: 100, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), VoidedAt: time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)},
		{ID: l.p3, Supplier: "Zed Co", Lines: 1, Total: 200, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 3, 23, 59, 59, 999e6, time.UTC)},
		{ID: l.p2, Supplier: "acme", Lines: 1, Total: 500, MadeByID: 2, MadeByName: "alice",
			CreatedAt: time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC)},
		{ID: l.p1, Supplier: "Acme", Reference: "INV-1", Lines: 1, Total: 600, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
	}
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for i := range want {
		g := rows[i]
		if g.ID != want[i].ID || g.Supplier != want[i].Supplier || g.Reference != want[i].Reference ||
			g.Lines != want[i].Lines || g.Total != want[i].Total || g.MadeByID != want[i].MadeByID ||
			g.MadeByName != want[i].MadeByName || !g.CreatedAt.Equal(want[i].CreatedAt) || !g.VoidedAt.Equal(want[i].VoidedAt) {
			t.Errorf("row %d = %+v, want %+v", i, g, want[i])
		}
	}
}

// returnedOf is the list's row of the purchase.
func returnedOf(t *testing.T, p *Purchases, id int64) PurchaseRow {
	t.Helper()
	rows, _, err := p.List(t.Context(), Filter{IncludeVoided: true}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("purchase %d is not listed", id)
	return PurchaseRow{}
}

func TestListRowsCarryWhatWasReturned(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	r := NewPurchaseReturns(d)
	id := mustBuy(t, p, buy(1, 5, "10.00"), buy(2, 5, "10.00"))
	none := mustBuy(t, p, buy(1, 1, "10.00"))

	if got := returnedOf(t, p, none); got.Returned != 0 || got.IsFullyReturned {
		t.Errorf("purchase with no return = %d, fully %t; want 0, false", got.Returned, got.IsFullyReturned)
	}

	first := mustReturn(t, r, id, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 2})
	if got := returnedOf(t, p, id); got.Returned != 2000 || got.IsFullyReturned {
		t.Errorf("part returned = %d, fully %t; want 2000, false", got.Returned, got.IsFullyReturned)
	}

	mustReturn(t, r, id, NewPurchaseReturnLine{PurchaseLineNo: 1, Quantity: 3}, NewPurchaseReturnLine{PurchaseLineNo: 2, Quantity: 5})
	if got := returnedOf(t, p, id); got.Returned != 10000 || !got.IsFullyReturned {
		t.Errorf("all returned = %d, fully %t; want 10000, true", got.Returned, got.IsFullyReturned)
	}

	if _, err := r.Void(t.Context(), actor, first.ID, 1); err != nil {
		t.Fatal(err)
	}
	if got := returnedOf(t, p, id); got.Returned != 8000 || got.IsFullyReturned {
		t.Errorf("a return voided = %d, fully %t; want 8000, false", got.Returned, got.IsFullyReturned)
	}

	live, err := p.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Void(t.Context(), actor, id, live.Version); err != nil {
		t.Fatal(err)
	}
	if got := returnedOf(t, p, id); got.Returned != 8000 || got.IsFullyReturned {
		t.Errorf("a voided purchase = %d, fully %t; want 8000 kept, false", got.Returned, got.IsFullyReturned)
	}
	if got := returnedOf(t, p, id); got.Lines != 2 || got.Total != 10000 {
		t.Errorf("a voided purchase = %d lines, total %d; want the 2 lines and 10000 it held", got.Lines, got.Total)
	}
}

func TestListDoesNotSearchOrFilterByRemovedLines(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	exec(t, l.d, "UPDATE purchase_lines SET removed_at = 9, version = 2 WHERE purchase_id = ? AND line_no = 2", l.p2)
	for _, f := range []Filter{{ItemID: 3}, {Q: "item c"}} {
		rows, total, err := l.s.List(t.Context(), f, 0, 50)
		if err != nil || len(rows) != 0 || total != 0 {
			t.Errorf("List(%+v) = %v of %d, %v; want nothing: the purchase's line for C is removed", f, ids(rows), total, err)
		}
	}
}

func TestListWithNoAuditActionHasNoMaker(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	exec(t, l.d, "INSERT INTO purchases (id, version, created_at, updated_at) VALUES (50, 1, ?, 0)", time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC).UnixMilli())

	rows, _, err := l.s.List(t.Context(), Filter{}, 0, 1)
	if err != nil || len(rows) != 1 || rows[0].ID != 50 || rows[0].MadeByID != 0 || rows[0].MadeByName != "" || rows[0].Lines != 0 || rows[0].Total != 0 {
		t.Fatalf("List = %+v, %v; want the purchase 50 with no maker, lines or total", rows, err)
	}
	for _, by := range []int64{1, 2} {
		rows, _, err := l.s.List(t.Context(), Filter{MadeBy: by}, 0, 50)
		if err != nil || slicesContain(ids(rows), 50) {
			t.Errorf("made by %d lists %v, %v; want no purchase 50", by, ids(rows), err)
		}
	}
}

func slicesContain(s []int64, v int64) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestListSearchLimit(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	tests := []struct {
		name    string
		q       string
		wantErr bool
	}{
		{"200 characters", strings.Repeat("a", 200), false},
		{"201 characters", strings.Repeat("a", 201), true},
		{"200 characters of two bytes", strings.Repeat("é", 200), false},
		{"201 characters of two bytes", strings.Repeat("é", 201), true},
		{"spaces around 200 are trimmed away", "  " + strings.Repeat("a", 200) + "  ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := l.s.List(t.Context(), Filter{Q: tt.q}, 0, 10)
			if got := errors.Is(err, ErrSearchTooLong); got != tt.wantErr || (err != nil) != tt.wantErr {
				t.Errorf("List error = %v, want ErrSearchTooLong %t", err, tt.wantErr)
			}
			_, err = l.s.ListAfter(t.Context(), Filter{Q: tt.q}, Cursor{}, 10)
			if got := errors.Is(err, ErrSearchTooLong); got != tt.wantErr || (err != nil) != tt.wantErr {
				t.Errorf("ListAfter error = %v, want ErrSearchTooLong %t", err, tt.wantErr)
			}
		})
	}
}

func TestListRefusesRangesThatMeanNothing(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	if _, _, err := l.s.List(t.Context(), Filter{}, -1, 10); err == nil {
		t.Error("List accepted a negative offset")
	}
	if _, _, err := l.s.List(t.Context(), Filter{}, 0, 0); err == nil {
		t.Error("List accepted a limit of 0")
	}
	if _, err := l.s.ListAfter(t.Context(), Filter{}, Cursor{}, 0); err == nil {
		t.Error("ListAfter accepted a limit of 0")
	}
}

func TestListPagesAndCursorsAgree(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	// Two purchases at one instant are told apart by ID.
	exec(t, l.d, "INSERT INTO purchases (id, version, created_at, updated_at) VALUES (60, 1, ?, 0), (61, 1, ?, 0)",
		time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC).UnixMilli(), time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC).UnixMilli())
	filter := Filter{IncludeVoided: true}

	all, total, err := l.s.List(t.Context(), filter, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{l.p4, l.p3, 61, 60, l.p2, l.p1}
	if !reflect.DeepEqual(ids(all), want) || total != 6 {
		t.Fatalf("List = %v of %d, want %v of 6", ids(all), total, want)
	}

	for _, size := range []int{1, 2, 4, 6, 7} {
		var byOffset, byCursor []int64
		for offset := 0; ; offset += size {
			rows, n, err := l.s.List(t.Context(), filter, offset, size)
			if err != nil || n != 6 {
				t.Fatalf("List(offset %d, limit %d) = %d, total %d, %v", offset, size, len(rows), n, err)
			}
			if len(rows) == 0 {
				break
			}
			byOffset = append(byOffset, ids(rows)...)
		}
		after := Cursor{}
		for {
			rows, err := l.s.ListAfter(t.Context(), filter, after, size)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) == 0 {
				break
			}
			byCursor = append(byCursor, ids(rows)...)
			last := rows[len(rows)-1]
			after = Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
		}
		if !reflect.DeepEqual(byOffset, want) || !reflect.DeepEqual(byCursor, want) {
			t.Errorf("pages of %d: by offset %v, by cursor %v; want %v", size, byOffset, byCursor, want)
		}
	}
}

func TestListAfterKeepsTheFilter(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	rows, err := l.s.ListAfter(t.Context(), Filter{Q: "acme"}, Cursor{}, 10)
	if err != nil || !reflect.DeepEqual(ids(rows), []int64{l.p2, l.p1}) {
		t.Errorf("ListAfter = %v, %v; want p2 and p1", ids(rows), err)
	}
	rows, err = l.s.ListAfter(t.Context(), Filter{Q: "acme"}, Cursor{CreatedAt: rows[0].CreatedAt, ID: rows[0].ID}, 10)
	if err != nil || !reflect.DeepEqual(ids(rows), []int64{l.p1}) {
		t.Errorf("ListAfter the first = %v, %v; want p1", ids(rows), err)
	}
}

func TestSuppliers(t *testing.T) {
	t.Parallel()
	t.Run("one spelling for each name, the latest, ordered ignoring case, voided included", func(t *testing.T) {
		l := openListShop(t)
		got, err := l.s.Suppliers(t.Context())
		want := []string{"acme", "Beta", "Zed Co"}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Suppliers = %q, %v; want %q", got, err, want)
		}
	})
	t.Run("the latest spelling follows the newest purchase", func(t *testing.T) {
		l := openListShop(t)
		setCreated(t, l.d, l.p1, time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC))
		got, err := l.s.Suppliers(t.Context())
		if err != nil || got[0] != "Acme" {
			t.Errorf("Suppliers = %q, %v; want Acme first", got, err)
		}
	})
	t.Run("none is an empty list", func(t *testing.T) {
		_, s := openShop(t)
		got, err := s.Suppliers(t.Context())
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("Suppliers = %#v, %v; want an empty list", got, err)
		}
	})
	t.Run("at most 500", func(t *testing.T) {
		d, s := openShop(t)
		for i := range 501 {
			exec(t, d, "INSERT INTO purchases (supplier, version, created_at, updated_at) VALUES (?, 1, 0, 0)", fmt.Sprintf("s%03d", i))
		}
		got, err := s.Suppliers(t.Context())
		if err != nil || len(got) != 500 {
			t.Errorf("Suppliers = %d names, %v; want 500", len(got), err)
		}
	})
}

func TestListTotalIsTheWholeMatchOnEveryPageEvenPastTheEnd(t *testing.T) {
	t.Parallel()
	l := openListShop(t)
	tests := []struct {
		name      string
		filter    Filter
		wantTotal int
	}{
		{"everything live", Filter{}, 3},
		{"voided too", Filter{IncludeVoided: true}, 4},
		{"a search", Filter{Q: "acme"}, 2},
		{"a text with wildcards", Filter{Q: "%"}, 1},
		{"no match", Filter{Q: "nowhere"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, offset := range []int{0, 1, 2, 3, 4, 10} {
				rows, total, err := l.s.List(t.Context(), tt.filter, offset, 1)
				if err != nil {
					t.Fatal(err)
				}
				wantRows := 0
				if offset < tt.wantTotal {
					wantRows = 1
				}
				if total != tt.wantTotal || len(rows) != wantRows {
					t.Errorf("offset %d: %d rows of %d, want %d rows of %d", offset, len(rows), total, wantRows, tt.wantTotal)
				}
			}
		})
	}
}
