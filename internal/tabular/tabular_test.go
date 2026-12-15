package tabular

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func sample() Document {
	return Document{
		Title:     "Profit",
		Generated: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
		Settings:  [][2]string{{"From", "2026-12-01"}, {"Currency", "USD"}},
		Totals:    [][2]string{{"Total", "12.50"}},
		Sheet: Sheet{
			Name:    "Profit",
			Columns: []Column{{"name", "Name"}, {"qty", "Quantity"}, {"amount", "Amount"}, {"note", "Note"}},
			Rows: [][]any{
				{"Widget, large", int64(3), Decimal("12.50"), "say \"hi\""},
				{"line\nbreak", int64(0), Decimal("-3"), nil},
				{"قلم é", nil, Decimal("0"), "ok"},
			},
		},
	}
}

func csvOf(t *testing.T, d Document) string {
	t.Helper()
	var b bytes.Buffer
	if err := WriteCSV(&b, d); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestCSVGoldenOutput(t *testing.T) {
	want := "\ufeff" +
		"From,2026-12-01\r\nCurrency,USD\r\nTotal,12.50\r\n\r\n" +
		"Name,Quantity,Amount,Note\r\n" +
		"\"Widget, large\",3,12.50,\"say \"\"hi\"\"\"\r\n" +
		"\"line\r\nbreak\",0,-3,\r\n" +
		"قلم é,,0,ok\r\n"
	if got := csvOf(t, sample()); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestCSVWithoutSettingsStartsWithTheHeader(t *testing.T) {
	d := sample()
	d.Settings, d.Totals = nil, nil
	if got := csvOf(t, d); !strings.HasPrefix(got, "\ufeffName,Quantity,") {
		t.Fatalf("got %q", got)
	}
}

func TestAnAbsentCellIsEmptyAndZeroIsZero(t *testing.T) {
	d := Document{Sheet: Sheet{Columns: []Column{{"a", "A"}, {"b", "B"}}, Rows: [][]any{{nil, int64(0)}}}}
	if got := csvOf(t, d); got != "\ufeffA,B\r\n,0\r\n" {
		t.Fatalf("got %q", got)
	}
}

func TestAFormulaLookingCellIsWrittenAsText(t *testing.T) {
	for _, s := range []string{"=1+1", "+1", "-1", "@SUM(A1)", "\tx", "\rx"} {
		d := Document{
			Settings: [][2]string{{s, s}},
			Totals:   [][2]string{{s, s}},
			Sheet:    Sheet{Columns: []Column{{"a", s}}, Rows: [][]any{{s}}},
		}
		got := csvOf(t, d)
		for _, line := range strings.Split(strings.TrimPrefix(got, "\ufeff"), "\r\n") {
			if line == "" {
				continue
			}
			for _, f := range strings.Split(line, ",") {
				f = strings.Trim(f, "\"")
				if f != "" && strings.ContainsRune("=+-@\t\r", rune(f[0])) && !(s == "-1" && f == "-1") {
					t.Fatalf("csv field %q starts dangerously in %q", f, got)
				}
			}
		}
		x := sheetXML(d)
		// Header, two settings cells, two totals cells and the data cell.
		// A setting or total that is a plain number is a number, not protected text.
		want := 6
		if s == "-1" {
			want = 4
		}
		if strings.Count(x, ">&#39;") != want {
			t.Fatalf("xlsx %q: want %d protected cells in %s", s, want, x)
		}
	}
	if got := csvOf(t, Document{Sheet: Sheet{Columns: []Column{{"a", "A"}}, Rows: [][]any{{"=1+1"}}}}); !strings.Contains(got, "'=1+1\r\n") {
		t.Fatalf("got %q", got)
	}
}

func TestNumbersTimesAndDaysAreNeverChangedByFormulaProtection(t *testing.T) {
	when := time.Date(2026, 12, 15, 10, 30, 0, 0, time.FixedZone("x", 3600))
	d := Document{Sheet: Sheet{
		Columns: []Column{{"a", "A"}, {"b", "B"}, {"c", "C"}, {"d", "D"}},
		Rows:    [][]any{{Decimal("-3"), int64(-7), when, Day(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))}},
	}}
	if got := csvOf(t, d); !strings.HasSuffix(got, "-3,-7,2026-12-15T09:30:00Z,2026-12-01\r\n") {
		t.Fatalf("got %q", got)
	}
	x := sheetXML(d)
	if !strings.Contains(x, `<v>-3</v>`) || !strings.Contains(x, `<v>-7</v>`) {
		t.Fatalf("negative numbers changed: %s", x)
	}
	if !strings.Contains(x, `>2026-12-15T09:30:00Z<`) || !strings.Contains(x, `>2026-12-01<`) {
		t.Fatalf("time or day changed: %s", x)
	}
}

func TestABadDecimalOrCellTypeIsRefused(t *testing.T) {
	for _, v := range []any{Decimal("1e5"), Decimal(""), Decimal("+1"), Decimal("1."), Decimal("=1"), struct{}{}} {
		d := Document{Sheet: Sheet{Columns: []Column{{"a", "A"}}, Rows: [][]any{{v}}}}
		var b bytes.Buffer
		if WriteCSV(&b, d) == nil || WriteXLSX(&b, d) == nil || b.Len() != 0 {
			t.Fatalf("%v: not refused cleanly", v)
		}
	}
}

func TestTooManyRowsIsRefusedBeforeWritingAnything(t *testing.T) {
	rows := make([][]any, MaxRows+1)
	for i := range rows {
		rows[i] = []any{int64(i)}
	}
	d := Document{Sheet: Sheet{Columns: []Column{{"a", "A"}}, Rows: rows}}
	for _, f := range Formats {
		var b bytes.Buffer
		if err := Write(&b, f, d); !errors.Is(err, ErrTooManyRows) || b.Len() != 0 {
			t.Fatalf("%s: err %v, wrote %d bytes", f.Ext, err, b.Len())
		}
	}
}

func TestExactlyMaxRowsIsAccepted(t *testing.T) {
	rows := make([][]any, MaxRows)
	for i := range rows {
		rows[i] = []any{int64(i)}
	}
	d := Document{Sheet: Sheet{Columns: []Column{{"a", "A"}}, Rows: rows}}
	if err := WriteCSV(io.Discard, d); err != nil {
		t.Fatal(err)
	}
}

func TestARowOfTheWrongWidthIsRefusedAndNothingIsWritten(t *testing.T) {
	for _, row := range [][]any{{int64(1)}, {int64(1), int64(2), int64(3)}} {
		d := Document{Sheet: Sheet{Columns: []Column{{"a", "A"}, {"b", "B"}}, Rows: [][]any{{int64(1), int64(2)}, row}}}
		for _, f := range Formats {
			var b bytes.Buffer
			if err := Write(&b, f, d); err == nil || b.Len() != 0 {
				t.Fatalf("%s: err %v, wrote %d bytes", f.Ext, err, b.Len())
			}
		}
	}
}

func readZip(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func xlsxOf(t *testing.T, d Document) (map[string]string, []byte) {
	t.Helper()
	var b bytes.Buffer
	if err := WriteXLSX(&b, d); err != nil {
		t.Fatal(err)
	}
	return readZip(t, b.Bytes()), b.Bytes()
}

func TestXLSXHasEveryPartAndEachIsWellFormedXML(t *testing.T) {
	parts, _ := xlsxOf(t, sample())
	for _, name := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/worksheets/sheet1.xml", "xl/styles.xml"} {
		body, ok := parts[name]
		if !ok {
			t.Fatalf("missing part %s", name)
		}
		dec := xml.NewDecoder(strings.NewReader(body))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
	if !strings.Contains(parts["xl/styles.xml"], "<b/>") {
		t.Fatal("no bold font")
	}
	if !strings.Contains(parts["xl/workbook.xml"], `name="Profit"`) {
		t.Fatal("sheet not named")
	}
}

type sheetDoc struct {
	Rows []struct {
		R     int `xml:"r,attr"`
		Cells []struct {
			Ref  string `xml:"r,attr"`
			Type string `xml:"t,attr"`
			S    string `xml:"s,attr"`
			V    string `xml:"v"`
			T    string `xml:"is>t"`
		} `xml:"c"`
	} `xml:"sheetData>row"`
}

func TestXLSXLayoutNumbersTextAndBlanks(t *testing.T) {
	parts, _ := xlsxOf(t, sample())
	var sd sheetDoc
	if err := xml.Unmarshal([]byte(parts["xl/worksheets/sheet1.xml"]), &sd); err != nil {
		t.Fatal(err)
	}
	// 2 settings, 1 total, blank row 4, header row 5, data rows 6 to 8.
	if len(sd.Rows) != 7 || sd.Rows[3].R != 5 || sd.Rows[4].R != 6 {
		t.Fatalf("layout: %+v", sd.Rows)
	}
	head := sd.Rows[3]
	if len(head.Cells) != 4 || head.Cells[0].S != "1" || head.Cells[0].T != "Name" {
		t.Fatalf("header: %+v", head)
	}
	first := sd.Rows[4].Cells
	if first[0].T != "Widget, large" || first[1].Type != "" || first[1].V != "3" || first[2].V != "12.50" || first[3].T != `say "hi"` {
		t.Fatalf("first row: %+v", first)
	}
	second := sd.Rows[5].Cells
	if len(second) != 3 || second[0].T != "line\nbreak" || second[1].V != "0" || second[2].V != "-3" {
		t.Fatalf("second row (nil must be omitted): %+v", second)
	}
	third := sd.Rows[6].Cells
	if len(third) != 3 || third[0].T != "قلم é" || third[1].Ref != "C8" || third[1].V != "0" || third[2].Ref != "D8" {
		t.Fatalf("third row: %+v", third)
	}
}

func TestXLSXTextIsEscapedAndControlCharactersAreDropped(t *testing.T) {
	d := Document{Sheet: Sheet{Columns: []Column{{"a", "A"}}, Rows: [][]any{{"<b>&\"x\x01\x00y\x1f"}, {"\x01=1+1"}}}}
	parts, _ := xlsxOf(t, d)
	x := parts["xl/worksheets/sheet1.xml"]
	if !strings.Contains(x, "&lt;b&gt;&amp;&#34;xy") {
		t.Fatalf("escaping: %s", x)
	}
	if !strings.Contains(x, ">&#39;=1+1<") {
		t.Fatalf("a formula hidden behind a control character: %s", x)
	}
	var sd sheetDoc
	if err := xml.Unmarshal([]byte(x), &sd); err != nil {
		t.Fatal(err)
	}
}

func TestSheetNamesAreMadeLegal(t *testing.T) {
	cases := map[string]string{
		"Profit":                          "Profit",
		"":                                "Sheet1",
		"   ":                             "Sheet1",
		`a:b\c/d?e*f[g]h`:                 "a b c d e f g h",
		"'quoted'":                        "quoted",
		strings.Repeat("é", 40):           strings.Repeat("é", 31),
		"<&>":                             "<&>",
		strings.Repeat("x", 30) + ":tail": strings.Repeat("x", 30),
	}
	for in, want := range cases {
		if got := sheetName(in); got != want {
			t.Errorf("sheetName(%q) = %q, want %q", in, got, want)
		}
	}
	d := sample()
	d.Sheet.Name = "<&>"
	parts, _ := xlsxOf(t, d)
	if err := xml.Unmarshal([]byte(parts["xl/workbook.xml"]), new(struct{})); err != nil {
		t.Fatal(err)
	}
}

func TestTheSameDocumentGivesTheSameXLSXBytes(t *testing.T) {
	_, a := xlsxOf(t, sample())
	_, b := xlsxOf(t, sample())
	if !bytes.Equal(a, b) {
		t.Fatal("two writes differ")
	}
}

func TestFileName(t *testing.T) {
	d := func(y int, m time.Month, day int) time.Time { return time.Date(y, m, day, 0, 0, 0, 0, time.UTC) }
	cases := []struct {
		base     string
		from, to time.Time
		ext      string
		want     string
	}{
		{"profit", d(2026, 12, 1), d(2026, 12, 15), "csv", "profit-2026-12-01-2026-12-15.csv"},
		{"Profit Report", d(2026, 12, 1), d(2026, 12, 15), ".XLSX", "profit-report-2026-12-01-2026-12-15.xlsx"},
		{"stock", time.Time{}, time.Time{}, "csv", "stock.csv"},
		{"Stock / Levels!", time.Time{}, time.Time{}, "csv", "stock-levels.csv"},
		{"sales", d(2026, 1, 2), time.Time{}, "csv", "sales-2026-01-02.csv"},
		{"sales", time.Time{}, d(2026, 1, 2), "csv", "sales-2026-01-02.csv"},
		{"", time.Time{}, time.Time{}, "csv", "export.csv"},
	}
	for _, c := range cases {
		if got := FileName(c.base, c.from, c.to, c.ext); got != c.want {
			t.Errorf("FileName(%q) = %q, want %q", c.base, got, c.want)
		}
	}
}

func TestLookupFindsFormatsByExtension(t *testing.T) {
	for _, ext := range []string{"csv", "CSV", ".csv"} {
		if f, ok := Lookup(ext); !ok || f != CSV {
			t.Errorf("Lookup(%q) = %v, %v", ext, f, ok)
		}
	}
	if f, ok := Lookup("xlsx"); !ok || f != XLSX {
		t.Errorf("xlsx: %v, %v", f, ok)
	}
	if _, ok := Lookup("pdf"); ok {
		t.Error("pdf found")
	}
	if len(Formats) != 2 {
		t.Errorf("Formats = %v", Formats)
	}
}

func TestWriteDispatchesByFormat(t *testing.T) {
	var a, b bytes.Buffer
	if err := Write(&a, CSV, sample()); err != nil || !strings.HasPrefix(a.String(), "\ufeff") {
		t.Fatalf("csv: %v", err)
	}
	if err := Write(&b, XLSX, sample()); err != nil || !bytes.HasPrefix(b.Bytes(), []byte("PK")) {
		t.Fatalf("xlsx: %v", err)
	}
	if err := Write(io.Discard, Format{Ext: "pdf"}, sample()); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestXLSXMoneyCellsGetANumberFormatWithTheirDecimalPlaces(t *testing.T) {
	d := Document{Sheet: Sheet{Columns: []Column{{"a", "A"}, {"b", "B"}, {"c", "C"}, {"d", "D"}}, Rows: [][]any{
		{Decimal("21.00"), Decimal("4"), int64(7), Decimal("1.125")},
	}}}
	parts, _ := xlsxOf(t, d)
	var sd sheetDoc
	if err := xml.Unmarshal([]byte(parts["xl/worksheets/sheet1.xml"]), &sd); err != nil {
		t.Fatal(err)
	}
	row := sd.Rows[1].Cells
	if row[0].S != "3" || row[1].S != "2" || row[2].S != "" || row[3].S != "4" {
		t.Fatalf("styles: %+v", row)
	}
	st := parts["xl/styles.xml"]
	for _, want := range []string{`numFmtId="1"`, `numFmtId="2"`, `formatCode="0.000"`, `<cellXfs count="5">`} {
		if !strings.Contains(st, want) {
			t.Errorf("styles lack %s: %s", want, st)
		}
	}
	dec := xml.NewDecoder(strings.NewReader(st))
	for {
		if _, err := dec.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestXLSXColumnWidthsFollowTheLongestTextWithinTenAndFifty(t *testing.T) {
	d := Document{Sheet: Sheet{Columns: []Column{{"a", "N"}, {"b", "Name"}, {"c", "Long"}}, Rows: [][]any{
		{"x", "a name of twenty ch", strings.Repeat("z", 80)},
	}}}
	parts, _ := xlsxOf(t, d)
	sheet := parts["xl/worksheets/sheet1.xml"]
	for _, want := range []string{`<col min="1" max="1" width="10" customWidth="1"/>`, `<col min="2" max="2" width="21" customWidth="1"/>`, `<col min="3" max="3" width="50" customWidth="1"/>`} {
		if !strings.Contains(sheet, want) {
			t.Errorf("missing %s in %s", want, sheet)
		}
	}
	if strings.Index(sheet, "<cols>") > strings.Index(sheet, "<sheetData>") {
		t.Error("cols must come before the data")
	}
}

func TestXLSXPlainNumbersInSettingsAndTotalsAreNumericCellsAndOtherValuesStayText(t *testing.T) {
	d := Document{
		Settings: [][2]string{{"Search", "007"}, {"Group", "item"}, {"Limit", "25"}},
		Totals:   [][2]string{{"Total Amount", "21.00"}, {"Total Count", "4"}, {"Total Cost", "—"}},
		Sheet:    Sheet{Columns: []Column{{"a", "A"}}, Rows: [][]any{{"x"}}},
	}
	parts, _ := xlsxOf(t, d)
	var sd sheetDoc
	if err := xml.Unmarshal([]byte(parts["xl/worksheets/sheet1.xml"]), &sd); err != nil {
		t.Fatal(err)
	}
	b := func(i int) (string, string) { return sd.Rows[i].Cells[1].V, sd.Rows[i].Cells[1].T }
	if v, tx := b(0); v != "" || tx != "007" {
		t.Errorf("007 must stay text: %q %q", v, tx)
	}
	if v, tx := b(1); v != "" || tx != "item" {
		t.Errorf("item: %q %q", v, tx)
	}
	for i, want := range map[int]string{2: "25", 3: "21.00", 4: "4"} {
		if v, _ := b(i); v != want {
			t.Errorf("row %d: %q, want numeric %s", i, v, want)
		}
	}
	if v, tx := b(5); v != "" || tx != "—" {
		t.Errorf("dash: %q %q", v, tx)
	}
	_, a := xlsxOf(t, d)
	_, c := xlsxOf(t, d)
	if !bytes.Equal(a, c) {
		t.Error("bytes differ between runs")
	}
}

func TestANegativeNumberInTheSettingsAndTotalsIsNotChanged(t *testing.T) {
	d := Document{
		Totals: [][2]string{{"Total Gross profit", "-12.50"}, {"Note", "-x"}},
		Sheet:  Sheet{Columns: []Column{{"a", "A"}}, Rows: [][]any{{Decimal("-3.00")}}},
	}
	got := csvOf(t, d)
	if !strings.Contains(got, "Total Gross profit,-12.50\r\n") {
		t.Errorf("a negative total was changed: %q", got)
	}
	if !strings.Contains(got, "Note,'-x\r\n") {
		t.Errorf("text starting with a minus was not protected: %q", got)
	}
}

func TestXLSXMoneyInTheSettingsAndTotalsGetsTheNumberFormatOfItsDecimalPlaces(t *testing.T) {
	d := Document{
		Settings: [][2]string{{"Limit", "25"}, {"Rate", "1.125"}},
		Totals:   [][2]string{{"Total Net sales", "296.00"}, {"Total Margin", "37.5"}, {"Total Count", "4"}},
		Sheet:    Sheet{Columns: []Column{{"a", "A"}}, Rows: [][]any{{Decimal("5.00")}}},
	}
	parts, _ := xlsxOf(t, d)
	var sd sheetDoc
	if err := xml.Unmarshal([]byte(parts["xl/worksheets/sheet1.xml"]), &sd); err != nil {
		t.Fatal(err)
	}
	st := parts["xl/styles.xml"]
	for _, want := range []string{`formatCode="0.0"`, `formatCode="0.000"`, `numFmtId="2"`} {
		if !strings.Contains(st, want) {
			t.Errorf("styles lack %s: %s", want, st)
		}
	}
	// Styles come one for each count of decimal places, ascending: 1, 2, 3.
	for i, want := range map[int][2]string{0: {"", "25"}, 1: {"4", "1.125"}, 2: {"3", "296.00"}, 3: {"2", "37.5"}, 4: {"", "4"}} {
		c := sd.Rows[i].Cells[1]
		if c.S != want[0] || c.V != want[1] {
			t.Errorf("row %d: style %q value %q, want style %q value %q", i, c.S, c.V, want[0], want[1])
		}
	}
}

func TestXLSXWritesNumbersASpreadsheetWouldRoundAsTextWithEveryDigit(t *testing.T) {
	d := Document{Sheet: Sheet{
		Name:    "Numbers",
		Columns: []Column{{Key: "a", Label: "A"}, {Key: "b", Label: "B"}, {Key: "c", Label: "C"}, {Key: "d", Label: "D"}},
		Rows: [][]any{
			{int64(9007199254740993), Decimal("12345678901234567.89"), Decimal("-1234567890123456"), int64(-9007199254740993)},
			{int64(9007199254740992), Decimal("123456789012345"), Decimal("-0.00123456789012345"), 7},
		},
	}}
	parts, _ := xlsxOf(t, d)
	var sd sheetDoc
	if err := xml.Unmarshal([]byte(parts["xl/worksheets/sheet1.xml"]), &sd); err != nil {
		t.Fatal(err)
	}
	big := sd.Rows[1].Cells
	for i, want := range []string{"9007199254740993", "12345678901234567.89", "-1234567890123456", "-9007199254740993"} {
		if big[i].Type != "inlineStr" || big[i].T != want || big[i].V != "" {
			t.Errorf("cell %d = %+v, want the text %q with no apostrophe", i, big[i], want)
		}
	}
	exact := sd.Rows[2].Cells
	for i, want := range []string{"9007199254740992", "123456789012345", "-0.00123456789012345", "7"} {
		if exact[i].Type != "" || exact[i].V != want {
			t.Errorf("cell %d = %+v, want the number %q", i, exact[i], want)
		}
	}
	// CSV is as it was.
	if got := csvOf(t, d); !strings.Contains(got, "9007199254740993,12345678901234567.89,-1234567890123456,-9007199254740993\r\n") {
		t.Errorf("csv = %q", got)
	}
}
