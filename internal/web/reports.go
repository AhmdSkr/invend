package web

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/report"
	"github.com/AhmdSkr/invend/internal/tabular"
)

// reportsPath is the reports index.
const reportsPath = "/reports"

// printRowLimit is the most rows a print view holds. Only tests change it.
var printRowLimit = report.PrintLimit

// reportTable is the name of a report's paged table.
const reportTable = "report"

const (
	reportTooManyRows  = "This report has too many rows for a file. Narrow the period or the filters and try again."
	exportTooManyItems = "There are too many items for one file."
	exportTooManyLines = "There are too many lines for one file. Narrow the period and try again."
)

// reportsPage is the index of the reports and the downloads. From and To are
// the days the lines download starts with.
type reportsPage struct {
	viewer
	Defs     []report.Def
	From, To string
	// Zone is the time zone the default period is counted in.
	Zone string
}

func (reportsPage) templateName() string { return "reports" }
func (reportsPage) Title() string        { return "Reports" }
func (reportsPage) Section() string      { return "reports" }

// reportCell is one cell as shown.
type reportCell struct {
	Text    string
	IsRight bool
	// IsNegative says the figure is below zero, which the page shows in the
	// error colour with a true minus sign.
	IsNegative bool
}

// reportRow is one row of the table, with the page its first cell leads to,
// empty for none.
type reportRow struct {
	Cells []reportCell
	Href  string
}

// reportColumn is a column heading.
type reportColumn struct {
	Label   string
	IsRight bool
}

// presetLink is a quick period.
type presetLink struct {
	Label, Href string
	IsCurrent   bool
}

// groupChoice is one grouping the group select offers.
type groupChoice struct {
	Value, Label string
	IsSelected   bool
}

// reportPage is one report, a page of its table and the form that sets it.
type reportPage struct {
	viewer
	Def                  report.Def
	From, To             string
	Category, Search     string
	Groups               []groupChoice
	Presets              []presetLink
	Errors               []report.FieldError
	Settings             [][2]string
	Zone                 string
	Columns              []reportColumn
	Rows                 []reportRow
	Totals               []reportCell
	Pager                pager
	CSVHref, XLSXHref    string
	PrintHref, BackHref  string
	IsFragment           bool
	Empty                string
	Cut, Shown, RowCount int
	Group                string
}

func (reportPage) templateName() string { return "report" }
func (p reportPage) Title() string      { return p.Def.Title }
func (reportPage) Section() string      { return "reports" }

// HasTable says the report ran, so there is a table to show.
func (p reportPage) HasTable() bool { return len(p.Errors) == 0 }

// HasSalesNote says the totals row needs its note: on the profit report by
// item or by category, a sale of several lines is counted once in the
// totals, so its count can be less than the rows add up to.
func (p reportPage) HasSalesNote() bool {
	return p.Def.Name == report.Profit && (p.Group == "item" || p.Group == "category")
}

// reportPrintPage is a report laid out for paper, without the app around it.
type reportPrintPage struct {
	reportPage
}

func (reportPrintPage) templateName() string { return "report-print" }

// zoneCurrency is the stored currency, or US dollars while none is set, when
// every amount is nothing anyway.
func (p prices) zoneCurrency() currency.Currency {
	if p.setting != nil {
		return p.setting.Currency
	}
	c, _ := currency.Lookup("USD")
	return c
}

func (s *site) reportsIndex(w http.ResponseWriter, r *http.Request) {
	zone := readerZone(r)
	today := time.Now().In(zone)
	s.show(w, r, http.StatusOK, reportsPage{
		viewer: viewerOf(r.Context()),
		Zone:   zone.String(),
		Defs:   report.Defs(),
		From:   today.AddDate(0, 0, -29).Format("2006-01-02"),
		To:     today.Format("2006-01-02"),
	})
}

// reportRun is a report read for a request.
type reportRun struct {
	def    report.Def
	result report.Result
	errs   []report.FieldError
	prices prices
	zone   *time.Location
	query  url.Values
}

// readReport reads the parameters of the report in the path and, when they are
// good, runs it. It answers 404 for a report that does not exist, and returns
// false then or on a failure.
func (s *site) readReport(w http.ResponseWriter, r *http.Request, name string) (reportRun, bool) {
	def, ok := report.Lookup(name)
	if !ok {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return reportRun{}, false
	}
	run := reportRun{def: def, zone: readerZone(r), query: r.URL.Query()}
	var err error
	if run.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return reportRun{}, false
	}
	params, errs := report.ParseParams(def, run.query, time.Now(), run.zone)
	if len(errs) > 0 {
		run.errs = errs
		return run, true
	}
	if run.result, err = report.Run(r.Context(), s.purchases, def, params); err != nil {
		s.fail(w, r, err)
		return reportRun{}, false
	}
	return run, true
}

// reportQuery is the query a link to the same report with other output
// carries: every parameter but the page.
func reportQuery(q url.Values) string {
	q = cleanQuery(q)
	q.Del(pageParam(reportTable))
	return q.Encode()
}

func cloneQuery(q url.Values) url.Values {
	out := make(url.Values, len(q))
	for k, v := range q {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// cleanQuery is a copy of q without its empty parameters.
func cleanQuery(q url.Values) url.Values {
	out := cloneQuery(q)
	dropEmpty(out)
	return out
}

func withQuery(path, query string) string {
	if query == "" {
		return path
	}
	return path + "?" + query
}

// fill puts the report's form, links and settings into a page.
func (run reportRun) fill(r *http.Request) reportPage {
	p := reportPage{
		viewer: viewerOf(r.Context()),
		Def:    run.def,
		Errors: run.errs,
		Zone:   run.zone.String(),
	}
	q := cleanQuery(run.query)
	p.From, p.To = strings.TrimSpace(q.Get("from")), strings.TrimSpace(q.Get("to"))
	p.Category, p.Search = strings.TrimSpace(q.Get("category")), strings.TrimSpace(q.Get("search"))
	group := strings.TrimSpace(q.Get("group"))
	for _, e := range run.errs {
		// What could not be read is not put back in the date field.
		switch e.Param {
		case "from":
			p.From = ""
		case "to":
			p.To = ""
		}
	}
	if len(run.errs) == 0 {
		prm := run.result.Params
		if run.def.HasPeriod {
			p.From, p.To = prm.From.Format("2006-01-02"), prm.To.Format("2006-01-02")
		}
		group = prm.Group
	}
	if group == "" {
		group = run.def.DefaultGroup()
	}
	p.Group = group
	if len(run.def.Groups) > 1 {
		for _, g := range run.def.Groups {
			p.Groups = append(p.Groups, groupChoice{Value: g, Label: strings.ToUpper(g[:1]) + g[1:], IsSelected: g == group})
		}
	}
	base := reportsPath + "/" + string(run.def.Name)
	if run.def.HasPeriod {
		for _, pr := range report.Presets(time.Now(), run.zone) {
			pq := cloneQuery(q)
			pq.Del(pageParam(reportTable))
			pq.Set("from", pr.From.Format("2006-01-02"))
			pq.Set("to", pr.To.Format("2006-01-02"))
			p.Presets = append(p.Presets, presetLink{
				Label: pr.Label, Href: withQuery(base, pq.Encode()),
				IsCurrent: p.From == pq.Get("from") && p.To == pq.Get("to"),
			})
		}
	}
	qs := reportQuery(q)
	p.CSVHref = withQuery(base+".csv", qs)
	p.XLSXHref = withQuery(base+".xlsx", qs)
	p.PrintHref = withQuery(base+"/print", qs)
	p.BackHref = withQuery(base, qs)
	return p
}

// minusSign is the true minus sign that negative figures show on a page; the
// files keep the plain hyphen.
const minusSign = "\u2212"

// cell words one cell of the result. Money is the amount alone: its column
// heading names the currency, as the other tables do.
func (run reportRun) cell(c report.Cell) reportCell {
	cur := run.prices.zoneCurrency()
	text := ""
	if c.Kind == report.Money && !c.Absent {
		text = cur.Display(c.Int)
	} else {
		text = run.result.Format(c, cur)
	}
	cell := reportCell{Text: text, IsRight: c.Kind != report.Text && c.Kind != report.Day}
	switch c.Kind {
	case report.Count, report.Money, report.Quantity, report.Percent:
		if !c.Absent && c.Int < 0 {
			// Only money and margin are red: a column of units that are always
			// negative, such as stock sold, would be red on every row.
			cell.IsNegative = c.Kind == report.Money || c.Kind == report.Percent
			cell.Text = minusSign + strings.TrimPrefix(text, "-")
		}
	}
	return cell
}

func (run reportRun) columns() []reportColumn {
	out := make([]reportColumn, len(run.result.Columns))
	for i, c := range run.result.Columns {
		label := c.Label
		if code := run.prices.CurrencyCode(); c.Kind == report.Money && code != "" {
			label += " (" + code + ")"
		}
		out[i] = reportColumn{Label: label, IsRight: c.Kind != report.Text && c.Kind != report.Day}
	}
	return out
}

func (run reportRun) rows(rows [][]report.Cell, links []string) []reportRow {
	out := make([]reportRow, len(rows))
	for i, row := range rows {
		out[i].Cells = make([]reportCell, len(row))
		for j, c := range row {
			out[i].Cells[j] = run.cell(c)
		}
		if i < len(links) {
			out[i].Href = links[i]
		}
	}
	return out
}

func (run reportRun) totals() []reportCell {
	out := make([]reportCell, len(run.result.Totals))
	for i, c := range run.result.Totals {
		out[i] = run.cell(c)
	}
	return out
}

// emptyWords says nothing happened, or "" when something did: every total
// that has a value is zero. A report by day lists every day, so its rows
// alone do not tell. With a category or a search set it says nothing matches.
func (run reportRun) emptyWords() string {
	switch run.result.Params.Group {
	case "day", "week", "month":
	default:
		if len(run.result.Rows) > 0 {
			return ""
		}
	}
	for _, c := range run.result.Totals {
		if !c.Absent && c.Int != 0 {
			return ""
		}
	}
	if run.result.Params.Category != "" || run.result.Params.Search != "" {
		return "Nothing matches these filters."
	}
	if run.def.HasPeriod {
		return "There are no documents in this period."
	}
	return "There is no stock to show."
}

// showReport shows the report in the path, a page of its table at a time, or
// the file of it when the name ends in .csv or .xlsx.
func (s *site) showReport(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		format, ok := tabular.Lookup(name[i+1:])
		if !ok {
			s.renderError(w, r, http.StatusNotFound, noSuchPage)
			return
		}
		s.downloadReport(w, r, name[:i], format)
		return
	}
	run, ok := s.readReport(w, r, name)
	if !ok {
		return
	}
	p := run.fill(r)
	p.IsFragment = wantsTable(r, reportTable)
	if len(run.errs) == 0 {
		p.Settings = run.result.Settings
		p.Columns = run.columns()
		page := requestedPage(r, reportTable)
		rows, links, _, _ := report.Page(run.result.Rows, run.result.Links, page, tablePageSize)
		p.Rows = run.rows(rows, links)
		p.Totals = run.totals()
		p.Pager = newPager(r, reportTable, len(run.result.Rows))
		p.Empty = run.emptyWords()
	}
	s.showTables(w, r, http.StatusOK, p, reportTable)
}

// printReport shows the whole report for paper, cut at printRowLimit rows.
func (s *site) printReport(w http.ResponseWriter, r *http.Request) {
	run, ok := s.readReport(w, r, r.PathValue("name"))
	if !ok {
		return
	}
	p := run.fill(r)
	if len(run.errs) == 0 {
		p.Settings = run.result.Settings
		p.Columns = run.columns()
		rows, links := run.result.Rows, run.result.Links
		p.RowCount = len(rows)
		if len(rows) > printRowLimit {
			rows = rows[:printRowLimit]
			if len(links) > printRowLimit {
				links = links[:printRowLimit]
			}
			p.Cut = printRowLimit
		}
		p.Shown = len(rows)
		p.Rows = run.rows(rows, links)
		p.Totals = run.totals()
		p.Empty = run.emptyWords()
	}
	s.show(w, r, http.StatusOK, reportPrintPage{p})
}

// fieldErrorWords is what a refused parameter says, for the error page.
func fieldErrorWords(errs []report.FieldError) string {
	words := make([]string, len(errs))
	for i, e := range errs {
		words[i] = strings.ToUpper(e.Param[:1]) + e.Param[1:] + ": " + e.Detail + "."
	}
	return strings.Join(words, " ")
}

func (s *site) downloadReport(w http.ResponseWriter, r *http.Request, name string, format tabular.Format) {
	run, ok := s.readReport(w, r, name)
	if !ok {
		return
	}
	if len(run.errs) > 0 {
		s.renderErrorBack(w, r, http.StatusBadRequest, fieldErrorWords(run.errs), "Back to the report", withQuery(reportsPath+"/"+name, reportQuery(run.query)))
		return
	}
	doc, err := run.result.Document(run.prices.zoneCurrency(), time.Now())
	if errors.Is(err, tabular.ErrTooManyRows) {
		s.renderErrorBack(w, r, http.StatusUnprocessableEntity, reportTooManyRows, "Back to the report", withQuery(reportsPath+"/"+name, reportQuery(run.query)))
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.sendFile(w, r, format, run.result.FileName(format.Ext), doc)
}

// sendFile writes doc whole, so a failure sends an error page and no half a
// file.
func (s *site) sendFile(w http.ResponseWriter, r *http.Request, format tabular.Format, name string, doc tabular.Document) {
	var buf bytes.Buffer
	if err := tabular.Write(&buf, format, doc); err != nil {
		if errors.Is(err, tabular.ErrTooManyRows) {
			s.renderErrorBack(w, r, http.StatusUnprocessableEntity, reportTooManyRows, "Back to reports", reportsPath)
			return
		}
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", format.ContentType)
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	h.Set("Cache-Control", "no-store")
	_, _ = buf.WriteTo(w)
}

// downloadItems sends every item as a CSV file.
func (s *site) downloadItems(w http.ResponseWriter, r *http.Request) {
	p, _, err := s.readPrices(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.items.ExportItems(r.Context())
	if errors.Is(err, catalog.ErrTooMany) {
		s.renderErrorBack(w, r, http.StatusUnprocessableEntity, exportTooManyItems, "Back to reports", reportsPath)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	doc, err := report.ItemsDocument(items, p.zoneCurrency(), time.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.sendFile(w, r, tabular.CSV, tabular.FileName("items", time.Time{}, time.Time{}, tabular.CSV.Ext), doc)
}

// downloadLines sends every line of the documents of a period as a CSV file.
func (s *site) downloadLines(w http.ResponseWriter, r *http.Request) {
	p, _, err := s.readPrices(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	zone := readerZone(r)
	params, errs := report.ParseParams(report.Def{HasPeriod: true}, r.URL.Query(), time.Now(), zone)
	if len(errs) > 0 {
		s.renderErrorBack(w, r, http.StatusBadRequest, fieldErrorWords(errs), "Back to reports", reportsPath)
		return
	}
	period := params.Period()
	lines, err := s.purchases.ExportLines(r.Context(), ledger.ExportLinesQuery{From: period.From, To: period.To})
	if errors.Is(err, ledger.ErrTooManyRows) {
		s.renderErrorBack(w, r, http.StatusUnprocessableEntity, exportTooManyLines, "Back to reports", reportsPath)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	doc, err := report.LinesDocument(lines, params.From, params.To, p.zoneCurrency(), time.Now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.sendFile(w, r, tabular.CSV, tabular.FileName("lines", params.From, params.To, tabular.CSV.Ext), doc)
}
