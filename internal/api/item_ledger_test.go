package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// ledgerRows reads every page of target and returns the rows as
// "kind document line +quantity balance", and how many pages there were.
func (s shop) ledgerRows(target string) ([]string, int) {
	s.t.Helper()
	var rows []string
	pages := 0
	for target != "" {
		if pages++; pages > 20 {
			s.t.Fatal("the pages never end")
		}
		body := readJSON(s.t, s.get(target, s.secret))
		for _, raw := range body["items"].([]any) {
			row := raw.(map[string]any)
			rows = append(rows, strings.Join([]string{
				row["kind"].(string),
				itoa(int64(row["document_id"].(float64))),
				itoa(int64(row["line_no"].(float64))),
				itoa(int64(row["quantity"].(float64))),
				itoa(int64(row["balance"].(float64))),
			}, " "))
		}
		target, _ = body["next"].(string)
	}
	return rows, pages
}

func TestGetItemStockShowsWhatIsOnHand(t *testing.T) {
	s := newShop(t)

	tests := []struct {
		name     string
		before   func()
		item     catalog.Item
		quantity float64
		value    string
		latest   any
	}{
		{"an item never bought", func() {}, s.b, 0, "0.00", nil},
		{"after one purchase", func() { s.buy(s.a, 3, "10.00") }, s.a, 3, "30.00", "10.00"},
		{"after another at a new cost", func() { s.buy(s.a, 4, "11.00") }, s.a, 7, "74.00", "11.00"},
		{"a latest cost of 0", func() { s.buy(s.a, 1, "0") }, s.a, 8, "74.00", "0.00"},
		{"an archived item", func() {
			if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
				t.Fatal(err)
			}
		}, s.a, 8, "74.00", "0.00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.before()
			body := readJSON(t, s.get(itemPath(tt.item.ID)+"/stock", s.secret))
			if len(body) != 3 || body["quantity"] != tt.quantity || body["value"] != tt.value || body["latest_cost"] != tt.latest {
				t.Errorf("stock = %v, want quantity %v, value %q, latest cost %v", body, tt.quantity, tt.value, tt.latest)
			}
		})
	}
}

func TestGetItemStockAnswers404ForAnUnknownItem(t *testing.T) {
	s := newShop(t)
	for _, target := range []string{
		"/api/v1/items/99/stock",
		"/api/v1/items/0/stock",
		"/api/v1/items/01/stock",
		"/api/v1/items/abc/stock",
		"/api/v1/items/" + itoa(s.a.ID) + "/stock/",
	} {
		t.Run(target, func(t *testing.T) {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		})
	}
}

func TestListItemLedgerShowsEachRowWithItsBalance(t *testing.T) {
	s := newShop(t)
	first := s.buy(s.a, 3, "10.00")
	second := s.buy(s.a, 4, "11.00")
	s.buy(s.b, 9, "1.00")

	want := []string{
		"purchase " + itoa(second.ID) + " 1 4 7",
		"purchase " + itoa(first.ID) + " 1 3 3",
	}
	for _, view := range []string{"", "?view=recorded", "?view=corrected"} {
		t.Run("view"+view, func(t *testing.T) {
			rows, pages := s.ledgerRows(itemPath(s.a.ID) + "/ledger" + view)
			if !slices.Equal(rows, want) || pages != 1 {
				t.Errorf("rows = %v in %d pages, want %v in 1", rows, pages, want)
			}
		})
	}

	body := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?limit=1", s.secret))
	row := body["items"].([]any)[0].(map[string]any)
	if len(row) != 7 || row["version"] != 1.0 || row["document_id"] != float64(second.ID) {
		t.Errorf("row = %v, want the seven fields of the newest", row)
	}
	if at, _ := row["at"].(string); !utcSecond.MatchString(at) {
		t.Errorf("at = %q, want an RFC 3339 UTC time", row["at"])
	}
}

func TestListItemLedgerShowsASaleWithItsPriceAndNoCost(t *testing.T) {
	s := newShop(t)
	bought := s.buy(s.a, 5, "10.00")
	sold := s.sell(s.a, 2, "15.00")

	want := []string{
		"sale " + itoa(sold.ID) + " 1 -2 3",
		"purchase " + itoa(bought.ID) + " 1 5 5",
	}
	if rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger"); !slices.Equal(rows, want) {
		t.Errorf("rows = %v, want %v", rows, want)
	}
	row := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	if row["unit_price"] != "15.00" {
		t.Errorf("unit_price = %v, want 15.00", row["unit_price"])
	}
	for key := range row {
		if strings.Contains(key, "cost") {
			t.Errorf("the sale row shows %s = %v, want no cost", key, row[key])
		}
	}
	if len(row) != 8 {
		t.Errorf("row = %v, want the eight fields", row)
	}
}

func TestListItemLedgerShowsARefundWithItsPriceAndAReturnWithItsCost(t *testing.T) {
	s := newShop(t)
	first := s.buy(s.a, 3, "10.00")
	s.buy(s.a, 4, "11.00")
	s.sell(s.a, 2, "15.00")
	second := s.sell(s.a, 3, "16.00")
	refund := s.refundUnits(second, 2)
	s.sell(s.a, 2, "15.00")
	back := s.returnUnits(first, 1)

	rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger?view=corrected")
	if len(rows) != 7 {
		t.Fatalf("rows = %v, want 7", rows)
	}
	for i, want := range []string{
		"return " + itoa(back.ID) + " 1 -1 ",
		"",
		"refund " + itoa(refund.ID) + " 1 2 ",
	} {
		if want != "" && !strings.HasPrefix(rows[i], want) {
			t.Errorf("row %d = %q, want it to start %q", i, rows[i], want)
		}
	}

	body := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?view=corrected&limit=7", s.secret))
	for _, raw := range body["items"].([]any) {
		row := raw.(map[string]any)
		wantFields := map[string]string{"unit_price": "", "unit_cost": ""}
		switch row["kind"] {
		case "return":
			wantFields["unit_cost"] = "10.00"
		case "refund":
			wantFields["unit_price"] = "16.00"
		case "sale":
			wantFields["unit_price"] = row["unit_price"].(string)
		}
		for _, key := range costKeys(row) {
			if wantFields[key] == "" {
				t.Errorf("the %s row shows %s = %v, want no such field", row["kind"], key, row[key])
			}
		}
		for key, want := range wantFields {
			if want != "" && row[key] != want {
				t.Errorf("the %s row has %s = %v, want %s", row["kind"], key, row[key], want)
			}
		}
	}
}

func TestListItemLedgerPagesThroughEveryRow(t *testing.T) {
	s := newShop(t)
	var want []string
	var balance int64
	for i := range 5 {
		p := s.buy(s.a, int64(i+1), "1.00")
		balance += int64(i + 1)
		want = append(want, strings.Join([]string{"purchase", itoa(p.ID), "1", itoa(int64(i + 1)), itoa(balance)}, " "))
	}
	slices.Reverse(want)

	tests := []struct {
		name      string
		query     string
		wantPages int
	}{
		{"one a page", "limit=1", 5},
		{"two a page", "limit=2", 3},
		{"exactly all of them", "limit=5", 1},
		{"more than there are", "limit=100", 1},
		{"the corrected view", "limit=2&view=corrected", 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, pages := s.ledgerRows(itemPath(s.a.ID) + "/ledger?" + tt.query)
			if !slices.Equal(rows, want) || pages != tt.wantPages {
				t.Errorf("rows = %v in %d pages, want %v in %d", rows, pages, want, tt.wantPages)
			}
		})
	}

	t.Run("the next link keeps the view", func(t *testing.T) {
		next, _ := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?limit=1&view=corrected", s.secret))["next"].(string)
		if !strings.Contains(next, "view=corrected") || !strings.HasPrefix(next, itemPath(s.a.ID)+"/ledger?") {
			t.Errorf("next = %q, want the same path and view", next)
		}
	})
	t.Run("the last page has no next link", func(t *testing.T) {
		if _, ok := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?limit=5", s.secret))["next"]; ok {
			t.Error("the last page has a next link")
		}
	})
}

func TestListItemLedgerAnswersOnlyForItemsThatExist(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 1, "1.00")
	cursor := ledgerCursor(ledger.LedgerCursor{At: time.UnixMilli(1_700_000_000_000), Kind: "purchase", DocumentID: 1, LineNo: 1, Version: 1})

	t.Run("an item with no rows is an empty list", func(t *testing.T) {
		body := readJSON(t, s.get(itemPath(s.b.ID)+"/ledger", s.secret))
		if items, ok := body["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("items = %v, want []", body["items"])
		}
	})
	t.Run("an archived item is read", func(t *testing.T) {
		if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
			t.Fatal(err)
		}
		if rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger"); len(rows) != 1 {
			t.Errorf("rows = %v, want 1", rows)
		}
	})
	t.Run("an unknown item", func(t *testing.T) {
		for _, target := range []string{"/api/v1/items/99/ledger", "/api/v1/items/0/ledger", "/api/v1/items/x/ledger"} {
			readProblem(t, s.get(target, s.secret), http.StatusNotFound)
		}
	})
	t.Run("an unknown item is refused before it is looked up if the request is bad", func(t *testing.T) {
		readProblem(t, s.get("/api/v1/items/99/ledger?view=bogus", s.secret), http.StatusBadRequest)
	})
	t.Run("a cursor past the end is an empty page", func(t *testing.T) {
		body := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?cursor="+cursor, s.secret))
		if items, ok := body["items"].([]any); !ok || len(items) != 0 {
			t.Errorf("items = %v, want []", body["items"])
		}
	})
}

func TestListItemLedgerRefusesWhatItCannotRead(t *testing.T) {
	s := newShop(t)
	s.buy(s.a, 1, "1.00")

	for _, query := range []string{
		"view=bogus",
		"view=",
		"view=Recorded",
		"view=recorded&view=corrected",
		"limit=0",
		"limit=101",
		"limit=1&limit=1",
		"cursor=nope",
		"cursor=" + encodeCursor(1),
		"cursor=" + encodeParts("1", "purchase", "1", "1"),
		"cursor=" + encodeParts("1", "gift", "1", "1", "1"),
		"cursor=" + encodeParts("0", "purchase", "1", "1", "1"),
		"cursor=" + encodeParts("1", "purchase", "1", "0", "1"),
		"cursor=" + encodeParts("1", "purchase", "01", "1", "1"),
		"view=corrected&cursor=" + encodeCursor(1),
	} {
		t.Run(query[:min(len(query), 30)], func(t *testing.T) {
			readProblem(t, s.get(itemPath(s.a.ID)+"/ledger?"+query, s.secret), http.StatusBadRequest)
		})
	}
}

func TestLedgerCursor(t *testing.T) {
	c := ledger.LedgerCursor{At: time.UnixMilli(1_700_000_123_456), Kind: "refund", DocumentID: 4, LineNo: 2, Version: 3}
	got, ok := decodeLedgerCursor(ledgerCursor(c))
	if !ok || got != c {
		t.Errorf("decode = %+v, %v; want %+v", got, ok, c)
	}
	for _, kind := range ledgerKinds {
		c.Kind = kind
		if got, ok := decodeLedgerCursor(ledgerCursor(c)); !ok || got.Kind != kind {
			t.Errorf("kind %s: decode = %+v, %v", kind, got, ok)
		}
	}
	for _, bad := range []string{"", "!!!", encodeCursor(5), encodeParts("1", "purchase", "1", "1"),
		encodeParts("1", "Purchase", "1", "1", "1"), encodeParts("1", "purchase", "1", "1", "-1"),
		encodeParts("x", "purchase", "1", "1", "1"), encodeParts("1125899906842625", "purchase", "1", "1", "1"),
		ledgerCursor(c) + "="} {
		if got, ok := decodeLedgerCursor(bad); ok {
			t.Errorf("decode(%q) = %+v, want it refused", bad, got)
		}
	}
}

func TestListItemLedgerShowsWasteAsAnOutgoingRowWithNoCost(t *testing.T) {
	s := newWasteShop(t)
	bought := s.buy(s.a, 10, "5.00")
	wasted := s.waste(s.a, 2, "dropped")

	want := []string{
		"waste " + itoa(wasted.ID) + " 1 -2 8",
		"purchase " + itoa(bought.ID) + " 1 10 10",
	}
	for _, view := range []string{"recorded", "corrected"} {
		t.Run(view, func(t *testing.T) {
			rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger?view=" + view)
			if !slices.Equal(rows, want) {
				t.Errorf("rows = %v, want %v", rows, want)
			}
		})
	}
	row := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	if len(row) != 7 {
		t.Errorf("row = %v, want the seven fields with no price or cost", row)
	}
	if next := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?limit=1", s.secret))["next"]; next == nil {
		t.Error("a page cut after a waste row has no next page")
	}
	voided := s.voidWasteDirect(wasted)
	if rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger?view=corrected"); len(rows) != 1 || voided.VoidedAt.IsZero() {
		t.Errorf("corrected rows = %v, want the waste gone once voided", rows)
	}
	if rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger"); len(rows) != 1 {
		t.Errorf("rows without a view = %v, want the corrected ones", rows)
	}
	if rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger?view=recorded"); len(rows) != 3 {
		t.Errorf("recorded rows = %v, want the waste, its undoing and the purchase", rows)
	}
}

func TestListItemLedgerShowsStocktakeRowsWithNoCost(t *testing.T) {
	s := newStocktakeShop(t)
	bought := s.buy(s.a, 10, "5.00")
	lost := s.stocktake(s.a, 10, 8, "", "short")
	found := s.stocktake(s.a, 8, 11, "6.00", "over")

	want := []string{
		"stocktake " + itoa(found.ID) + " 1 3 11",
		"stocktake " + itoa(lost.ID) + " 1 -2 8",
		"purchase " + itoa(bought.ID) + " 1 10 10",
	}
	for _, view := range []string{"recorded", "corrected"} {
		t.Run(view, func(t *testing.T) {
			rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger?view=" + view)
			if !slices.Equal(rows, want) {
				t.Errorf("rows = %v, want %v", rows, want)
			}
		})
	}
	row := readJSON(t, s.get(itemPath(s.a.ID)+"/ledger?limit=1", s.secret))["items"].([]any)[0].(map[string]any)
	if len(row) != 7 {
		t.Errorf("row = %v, want the seven fields with no price or cost", row)
	}
	s.voidStocktakeDirect(found)
	if rows, _ := s.ledgerRows(itemPath(s.a.ID) + "/ledger?view=corrected"); len(rows) != 2 {
		t.Errorf("corrected rows = %v, want the voided stocktake gone", rows)
	}
}
