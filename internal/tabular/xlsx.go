package tabular

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// WriteXLSX writes the document as a one-sheet Excel workbook with the same
// layout as the CSV: settings, totals, a blank row, a bold header, the rows.
// Numbers are numeric cells, but one a spreadsheet would round (a whole number
// past 2^53, a decimal of over 15 digits) is text, so none of its digits is lost;
// text is inline strings, absent values are blank
// cells. The bytes depend only on the document.
func WriteXLSX(w io.Writer, d Document) error {
	if err := check(d); err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	parts := []struct{ name, body string }{
		{"[Content_Types].xml", contentTypes},
		{"_rels/.rels", rootRels},
		{"xl/workbook.xml", workbook(sheetName(d.Sheet.Name))},
		{"xl/_rels/workbook.xml.rels", workbookRels},
		{"xl/styles.xml", stylesXML(numberStyles(d))},
		{"xl/worksheets/sheet1.xml", sheetXML(d)},
	}
	fixed := time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range parts {
		pw, err := zw.CreateHeader(&zip.FileHeader{Name: p.name, Method: zip.Deflate, Modified: fixed})
		if err != nil {
			return err
		}
		if _, err := io.WriteString(pw, p.body); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

const xmlHead = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

const contentTypes = xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
	`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
	`<Default Extension="xml" ContentType="application/xml"/>` +
	`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
	`</Types>`

const rootRels = xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
	`</Relationships>`

const workbookRels = xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
	`</Relationships>`

// Style 0 is plain, style 1 is bold; the styles after them are numbers, one
// per count of decimal places in the document, in ascending order.
func stylesXML(places []int) string {
	var fmts, xfs strings.Builder
	custom := 0
	for _, n := range places {
		id := 1 // "0"
		switch {
		case n == 0:
		case n == 2:
			id = 2 // "0.00"
		default:
			id = 164 + custom
			custom++
			fmts.WriteString(`<numFmt numFmtId="` + strconv.Itoa(id) + `" formatCode="0.` + strings.Repeat("0", n) + `"/>`)
		}
		xfs.WriteString(`<xf numFmtId="` + strconv.Itoa(id) + `" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>`)
	}
	out := xmlHead + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`
	if custom > 0 {
		out += `<numFmts count="` + strconv.Itoa(custom) + `">` + fmts.String() + `</numFmts>`
	}
	return out +
		`<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
		`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
		`<cellXfs count="` + strconv.Itoa(2+len(places)) + `"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
		`<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>` + xfs.String() + `</cellXfs>` +
		`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
		`</styleSheet>`
}

// maxExactInt is the largest whole number a spreadsheet keeps exactly.
const maxExactInt = 1 << 53

// maxSignificantDigits is how many digits of a number a spreadsheet keeps.
const maxSignificantDigits = 15

// keepsExactly says a spreadsheet would hold the number cell v
// without rounding it. A number it would round is written as text instead, so
// every digit survives.
func keepsExactly(v any) bool {
	switch v := v.(type) {
	case int:
		return int64(v) >= -maxExactInt && int64(v) <= maxExactInt
	case int64:
		return v >= -maxExactInt && v <= maxExactInt
	case Decimal:
		return significantDigits(string(v)) <= maxSignificantDigits
	}
	return true
}

// significantDigits counts the digits of a plain decimal from its first one
// that is not 0, those after the point included.
func significantDigits(s string) int {
	s = strings.TrimPrefix(s, "-")
	whole, frac, _ := strings.Cut(s, ".")
	all := strings.TrimLeft(whole+frac, "0")
	return len(all)
}

// decimalPlaces is the count of digits after the point of a plain decimal.
func decimalPlaces(s string) int {
	if _, frac, ok := strings.Cut(s, "."); ok {
		return len(frac)
	}
	return 0
}

// plainNumber says text is a decimal a spreadsheet would show unchanged: no
// leading zeros, no "-0", so an identifier such as 007 stays text.
func plainNumber(s string) bool {
	if !validDecimal(s) {
		return false
	}
	whole, _, _ := strings.Cut(strings.TrimPrefix(s, "-"), ".")
	if len(whole) > 1 && whole[0] == '0' {
		return false
	}
	return len(s) <= 15
}

// numberStyles lists, ascending, the decimal places of every Decimal cell and
// of every settings or totals value that is written as a number with a
// fraction.
func numberStyles(d Document) []int {
	seen := map[int]bool{}
	for _, ps := range [][][2]string{d.Settings, d.Totals} {
		for _, p := range ps {
			if plainNumber(p[1]) && decimalPlaces(p[1]) > 0 {
				seen[decimalPlaces(p[1])] = true
			}
		}
	}
	for _, row := range d.Sheet.Rows {
		for _, v := range row {
			if dec, ok := v.(Decimal); ok && keepsExactly(dec) {
				seen[decimalPlaces(string(dec))] = true
			}
		}
	}
	places := make([]int, 0, len(seen))
	for n := range seen {
		places = append(places, n)
	}
	sort.Ints(places)
	return places
}

// columnWidths are the widths in characters, by the longest text of each
// column, kept between 10 and 50.
func columnWidths(d Document) []int {
	w := make([]int, len(d.Sheet.Columns))
	for i, c := range d.Sheet.Columns {
		w[i] = utf8.RuneCountInString(c.Label)
	}
	for _, row := range d.Sheet.Rows {
		for i, v := range row {
			s, _, _ := cell(v)
			w[i] = max(w[i], utf8.RuneCountInString(s))
		}
	}
	for i := range w {
		w[i] = min(max(w[i]+2, 10), 50)
	}
	return w
}

func workbook(name string) string {
	return xmlHead + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
		`<sheets><sheet name="` + escape(name) + `" sheetId="1" r:id="rId1"/></sheets></workbook>`
}

// sheetName makes a name Excel accepts: none of : \ / ? * [ ], no apostrophe at
// either end, 31 characters at most, never empty.
func sheetName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`:\/?*[]`, r) {
			return ' '
		}
		return clean(r)
	}, s)
	s = strings.Trim(s, " '")
	if utf8.RuneCountInString(s) > 31 {
		s = strings.Trim(string([]rune(s)[:31]), " '")
	}
	if s == "" {
		return "Sheet1"
	}
	return s
}

// clean drops the characters XML 1.0 cannot hold.
func clean(r rune) rune {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return r
	case r < 0x20, r == 0xFFFE, r == 0xFFFF, r == utf8.RuneError:
		return -1
	}
	return r
}

func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(strings.Map(clean, s)))
	return b.String()
}

func colName(i int) string {
	var out []byte
	for i++; i > 0; i = (i - 1) / 26 {
		out = append([]byte{byte('A' + (i-1)%26)}, out...)
	}
	return string(out)
}

func sheetXML(d Document) string {
	var b strings.Builder
	b.WriteString(xmlHead)
	b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	if widths := columnWidths(d); len(widths) > 0 {
		b.WriteString(`<cols>`)
		for i, w := range widths {
			n := strconv.Itoa(i + 1)
			b.WriteString(`<col min="` + n + `" max="` + n + `" width="` + strconv.Itoa(w) + `" customWidth="1"/>`)
		}
		b.WriteString(`</cols>`)
	}
	b.WriteString(`<sheetData>`)
	styleOf := map[int]int{}
	for i, n := range numberStyles(d) {
		styleOf[n] = 2 + i
	}
	row := 0
	text := func(ref, s string, style int) {
		b.WriteString(`<c r="` + ref + `" t="inlineStr"`)
		if style != 0 {
			b.WriteString(` s="` + strconv.Itoa(style) + `"`)
		}
		b.WriteString(`><is><t xml:space="preserve">` + escape(protect(strings.Map(clean, s))) + `</t></is></c>`)
	}
	value := func(ref, s string) {
		if plainNumber(s) {
			style := ""
			if n := decimalPlaces(s); n > 0 {
				style = ` s="` + strconv.Itoa(styleOf[n]) + `"`
			}
			b.WriteString(`<c r="` + ref + `"` + style + `><v>` + s + `</v></c>`)
			return
		}
		text(ref, s, 0)
	}
	open := func() { row++; b.WriteString(`<row r="` + strconv.Itoa(row) + `">`) }
	pairs := func(ps [][2]string) {
		for _, p := range ps {
			open()
			text("A"+strconv.Itoa(row), p[0], 0)
			value("B"+strconv.Itoa(row), p[1])
			b.WriteString(`</row>`)
		}
	}
	pairs(d.Settings)
	pairs(d.Totals)
	if row > 0 {
		row++ // the blank row
	}
	open()
	for i, c := range d.Sheet.Columns {
		text(colName(i)+strconv.Itoa(row), c.Label, 1)
	}
	b.WriteString(`</row>`)
	for _, r := range d.Sheet.Rows {
		open()
		for i, v := range r {
			ref := colName(i) + strconv.Itoa(row)
			if str, ok := v.(string); ok {
				text(ref, str, 0)
				continue
			}
			s, kind, _ := cell(v)
			switch kind {
			case kindNumber:
				if !keepsExactly(v) {
					// A number is not protected against reading as a formula,
					// a negative one included.
					b.WriteString(`<c r="` + ref + `" t="inlineStr"><is><t xml:space="preserve">` + escape(s) + `</t></is></c>`)
					break
				}
				style := ""
				if _, ok := v.(Decimal); ok {
					style = ` s="` + strconv.Itoa(styleOf[decimalPlaces(s)]) + `"`
				}
				b.WriteString(`<c r="` + ref + `"` + style + `><v>` + s + `</v></c>`)
			case kindText: // a time or a day
				b.WriteString(`<c r="` + ref + `" t="inlineStr"><is><t xml:space="preserve">` + escape(s) + `</t></is></c>`)
			}
		}
		b.WriteString(`</row>`)
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}
