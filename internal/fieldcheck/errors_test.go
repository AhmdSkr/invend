package fieldcheck

import (
	"errors"
	"slices"
	"testing"
)

func TestErrorNamesEachField(t *testing.T) {
	c := Collector{Subject: "item"}
	c.Add("sku", errors.New("a SKU is required"))
	c.Add("name", nil)
	c.Add("tags", errors.New("a tag is 1 to 50 characters"))
	err := c.Err()

	fe, ok := errors.AsType[*Error](err)
	if !ok {
		t.Fatalf("errors.AsType(%v) found no *Error", err)
	}
	want := []FieldError{
		{Field: "sku", Reason: "a SKU is required"},
		{Field: "tags", Reason: "a tag is 1 to 50 characters"},
	}
	if !slices.Equal(fe.Fields, want) {
		t.Errorf("Fields = %+v, want %+v", fe.Fields, want)
	}
	if got := err.Error(); got != "invalid item: sku: a SKU is required; tags: a tag is 1 to 50 characters" {
		t.Errorf("Error() = %q", got)
	}
}

func TestCollectorWithNoRefusalsGivesNil(t *testing.T) {
	c := Collector{Subject: "item"}
	c.Add("name", nil)
	if err := c.Err(); err != nil {
		t.Errorf("no refusals gave %v, want nil", err)
	}
}

func TestCheckRecordsTheRefusalAndReturnsTheValue(t *testing.T) {
	c := Collector{Subject: "item"}
	got := c.Check("name", " x ", func(s string) (string, error) { return "kept", errors.New("no") })
	if got != "kept" {
		t.Errorf("Check returned %q, want %q", got, "kept")
	}
	fe, ok := errors.AsType[*Error](c.Err())
	if !ok || !slices.Equal(fe.Fields, []FieldError{{Field: "name", Reason: "no"}}) {
		t.Errorf("Err() = %v, want the one refusal of name", c.Err())
	}
}
