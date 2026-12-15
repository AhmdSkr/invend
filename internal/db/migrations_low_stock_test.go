package db_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func TestMigratingToLowStockThresholdsLeavesStoredItemsWithNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0008_currency_history_prices.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (2, 'KIT-2', 'Kit', 0, 0)",
		"INSERT INTO item_tags (item_id, tag) VALUES (1, 'red')",
		// Keeps item 1's first version in history.
		"UPDATE items SET name = 'Kit one' WHERE id = 1",
	} {
		if _, err := old.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	const (
		items   = "SELECT id, sku, name, version, updated_at FROM items ORDER BY id"
		history = "SELECT history_id, id, sku, name, version, tags FROM items_history ORDER BY history_id"
	)
	itemsBefore, historyBefore := rowsOf(t, old, items), rowsOf(t, old, history)
	if len(historyBefore) == 0 {
		t.Fatal("the setup left no history to compare")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0009_low_stock.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	// The steps build on each other.
	t.Run("rows and versions are as they were", func(t *testing.T) {
		if got := rowsOf(t, d, items); !slices.Equal(got, itemsBefore) {
			t.Errorf("items =\n%q\nwant\n%q", got, itemsBefore)
		}
		if got := rowsOf(t, d, history); !slices.Equal(got, historyBefore) {
			t.Errorf("history =\n%q\nwant\n%q", got, historyBefore)
		}
	})

	t.Run("no stored row has a threshold", func(t *testing.T) {
		got := rowsOf(t, d, `SELECT low_stock_threshold FROM items
			UNION ALL SELECT low_stock_threshold FROM items_history`)
		if want := []string{"<nil>", "<nil>", "<nil>"}; !slices.Equal(got, want) {
			t.Errorf("thresholds = %q, want %q", got, want)
		}
	})

	for _, tt := range []struct {
		name    string
		value   string
		allowed bool
	}{
		{"below zero", "-1", false},
		{"over the limit", "1000000001", false},
		{"zero", "0", true},
		{"the limit", "1000000000", true},
	} {
		t.Run("a threshold "+tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), "UPDATE items SET low_stock_threshold = "+tt.value+" WHERE id = 2")
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}

	t.Run("an update keeps the old threshold in history", func(t *testing.T) {
		// Item 2 is now at version 3, holding the limit.
		got := rowsOf(t, d, "SELECT version, low_stock_threshold FROM items_history WHERE id = 2 ORDER BY version")
		if want := []string{"1|<nil>", "2|0"}; !slices.Equal(got, want) {
			t.Errorf("history = %q, want %q", got, want)
		}
		got = rowsOf(t, d, "SELECT version, low_stock_threshold FROM items WHERE id = 2")
		if want := []string{"3|1000000000"}; !slices.Equal(got, want) {
			t.Errorf("item = %q, want %q", got, want)
		}
	})
}
