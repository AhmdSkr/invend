// Package currency knows the ISO 4217 currencies a deployment can price in,
// and reads and writes prices as integer counts of the currency's minor unit.
package currency

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// MaxPrice is the largest price, in minor units.
const MaxPrice int64 = 1_000_000_000_000_000

var (
	ErrUnknownCode = errors.New("that is not a currency code in circulation")
	// ErrInvalidPrice covers every refused price; the error returned by Parse
	// says why in a sentence fit to show the user.
	ErrInvalidPrice = errors.New("that is not a valid price")
)

// Currency is an ISO 4217 code and its exponent: how many decimal places the
// minor unit sits behind the major unit (2 for USD cents, 0 for JPY, 3 for
// KWD fils). The exponent is stored beside the code, so build a Currency from
// stored values rather than looking it up again; a negative exponent is read
// as 0.
type Currency struct {
	Code     string
	Exponent int
}

// exponents lists the ISO 4217 currencies in circulation with their exponent.
// Funds, precious metals, units of account and test codes are left out: no
// shop prices stock in them. LBP, IRR and SYP depart from ISO 4217, which
// gives them 2: their subunits are unused, so two decimals would only make
// every price carry two spurious zeros.
var exponents = map[string]int{
	"AED": 2, "AFN": 2, "ALL": 2, "AMD": 2, "AOA": 2, "ARS": 2, "AUD": 2, "AWG": 2,
	"AZN": 2, "BAM": 2, "BBD": 2, "BDT": 2, "BMD": 2, "BND": 2, "BOB": 2, "BRL": 2,
	"BSD": 2, "BTN": 2, "BWP": 2, "BYN": 2, "BZD": 2, "CAD": 2, "CDF": 2, "CHF": 2,
	"CNY": 2, "COP": 2, "CRC": 2, "CUP": 2, "CVE": 2, "CZK": 2, "DKK": 2, "DOP": 2,
	"DZD": 2, "EGP": 2, "ERN": 2, "ETB": 2, "EUR": 2, "FJD": 2, "FKP": 2, "GBP": 2,
	"GEL": 2, "GHS": 2, "GIP": 2, "GMD": 2, "GTQ": 2, "GYD": 2, "HKD": 2, "HNL": 2,
	"HTG": 2, "HUF": 2, "IDR": 2, "ILS": 2, "INR": 2, "JMD": 2, "KES": 2, "KGS": 2,
	"KHR": 2, "KPW": 2, "KYD": 2, "KZT": 2, "LAK": 2, "LKR": 2, "LRD": 2, "LSL": 2,
	"MAD": 2, "MDL": 2, "MGA": 2, "MKD": 2, "MMK": 2, "MNT": 2, "MOP": 2, "MRU": 2,
	"MUR": 2, "MVR": 2, "MWK": 2, "MXN": 2, "MYR": 2, "MZN": 2, "NAD": 2, "NGN": 2,
	"NIO": 2, "NOK": 2, "NPR": 2, "NZD": 2, "PAB": 2, "PEN": 2, "PGK": 2, "PHP": 2,
	"PKR": 2, "PLN": 2, "QAR": 2, "RON": 2, "RSD": 2, "RUB": 2, "SAR": 2, "SBD": 2,
	"SCR": 2, "SDG": 2, "SEK": 2, "SGD": 2, "SHP": 2, "SLE": 2, "SOS": 2, "SRD": 2,
	"SSP": 2, "STN": 2, "SVC": 2, "SZL": 2, "THB": 2, "TJS": 2, "TMT": 2, "TOP": 2,
	"TRY": 2, "TTD": 2, "TWD": 2, "TZS": 2, "UAH": 2, "USD": 2, "UYU": 2, "UZS": 2,
	"VED": 2, "VES": 2, "WST": 2, "XCD": 2, "XCG": 2, "YER": 2, "ZAR": 2, "ZMW": 2,
	"ZWG": 2,

	"BIF": 0, "CLP": 0, "DJF": 0, "GNF": 0, "ISK": 0, "JPY": 0, "KMF": 0, "KRW": 0,
	"PYG": 0, "RWF": 0, "UGX": 0, "VND": 0, "VUV": 0, "XAF": 0, "XOF": 0, "XPF": 0,

	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,

	"LBP": 0, "IRR": 0, "SYP": 0,
}

// symbols holds CLDR narrow symbols, only where they are well established,
// except LBP, which takes the Arabic-locale ل.ل. that Lebanese shops use.
var symbols = map[string]string{
	"USD": "$", "AUD": "$", "BBD": "$", "BMD": "$", "BND": "$", "BSD": "$", "BZD": "$",
	"CAD": "$", "FJD": "$", "GYD": "$", "HKD": "$", "JMD": "$", "KYD": "$", "LRD": "$",
	"NAD": "$", "NZD": "$", "SBD": "$", "SGD": "$", "SRD": "$", "TTD": "$", "TWD": "$",
	"XCD": "$", "ARS": "$", "CLP": "$", "COP": "$", "CUP": "$", "DOP": "$", "MXN": "$",
	"UYU": "$",
	"EUR": "€",
	"GBP": "£", "FKP": "£", "GIP": "£", "SHP": "£", "SSP": "£", "SYP": "£",
	"EGP": "E£",
	"JPY": "¥", "CNY": "¥",
	"KRW": "₩", "KPW": "₩",
	"INR": "₹", "ILS": "₪", "NGN": "₦", "PHP": "₱", "RUB": "₽", "THB": "฿", "TRY": "₺",
	"UAH": "₴", "VND": "₫", "KZT": "₸", "MNT": "₮", "PYG": "₲", "LAK": "₭", "KHR": "៛",
	"GEL": "₾", "AZN": "₼", "CRC": "₡", "AMD": "֏", "BDT": "৳",
	"BRL": "R$", "ZAR": "R", "NIO": "C$",
	"PLN": "zł", "CZK": "Kč", "HUF": "Ft", "RON": "lei",
	"SEK": "kr", "NOK": "kr", "DKK": "kr", "ISK": "kr",
	"MYR": "RM", "IDR": "Rp",
	"PKR": "Rs", "LKR": "Rs", "NPR": "Rs", "MUR": "Rs",
	"BOB": "Bs", "GTQ": "Q", "HNL": "L", "BWP": "P",
	"LBP": "ل.ل.",
}

// Lookup returns the currency for an ISO 4217 code, ignoring case and
// surrounding space.
func Lookup(code string) (Currency, error) {
	code = normalize(code)
	exp, ok := exponents[code]
	if !ok {
		return Currency{}, ErrUnknownCode
	}
	return Currency{Code: code, Exponent: exp}, nil
}

// Codes returns every known code in order, for a picker.
func Codes() []string {
	return slices.Sorted(maps.Keys(exponents))
}

// DefaultSymbol returns the narrow symbol for a code, or the code itself,
// upper-cased, where there is none.
func DefaultSymbol(code string) string {
	code = normalize(code)
	if s, ok := symbols[code]; ok {
		return s
	}
	return code
}

// Parse reads a price, as a form or the API sends it, into minor units. It
// takes one or more ASCII digits, optionally a point and 1 to Exponent more;
// a currency with no decimals takes no point. It never rounds, and refuses a
// sign, space, exponent, separator or a price above MaxPrice. Leading zeros
// are accepted. A refusal is ErrInvalidPrice, worded for the user.
func (c Currency) Parse(s string) (int64, error) {
	exp := c.exponent()
	whole, frac, hasPoint := strings.Cut(s, ".")
	switch {
	case !isDigits(whole) || (hasPoint && !isDigits(frac)):
		return 0, refuse(c.shape())
	case hasPoint && exp == 0:
		return 0, refuse("a price in " + c.name() + " takes no decimal point")
	case len(frac) > exp:
		return 0, refuse("a price in " + c.name() + " has at most " + strconv.Itoa(exp) + " decimals")
	}

	digits := strings.TrimLeft(whole+frac+strings.Repeat("0", exp-len(frac)), "0")
	// More digits than MaxPrice has can't fit, and could overflow int64.
	if len(digits) > len(strconv.FormatInt(MaxPrice, 10)) {
		return 0, c.tooLarge()
	}
	if digits == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n > MaxPrice {
		return 0, c.tooLarge()
	}
	return n, nil
}

// Format writes minor units ungrouped, as Parse reads them back: 1250 is
// "12.50" in USD, "1250" in JPY and "1.250" in KWD.
func (c Currency) Format(minorUnits int64) string {
	return c.format(minorUnits, false)
}

// Display writes minor units for reading, the whole part grouped in threes by
// commas: 123456789 is "1,234,567.89" in USD. It adds no symbol.
func (c Currency) Display(minorUnits int64) string {
	return c.format(minorUnits, true)
}

func (c Currency) format(minorUnits int64, isGrouped bool) string {
	exp := c.exponent()
	digits, isNegative := strings.CutPrefix(strconv.FormatInt(minorUnits, 10), "-")
	if len(digits) <= exp {
		digits = strings.Repeat("0", exp-len(digits)+1) + digits
	}
	whole, frac := digits[:len(digits)-exp], digits[len(digits)-exp:]
	if isGrouped {
		whole = group(whole)
	}

	var b strings.Builder
	if isNegative {
		b.WriteByte('-')
	}
	b.WriteString(whole)
	if exp > 0 {
		b.WriteByte('.')
		b.WriteString(frac)
	}
	return b.String()
}

func (c Currency) exponent() int {
	return max(c.Exponent, 0)
}

// name is the code for error text, or a generic word for the zero Currency.
func (c Currency) name() string {
	return cmp.Or(c.Code, "this currency")
}

// shape describes the accepted grammar with an example.
func (c Currency) shape() string {
	exp := c.exponent()
	if exp == 0 {
		return "a price is whole digits, like 1250"
	}
	return "a price is digits with up to " + strconv.Itoa(exp) + " decimals after a point, like " + c.Format(1250)
}

func (c Currency) tooLarge() error {
	return refuse("a price is at most " + c.Display(MaxPrice))
}

func refuse(msg string) error {
	return &priceError{msg: msg}
}

// priceError is a refused price: its text is for the user, and it is
// ErrInvalidPrice to errors.Is.
type priceError struct {
	msg string
}

func (e *priceError) Error() string { return e.msg }

func (e *priceError) Unwrap() error { return ErrInvalidPrice }

func normalize(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// isDigits reports whether s is one or more ASCII digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// group puts a comma between every three digits, from the right.
func group(digits string) string {
	var b strings.Builder
	for i := range len(digits) {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteByte(digits[i])
	}
	return b.String()
}
