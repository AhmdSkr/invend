package catalog

import (
	"reflect"
	"testing"

	"github.com/AhmdSkr/invend/internal/currency"
)

func TestCurrencyVersionPairsReadBothSidesOfEachChange(t *testing.T) {
	c := NewCurrency(openDB(t))
	usd := mustSetCode(t, c, "USD", 0)
	jpy := mustSetCode(t, c, "JPY", usd.Version)
	sym, err := c.SetSymbol(t.Context(), actor, "JP¥", jpy.Version)
	if err != nil {
		t.Fatal(err)
	}

	got, err := c.VersionPairs(t.Context(), []int64{3, 2, 1, 9})
	if err != nil {
		t.Fatal(err)
	}
	v1 := &CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: usd.Symbol, Version: 1}
	v2 := &CurrencySetting{Currency: currency.Currency{Code: "JPY", Exponent: 0}, Symbol: jpy.Symbol, Version: 2}
	v3 := &CurrencySetting{Currency: currency.Currency{Code: "JPY", Exponent: 0}, Symbol: sym.Symbol, Version: 3}
	want := map[int64][2]*CurrencySetting{
		3: {v2, v3},
		2: {v1, v2},
		1: {nil, v1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pairs = %v, want %v", got, want)
	}
}

func TestTheFirstCurrencyVersionHasNoEarlierOne(t *testing.T) {
	c := NewCurrency(openDB(t))
	usd := mustSetCode(t, c, "USD", 0)

	got, err := c.VersionPairs(t.Context(), []int64{usd.Version})
	if err != nil {
		t.Fatal(err)
	}
	if p := got[usd.Version]; p[0] != nil || p[1] == nil || *p[1] != usd {
		t.Errorf("pair of version 1 = %v, want no earlier one and %+v", p, usd)
	}
}

func TestCurrencyVersionPairsWithNoCurrencySet(t *testing.T) {
	c := NewCurrency(openDB(t))
	got, err := c.VersionPairs(t.Context(), []int64{1})
	if err != nil || len(got) != 0 {
		t.Errorf("VersionPairs = %v, %v, want an empty map", got, err)
	}
}
