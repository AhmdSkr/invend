// Package tabular writes a titled document holding one table as CSV or as an
// Excel (.xlsx) file. It knows nothing about where the rows come from.
package tabular

import (
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxRows is the most data rows one sheet may hold.
const MaxRows = 100000

// ErrTooManyRows is returned, before anything is written, for a sheet with more
// than MaxRows rows.
var ErrTooManyRows = errors.New("tabular: too many rows")

// Column names one column: Key is for callers, Label is what is printed.
type Column struct{ Key, Label string }

// Sheet is one table. Every row must be as wide as Columns.
type Sheet struct {
	Name    string
	Columns []Column
	Rows    [][]any
}

// Document is a table with the settings and totals printed before it.
type Document struct {
	Title     string
	Generated time.Time
	Settings  [][2]string
	Totals    [][2]string
	Sheet     Sheet
}

// Decimal is a plain decimal number such as "12.50" or "-3". It is written as a
// number, never as text.
type Decimal string

// Day is a calendar day, written as YYYY-MM-DD.
type Day time.Time

// Format describes one output format.
type Format struct{ Ext, ContentType, Label string }

var (
	// CSV is comma-separated text.
	CSV = Format{Ext: "csv", ContentType: "text/csv; charset=utf-8", Label: "CSV"}
	// XLSX is an Excel workbook.
	XLSX = Format{Ext: "xlsx", ContentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Label: "Excel"}
	// Formats lists every format, in the order to offer them.
	Formats = []Format{CSV, XLSX}
)

// Lookup finds a format by extension, ignoring case and a leading dot.
func Lookup(ext string) (Format, bool) {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	for _, f := range Formats {
		if f.Ext == ext {
			return f, true
		}
	}
	return Format{}, false
}

// Write writes the document in the given format.
func Write(w io.Writer, f Format, d Document) error {
	switch f.Ext {
	case CSV.Ext:
		return WriteCSV(w, d)
	case XLSX.Ext:
		return WriteXLSX(w, d)
	}
	return fmt.Errorf("tabular: unknown format %q", f.Ext)
}

// FileName builds a download name such as profit-2026-12-01-2026-12-15.csv.
// The base is made a lowercase slug; a zero date is left out, and with both
// zero there are no dates. Dates are formatted as they stand, in their own
// location.
func FileName(base string, from, to time.Time, ext string) string {
	parts := []string{slug(base)}
	if !from.IsZero() {
		parts = append(parts, from.Format("2006-01-02"))
	}
	if !to.IsZero() {
		parts = append(parts, to.Format("2006-01-02"))
	}
	return strings.Join(parts, "-") + "." + strings.ToLower(strings.TrimPrefix(ext, "."))
}

func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.TrimRight(b.String(), "-")
	if out == "" {
		return "export"
	}
	return out
}

// cellKind says how a cell is written.
type cellKind int

const (
	kindBlank cellKind = iota
	kindText
	kindNumber
)

// cell turns a value into its text and kind. Text is protected against being
// read as a formula; numbers, times and days are never changed.
func cell(v any) (string, cellKind, error) {
	switch v := v.(type) {
	case nil:
		return "", kindBlank, nil
	case string:
		return protect(v), kindText, nil
	case int:
		return strconv.Itoa(v), kindNumber, nil
	case int64:
		return strconv.FormatInt(v, 10), kindNumber, nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "", kindBlank, errors.New("tabular: a number is not finite")
		}
		return strconv.FormatFloat(v, 'f', -1, 64), kindNumber, nil
	case Decimal:
		if !validDecimal(string(v)) {
			return "", kindBlank, fmt.Errorf("tabular: %q is not a plain decimal number", string(v))
		}
		return string(v), kindNumber, nil
	case time.Time:
		return v.UTC().Format(time.RFC3339), kindText, nil
	case Day:
		return time.Time(v).Format("2006-01-02"), kindText, nil
	}
	return "", kindBlank, fmt.Errorf("tabular: unsupported cell type %T", v)
}

// protect puts an apostrophe before text a spreadsheet would run as a formula.
func protect(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// validDecimal accepts an optional minus, digits, and optional fraction digits.
func validDecimal(s string) bool {
	s = strings.TrimPrefix(s, "-")
	whole, frac, dot := strings.Cut(s, ".")
	if !digits(whole) || (dot && !digits(frac)) {
		return false
	}
	return true
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// check refuses a document before anything is written: too many rows, a row
// of the wrong width, or a cell of a type that cannot be written.
func check(d Document) error {
	s := d.Sheet
	if len(s.Rows) > MaxRows {
		return ErrTooManyRows
	}
	for i, row := range s.Rows {
		if len(row) != len(s.Columns) {
			return fmt.Errorf("tabular: row %d has %d cells, want %d", i+1, len(row), len(s.Columns))
		}
		for _, v := range row {
			if _, _, err := cell(v); err != nil {
				return fmt.Errorf("tabular: row %d: %w", i+1, err)
			}
		}
	}
	if !utf8.ValidString(d.Title) {
		return errors.New("tabular: title is not valid UTF-8")
	}
	return nil
}
