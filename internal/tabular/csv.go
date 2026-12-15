package tabular

import (
	"bytes"
	"encoding/csv"
	"io"
)

// WriteCSV writes the document as UTF-8 CSV with a byte order mark and CRLF
// line ends: the settings, the totals, one blank row, the header, the rows.
func WriteCSV(w io.Writer, d Document) error {
	if err := check(d); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("\ufeff")
	cw := csv.NewWriter(&buf)
	cw.UseCRLF = true

	pairs := func(ps [][2]string) error {
		for _, p := range ps {
			if err := cw.Write([]string{protect(p[0]), protectValue(p[1])}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := pairs(d.Settings); err != nil {
		return err
	}
	if err := pairs(d.Totals); err != nil {
		return err
	}
	cw.Flush()
	if len(d.Settings)+len(d.Totals) > 0 {
		buf.WriteString("\r\n")
	}

	head := make([]string, len(d.Sheet.Columns))
	for i, c := range d.Sheet.Columns {
		head[i] = protect(c.Label)
	}
	if err := cw.Write(head); err != nil {
		return err
	}
	for _, row := range d.Sheet.Rows {
		rec := make([]string, len(row))
		for i, v := range row {
			rec[i], _, _ = cell(v)
		}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// protectValue is protect for a value that may be a plain number, which is
// never changed.
func protectValue(s string) string {
	if plainNumber(s) {
		return s
	}
	return protect(s)
}
