package currency

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

var (
	usd = Currency{Code: "USD", Exponent: 2}
	jpy = Currency{Code: "JPY", Exponent: 0}
	kwd = Currency{Code: "KWD", Exponent: 3}
)

func TestLookup(t *testing.T) {
	tests := []struct {
		name string
		code string
		want Currency
	}{
		{name: "two decimals", code: "USD", want: usd},
		{name: "case and space are ignored", code: " eur ", want: Currency{Code: "EUR", Exponent: 2}},
		{name: "no decimals", code: "jpy", want: jpy},
		{name: "three decimals", code: "KWD", want: kwd},
		{name: "a recent code", code: "XCG", want: Currency{Code: "XCG", Exponent: 2}},
		{name: "lbp departs from iso", code: "LBP", want: Currency{Code: "LBP", Exponent: 0}},
		{name: "irr departs from iso", code: "IRR", want: Currency{Code: "IRR", Exponent: 0}},
		{name: "syp departs from iso", code: "SYP", want: Currency{Code: "SYP", Exponent: 0}},
		{name: "a neighbour keeps iso", code: "EGP", want: Currency{Code: "EGP", Exponent: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Lookup(tt.code)
			if err != nil || got != tt.want {
				t.Errorf("Lookup(%q) = %+v, %v; want %+v", tt.code, got, err, tt.want)
			}
		})
	}

	for _, code := range []string{"", "US", "USDD", "XYZ", "XAU", "XAG", "XTS", "XXX", "XDR", "CHE", "$", "HRK", "ANG"} {
		t.Run("refuses "+code, func(t *testing.T) {
			if got, err := Lookup(code); !errors.Is(err, ErrUnknownCode) {
				t.Errorf("Lookup(%q) = %+v, %v; want ErrUnknownCode", code, got, err)
			}
		})
	}
}

func TestCodes(t *testing.T) {
	codes := Codes()
	if !slices.IsSorted(codes) {
		t.Error("Codes() is not sorted")
	}
	if len(codes) != len(exponents) {
		t.Errorf("len(Codes()) = %d, want %d", len(codes), len(exponents))
	}
	for _, code := range codes {
		if len(code) != 3 || strings.ToUpper(code) != code {
			t.Errorf("code %q is not three capitals", code)
		}
	}
	codes[0] = "changed"
	if Codes()[0] == "changed" {
		t.Error("Codes() shares its slice between calls")
	}
	for code := range symbols {
		if _, ok := exponents[code]; !ok {
			t.Errorf("symbol for %q, which is not a known code", code)
		}
	}
}

func TestDefaultSymbol(t *testing.T) {
	tests := []struct {
		code string
		want string
	}{
		{code: "USD", want: "$"},
		{code: "eur", want: "€"},
		{code: "GBP", want: "£"},
		{code: "JPY", want: "¥"},
		{code: "LBP", want: "ل.ل."},
		{code: "KWD", want: "KWD"},
		{code: " chf ", want: "CHF"},
	}
	for _, tt := range tests {
		t.Run(strings.ToLower(strings.TrimSpace(tt.code)), func(t *testing.T) {
			if got := DefaultSymbol(tt.code); got != tt.want {
				t.Errorf("DefaultSymbol(%q) = %q, want %q", tt.code, got, tt.want)
			}
		})
	}
}

func TestParseReadsPrices(t *testing.T) {
	tests := []struct {
		name string
		c    Currency
		in   string
		want int64
	}{
		{name: "two decimals", c: usd, in: "12.50", want: 1250},
		{name: "one of two decimals", c: usd, in: "12.5", want: 1250},
		{name: "no decimals given", c: usd, in: "12", want: 1200},
		{name: "zero", c: usd, in: "0", want: 0},
		{name: "zero with decimals", c: usd, in: "0.00", want: 0},
		{name: "a cent", c: usd, in: "0.05", want: 5},
		{name: "leading zeros", c: usd, in: "007.10", want: 710},
		{name: "many leading zeros", c: usd, in: strings.Repeat("0", 40) + "1", want: 100},
		{name: "whole currency", c: jpy, in: "1250", want: 1250},
		{name: "three decimals", c: kwd, in: "1.250", want: 1250},
		{name: "one of three decimals", c: kwd, in: "1.2", want: 1200},
		{name: "the largest price", c: usd, in: "10000000000000.00", want: MaxPrice},
		{name: "the largest whole price", c: jpy, in: "1000000000000000", want: MaxPrice},
		{name: "the zero currency takes whole digits", c: Currency{}, in: "42", want: 42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.c.Parse(tt.in)
			if err != nil || got != tt.want {
				t.Errorf("%s.Parse(%q) = %d, %v; want %d", tt.c.Code, tt.in, got, err, tt.want)
			}
		})
	}
}

func TestParseRefusesMalformedPrices(t *testing.T) {
	tests := []struct {
		name string
		c    Currency
		in   string
		want string
	}{
		{name: "empty", c: usd, in: "", want: "a price is digits with up to 2 decimals after a point, like 12.50"},
		{name: "a lone point", c: usd, in: ".", want: "a price is digits"},
		{name: "no whole part", c: usd, in: ".5", want: "a price is digits"},
		{name: "a trailing point", c: usd, in: "12.", want: "a price is digits"},
		{name: "two points", c: usd, in: "1.2.3", want: "a price is digits"},
		{name: "a minus sign", c: usd, in: "-1", want: "a price is digits"},
		{name: "a plus sign", c: usd, in: "+1", want: "a price is digits"},
		{name: "a leading space", c: usd, in: " 1", want: "a price is digits"},
		{name: "a trailing space", c: usd, in: "1 ", want: "a price is digits"},
		{name: "a comma", c: usd, in: "1,000", want: "a price is digits"},
		{name: "an underscore", c: usd, in: "1_000", want: "a price is digits"},
		{name: "an exponent", c: usd, in: "1e3", want: "a price is digits"},
		{name: "hex", c: usd, in: "0x10", want: "a price is digits"},
		{name: "a fullwidth digit", c: usd, in: "９", want: "a price is digits"},
		{name: "an arabic-indic digit", c: usd, in: "٥", want: "a price is digits"},
		{name: "too many decimals", c: usd, in: "12.505", want: "a price in USD has at most 2 decimals"},
		{name: "too many of three decimals", c: kwd, in: "1.2345", want: "a price in KWD has at most 3 decimals"},
		{name: "a point in a whole currency", c: jpy, in: "12.0", want: "a price in JPY takes no decimal point"},
		{name: "a trailing point in a whole currency", c: jpy, in: "12.", want: "a price is whole digits, like 1250"},
		{name: "one past the largest", c: usd, in: "10000000000000.01", want: "a price is at most 10,000,000,000,000.00"},
		{name: "one past the largest whole", c: jpy, in: "1000000000000001", want: "a price is at most 1,000,000,000,000,000"},
		{name: "past int64", c: usd, in: "92233720368547758.08", want: "a price is at most"},
		{name: "a long digit string", c: usd, in: strings.Repeat("9", 400), want: "a price is at most"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.c.Parse(tt.in)
			if !errors.Is(err, ErrInvalidPrice) {
				t.Fatalf("%s.Parse(%q) = %d, %v; want ErrInvalidPrice", tt.c.Code, tt.in, got, err)
			}
			if !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("%s.Parse(%q) error = %q, want it to start %q", tt.c.Code, tt.in, err, tt.want)
			}
		})
	}
}

func TestFormatIsUngrouped(t *testing.T) {
	tests := []struct {
		name string
		c    Currency
		in   int64
		want string
	}{
		{name: "zero", c: usd, in: 0, want: "0.00"},
		{name: "a cent", c: usd, in: 5, want: "0.05"},
		{name: "dollars and cents", c: usd, in: 1250, want: "12.50"},
		{name: "ungrouped", c: usd, in: 123456789, want: "1234567.89"},
		{name: "negative", c: usd, in: -5, want: "-0.05"},
		{name: "whole", c: jpy, in: 1250, want: "1250"},
		{name: "whole zero", c: jpy, in: 0, want: "0"},
		{name: "three decimals", c: kwd, in: 1250, want: "1.250"},
		{name: "a fils", c: kwd, in: 5, want: "0.005"},
		{name: "the smallest int64", c: usd, in: -9223372036854775808, want: "-92233720368547758.08"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.Format(tt.in); got != tt.want {
				t.Errorf("%s.Format(%d) = %q, want %q", tt.c.Code, tt.in, got, tt.want)
			}
		})
	}
}

func TestDisplayGroupsTheWholePart(t *testing.T) {
	tests := []struct {
		name string
		c    Currency
		in   int64
		want string
	}{
		{name: "zero", c: usd, in: 0, want: "0.00"},
		{name: "below a thousand", c: usd, in: 99999, want: "999.99"},
		{name: "a thousand", c: usd, in: 100000, want: "1,000.00"},
		{name: "millions", c: usd, in: 123456789, want: "1,234,567.89"},
		{name: "negative", c: usd, in: -123456789, want: "-1,234,567.89"},
		{name: "whole below a thousand", c: jpy, in: 999, want: "999"},
		{name: "whole thousand", c: jpy, in: 1000, want: "1,000"},
		{name: "whole hundred thousand", c: jpy, in: 100000, want: "100,000"},
		{name: "three decimals", c: kwd, in: 1234567, want: "1,234.567"},
		{name: "the largest price", c: usd, in: MaxPrice, want: "10,000,000,000,000.00"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.Display(tt.in); got != tt.want {
				t.Errorf("%s.Display(%d) = %q, want %q", tt.c.Code, tt.in, got, tt.want)
			}
		})
	}
}

func TestRoundTrip(t *testing.T) {
	for _, c := range []Currency{usd, jpy, kwd} {
		for _, n := range []int64{0, 1, 5, 99, 100, 1250, 999999, MaxPrice - 1, MaxPrice} {
			if got, err := c.Parse(c.Format(n)); err != nil || got != n {
				t.Errorf("%s: Parse(Format(%d)) = %d, %v", c.Code, n, got, err)
			}
		}
	}
}

func FuzzRoundTrip(f *testing.F) {
	for _, n := range []int64{0, 1, 5, 1250, 123456789, MaxPrice} {
		for _, exp := range []uint8{0, 2, 3} {
			f.Add(n, exp)
		}
	}
	f.Fuzz(func(t *testing.T, n int64, exp uint8) {
		if n < 0 || n > MaxPrice {
			t.Skip()
		}
		c := Currency{Code: "TST", Exponent: int(exp % 4)}
		if got, err := c.Parse(c.Format(n)); err != nil || got != n {
			t.Errorf("exponent %d: Parse(Format(%d)) = %d, %v", c.Exponent, n, got, err)
		}
	})
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"12.50", "0", "007", "12.", ".5", "", "-1", "1e3", "1,000", "９", strings.Repeat("9", 30)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n, err := usd.Parse(s)
		if err != nil {
			if !errors.Is(err, ErrInvalidPrice) {
				t.Errorf("Parse(%q) error %v is not ErrInvalidPrice", s, err)
			}
			return
		}
		if n < 0 || n > MaxPrice {
			t.Errorf("Parse(%q) = %d, out of range", s, n)
		}
		if again, err := usd.Parse(usd.Format(n)); err != nil || again != n {
			t.Errorf("Parse(Format(%d)) = %d, %v", n, again, err)
		}
	})
}
