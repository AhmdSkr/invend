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
)

// The field names a ValidationError reports, as the API spells them.
const (
	FieldSKU          = "sku"
	FieldName         = "name"
	FieldDescription  = "description"
	FieldUnit         = "unit"
	FieldCategory     = "category"
	FieldTags         = "tags"
	FieldSellingPrice = "selling_price"
)

const (
	maxTags   = 20
	maxTagLen = 50
)

// errPriceNeedsCurrency refuses a price while no currency is set.
var errPriceNeedsCurrency = errors.New("no price can be entered until root sets the currency")

// FieldError is one refused field: its API name and why, in a sentence fit
// to show the user.
type FieldError struct {
	Field  string
	Reason string
}

// ValidationError lists every refused field of a create or a patch, in the
// order the fields are declared on Item.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Field+": "+f.Reason)
	}
	return "invalid item: " + strings.Join(parts, "; ")
}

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

// Patch is a change to some fields of an item. Clearing SKU or Name is
// refused; a present Tags replaces every tag, and clearing it or setting it
// empty removes them. SellingPrice is the price as typed, as on NewItem.
type Patch struct {
	SKU          Change[string]
	Name         Change[string]
	Description  Change[string]
	Unit         Change[string]
	Category     Change[string]
	Tags         Change[[]string]
	SellingPrice Change[string]
}

// textRule is how one text field is checked.
type textRule struct {
	// label names the field at the start of a sentence.
	label       string
	maxLen      int
	isRequired  bool
	allowsLines bool
}

var (
	skuRule         = textRule{label: "a SKU", maxLen: 64, isRequired: true}
	nameRule        = textRule{label: "a name", maxLen: 200, isRequired: true}
	descriptionRule = textRule{label: "a description", maxLen: 2000, allowsLines: true}
	unitRule        = textRule{label: "a unit", maxLen: 50}
	categoryRule    = textRule{label: "a category", maxLen: 100}
)

func checkSKU(s string) (string, error)         { return checkText(s, skuRule) }
func checkName(s string) (string, error)        { return checkText(s, nameRule) }
func checkDescription(s string) (string, error) { return checkText(s, descriptionRule) }
func checkUnit(s string) (string, error)        { return checkText(s, unitRule) }
func checkCategory(s string) (string, error)    { return checkText(s, categoryRule) }

// checkText returns s trimmed, or why r refuses it. Lengths count code
// points. Where lines are allowed, a CRLF or lone CR becomes LF and a tab
// is allowed too.
func checkText(s string, r textRule) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New(r.label + " must be valid UTF-8 text")
	}
	if r.allowsLines {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	s = strings.TrimSpace(s)
	if s == "" && r.isRequired {
		return "", errors.New(r.label + " is required")
	}
	if utf8.RuneCountInString(s) > r.maxLen {
		return "", errors.New(r.label + " is at most " + strconv.Itoa(r.maxLen) + " characters")
	}
	isRefused := func(c rune) bool {
		return unicode.IsControl(c) && !(r.allowsLines && (c == '\n' || c == '\t'))
	}
	if strings.ContainsFunc(s, isRefused) {
		if r.allowsLines {
			return "", errors.New(r.label + " can't hold control characters other than line breaks and tabs")
		}
		return "", errors.New(r.label + " can't hold control characters")
	}
	return s, nil
}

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

// fieldErrors collects refused fields.
type fieldErrors []FieldError

func (fe *fieldErrors) add(field string, err error) {
	if err != nil {
		*fe = append(*fe, FieldError{Field: field, Reason: err.Error()})
	}
}

// check runs f on s and records its refusal under field.
func (fe *fieldErrors) check(field, s string, f func(string) (string, error)) string {
	v, err := f(s)
	fe.add(field, err)
	return v
}

// err returns a *ValidationError, or nil if nothing was refused.
func (fe fieldErrors) err() error {
	if len(fe) == 0 {
		return nil
	}
	return &ValidationError{Fields: slices.Clone(fe)}
}
