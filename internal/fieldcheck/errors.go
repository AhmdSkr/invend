package fieldcheck

import (
	"slices"
	"strings"
)

// FieldError is one refused field: its API name and why, in a sentence fit
// to show the user.
type FieldError struct {
	Field  string
	Reason string
}

// Error lists every refused field of a create or a patch, in the order the
// fields are declared on the record. Subject names the record in the
// message, as "item" does in "invalid item: ...".
type Error struct {
	Subject string
	Fields  []FieldError
}

func (e *Error) Error() string {
	parts := make([]string, 0, len(e.Fields))
	for _, f := range e.Fields {
		parts = append(parts, f.Field+": "+f.Reason)
	}
	return "invalid " + e.Subject + ": " + strings.Join(parts, "; ")
}

// Collector gathers refused fields. Subject is passed on to the *Error it
// returns.
type Collector struct {
	Subject string
	fields  []FieldError
}

// Add records err under field; a nil err records nothing.
func (c *Collector) Add(field string, err error) {
	if err != nil {
		c.fields = append(c.fields, FieldError{Field: field, Reason: err.Error()})
	}
}

// Check runs f on s, records its refusal under field, and returns what f
// returned.
func (c *Collector) Check(field, s string, f func(string) (string, error)) string {
	v, err := f(s)
	c.Add(field, err)
	return v
}

// Err returns an *Error, or nil if nothing was refused.
func (c *Collector) Err() error {
	if len(c.fields) == 0 {
		return nil
	}
	return &Error{Subject: c.Subject, Fields: slices.Clone(c.fields)}
}
