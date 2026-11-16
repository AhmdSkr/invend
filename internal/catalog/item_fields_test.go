package catalog

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/currency"
)

func TestTextFieldsAreCheckedAndTrimmed(t *testing.T) {
	tests := []struct {
		name  string
		check func(string) (string, error)
		in    string
		want  string
		ok    bool
	}{
		{"sku trimmed", checkSKU, "  KIT-1 ", "KIT-1", true},
		{"sku of 64 code points", checkSKU, strings.Repeat("é", 64), strings.Repeat("é", 64), true},
		{"sku of 65 code points", checkSKU, strings.Repeat("a", 65), "", false},
		{"sku empty", checkSKU, "", "", false},
		{"sku only spaces", checkSKU, "   ", "", false},
		{"sku with a control character", checkSKU, "KIT\x01", "", false},
		{"sku with a tab inside", checkSKU, "KIT\t1", "", false},
		{"sku not utf-8", checkSKU, "KIT\xff", "", false},
		{"name of 200 code points", checkName, strings.Repeat("ل", 200), strings.Repeat("ل", 200), true},
		{"name of 201 code points", checkName, strings.Repeat("a", 201), "", false},
		{"name empty", checkName, " ", "", false},
		{"name with a line break", checkName, "Kit\nBox", "", false},
		{"name with a c1 control inside", checkName, "K\u0085it", "", false},
		{"description empty", checkDescription, "  ", "", true},
		{"description trimmed", checkDescription, " \n Kit \n", "Kit", true},
		{"description keeps line breaks and tabs", checkDescription, "a\n\tb", "a\n\tb", true},
		{"description crlf becomes lf", checkDescription, "a\r\nb", "a\nb", true},
		{"description lone cr becomes lf", checkDescription, "a\rb", "a\nb", true},
		{"description of 2000 code points", checkDescription, strings.Repeat("é", 2000), strings.Repeat("é", 2000), true},
		{"description of 2000 after crlf", checkDescription, strings.Repeat("a\r\n", 999) + "ab", strings.Repeat("a\n", 999) + "ab", true},
		{"description of 2001 code points", checkDescription, strings.Repeat("a", 2001), "", false},
		{"description with a bell", checkDescription, "a\ab", "", false},
		{"description not utf-8", checkDescription, "\xc3", "", false},
		{"unit empty", checkUnit, "", "", true},
		{"unit trimmed", checkUnit, " box ", "box", true},
		{"unit of 50", checkUnit, strings.Repeat("a", 50), strings.Repeat("a", 50), true},
		{"unit of 51", checkUnit, strings.Repeat("a", 51), "", false},
		{"unit with a delete character", checkUnit, "box\x7f", "", false},
		{"category of 100", checkCategory, strings.Repeat("a", 100), strings.Repeat("a", 100), true},
		{"category of 101", checkCategory, strings.Repeat("a", 101), "", false},
		{"category with a tab", checkCategory, "a\tb", "", false},
		{"category not utf-8", checkCategory, "\xff", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.check(tt.in)
			if !tt.ok {
				if err == nil {
					t.Errorf("check(%q) = %q, want a refusal", tt.in, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("check(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestTagsAreCheckedTrimmedAndSorted(t *testing.T) {
	twenty := make([]string, 20)
	for i := range twenty {
		twenty[i] = "t" + strconv.Itoa(i)
	}
	tests := []struct {
		name string
		in   []string
		want []string
		ok   bool
	}{
		{"none", nil, []string{}, true},
		{"sorted ignoring case", []string{"b", " Apple ", "C"}, []string{"Apple", "b", "C"}, true},
		{"twenty", twenty, slices.Sorted(slices.Values(twenty)), true},
		{"fifty code points", []string{strings.Repeat("é", 50)}, []string{strings.Repeat("é", 50)}, true},
		{"twenty one", append(slices.Clone(twenty), "x"), nil, false},
		{"empty tag", []string{"a", "  "}, nil, false},
		{"fifty one code points", []string{strings.Repeat("a", 51)}, nil, false},
		{"a comma", []string{"red,blue"}, nil, false},
		{"a control character", []string{"red\tblue"}, nil, false},
		{"not utf-8", []string{"\xff"}, nil, false},
		{"the same ignoring case", []string{"Red", "blue", "red"}, nil, false},
		{"the same after trimming", []string{"red", " red"}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checkTags(tt.in)
			if !tt.ok {
				if err == nil {
					t.Errorf("checkTags(%q) = %q, want a refusal", tt.in, got)
				}
				return
			}
			if err != nil || got == nil || !slices.Equal(got, tt.want) {
				t.Errorf("checkTags(%q) = %#v, %v; want %#v", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestPricesAreReadInTheStoredCurrency(t *testing.T) {
	usd := currency.Currency{Code: "USD", Exponent: 2}
	tests := []struct {
		name        string
		in          string
		cur         currency.Currency
		hasCurrency bool
		want        int64
		wantErr     error
	}{
		{"usd cents", "12.50", usd, true, 1250, nil},
		{"zero", "0", usd, true, 0, nil},
		{"a trailing point", "12.", usd, true, 0, currency.ErrInvalidPrice},
		{"too many decimals", "1.234", usd, true, 0, currency.ErrInvalidPrice},
		{"empty", "", usd, true, 0, currency.ErrInvalidPrice},
		{"no currency set", "12", currency.Currency{}, false, 0, errPriceNeedsCurrency},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := checkPrice(tt.in, tt.cur, tt.hasCurrency)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Errorf("checkPrice(%q) = %d, %v; want %d, %v", tt.in, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestValidationErrorNamesEachField(t *testing.T) {
	var fe fieldErrors
	fe.add(FieldSKU, errors.New("a SKU is required"))
	fe.add(FieldName, nil)
	fe.add(FieldTags, errors.New("a tag is 1 to 50 characters"))
	err := error(fe.err())

	ve, ok := errors.AsType[*ValidationError](err)
	if !ok {
		t.Fatalf("errors.AsType(%v) found no *ValidationError", err)
	}
	want := []FieldError{
		{Field: FieldSKU, Reason: "a SKU is required"},
		{Field: FieldTags, Reason: "a tag is 1 to 50 characters"},
	}
	if !slices.Equal(ve.Fields, want) {
		t.Errorf("Fields = %+v, want %+v", ve.Fields, want)
	}
	if got := err.Error(); got != "invalid item: sku: a SKU is required; tags: a tag is 1 to 50 characters" {
		t.Errorf("Error() = %q", got)
	}
	if err := (fieldErrors{}).err(); err != nil {
		t.Errorf("no refusals gave %v, want nil", err)
	}
}
