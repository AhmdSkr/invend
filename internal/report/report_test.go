package report

import (
	"bytes"
	"encoding/csv"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // so that the zones are found on every machine

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/dbtest"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/tabular"
)

var usd = currency.Currency{Code: "USD", Exponent: 2}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func mustDef(t *testing.T, name Name) Def {
	t.Helper()
	d, ok := Lookup(string(name))
	if !ok {
		t.Fatalf("no report %q", name)
	}
	return d
}

func parse(t *testing.T, def Def, query string, now time.Time, loc *time.Location) (Params, []FieldError) {
	t.Helper()
	q, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	return ParseParams(def, q, now, loc)
}

func TestDefsListTheFiveReportsInOrderWithTheirGroupings(t *testing.T) {
	t.Parallel()
	var got []string
	for _, d := range Defs() {
		got = append(got, string(d.Name)+":"+strings.Join(d.Groups, ","))
		if d.Title == "" || d.Blurb == "" {
			t.Errorf("%s has no title or blurb", d.Name)
		}
	}
	want := []string{
		"profit:day,week,month,item,category", "sales-and-purchases:day,item", "stock-movement:",
		"stock-value:item,category", "losses:day,item",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Defs = %v, want %v", got, want)
	}
	if _, ok := Lookup("nope"); ok {
		t.Error("Lookup found a report that does not exist")
	}
	if d := mustDef(t, StockMovement); !d.HasSearch || !d.HasPeriod || !d.HasCategory || d.DefaultGroup() != "" {
		t.Errorf("stock movement = %+v", d)
	}
	if d := mustDef(t, StockValue); d.HasPeriod || d.HasSearch {
		t.Errorf("stock value = %+v", d)
	}
}

func TestParseParamsDefaultsToTheLastThirtyDaysEndingToday(t *testing.T) {
	t.Parallel()
	loc := zone(t, "America/New_York")
	// 03:00 UTC on 16 December is still the 15th in New York.
	now := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC)
	p, errs := parse(t, mustDef(t, Profit), "", now, loc)
	if errs != nil {
		t.Fatal(errs)
	}
	if want := time.Date(2026, 11, 16, 0, 0, 0, 0, loc); !p.From.Equal(want) {
		t.Errorf("From = %v, want %v", p.From, want)
	}
	if want := time.Date(2026, 12, 15, 0, 0, 0, 0, loc); !p.To.Equal(want) {
		t.Errorf("To = %v, want %v", p.To, want)
	}
	if p.Group != "day" {
		t.Errorf("Group = %q, want day", p.Group)
	}
}

func TestParseParamsReadsPeriodGroupAndFilters(t *testing.T) {
	t.Parallel()
	loc := time.UTC
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, loc)
	p, errs := parse(t, mustDef(t, SalesAndPurchases), "from=2026-01-01&to=2026-01-31&group=item&category=+Drinks+&x=1", now, loc)
	if errs != nil {
		t.Fatal(errs)
	}
	if p.From != time.Date(2026, 1, 1, 0, 0, 0, 0, loc) || p.To != time.Date(2026, 1, 31, 0, 0, 0, 0, loc) ||
		p.Group != "item" || p.Category != " Drinks " {
		t.Errorf("params = %+v", p)
	}
	m, errs := parse(t, mustDef(t, StockMovement), "search=%20cola%20&category=x&group=item", now, loc)
	if errs != nil || m.Search != "cola" || m.Group != "" {
		t.Errorf("movement params = %+v, %v", m, errs)
	}
	v, errs := parse(t, mustDef(t, StockValue), "from=garbage&to=2020-01-01", now, loc)
	if errs != nil || !v.From.IsZero() || !v.To.IsZero() || v.Group != "item" {
		t.Errorf("stock value params = %+v, %v; want the period ignored", v, errs)
	}
	// Only one end given.
	o, errs := parse(t, mustDef(t, Profit), "to=2026-02-10", now, loc)
	if errs != nil || o.From != time.Date(2026, 1, 12, 0, 0, 0, 0, loc) {
		t.Errorf("only to: %+v, %v", o, errs)
	}
}

func TestParseParamsRefusesBadValues(t *testing.T) {
	t.Parallel()
	loc := time.UTC
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, loc)
	cases := []struct {
		name  string
		def   Name
		query string
		param string
	}{
		{"a date that is not a date", Profit, "from=2026-02-30", "from"},
		{"a date in the wrong shape", Profit, "to=15/12/2026", "to"},
		{"a first day after the last", Profit, "from=2026-02-02&to=2026-02-01", "from"},
		{"a period of over five years", Profit, "from=2020-12-15&to=2026-01-01", "to"},
		{"a grouping the report lacks", StockValue, "group=day", "group"},
		{"a search over 200 characters", StockMovement, "search=" + strings.Repeat("a", 201), "search"},
	}
	for _, c := range cases {
		_, errs := parse(t, mustDef(t, c.def), c.query, now, loc)
		if len(errs) != 1 || errs[0].Param != c.param || errs[0].Detail == "" {
			t.Errorf("%s: errors = %v, want one for %s", c.name, errs, c.param)
		}
	}
	// Exactly five years is allowed, a day more is not.
	if _, errs := parse(t, mustDef(t, Profit), "from=2021-12-16&to=2026-12-15", now, loc); errs != nil {
		t.Errorf("five years: %v", errs)
	}
	if _, errs := parse(t, mustDef(t, Profit), "from=2021-12-15&to=2026-12-15", now, loc); errs == nil {
		t.Error("five years and a day was allowed")
	}
	if _, errs := parse(t, mustDef(t, StockMovement), "search="+strings.Repeat("é", 200), now, loc); errs != nil {
		t.Errorf("200 characters: %v", errs)
	}
}

func TestPeriodIsRightAcrossClockChanges(t *testing.T) {
	t.Parallel()
	loc := zone(t, "America/New_York")
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, loc)
	// 8 March 2026 has 23 hours, 1 November 2026 has 25.
	p, errs := parse(t, mustDef(t, Profit), "from=2026-03-08&to=2026-03-08", now, loc)
	if errs != nil {
		t.Fatal(errs)
	}
	per := p.Period()
	if got := per.To.Sub(per.From); got != 23*time.Hour {
		t.Errorf("spring day = %v, want 23h", got)
	}
	p, _ = parse(t, mustDef(t, Profit), "from=2026-11-01&to=2026-11-01", now, loc)
	if got := p.Period().To.Sub(p.Period().From); got != 25*time.Hour {
		t.Errorf("autumn day = %v, want 25h", got)
	}
	// A 30-day default across the spring change still starts at midnight.
	p, _ = parse(t, mustDef(t, Profit), "", time.Date(2026, 3, 20, 12, 0, 0, 0, loc), loc)
	if y, m, d := p.From.Date(); y != 2026 || m != time.February || d != 19 || p.From.Hour() != 0 {
		t.Errorf("From = %v, want 19 February at 00:00", p.From)
	}
	if per := p.Period(); per.To != time.Date(2026, 3, 21, 0, 0, 0, 0, loc) {
		t.Errorf("Period.To = %v", per.To)
	}
}

func TestPresetsAreDaysInTheZoneAcrossAClockChange(t *testing.T) {
	t.Parallel()
	loc := zone(t, "America/New_York")
	now := time.Date(2026, 3, 10, 9, 0, 0, 0, loc)
	got := map[string]string{}
	for _, p := range Presets(now, loc) {
		if p.Label == "" || p.From.Hour() != 0 || p.To.Hour() != 0 {
			t.Errorf("preset %+v is not whole days", p)
		}
		got[p.Key] = p.From.Format("2006-01-02") + ".." + p.To.Format("2006-01-02")
	}
	want := map[string]string{
		"today": "2026-03-10..2026-03-10", "7-days": "2026-03-04..2026-03-10", "30-days": "2026-02-09..2026-03-10",
		"this-month": "2026-03-01..2026-03-10", "last-month": "2026-02-01..2026-02-28", "this-year": "2026-01-01..2026-03-10",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("presets = %v, want %v", got, want)
	}
	if p := Presets(time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), time.UTC)[4]; p.From.Format("2006-01-02") != "2025-12-01" || p.To.Format("2006-01-02") != "2025-12-31" {
		t.Errorf("last month in January = %v..%v", p.From, p.To)
	}
}

func TestPageClampsToTheLastPage(t *testing.T) {
	t.Parallel()
	rows := make([][]Cell, 45)
	links := make([]string, 45)
	got, gotLinks, cur, pages := Page(rows, links, 99, 0)
	if len(got) != 5 || len(gotLinks) != 5 || cur != 3 || pages != 3 {
		t.Errorf("page 99 = %d rows, page %d of %d", len(got), cur, pages)
	}
	if got, _, cur, _ := Page(rows, links, 0, 20); len(got) != 20 || cur != 1 {
		t.Errorf("page 0 = %d rows, page %d", len(got), cur)
	}
	if got, _, cur, pages := Page(nil, nil, 4, 20); len(got) != 0 || cur != 1 || pages != 1 {
		t.Errorf("empty = %d rows, page %d of %d", len(got), cur, pages)
	}
}

func TestFormatWordsEachKindForAPage(t *testing.T) {
	t.Parallel()
	var r Result
	loc := zone(t, "UTC")
	cases := []struct {
		c    Cell
		want string
	}{
		{num(Money, 123456), "$\u00a01,234.56"},
		{num(Money, -500), "$\u00a0-5.00"},
		{num(Count, 1200), "1200"},
		{num(Quantity, 4), "+4"},
		{num(Quantity, -4), "-4"},
		{num(Quantity, 0), "0"},
		{num(Percent, 375), "37.5%"},
		{num(Percent, -5), "-0.5%"},
		{day(time.Date(2026, 12, 5, 0, 0, 0, 0, loc)), "5 Dec 2026"},
		{Cell{Kind: Moment, Time: time.Date(2026, 12, 5, 14, 30, 0, 0, loc)}, "5 Dec 2026, 14:30 UTC"},
		{text("Cola"), "Cola"},
		{absent(Percent), "–"},
	}
	for _, c := range cases {
		if got := r.Format(c.c, usd); got != c.want {
			t.Errorf("Format(%+v) = %q, want %q", c.c, got, c.want)
		}
	}
}

// shop is a database with the worked example: Cola, bought 10 at 5.00 and
// sold 6 at 8.00, and Chips, bought 10 at 2.00 and sold 4 at 3.00.
type shop struct {
	purchases *ledger.Purchases
	cola      int64
	chips     int64
}

var actor = audit.Actor{UserID: 1, Via: audit.ViaSession, SessionID: new(int64(10)), Address: "203.0.113.5"}

func exec(t *testing.T, d *db.DB, query string, args ...any) {
	t.Helper()
	if _, err := d.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func newShop(t *testing.T, colaName string) shop {
	t.Helper()
	d := dbtest.Open(t)
	exec(t, d, "INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', zeroblob(32), 1, 0, 0)")
	exec(t, d, "INSERT INTO currency (id, code, exponent, symbol) VALUES (1, 'USD', 2, '$')")
	exec(t, d, "INSERT INTO items (sku, name, category, created_at, updated_at) VALUES ('COLA', ?, 'Drinks', 0, 0)", colaName)
	exec(t, d, "INSERT INTO items (sku, name, category, created_at, updated_at) VALUES ('CHIP', 'Chips', 'Snacks', 0, 0)")
	exec(t, d, "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('IDLE', 'Idle', 0, 0)")
	s := shop{purchases: ledger.NewPurchases(d), cola: 1, chips: 2}
	_, _, err := s.purchases.Create(t.Context(), actor, "", ledger.NewPurchase{Lines: []ledger.NewLine{
		{ItemID: 1, Quantity: 10, UnitCost: "5.00"}, {ItemID: 2, Quantity: 10, UnitCost: "2.00"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = ledger.NewSales(d).Create(t.Context(), actor, "", ledger.NewSale{Lines: []ledger.NewSaleLine{
		{ItemID: 1, Quantity: 6, UnitPrice: "8.00"}, {ItemID: 2, Quantity: 4, UnitPrice: "3.00"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// window is a period of whole UTC days around today.
func window() Params {
	y, m, d := time.Now().UTC().Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return Params{From: today.AddDate(0, 0, -3), To: today.AddDate(0, 0, 3), Location: time.UTC}
}

func run(t *testing.T, s shop, name Name, group string) Result {
	t.Helper()
	def := mustDef(t, name)
	p := window()
	p.Group = group
	r, err := Run(t.Context(), s.purchases, def, p)
	if err != nil {
		t.Fatalf("Run(%s, %s) = %v", name, group, err)
	}
	return r
}

// line is a row as text, for comparing.
func (r Result) line(row []Cell) string {
	parts := make([]string, len(row))
	for i, c := range row {
		parts[i] = strings.ReplaceAll(r.Format(c, usd), "\u00a0", " ")
	}
	return strings.Join(parts, " | ")
}

func TestTheReportLayerGivesTheProfitWorkedExample(t *testing.T) {
	t.Parallel()
	s := newShop(t, "Cola")

	byItem := run(t, s, Profit, "item")
	wantItem := []string{
		"Cola | COLA | 1 | 6 | $ 48.00 | $ 30.00 | $ 18.00 | 37.5%",
		"Chips | CHIP | 1 | 4 | $ 12.00 | $ 8.00 | $ 4.00 | 33.3%",
	}
	checkRows(t, byItem, wantItem, "– | – | 1 | 10 | $ 60.00 | $ 38.00 | $ 22.00 | 36.7%")
	if !reflect.DeepEqual(byItem.Links, []string{"/items/1", "/items/2"}) {
		t.Errorf("links = %v", byItem.Links)
	}

	byCategory := run(t, s, Profit, "category")
	checkRows(t, byCategory, []string{
		"Drinks | 1 | 6 | $ 48.00 | $ 30.00 | $ 18.00 | 37.5%",
		"Snacks | 1 | 4 | $ 12.00 | $ 8.00 | $ 4.00 | 33.3%",
	}, "– | 1 | 10 | $ 60.00 | $ 38.00 | $ 22.00 | 36.7%")
	if byCategory.Links[0] != "" {
		t.Errorf("a category row links to %q", byCategory.Links[0])
	}

	byDay := run(t, s, Profit, "day")
	if len(byDay.Rows) != 7 {
		t.Fatalf("%d day rows, want 7", len(byDay.Rows))
	}
	traded := 0
	for i, row := range byDay.Rows {
		if row[1].Int != 0 {
			traded++
			if got := byDay.line(row[1:]); got != "1 | 10 | $ 60.00 | $ 38.00 | $ 22.00 | 36.7%" {
				t.Errorf("trading day = %q", got)
			}
		} else if !row[len(row)-1].Absent {
			t.Errorf("an idle day has margin %v, want absent", row[len(row)-1])
		}
		if row[0].Kind != Day || byDay.Links[i] != "" {
			t.Errorf("row %d = %+v link %q", i, row[0], byDay.Links[i])
		}
	}
	if traded < 1 || traded > 2 {
		t.Errorf("%d trading days", traded)
	}

	byMonth := run(t, s, Profit, "month")
	if c := byMonth.Rows[0][0]; c.Kind != Text || len(c.Text) != 7 || c.Text[4] != '-' {
		t.Errorf("month label = %+v, want 2026-12 style", c)
	}
	byWeek := run(t, s, Profit, "week")
	if c := byWeek.Rows[0][0]; c.Kind != Day || c.Time.Weekday() != time.Monday {
		t.Errorf("week label = %+v, want a Monday", c)
	}
}

func checkRows(t *testing.T, r Result, want []string, wantTotals string) {
	t.Helper()
	var got []string
	for _, row := range r.Rows {
		if len(row) != len(r.Columns) {
			t.Fatalf("a row has %d cells for %d columns", len(row), len(r.Columns))
		}
		got = append(got, r.line(row))
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s rows = %q, want %q", r.Def.Name, got, want)
	}
	if len(r.Totals) != len(r.Columns) {
		t.Fatalf("%d totals for %d columns", len(r.Totals), len(r.Columns))
	}
	if len(r.Links) != len(r.Rows) {
		t.Errorf("%d links for %d rows", len(r.Links), len(r.Rows))
	}
	for i := range r.Totals {
		if r.Totals[i].Kind != r.Columns[i].Kind {
			t.Errorf("total %d is %v, its column %v", i, r.Totals[i].Kind, r.Columns[i].Kind)
		}
	}
	gotTotals := r.line(r.Totals)
	if gotTotals != wantTotals {
		t.Errorf("%s totals = %q, want %q", r.Def.Name, gotTotals, wantTotals)
	}
}

func TestEachReportHasColumnsRowsAndTotalsThatLineUp(t *testing.T) {
	t.Parallel()
	s := newShop(t, "Cola")
	for _, c := range []struct {
		name   Name
		group  string
		rows   []string
		totals string
	}{
		{SalesAndPurchases, "item", []string{
			"Chips | CHIP | 4 | $ 12.00 | 10 | $ 20.00",
			"Cola | COLA | 6 | $ 48.00 | 10 | $ 50.00",
		}, "– | – | 10 | $ 60.00 | 20 | $ 70.00"},
		{StockMovement, "", []string{
			"Chips | CHIP | 0 | +10 | -4 | 0 | 6",
			"Cola | COLA | 0 | +10 | -6 | 0 | 4",
		}, "– | – | 0 | +20 | -10 | 0 | 10"},
		{StockValue, "item", []string{"Chips | CHIP | 6 | $ 12.00 | %s", "Cola | COLA | 4 | $ 20.00 | %s"}, "– | – | 10 | $ 32.00 | –"},
		{StockValue, "category", []string{"Drinks | 4 | $ 20.00 | %s", "Snacks | 6 | $ 12.00 | %s"}, "– | 10 | $ 32.00 | –"},
		{Losses, "item", nil, "– | – | 0 | $ 0.00 | 0 | $ 0.00 | $ 0.00"},
	} {
		r := run(t, s, c.name, c.group)
		if len(r.Settings) == 0 || r.Settings[0] != [2]string{"Report", r.Def.Title} {
			t.Errorf("%s settings = %v", c.name, r.Settings)
		}
		wantRows := c.rows
		if c.name == StockValue {
			today := time.Now().UTC().Format("2 Jan 2006")
			wantRows = nil
			for _, row := range c.rows {
				wantRows = append(wantRows, strings.Replace(row, "%s", today, 1))
			}
			if r.Rows != nil && r.Rows[0][len(r.Columns)-1].Kind != Day {
				t.Errorf("last movement is not a day")
			}
		}
		checkRows(t, r, wantRows, c.totals)
	}
}

func TestLossesByDayListsEveryDay(t *testing.T) {
	t.Parallel()
	s := newShop(t, "Cola")
	r := run(t, s, Losses, "day")
	if len(r.Rows) != 7 || r.Columns[0].Kind != Day {
		t.Fatalf("%d rows, first column %+v", len(r.Rows), r.Columns[0])
	}
	if got := r.Columns[len(r.Columns)-1].Label; got != "Stock lost" {
		t.Errorf("last column = %q", got)
	}
	// Settings say what was asked.
	p := window()
	p.Group, p.Category = "item", "Drinks"
	r, err := Run(t.Context(), s.purchases, mustDef(t, Losses), p)
	if err != nil {
		t.Fatal(err)
	}
	last := r.Settings[len(r.Settings)-1]
	if last != [2]string{"Category", "Drinks"} {
		t.Errorf("settings = %v", r.Settings)
	}
}

func TestRunRefusesAGroupingTheReportLacks(t *testing.T) {
	t.Parallel()
	s := newShop(t, "Cola")
	p := window()
	p.Group = "week"
	if _, err := Run(t.Context(), s.purchases, mustDef(t, Losses), p); err == nil {
		t.Error("Run accepted a grouping the report does not have")
	}
}

func TestStockValueSettingsLeaveOutThePeriod(t *testing.T) {
	t.Parallel()
	s := newShop(t, "Cola")
	r := run(t, s, StockValue, "")
	for _, kv := range r.Settings {
		if kv[0] == "Period" {
			t.Errorf("settings = %v, want no period", r.Settings)
		}
	}
	if r.Params.Group != "item" {
		t.Errorf("group = %q, want the default", r.Params.Group)
	}
	if got := r.FileName("csv"); got != "stock-value.csv" {
		t.Errorf("file name = %q", got)
	}
	if got := run(t, s, Profit, "").FileName("xlsx"); !strings.HasPrefix(got, "profit-20") || !strings.HasSuffix(got, ".xlsx") {
		t.Errorf("file name = %q", got)
	}
}

// records writes the document as CSV and reads it back.
func records(t *testing.T, d tabular.Document) [][]string {
	t.Helper()
	var buf bytes.Buffer
	if err := tabular.WriteCSV(&buf, d); err != nil {
		t.Fatal(err)
	}
	cr := csv.NewReader(strings.NewReader(strings.TrimPrefix(buf.String(), "\ufeff")))
	cr.FieldsPerRecord = -1
	out, err := cr.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDocumentOfEveryReportRoundTripsThroughCSV(t *testing.T) {
	t.Parallel()
	s := newShop(t, "=1+1")
	generated := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		name  Name
		group string
	}{
		{Profit, "item"}, {Profit, "day"}, {Profit, "month"}, {SalesAndPurchases, "item"}, {SalesAndPurchases, "day"},
		{StockMovement, ""}, {StockValue, "item"}, {StockValue, "category"}, {Losses, "item"}, {Losses, "day"},
	} {
		r := run(t, s, c.name, c.group)
		doc, err := r.Document(usd, generated)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if doc.Sheet.Name != r.Def.Title || doc.Title != r.Def.Title {
			t.Errorf("%s: sheet %q, title %q", c.name, doc.Sheet.Name, doc.Title)
		}
		if got := doc.Settings[len(doc.Settings)-2:]; !reflect.DeepEqual(got, [][2]string{{"Generated", "2026-12-15T10:30:00Z"}, {"Currency", "USD"}}) {
			t.Errorf("%s: settings end %v", c.name, got)
		}
		recs := records(t, doc)
		header := make([]string, len(r.Columns))
		for i, col := range r.Columns {
			header[i] = col.Label
		}
		at := -1
		for i, rec := range recs {
			if reflect.DeepEqual(rec, header) {
				at = i
			}
		}
		if at < 0 {
			t.Fatalf("%s: no header %v in %v", c.name, header, recs)
		}
		if got := len(recs) - at - 1; got != len(r.Rows) {
			t.Errorf("%s: %d rows written, want %d", c.name, got, len(r.Rows))
		}
		for _, rec := range recs[at+1:] {
			if len(rec) != len(header) {
				t.Errorf("%s: row %v is not as wide as the header", c.name, rec)
			}
			for _, f := range rec {
				if strings.Contains(f, "$") {
					t.Errorf("%s: a symbol in %q", c.name, f)
				}
			}
		}
		if len(doc.Totals) == 0 || !strings.HasPrefix(doc.Totals[0][0], "Total ") {
			t.Errorf("%s: totals = %v", c.name, doc.Totals)
		}
	}
}

func TestDocumentWritesMoneyAsPlainDecimalsAbsentAsEmptyAndProtectsFormulas(t *testing.T) {
	t.Parallel()
	s := newShop(t, "=1+1")
	r := run(t, s, Profit, "item")
	doc, err := r.Document(usd, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	wantRow := []any{"=1+1", "COLA", int64(1), int64(6), tabular.Decimal("48.00"), tabular.Decimal("30.00"), tabular.Decimal("18.00"), tabular.Decimal("37.5")}
	if !reflect.DeepEqual(doc.Sheet.Rows[0], wantRow) {
		t.Errorf("row = %#v, want %#v", doc.Sheet.Rows[0], wantRow)
	}
	wantTotals := [][2]string{
		{"Total Sales", "1"}, {"Total Net quantity", "10"}, {"Total Net sales", "60.00"},
		{"Total Cost of what was sold", "38.00"}, {"Total Gross profit", "22.00"}, {"Total Margin", "36.7"},
	}
	if !reflect.DeepEqual(doc.Totals, wantTotals) {
		t.Errorf("totals = %v, want %v", doc.Totals, wantTotals)
	}
	recs := records(t, doc)
	var found bool
	for _, rec := range recs {
		if len(rec) > 1 && rec[1] == "COLA" {
			found = true
			if rec[0] != "'=1+1" || rec[4] != "48.00" {
				t.Errorf("cola row = %v, want the formula protected and money plain", rec)
			}
		}
	}
	if !found {
		t.Errorf("no cola row in %v", recs)
	}

	// An absent cell is written empty: the idle category has no last movement.
	v := run(t, s, StockValue, "item")
	exec2 := v.Rows[0]
	exec2[len(exec2)-1] = absent(Day)
	vd, err := v.Document(usd, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := vd.Sheet.Rows[0][len(exec2)-1]; got != nil {
		t.Errorf("absent cell = %#v, want nil", got)
	}
	if rec := records(t, vd); !strings.HasSuffix(strings.Join(rec[len(rec)-2], ","), ",") {
		t.Errorf("absent cell not written empty in %v", rec[len(rec)-2])
	}

	// A profit report across idle days has absent margins, written empty.
	d := run(t, s, Profit, "day")
	dd, _ := d.Document(usd, time.Now())
	if dd.Sheet.Rows[0][len(d.Columns)-1] != nil {
		t.Errorf("idle day margin = %#v, want nil", dd.Sheet.Rows[0][len(d.Columns)-1])
	}
}

func TestDocumentRefusesMoreRowsThanASheetHolds(t *testing.T) {
	t.Parallel()
	r := Result{Def: Def{Title: "Big"}, Columns: []Column{{"a", "A", Count}}, Rows: make([][]Cell, tabular.MaxRows+1)}
	if _, err := r.Document(usd, time.Now()); !errors.Is(err, tabular.ErrTooManyRows) {
		t.Errorf("Document = %v, want ErrTooManyRows", err)
	}
	r.Rows = r.Rows[:tabular.MaxRows]
	for i := range r.Rows {
		r.Rows[i] = []Cell{num(Count, 1)}
	}
	if _, err := r.Document(usd, time.Now()); err != nil {
		t.Errorf("a full sheet: %v", err)
	}
}

func TestPrintLimitIsTwoThousand(t *testing.T) {
	t.Parallel()
	if PrintLimit != 2000 {
		t.Errorf("PrintLimit = %d", PrintLimit)
	}
}

func TestEveryReportThatListsItemsPutsTheNameFirstAndTheSKUSecond(t *testing.T) {
	t.Parallel()
	s := newShop(t, "Cola")
	for _, c := range []struct {
		name  Name
		group string
	}{{Profit, "item"}, {SalesAndPurchases, "item"}, {StockMovement, ""}, {StockValue, "item"}, {Losses, "item"}} {
		r := run(t, s, c.name, c.group)
		if len(r.Columns) < 2 || r.Columns[0].Key != "item" || r.Columns[1].Key != "sku" {
			t.Errorf("%s: leading columns are %v, want Item then SKU", c.name, r.Columns)
		}
		for i, link := range r.Links {
			if link == "" {
				t.Errorf("%s: row %d does not lead to its item", c.name, i)
			}
		}
	}
}

func TestProfitTakesACategoryAndSaysSoInItsSettings(t *testing.T) {
	t.Parallel()
	s := newShop(t, "Cola")
	if !mustDef(t, Profit).HasCategory {
		t.Fatal("the profit report has no category filter")
	}
	p := window()
	p.Group, p.Category = "item", "Drinks"
	r, err := Run(t.Context(), s.purchases, mustDef(t, Profit), p)
	if err != nil {
		t.Fatal(err)
	}
	checkRows(t, r, []string{"Cola | COLA | 1 | 6 | $ 48.00 | $ 30.00 | $ 18.00 | 37.5%"}, "– | – | 1 | 6 | $ 48.00 | $ 30.00 | $ 18.00 | 37.5%")
	if last := r.Settings[len(r.Settings)-1]; last != [2]string{"Category", "Drinks"} {
		t.Errorf("settings = %v", r.Settings)
	}
	params, errs := parse(t, mustDef(t, Profit), "category=+Drinks+", time.Now(), time.UTC)
	if len(errs) > 0 || params.Category != " Drinks " {
		t.Errorf("category parsed as %q with errors %v", params.Category, errs)
	}
}

func TestANegativeFigureStaysAPlainHyphenNumberInTheDocument(t *testing.T) {
	t.Parallel()
	r := Result{
		Def:     Def{Title: "T"},
		Columns: []Column{{"money", "Money", Money}, {"qty", "Quantity", Quantity}, {"margin", "Margin", Percent}},
		Rows:    [][]Cell{{num(Money, -450), num(Quantity, -3), num(Percent, -125)}},
		Totals:  []Cell{num(Money, -450), num(Quantity, -3), num(Percent, -125)},
	}
	doc, err := r.Document(usd, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := []any{tabular.Decimal("-4.50"), int64(-3), tabular.Decimal("-12.5")}
	if !reflect.DeepEqual(doc.Sheet.Rows[0], want) {
		t.Errorf("row = %#v, want %#v", doc.Sheet.Rows[0], want)
	}
	for _, tot := range doc.Totals {
		if !strings.HasPrefix(tot[1], "-") || strings.Contains(tot[1], "−") {
			t.Errorf("total %v is not a plain hyphen number", tot)
		}
	}
}

func TestParseParamsReadsGroupAndCategoryExactly(t *testing.T) {
	t.Parallel()
	loc := time.UTC
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, loc)
	if _, errs := parse(t, mustDef(t, Profit), "group=+day", now, loc); len(errs) != 1 || errs[0].Param != "group" {
		t.Errorf("a group with a space: errors = %v, want one for group", errs)
	}
	p, errs := parse(t, mustDef(t, Profit), "group=", now, loc)
	if errs != nil || p.Group != mustDef(t, Profit).DefaultGroup() {
		t.Errorf("an empty group = %q, %v; want the default", p.Group, errs)
	}
}
