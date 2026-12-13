package catalog

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
)

func openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	_, err = d.ExecContext(t.Context(),
		"INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', zeroblob(32), 1, 0, 0)")
	if err != nil {
		t.Fatalf("add user: %v", err)
	}
	return d
}

// actor is who the store's writes are made as; openDB holds their user.
var actor = audit.Actor{UserID: 1, Via: audit.ViaSession, SessionID: ptr(int64(10)), Address: "203.0.113.5"}

// storePrice puts a priced item straight into the database.
func storePrice(t *testing.T, d *db.DB) {
	t.Helper()
	_, err := d.ExecContext(t.Context(),
		"INSERT INTO items (sku, name, selling_price, created_at, updated_at) VALUES ('KIT-1', 'Kit', 1250, 0, 0)")
	if err != nil {
		t.Fatal(err)
	}
}

// mustSetCode sets code and returns the stored setting.
func mustSetCode(t *testing.T, c *Currency, code string, version int64) CurrencySetting {
	t.Helper()
	got, err := c.SetCode(t.Context(), actor, code, version)
	if err != nil {
		t.Fatalf("SetCode(%q, %d): %v", code, version, err)
	}
	return got
}

// wantStored fails unless the stored currency is want.
func wantStored(t *testing.T, c *Currency, want CurrencySetting) {
	t.Helper()
	got, err := c.Get(t.Context())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != want {
		t.Errorf("stored %+v, want %+v", got, want)
	}
}

func TestGetWithNoCurrencySet(t *testing.T) {
	if _, err := NewCurrency(openDB(t)).Get(t.Context()); !errors.Is(err, ErrNoCurrency) {
		t.Errorf("Get = %v, want ErrNoCurrency", err)
	}
}

func TestFirstSetCodeStoresTheCodesDefaultSymbol(t *testing.T) {
	tests := []struct {
		name string
		code string
		want CurrencySetting
	}{
		{"usd", "USD", CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$", Version: 1}},
		{"lower case with spaces", " kwd ", CurrencySetting{Currency: currency.Currency{Code: "KWD", Exponent: 3}, Symbol: "KWD", Version: 1}},
		{"lbp has no decimals", "LBP", CurrencySetting{Currency: currency.Currency{Code: "LBP", Exponent: 0}, Symbol: "ل.ل.", Version: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewCurrency(openDB(t))
			if got := mustSetCode(t, c, tt.code, 0); got != tt.want {
				t.Errorf("SetCode = %+v, want %+v", got, tt.want)
			}
			wantStored(t, c, tt.want)
		})
	}
}

func TestSetCodeRefusesAnUnknownCode(t *testing.T) {
	c := NewCurrency(openDB(t))
	if _, err := c.SetCode(t.Context(), actor, "XYZ", 0); !errors.Is(err, currency.ErrUnknownCode) {
		t.Errorf("SetCode = %v, want currency.ErrUnknownCode", err)
	}
	if _, err := c.Get(t.Context()); !errors.Is(err, ErrNoCurrency) {
		t.Errorf("Get after refusal = %v, want ErrNoCurrency", err)
	}
}

func TestSetCodeAgainWhileNoPriceIsStored(t *testing.T) {
	c := NewCurrency(openDB(t))
	usd := mustSetCode(t, c, "USD", 0)
	renamed, err := c.SetSymbol(t.Context(), actor, "US$", usd.Version)
	if err != nil {
		t.Fatal(err)
	}

	same := mustSetCode(t, c, "usd", renamed.Version)
	if same != renamed {
		t.Errorf("setting the same code = %+v, want %+v unchanged", same, renamed)
	}

	jpy := mustSetCode(t, c, "JPY", same.Version)
	want := CurrencySetting{Currency: currency.Currency{Code: "JPY", Exponent: 0}, Symbol: "¥", Version: same.Version + 1}
	if jpy != want {
		t.Errorf("SetCode = %+v, want %+v with the symbol reset", jpy, want)
	}
	wantStored(t, c, want)
}

func TestSetCodeIsRefusedOnceAPriceIsStored(t *testing.T) {
	d := openDB(t)
	c := NewCurrency(d)
	usd := mustSetCode(t, c, "USD", 0)
	storePrice(t, d)

	if _, err := c.SetCode(t.Context(), actor, "EUR", usd.Version); !errors.Is(err, ErrPricesStored) {
		t.Errorf("SetCode = %v, want ErrPricesStored", err)
	}
	priced := usd
	priced.InUse = true
	wantStored(t, c, priced)

	// The code it already has changes nothing a price depends on.
	same := mustSetCode(t, c, "USD", usd.Version)
	if same.Currency != usd.Currency || same.Version != usd.Version {
		t.Errorf("setting the same code = %+v, want USD kept at version %d", same, usd.Version)
	}
}

func TestSetCodeIsRefusedOnceStockIsStored(t *testing.T) {
	d := openDB(t)
	c := NewCurrency(d)
	usd := mustSetCode(t, c, "USD", 0)
	// An unpriced item with stock: only the stock holds the currency.
	for _, s := range []string{
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		"INSERT INTO item_stock (item_id, quantity, value) VALUES (1, 3, 3000)",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}

	inUse := usd
	inUse.InUse = true
	wantStored(t, c, inUse)

	if _, err := c.SetCode(t.Context(), actor, "EUR", usd.Version); !errors.Is(err, ErrPricesStored) {
		t.Errorf("SetCode = %v, want ErrPricesStored", err)
	}
	wantStored(t, c, inUse)

	same := mustSetCode(t, c, "USD", usd.Version)
	if same.Currency != usd.Currency || same.Version != usd.Version || !same.InUse {
		t.Errorf("setting the same code = %+v, want USD kept at version %d and in use", same, usd.Version)
	}
}

func TestInUseSaysWhetherAPriceOrACostIsStored(t *testing.T) {
	d := openDB(t)
	c := NewCurrency(d)
	usd := mustSetCode(t, c, "USD", 0)
	if usd.InUse {
		t.Error("SetCode with nothing stored says InUse")
	}
	symbol, err := c.SetSymbol(t.Context(), actor, "US$", usd.Version)
	if err != nil {
		t.Fatal(err)
	}
	if symbol.InUse {
		t.Error("SetSymbol with nothing stored says InUse")
	}
	wantStored(t, c, symbol)

	storePrice(t, d)
	got, err := c.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !got.InUse {
		t.Error("Get with a price stored says not InUse")
	}
	symbol, err = c.SetSymbol(t.Context(), actor, "$", got.Version)
	if err != nil {
		t.Fatal(err)
	}
	if !symbol.InUse {
		t.Error("SetSymbol with a price stored says not InUse")
	}
	same := mustSetCode(t, c, "USD", symbol.Version)
	if !same.InUse {
		t.Error("SetCode with a price stored says not InUse")
	}
}

func TestSetCodeRefusesAStaleVersion(t *testing.T) {
	c := NewCurrency(openDB(t))
	usd := mustSetCode(t, c, "USD", 0)
	eur := mustSetCode(t, c, "EUR", usd.Version)

	tests := []struct {
		name    string
		version int64
	}{
		{"a first set when one exists", 0},
		{"an old version", usd.Version},
		{"a version not yet reached", eur.Version + 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := c.SetCode(t.Context(), actor, "GBP", tt.version); !errors.Is(err, ErrStale) {
				t.Errorf("SetCode = %v, want ErrStale", err)
			}
			wantStored(t, c, eur)
		})
	}
}

func TestSetCodeWithAVersionButNoCurrencyIsStale(t *testing.T) {
	c := NewCurrency(openDB(t))
	if _, err := c.SetCode(t.Context(), actor, "USD", 1); !errors.Is(err, ErrStale) {
		t.Errorf("SetCode = %v, want ErrStale", err)
	}
}

func TestSetSymbolChecksTheSymbol(t *testing.T) {
	tests := []struct {
		name   string
		symbol string
		want   string
		ok     bool
	}{
		{"a symbol", "US$", "US$", true},
		{"trimmed", "  € ", "€", true},
		{"eight code points", "ل.ل.ل.ل.", "ل.ل.ل.ل.", true},
		{"empty", "", "", false},
		{"only spaces", "   ", "", false},
		{"nine code points", "123456789", "", false},
		{"a tab inside", "U\tS", "", false},
		{"a delete character", "US\x7f", "", false},
		{"a c1 control inside", "U\u0085S", "", false},
		{"invalid utf-8", "US\xff", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewCurrency(openDB(t))
			usd := mustSetCode(t, c, "USD", 0)
			got, err := c.SetSymbol(t.Context(), actor, tt.symbol, usd.Version)
			if !tt.ok {
				if !errors.Is(err, ErrInvalidSymbol) {
					t.Errorf("SetSymbol(%q) = %v, want ErrInvalidSymbol", tt.symbol, err)
				}
				wantStored(t, c, usd)
				return
			}
			if err != nil {
				t.Fatalf("SetSymbol(%q): %v", tt.symbol, err)
			}
			want := CurrencySetting{Currency: usd.Currency, Symbol: tt.want, Version: usd.Version + 1}
			if got != want {
				t.Errorf("SetSymbol(%q) = %+v, want %+v", tt.symbol, got, want)
			}
			wantStored(t, c, want)
		})
	}
}

func TestSetSymbolAnyTimeButNotStale(t *testing.T) {
	d := openDB(t)
	c := NewCurrency(d)
	usd := mustSetCode(t, c, "USD", 0)
	storePrice(t, d)

	got, err := c.SetSymbol(t.Context(), actor, "US$", usd.Version)
	if err != nil {
		t.Fatalf("SetSymbol with a price stored: %v", err)
	}
	if _, err := c.SetSymbol(t.Context(), actor, "$", usd.Version); !errors.Is(err, ErrStale) {
		t.Errorf("SetSymbol at an old version = %v, want ErrStale", err)
	}
	wantStored(t, c, got)
}

func TestSetSymbolWithNoCurrencySet(t *testing.T) {
	if _, err := NewCurrency(openDB(t)).SetSymbol(t.Context(), actor, "$", 1); !errors.Is(err, ErrNoCurrency) {
		t.Errorf("SetSymbol = %v, want ErrNoCurrency", err)
	}
}

func TestTriggerRefusalsAreRecognised(t *testing.T) {
	d := openDB(t)
	c := NewCurrency(d)
	mustSetCode(t, c, "USD", 0)
	storePrice(t, d)

	_, err := d.ExecContext(t.Context(), "UPDATE currency SET code = 'EUR'")
	if !db.IsTriggerRefusal(err) {
		t.Errorf("changing the code under a price: %v, not a trigger refusal", err)
	}
	_, err = d.ExecContext(t.Context(), "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('KIT-1', 'Kit', 0, 0)")
	if err == nil || db.IsTriggerRefusal(err) {
		t.Errorf("a taken sku: %v, want a refusal that is not a trigger's", err)
	}
}

func TestSetCodeIsRefusedOnceOnlyAnItemsHistoryHoldsAPrice(t *testing.T) {
	d := openDB(t)
	c := NewCurrency(d)
	usd := mustSetCode(t, c, "USD", 0)
	storePrice(t, d)
	if _, err := d.ExecContext(t.Context(), "UPDATE items SET selling_price = NULL WHERE sku = 'KIT-1'"); err != nil {
		t.Fatal(err)
	}

	if _, err := c.SetCode(t.Context(), actor, "JPY", usd.Version); !errors.Is(err, ErrPricesStored) {
		t.Errorf("SetCode = %v, want ErrPricesStored", err)
	}
	locked := usd
	locked.InUse = true
	wantStored(t, c, locked)
}

func TestSetCodeIsAllowedWhenNoItemEverHadAPrice(t *testing.T) {
	d := openDB(t)
	c := NewCurrency(d)
	usd := mustSetCode(t, c, "USD", 0)
	_, err := d.ExecContext(t.Context(),
		"INSERT INTO items (sku, name, created_at, updated_at) VALUES ('KIT-1', 'Kit', 0, 0)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(t.Context(), "UPDATE items SET name = 'Kit two' WHERE sku = 'KIT-1'"); err != nil {
		t.Fatal(err)
	}

	jpy := mustSetCode(t, c, "JPY", usd.Version)
	if jpy.Currency.Code != "JPY" || jpy.InUse {
		t.Errorf("SetCode = %+v, want JPY not in use", jpy)
	}
}
