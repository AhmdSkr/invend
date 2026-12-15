package db_test

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

// isCurrencyGuard says whether name is one of the triggers that fix the
// currency once a price is stored, which a later migration made again.
func isCurrencyGuard(name string) bool {
	return name == "currency_fixed_once_priced" || name == "currency_kept_once_priced" ||
		name == "currency_not_replaced_once_priced"
}

const unpriceKit = "UPDATE items SET selling_price = NULL WHERE id = 1"

func TestCurrencyIsFixedOnceAnItemsHistoryHoldsAPrice(t *testing.T) {
	t.Run("with a price only in the history", func(t *testing.T) {
		d := openItems(t, setUSD, priceKit, unpriceKit)
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'JPY', exponent = 0", false},
			{"change the exponent", "UPDATE currency SET exponent = 3", false},
			{"replace the row", "INSERT OR REPLACE INTO currency (id, code, exponent, symbol) VALUES (1, 'EUR', 2, '€')", false},
			{"remove the currency", "DELETE FROM currency", false},
			{"set the code it has", "UPDATE currency SET code = 'USD', exponent = 2", true},
			{"change the symbol", "UPDATE currency SET symbol = 'US$', version = version + 1", true},
		})
		if got := rowsOf(t, d, "SELECT code FROM currency"); !slices.Equal(got, []string{"USD"}) {
			t.Errorf("code = %v, want USD", got)
		}
	})
	t.Run("with a history that holds no price", func(t *testing.T) {
		d := openItems(t, setUSD, "UPDATE items SET name = 'Kit two' WHERE id = 1")
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'JPY', exponent = 0", true},
			{"remove the currency", "DELETE FROM currency", true},
		})
	})
}

func TestMigratingToHistoryPricesKeepsDataAndTriggers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0007_waste_stocktakes.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		setUSD,
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		priceKit,
		unpriceKit,
	} {
		if _, err := old.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	snapshots := map[string]string{
		"items":         "SELECT * FROM items ORDER BY id",
		"item history":  "SELECT * FROM items_history ORDER BY history_id",
		"the currency":  "SELECT * FROM currency",
		"currency logs": "SELECT * FROM currency_history ORDER BY history_id",
	}
	before := map[string][]string{}
	for name, query := range snapshots {
		before[name] = rowsOf(t, old, query)
	}
	if len(before["item history"]) == 0 {
		t.Fatal("the setup left no item history")
	}
	triggersBefore := triggersOf(t, old)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	d, err := db.OpenWith(t.Context(), path, migrationsThrough(t, "0008_currency_history_prices.sql"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	for _, name := range slices.Sorted(maps.Keys(snapshots)) {
		t.Run(name+" are as they were", func(t *testing.T) {
			if got := rowsOf(t, d, snapshots[name]); !slices.Equal(got, before[name]) {
				t.Errorf("rows =\n%q\nwant\n%q", got, before[name])
			}
		})
	}
	t.Run("only the currency triggers changed", func(t *testing.T) {
		after := triggersOf(t, d)
		changed := map[string]bool{
			"currency_fixed_once_priced":        true,
			"currency_kept_once_priced":         true,
			"currency_not_replaced_once_priced": true,
		}
		for _, name := range slices.Sorted(maps.Keys(triggersBefore)) {
			if after[name] == triggersBefore[name] && changed[name] {
				t.Errorf("trigger %s is unchanged", name)
			}
			if after[name] != triggersBefore[name] && !changed[name] {
				t.Errorf("trigger %s changed", name)
			}
		}
	})
	t.Run("old history now fixes the currency", func(t *testing.T) {
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'JPY', exponent = 0", false},
		})
	})
}
