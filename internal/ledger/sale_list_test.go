package ledger

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
)

// setSaleCreated dates a sale, as an edit that raises its version.
func setSaleCreated(t *testing.T, d *db.DB, id int64, at time.Time) {
	t.Helper()
	exec(t, d, "UPDATE sales SET created_at = ?, version = version + 1 WHERE id = ?", at.UnixMilli(), id)
}

func saleIDs(rows []SaleRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

// saleListShop is a shop with four sales, oldest first:
//
//	s1 by root, Bob, reference INV-1, note "50%_off", 2 of A at 3.00, 1 Mar 12:00 UTC
//	s2 by alice, bob, 1 of B at 5.00 and 4 of C at 1.50, 2 Mar 01:00
//	s3 by root, Zed Co, note `back\slash`, 1 of A at 2.00, 3 Mar 23:59:59.999
//	s4 by root, Beta, 1 of C at 1.00, 4 Mar 00:00, voided
type saleListShop struct {
	d              *db.DB
	s              *Sales
	s1, s2, s3, s4 int64
}

func openSaleListShop(t *testing.T) saleListShop {
	t.Helper()
	d, _, s := openStore(t)
	for id := range int64(3) {
		stock(t, d, id+1, costing.Stock{Quantity: 100, Value: 10000})
	}
	alice := addUser(t, d, 2, "alice")
	make := func(who int, in NewSale, at time.Time) int64 {
		t.Helper()
		a := actor
		if who == 2 {
			a = alice
		}
		sale, _, err := s.Create(t.Context(), a, "", in)
		if err != nil {
			t.Fatal(err)
		}
		setSaleCreated(t, d, sale.ID, at)
		return sale.ID
	}
	l := saleListShop{d: d, s: s}
	l.s1 = make(1, NewSale{Client: "Bob", Reference: "INV-1", Note: "50%_off", Lines: []NewSaleLine{sell(1, 2, "3.00")}},
		time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	l.s2 = make(2, NewSale{Client: "bob", Lines: []NewSaleLine{sell(2, 1, "5.00"), sell(3, 4, "1.50")}},
		time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC))
	l.s3 = make(1, NewSale{Client: "Zed Co", Note: `back\slash`, Lines: []NewSaleLine{sell(1, 1, "2.00")}},
		time.Date(2026, 3, 3, 23, 59, 59, 999e6, time.UTC))
	l.s4 = make(1, NewSale{Client: "Beta", Lines: []NewSaleLine{sell(3, 1, "1.00")}},
		time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC))
	exec(t, d, "UPDATE sales SET voided_at = ?, version = version + 1 WHERE id = ?",
		time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC).UnixMilli(), l.s4)
	return l
}

func TestListSalesFilters(t *testing.T) {
	t.Parallel()
	l := openSaleListShop(t)
	day := func(n, h int) time.Time { return time.Date(2026, 3, n, h, 0, 0, 0, time.UTC) }
	tests := []struct {
		name   string
		filter Filter
		want   []int64
	}{
		{"none hides the voided", Filter{}, []int64{l.s3, l.s2, l.s1}},
		{"voided included", Filter{IncludeVoided: true}, []int64{l.s4, l.s3, l.s2, l.s1}},
		{"client ignoring case", Filter{Q: "BOB"}, []int64{l.s2, l.s1}},
		{"reference", Filter{Q: "inv-1"}, []int64{l.s1}},
		{"note", Filter{Q: "back"}, []int64{l.s3}},
		{"item name", Filter{Q: "item b"}, []int64{l.s2}},
		{"one letter finds every field that has it", Filter{Q: "c"}, []int64{l.s3, l.s2}},
		{"percent matches itself", Filter{Q: "%"}, []int64{l.s1}},
		{"backslash matches itself", Filter{Q: `\`}, []int64{l.s3}},
		{"nothing found", Filter{Q: "nowhere"}, []int64{}},
		{"item", Filter{ItemID: 1}, []int64{l.s3, l.s1}},
		{"item, voided included", Filter{ItemID: 3, IncludeVoided: true}, []int64{l.s4, l.s2}},
		{"from the first day, both included", Filter{From: day(2, 15)}, []int64{l.s3, l.s2}},
		{"to the last day, both included", Filter{To: day(2, 15)}, []int64{l.s2, l.s1}},
		{"a single day", Filter{From: day(3, 12), To: day(3, 1)}, []int64{l.s3}},
		{"made by root", Filter{MadeBy: 1}, []int64{l.s3, l.s1}},
		{"made by alice", Filter{MadeBy: 2}, []int64{l.s2}},
		{"search and item and maker", Filter{Q: "bob", ItemID: 3, MadeBy: 2}, []int64{l.s2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, total, err := l.s.List(t.Context(), tt.filter, 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			if got := saleIDs(rows); !reflect.DeepEqual(got, tt.want) || total != len(tt.want) {
				t.Errorf("List = %v of %d, want %v of %d", got, total, tt.want, len(tt.want))
			}
		})
	}
}

func TestListSalesRowsCarryTheFieldsALineShows(t *testing.T) {
	t.Parallel()
	l := openSaleListShop(t)
	// A removed line neither counts nor adds to the total.
	exec(t, l.d, "UPDATE sale_lines SET removed_at = 9, version = 2 WHERE sale_id = ? AND line_no = 2", l.s2)
	// A void removes the lines the sale held, at the version it makes; the row keeps them.
	exec(t, l.d, "UPDATE sale_lines SET removed_at = 9, version = (SELECT version FROM sales WHERE id = ?) WHERE sale_id = ?", l.s4, l.s4)

	rows, _, err := l.s.List(t.Context(), Filter{IncludeVoided: true}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	want := []SaleRow{
		{ID: l.s4, Client: "Beta", Lines: 1, Total: 100, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC), VoidedAt: time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC)},
		{ID: l.s3, Client: "Zed Co", Lines: 1, Total: 200, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 3, 23, 59, 59, 999e6, time.UTC)},
		{ID: l.s2, Client: "bob", Lines: 1, Total: 500, MadeByID: 2, MadeByName: "alice",
			CreatedAt: time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC)},
		{ID: l.s1, Client: "Bob", Reference: "INV-1", Lines: 1, Total: 600, MadeByID: 1, MadeByName: "root",
			CreatedAt: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)},
	}
	if len(rows) != len(want) {
		t.Fatalf("%d rows, want %d", len(rows), len(want))
	}
	for i := range want {
		g := rows[i]
		if g.ID != want[i].ID || g.Client != want[i].Client || g.Reference != want[i].Reference ||
			g.Lines != want[i].Lines || g.Total != want[i].Total || g.MadeByID != want[i].MadeByID ||
			g.MadeByName != want[i].MadeByName || !g.CreatedAt.Equal(want[i].CreatedAt) || !g.VoidedAt.Equal(want[i].VoidedAt) {
			t.Errorf("row %d = %+v, want %+v", i, g, want[i])
		}
	}
}

// refundedOf is the list's row of the sale.
func refundedOf(t *testing.T, s *Sales, id int64) SaleRow {
	t.Helper()
	rows, _, err := s.List(t.Context(), Filter{IncludeVoided: true}, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("sale %d is not listed", id)
	return SaleRow{}
}

func TestListSalesRowsCarryWhatWasRefunded(t *testing.T) {
	t.Parallel()
	_, s, r, sale := refundShop(t) // 3 of A and 2 of B at 15.00
	none := mustSell(t, s, sell(1, 1, "15.00"))

	if got := refundedOf(t, s, none.ID); got.Refunded != 0 || got.IsFullyRefunded {
		t.Errorf("sale with no refund = %d, fully %t; want 0, false", got.Refunded, got.IsFullyRefunded)
	}

	first := mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 2})
	if got := refundedOf(t, s, sale.ID); got.Refunded != 3000 || got.IsFullyRefunded {
		t.Errorf("part refunded = %d, fully %t; want 3000, false", got.Refunded, got.IsFullyRefunded)
	}

	mustRefund(t, r, sale.ID, NewRefundLine{SaleLineNo: 1, Quantity: 1}, NewRefundLine{SaleLineNo: 2, Quantity: 2})
	if got := refundedOf(t, s, sale.ID); got.Refunded != 7500 || !got.IsFullyRefunded {
		t.Errorf("all refunded = %d, fully %t; want 7500, true", got.Refunded, got.IsFullyRefunded)
	}

	if _, err := r.Void(t.Context(), actor, first.ID, 1); err != nil {
		t.Fatal(err)
	}
	if got := refundedOf(t, s, sale.ID); got.Refunded != 4500 || got.IsFullyRefunded {
		t.Errorf("a refund voided = %d, fully %t; want 4500, false", got.Refunded, got.IsFullyRefunded)
	}

	live, err := s.Get(t.Context(), sale.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Void(t.Context(), actor, sale.ID, live.Version); err != nil {
		t.Fatal(err)
	}
	if got := refundedOf(t, s, sale.ID); got.Refunded != 4500 || got.IsFullyRefunded {
		t.Errorf("a voided sale = %d, fully %t; want 4500 kept, false", got.Refunded, got.IsFullyRefunded)
	}
	if got := refundedOf(t, s, sale.ID); got.Lines != 2 || got.Total != 7500 {
		t.Errorf("a voided sale = %d lines, total %d; want the 2 lines and 7500 it held", got.Lines, got.Total)
	}
}

func TestListSalesRefusesALongSearchAndRangesThatMeanNothing(t *testing.T) {
	t.Parallel()
	l := openSaleListShop(t)
	if _, _, err := l.s.List(t.Context(), Filter{Q: strings.Repeat("a", 201)}, 0, 10); !errors.Is(err, ErrSearchTooLong) {
		t.Errorf("List error = %v, want ErrSearchTooLong", err)
	}
	if _, err := l.s.ListAfter(t.Context(), Filter{Q: strings.Repeat("a", 201)}, Cursor{}, 10); !errors.Is(err, ErrSearchTooLong) {
		t.Errorf("ListAfter error = %v, want ErrSearchTooLong", err)
	}
	if _, _, err := l.s.List(t.Context(), Filter{}, -1, 10); err == nil {
		t.Error("List accepted a negative offset")
	}
	if _, err := l.s.ListAfter(t.Context(), Filter{}, Cursor{}, 0); err == nil {
		t.Error("ListAfter accepted a limit of 0")
	}
}

func TestListSalesPagesAndCursorsAgree(t *testing.T) {
	t.Parallel()
	l := openSaleListShop(t)
	// Two sales at one instant are told apart by ID.
	exec(t, l.d, "INSERT INTO sales (id, version, created_at, updated_at) VALUES (60, 1, ?, 0), (61, 1, ?, 0)",
		time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC).UnixMilli(), time.Date(2026, 3, 2, 1, 0, 0, 0, time.UTC).UnixMilli())
	filter := Filter{IncludeVoided: true}
	want := []int64{l.s4, l.s3, 61, 60, l.s2, l.s1}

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
			byOffset = append(byOffset, saleIDs(rows)...)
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
			byCursor = append(byCursor, saleIDs(rows)...)
			last := rows[len(rows)-1]
			after = Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
		}
		if !reflect.DeepEqual(byOffset, want) || !reflect.DeepEqual(byCursor, want) {
			t.Errorf("pages of %d: by offset %v, by cursor %v; want %v", size, byOffset, byCursor, want)
		}
	}
}

func TestClients(t *testing.T) {
	t.Parallel()
	t.Run("one spelling for each name, the latest, ordered ignoring case, voided included", func(t *testing.T) {
		l := openSaleListShop(t)
		got, err := l.s.Clients(t.Context())
		want := []string{"Beta", "bob", "Zed Co"}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Clients = %q, %v; want %q", got, err, want)
		}
	})
	t.Run("the latest spelling follows the newest sale", func(t *testing.T) {
		l := openSaleListShop(t)
		setSaleCreated(t, l.d, l.s1, time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC))
		got, err := l.s.Clients(t.Context())
		if err != nil || len(got) != 3 || got[1] != "Bob" {
			t.Errorf("Clients = %q, %v; want Bob second", got, err)
		}
	})
	t.Run("none is an empty list", func(t *testing.T) {
		_, _, s := openStore(t)
		got, err := s.Clients(t.Context())
		if err != nil || got == nil || len(got) != 0 {
			t.Errorf("Clients = %#v, %v; want an empty list", got, err)
		}
	})
	t.Run("at most 500", func(t *testing.T) {
		d, _, s := openStore(t)
		for i := range 501 {
			exec(t, d, "INSERT INTO sales (client, version, created_at, updated_at) VALUES (?, 1, 0, 0)", fmt.Sprintf("c%03d", i))
		}
		got, err := s.Clients(t.Context())
		if err != nil || len(got) != 500 {
			t.Errorf("Clients = %d names, %v; want 500", len(got), err)
		}
	})
}
