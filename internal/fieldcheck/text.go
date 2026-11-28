// Package fieldcheck holds the checks shared by every form of record: how a
// text field is trimmed and refused, and how refused fields are reported.
package fieldcheck

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Rule is how one text field is checked.
type Rule struct {
	// Label names the field at the start of a sentence.
	Label       string
	MaxLen      int
	Required    bool
	AllowsLines bool
}

// Text returns s trimmed, or why r refuses it. Lengths count code points.
// Where lines are allowed, a CRLF or lone CR becomes LF and a tab is allowed
// too. Text left empty is not refused unless the rule requires it.
func Text(s string, r Rule) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New(r.Label + " must be valid UTF-8 text")
	}
	if r.AllowsLines {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	s = strings.TrimSpace(s)
	if s == "" && r.Required {
		return "", errors.New(r.Label + " is required")
	}
	if utf8.RuneCountInString(s) > r.MaxLen {
		return "", errors.New(r.Label + " is at most " + strconv.Itoa(r.MaxLen) + " characters")
	}
	isRefused := func(c rune) bool {
		return unicode.IsControl(c) && !(r.AllowsLines && (c == '\n' || c == '\t'))
	}
	if strings.ContainsFunc(s, isRefused) {
		if r.AllowsLines {
			return "", errors.New(r.Label + " can't hold control characters other than line breaks and tabs")
		}
		return "", errors.New(r.Label + " can't hold control characters")
	}
	return s, nil
}
