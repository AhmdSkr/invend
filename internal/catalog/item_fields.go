package catalog

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
)

// The field names a ValidationError reports, as the API spells them.
const (
	FieldSKU               = "sku"
	FieldName              = "name"
	FieldDescription       = "description"
	FieldUnit              = "unit"
	FieldCategory          = "category"
	FieldTags              = "tags"
	FieldSellingPrice      = "selling_price"
	FieldLowStockThreshold = "low_stock_threshold"
)

const (
	maxTags              = 20
	maxTagLen            = 50
	maxLowStockThreshold = 1_000_000_000
)

// errPriceNeedsCurrency refuses a price while no currency is set.
var errPriceNeedsCurrency = errors.New("no price can be entered until root sets the currency")

// FieldError is one refused field: its API name and why.
type FieldError = fieldcheck.FieldError

// ValidationError lists every refused field of a create or a patch, in the
// order the fields are declared on Item.
type ValidationError = fieldcheck.Error

// validationSubject names an item in a ValidationError's message.
const validationSubject = "item"

// NewItem is what creating an item takes. Text is checked and trimmed as
// Create describes; optional text left empty is stored as absent.
type NewItem struct {
	SKU         string
	Name        string
	Description string
	Unit        string
	Category    string
	Tags        []string
	// SellingPrice is the price as typed, read in the stored currency; nil
	// is no price. An empty string is not a price and is refused.
	SellingPrice *string
	// LowStockThreshold is the stock on hand at or below which the item is
	// low; nil is no threshold.
	LowStockThreshold *int64
	// Image is the item's image, stored with it; nil is none.
	Image []byte
}

// Change is one field of a Patch. Its zero value keeps what is stored; Set
// and Clear make the other two.
type Change[T any] struct {
	// IsPresent means the field changes: to Value, or to nothing if IsNull.
	IsPresent bool
	IsNull    bool
	Value     T
}

// Set returns a Change to v.
func Set[T any](v T) Change[T] {
	return Change[T]{IsPresent: true, Value: v}
}

// Clear returns a Change that clears the field.
func Clear[T any]() Change[T] {
	return Change[T]{IsPresent: true, IsNull: true}
}

// Patch is a change to some fields of an item. Clearing SKU, Name or Unit
// is refused; a present Tags replaces every tag, and clearing it or setting it
// empty removes them. SellingPrice is the price as typed, as on NewItem.
type Patch struct {
	SKU               Change[string]
	Name              Change[string]
	Description       Change[string]
	Unit              Change[string]
	Category          Change[string]
	Tags              Change[[]string]
	SellingPrice      Change[string]
	LowStockThreshold Change[int64]
}

var (
	skuRule         = fieldcheck.Rule{Label: "a SKU", MaxLen: 64, Required: true}
	nameRule        = fieldcheck.Rule{Label: "a name", MaxLen: 200, Required: true}
	descriptionRule = fieldcheck.Rule{Label: "a description", MaxLen: 2000, AllowsLines: true}
	unitRule        = fieldcheck.Rule{Label: "a unit", MaxLen: 50, Required: true}
	categoryRule    = fieldcheck.Rule{Label: "a category", MaxLen: 100}
)

func checkSKU(s string) (string, error)         { return fieldcheck.Text(s, skuRule) }
func checkName(s string) (string, error)        { return fieldcheck.Text(s, nameRule) }
func checkDescription(s string) (string, error) { return fieldcheck.Text(s, descriptionRule) }
func checkUnit(s string) (string, error)        { return fieldcheck.Text(s, unitRule) }
func checkCategory(s string) (string, error)    { return fieldcheck.Text(s, categoryRule) }

// checkTags returns tags trimmed and sorted ignoring ASCII case, never nil,
// or why they are refused. Tags that differ only in case are refused.
func checkTags(tags []string) ([]string, error) {
	if len(tags) > maxTags {
		return nil, errors.New("an item has at most " + strconv.Itoa(maxTags) + " tags")
	}
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag, err := checkTag(tag)
		if err != nil {
			return nil, err
		}
		out = append(out, tag)
	}
	slices.SortFunc(out, compareFold)
	for i := 1; i < len(out); i++ {
		if compareFold(out[i-1], out[i]) == 0 {
			return nil, errors.New("the tags " + strconv.Quote(out[i-1]) + " and " + strconv.Quote(out[i]) +
				" are the same ignoring case; keep one")
		}
	}
	return out, nil
}

func checkTag(tag string) (string, error) {
	if !utf8.ValidString(tag) {
		return "", errors.New("a tag must be valid UTF-8 text")
	}
	tag = strings.TrimSpace(tag)
	if n := utf8.RuneCountInString(tag); n < 1 || n > maxTagLen {
		return "", errors.New("a tag is 1 to " + strconv.Itoa(maxTagLen) + " characters")
	}
	if strings.ContainsRune(tag, ',') || strings.ContainsFunc(tag, unicode.IsControl) {
		return "", errors.New("a tag can't hold a comma or control characters")
	}
	return tag, nil
}

// checkPrice reads s in cur into minor units. hasCurrency is false while no
// currency is set, when no price can be entered.
func checkPrice(s string, cur currency.Currency, hasCurrency bool) (int64, error) {
	if !hasCurrency {
		return 0, errPriceNeedsCurrency
	}
	return cur.Parse(s)
}

// checkLowStockThreshold refuses a threshold outside 0 to
// maxLowStockThreshold.
func checkLowStockThreshold(n int64) error {
	if n < 0 || n > maxLowStockThreshold {
		return errors.New("a low-stock threshold is a whole number from 0 to 1000000000")
	}
	return nil
}

// compareFold orders strings ignoring ASCII case only, as SQLite's NOCASE
// does.
func compareFold(a, b string) int {
	return cmp.Compare(lowerASCII(a), lowerASCII(b))
}

func lowerASCII(s string) string {
	return strings.Map(func(c rune) rune {
		if 'A' <= c && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}, s)
}
