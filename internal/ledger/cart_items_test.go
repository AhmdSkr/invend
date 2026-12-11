package ledger

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// skus lists the SKUs of items, in order.
func skus(items []CartItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.SKU)
	}
	return out
}

func TestSearchItems(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "INSERT INTO items (sku, name, unit, created_at, updated_at) VALUES ('WID_1', 'Widget 100%', 'box', 0, 0)")
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('WIDX', 'Widget plain', 0, 0)")
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE sku = 'C'")
	if _, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 3, "10.00"), buy(4, 2, "1.50")}}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		q    string
		want []string
	}{
		{"empty lists the active items by name, then the archived", "", []string{"A", "B", "WID_1", "WIDX", "C"}},
		{"an archived item comes after the active ones", "item", []string{"A", "B", "C"}},
		{"an archived item alone", "item c", []string{"C"}},
		{"SKU ignoring case", "wid_", []string{"WID_1"}},
		{"name ignoring case", "ITEM B", []string{"B"}},
		{"percent matches itself", "100%", []string{"WID_1"}},
		{"underscore matches itself", "d_1", []string{"WID_1"}},
		{"surrounding spaces are trimmed", "  widx ", []string{"WIDX"}},
		{"no match", "nothing", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.SearchItems(t.Context(), tt.q, 20)
			if err != nil {
				t.Fatal(err)
			}
			if want := append([]string{}, tt.want...); !slices.Equal(skus(got), want) {
				t.Errorf("SearchItems(%q) = %q, want %q", tt.q, skus(got), want)
			}
		})
	}

	t.Run("each item comes with its stock now", func(t *testing.T) {
		got, err := s.SearchItems(t.Context(), "", 20)
		if err != nil {
			t.Fatal(err)
		}
		want := []CartItem{
			{ID: 1, SKU: "A", Name: "Item A", Unit: "pcs", Quantity: 3, Value: 3000},
			{ID: 2, SKU: "B", Name: "Item B", Unit: "pcs"},
			{ID: 4, SKU: "WID_1", Name: "Widget 100%", Unit: "box", Quantity: 2, Value: 300},
			{ID: 5, SKU: "WIDX", Name: "Widget plain", Unit: "pcs"},
			{ID: 3, SKU: "C", Name: "Item C", Unit: "pcs", IsArchived: true},
		}
		if !slices.Equal(got, want) {
			t.Errorf("SearchItems = %+v, want %+v", got, want)
		}
	})

	t.Run("it stops at the limit", func(t *testing.T) {
		got, err := s.SearchItems(t.Context(), "", 2)
		if err != nil || !slices.Equal(skus(got), []string{"A", "B"}) {
			t.Errorf("SearchItems limit 2 = %q, %v; want A and B", skus(got), err)
		}
	})

	t.Run("the archived fill only what the active leave", func(t *testing.T) {
		got, err := s.SearchItems(t.Context(), "", 5)
		if err != nil || !slices.Equal(skus(got), []string{"A", "B", "WID_1", "WIDX", "C"}) {
			t.Errorf("SearchItems limit 5 = %q, %v; want the four active, then C", skus(got), err)
		}
		got, err = s.SearchItems(t.Context(), "", 4)
		if err != nil || !slices.Equal(skus(got), []string{"A", "B", "WID_1", "WIDX"}) {
			t.Errorf("SearchItems limit 4 = %q, %v; want the four active and no archived", skus(got), err)
		}
	})

	t.Run("a search over 200 characters is refused", func(t *testing.T) {
		if _, err := s.SearchItems(t.Context(), strings.Repeat("é", 201), 20); !errors.Is(err, ErrSearchTooLong) {
			t.Errorf("error = %v, want ErrSearchTooLong", err)
		}
		if _, err := s.SearchItems(t.Context(), strings.Repeat("é", 200), 20); err != nil {
			t.Errorf("200 characters: %v", err)
		}
	})

	t.Run("a limit below 1 is refused", func(t *testing.T) {
		if _, err := s.SearchItems(t.Context(), "", 0); err == nil {
			t.Error("limit 0 was accepted")
		}
	})
}

func TestSearchItemsReturnsAtMostTheLimit(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	for i := range 25 {
		exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES (?, ?, 0, 0)", "BULK-"+strconv.Itoa(i), "Bulk "+strconv.Itoa(i))
	}
	got, err := s.SearchItems(t.Context(), "bulk", 20)
	if err != nil || len(got) != 20 {
		t.Errorf("got %d items, %v; want 20", len(got), err)
	}
}

func TestItemBySKU(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE sku = 'C'")
	if _, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 4, "2.50")}}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		sku     string
		want    CartItem
		wantErr error
	}{
		{"exact", "A", CartItem{ID: 1, SKU: "A", Name: "Item A", Unit: "pcs", Quantity: 4, Value: 1000}, nil},
		{"ignoring ASCII case", "a", CartItem{ID: 1, SKU: "A", Name: "Item A", Unit: "pcs", Quantity: 4, Value: 1000}, nil},
		{"never bought has no stock", "B", CartItem{ID: 2, SKU: "B", Name: "Item B", Unit: "pcs"}, nil},
		{"a substring is not a match", "Item", CartItem{}, ErrNoItem},
		{"an archived item is found, flagged", "C", CartItem{ID: 3, SKU: "C", Name: "Item C", Unit: "pcs", IsArchived: true}, nil},
		{"too long", strings.Repeat("a", 201), CartItem{}, ErrSearchTooLong},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.ItemBySKU(t.Context(), tt.sku)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Errorf("ItemBySKU(%q) = %+v, %v; want %+v, %v", tt.sku, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestCartItems(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "UPDATE items SET archived_at = 5 WHERE sku = 'C'")
	if _, _, err := s.Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 2, "1.00")}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.CartItems(t.Context(), []int64{3, 99, 1, 1})
	if err != nil {
		t.Fatal(err)
	}
	want := []CartItem{
		{ID: 1, SKU: "A", Name: "Item A", Unit: "pcs", Quantity: 2, Value: 200},
		{ID: 3, SKU: "C", Name: "Item C", Unit: "pcs", IsArchived: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("CartItems = %+v, want %+v: by ID, archived kept, an unknown ID left out", got, want)
	}
	if none, err := s.CartItems(t.Context(), nil); err != nil || none == nil || len(none) != 0 {
		t.Errorf("CartItems(nil) = %#v, %v; want an empty list", none, err)
	}
}

func TestCartItemsCarryTheListedPrice(t *testing.T) {
	t.Parallel()
	d, s := openShop(t)
	exec(t, d, "UPDATE items SET selling_price = 1250 WHERE id = 1")
	exec(t, d, "UPDATE items SET selling_price = 0 WHERE id = 2")
	price := func(items []CartItem, id int64) *int64 {
		for _, it := range items {
			if it.ID == id {
				return it.Price
			}
		}
		t.Fatalf("item %d is missing from %+v", id, items)
		return nil
	}
	tests := []struct {
		name string
		read func() ([]CartItem, error)
	}{
		{"search", func() ([]CartItem, error) { return s.SearchItems(t.Context(), "", 10) }},
		{"by ID", func() ([]CartItem, error) { return s.CartItems(t.Context(), []int64{1, 2, 3}) }},
		{"by SKU", func() ([]CartItem, error) {
			var items []CartItem
			for _, sku := range []string{"A", "B", "C"} {
				it, err := s.ItemBySKU(t.Context(), sku)
				if err != nil {
					return nil, err
				}
				items = append(items, it)
			}
			return items, nil
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			items, err := tt.read()
			if err != nil {
				t.Fatal(err)
			}
			if p := price(items, 1); p == nil || *p != 1250 {
				t.Errorf("price of A = %v, want 1250", p)
			}
			if p := price(items, 2); p == nil || *p != 0 {
				t.Errorf("price of B = %v, want 0: a price of 0 is a price", p)
			}
			if p := price(items, 3); p != nil {
				t.Errorf("price of C = %v, want none", *p)
			}
		})
	}
}
