package catalog

import (
	"errors"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

type currencyHistoryRow struct {
	code, symbol     string
	exponent         int
	version, updated int64
}

// currencyHistory returns every kept version of the currency, oldest first.
func currencyHistory(t *testing.T, d *db.DB) []currencyHistoryRow {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT code, exponent, symbol, version, updated_at FROM currency_history ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []currencyHistoryRow
	for rows.Next() {
		var r currencyHistoryRow
		if err := rows.Scan(&r.code, &r.exponent, &r.symbol, &r.version, &r.updated); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// updatedAt returns the stored currency's updated_at.
func updatedAt(t *testing.T, d *db.DB) int64 {
	t.Helper()
	var ms int64
	if err := d.QueryRowContext(t.Context(), "SELECT updated_at FROM currency").Scan(&ms); err != nil {
		t.Fatal(err)
	}
	return ms
}

func TestSettingTheFirstCurrencyStartsAtVersionOneWithNoHistory(t *testing.T) {
	d := openDB(t)
	usd := mustSetCode(t, NewCurrency(d), "USD", 0)
	if usd.Version != 1 || len(currencyHistory(t, d)) != 0 {
		t.Errorf("version = %d with %d history rows, want 1 and none", usd.Version, len(currencyHistory(t, d)))
	}
	if updatedAt(t, d) == 0 {
		t.Error("updated_at is not set")
	}
}

func TestEachChangeRaisesTheVersionByOneAndKeepsTheOldOne(t *testing.T) {
	tests := []struct {
		name       string
		set        func(t *testing.T, c *Currency, version int64) CurrencySetting
		wantCode   string
		wantSymbol string
	}{
		{"a code change", func(t *testing.T, c *Currency, v int64) CurrencySetting { return mustSetCode(t, c, "JPY", v) }, "JPY", "¥"},
		{"a symbol change", func(t *testing.T, c *Currency, v int64) CurrencySetting {
			got, err := c.SetSymbol(t.Context(), actor, "US$", v)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}, "USD", "US$"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			c := NewCurrency(d)
			usd := mustSetCode(t, c, "USD", 0)
			before := updatedAt(t, d)

			got := tt.set(t, c, usd.Version)
			if got.Version != usd.Version+1 || got.Currency.Code != tt.wantCode || got.Symbol != tt.wantSymbol {
				t.Errorf("setting = %+v, want %s %s at version %d", got, tt.wantCode, tt.wantSymbol, usd.Version+1)
			}
			wantStored(t, c, got)
			if updatedAt(t, d) < before {
				t.Error("updated_at went back")
			}
			want := []currencyHistoryRow{{code: "USD", exponent: 2, symbol: "$", version: usd.Version, updated: before}}
			if hist := currencyHistory(t, d); len(hist) != 1 || hist[0] != want[0] {
				t.Errorf("history = %+v, want %+v", hist, want)
			}
		})
	}
}

func TestACurrencyWriteThatChangesNothingWritesNothing(t *testing.T) {
	tests := []struct {
		name string
		set  func(c *Currency, version int64) error
	}{
		{"the code it has", func(c *Currency, v int64) error { _, err := c.SetCode(t.Context(), actor, " usd ", v); return err }},
		{"the symbol it has", func(c *Currency, v int64) error { _, err := c.SetSymbol(t.Context(), actor, " $ ", v); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			c := NewCurrency(d)
			usd := mustSetCode(t, c, "USD", 0)
			if _, err := d.ExecContext(t.Context(), "UPDATE currency SET updated_at = 5, version = version"); err != nil {
				t.Fatal(err)
			}
			usd.Version++
			if err := tt.set(c, usd.Version); err != nil {
				t.Fatal(err)
			}
			wantStored(t, c, usd)
			if got := updatedAt(t, d); got != 5 {
				t.Errorf("updated_at = %d, want 5 untouched", got)
			}
			if got := len(currencyHistory(t, d)); got != 1 {
				t.Errorf("%d history rows, want only the one the setup made", got)
			}
		})
	}
}

func TestAStaleVersionIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	tests := []struct {
		name string
		set  func(c *Currency, version int64) error
	}{
		{"a different code", func(c *Currency, v int64) error { _, err := c.SetCode(t.Context(), actor, "EUR", v); return err }},
		{"the code it has", func(c *Currency, v int64) error { _, err := c.SetCode(t.Context(), actor, "USD", v); return err }},
		{"a different symbol", func(c *Currency, v int64) error { _, err := c.SetSymbol(t.Context(), actor, "US$", v); return err }},
		{"the symbol it has", func(c *Currency, v int64) error { _, err := c.SetSymbol(t.Context(), actor, "$", v); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			c := NewCurrency(d)
			usd := mustSetCode(t, c, "USD", 0)
			before := updatedAt(t, d)
			if err := tt.set(c, usd.Version+1); !errors.Is(err, ErrStale) {
				t.Errorf("err = %v, want ErrStale", err)
			}
			wantStored(t, c, usd)
			if updatedAt(t, d) != before || len(currencyHistory(t, d)) != 0 {
				t.Error("a refused change wrote something")
			}
		})
	}
}
