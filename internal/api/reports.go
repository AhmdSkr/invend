package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/problem"
	"github.com/AhmdSkr/invend/internal/report"
	"github.com/AhmdSkr/invend/internal/tabular"
)

var (
	errNoReport  = &problem.Problem{Status: http.StatusNotFound, Detail: "There is no such report."}
	errBadFormat = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "format must be csv or xlsx, given once.",
		Fields: []problem.Field{{Pointer: "/format", Detail: "must be csv or xlsx, given once"}},
	}
	errNarrowPeriod = &problem.Problem{
		Status: http.StatusUnprocessableEntity,
		Detail: "The report has more rows than a file holds; narrow the period or add a filter.",
	}
	errTooManyItems = &problem.Problem{
		Status: http.StatusUnprocessableEntity,
		Detail: "There are more items than a file holds.",
	}
	errTooManyLines = &problem.Problem{
		Status: http.StatusUnprocessableEntity,
		Detail: "There are more lines than a file holds; narrow the period.",
	}
)

// atPointer answers p's refusal again with its parameter named, as a body's
// field is.
func atPointer(p *problem.Problem, param string) *problem.Problem {
	return &problem.Problem{
		Status: p.Status,
		Detail: p.Detail,
		Fields: []problem.Field{{Pointer: "/" + param, Detail: p.Detail}},
	}
}

// reportRow is a row, or the totals, as a JSON object whose members keep the
// order of the report's columns.
type reportRow struct {
	columns []report.Column
	cells   []report.Cell
	cur     currency.Currency
}

func (r reportRow) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, c := range r.columns {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(c.Key)
		if err != nil {
			return nil, err
		}
		val, err := json.Marshal(report.JSONValue(r.cells[i], r.cur))
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(val)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// reportSettingsBody is what the report was run with. From and To are absent
// for a report with no period.
type reportSettingsBody struct {
	Report   string `json:"report"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Group    string `json:"group,omitempty"`
	Category string `json:"category,omitempty"`
	Search   string `json:"search,omitempty"`
}

// reportBody is one page of a report's rows with its settings and totals.
type reportBody struct {
	Settings reportSettingsBody `json:"settings"`
	Totals   reportRow          `json:"totals"`
	Items    []reportRow        `json:"items"`
	Next     string             `json:"next,omitempty"`
}

// reportCurrency is the stored currency, or one with no decimals before it is
// set, when every amount is 0.
func (a *api) reportCurrency(r *http.Request) (currency.Currency, error) {
	cur, err := a.currency(r.Context())
	if err != nil || cur == nil {
		return currency.Currency{}, err
	}
	return *cur, nil
}

// readFormat reads format from q: the file format asked for, or false for
// none. One that is not csv or xlsx, or given twice, is a 400 problem.
func readFormat(q url.Values) (tabular.Format, bool, error) {
	values, ok := q["format"]
	if !ok {
		return tabular.Format{}, false, nil
	}
	if len(values) != 1 {
		return tabular.Format{}, false, errBadFormat
	}
	for _, f := range tabular.Formats {
		if values[0] == f.Ext {
			return f, true, nil
		}
	}
	return tabular.Format{}, false, errBadFormat
}

// givenOnce refuses a query that holds any of params more than once, as a 400
// naming the first such parameter.
func givenOnce(q url.Values, params ...string) error {
	for _, name := range params {
		if len(q[name]) > 1 {
			return &problem.Problem{
				Status: http.StatusBadRequest,
				Detail: name + " must be given once.",
				Fields: []problem.Field{{Pointer: "/" + name, Detail: "must be given once"}},
			}
		}
	}
	return nil
}

// reportParams are the query parameters a report or the lines export reads,
// the file format and time zone included.
var reportParams = []string{"from", "to", "group", "category", "search", "tz", "format"}

// readReportParams reads the period and filters of def from q, in loc.
func readReportParams(def report.Def, q url.Values, loc *time.Location) (report.Params, error) {
	params, faults := report.ParseParams(def, q, time.Now(), loc)
	if len(faults) == 0 {
		return params, nil
	}
	fields := make([]problem.Field, len(faults))
	for i, f := range faults {
		fields[i] = problem.Field{Pointer: "/" + f.Param, Detail: f.Detail}
	}
	return report.Params{}, &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "Some query parameters can't be used; errors says which and why.",
		Fields: fields,
	}
}

// readZone reads tz as readTimeZone does, a refusal naming the parameter.
func readZone(q url.Values) (*time.Location, error) {
	loc, err := readTimeZone(q)
	if err != nil {
		return nil, atPointer(errBadTimeZone, "tz")
	}
	return loc, nil
}

// getReport answers a report: a page of its rows as JSON, or the whole of it
// as a file when format is given.
func (a *api) getReport(w http.ResponseWriter, r *http.Request) error {
	def, ok := report.Lookup(r.PathValue("name"))
	if !ok {
		return errNoReport
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return errBadQuery
	}
	if err := givenOnce(q, reportParams...); err != nil {
		return err
	}
	format, isFile, err := readFormat(q)
	if err != nil {
		return err
	}
	loc, err := readZone(q)
	if err != nil {
		return err
	}
	params, err := readReportParams(def, q, loc)
	if err != nil {
		return err
	}
	var offset int64
	limit := defaultLimit
	if !isFile {
		var cursor string
		var hasCursor bool
		if limit, cursor, hasCursor, err = readLimitAndCursor(r); err != nil {
			switch err {
			case errBadLimit:
				err = atPointer(errBadLimit, "limit")
			case errBadCursor:
				err = atPointer(errBadCursor, "cursor")
			}
			return err
		}
		if hasCursor {
			var ok bool
			if offset, ok = decodeCursor(cursor); !ok {
				return atPointer(errBadCursor, "cursor")
			}
		}
	}
	cur, err := a.reportCurrency(r)
	if err != nil {
		return err
	}
	res, err := report.Run(r.Context(), a.o.Purchases, def, params)
	if err != nil {
		return err
	}
	if isFile {
		now := time.Now()
		doc, err := res.Document(cur, now)
		if errors.Is(err, tabular.ErrTooManyRows) {
			return errNarrowPeriod
		}
		if err != nil {
			return err
		}
		return writeFile(w, format, res.FileName(format.Ext), doc)
	}
	return writeJSON(w, newReportBody(r, res, cur, int(min(offset, int64(len(res.Rows)))), limit))
}

// newReportBody shows the rows of res from offset on, at most limit of them.
func newReportBody(r *http.Request, res report.Result, cur currency.Currency, offset, limit int) reportBody {
	settings := reportSettingsBody{
		Report: string(res.Def.Name), Group: res.Params.Group,
		Category: res.Params.Category, Search: res.Params.Search,
	}
	if res.Def.HasPeriod {
		settings.From, settings.To = res.Params.From.Format("2006-01-02"), res.Params.To.Format("2006-01-02")
	}
	end := min(offset+limit+1, len(res.Rows))
	window := make([]reportRow, 0, end-offset)
	for _, cells := range res.Rows[offset:end] {
		window = append(window, reportRow{columns: res.Columns, cells: cells, cur: cur})
	}
	p := newPageBy(r, limit, window, func(reportRow) string { return encodeCursor(int64(offset + limit)) })
	return reportBody{
		Settings: settings,
		Totals:   reportRow{columns: res.Columns, cells: res.Totals, cur: cur},
		Items:    p.Items,
		Next:     p.Next,
	}
}

// writeFile sends doc in format as a download named name. The file is made
// whole first, so a failure is still a problem.
func writeFile(w http.ResponseWriter, format tabular.Format, name string, doc tabular.Document) error {
	var buf bytes.Buffer
	if err := tabular.Write(&buf, format, doc); err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", format.ContentType)
	h.Set("Content-Disposition", "attachment; filename=\""+name+"\"")
	w.WriteHeader(http.StatusOK)
	// A failed write means the client has gone, so there is nobody to tell.
	_, _ = w.Write(buf.Bytes())
	return nil
}

// readExportFormat is readFormat for a download, csv when none is given.
func readExportFormat(q url.Values) (tabular.Format, error) {
	f, ok, err := readFormat(q)
	if err != nil {
		return tabular.Format{}, err
	}
	if !ok {
		return tabular.CSV, nil
	}
	return f, nil
}

// exportItems answers every item, archived ones too, as a file.
func (a *api) exportItems(w http.ResponseWriter, r *http.Request) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return errBadQuery
	}
	if err := givenOnce(q, "format"); err != nil {
		return err
	}
	format, err := readExportFormat(q)
	if err != nil {
		return err
	}
	cur, err := a.reportCurrency(r)
	if err != nil {
		return err
	}
	items, err := a.o.Items.ExportItems(r.Context())
	if errors.Is(err, catalog.ErrTooMany) {
		return errTooManyItems
	}
	if err != nil {
		return err
	}
	now := time.Now()
	doc, err := report.ItemsDocument(items, cur, now)
	if errors.Is(err, tabular.ErrTooManyRows) {
		return errTooManyItems
	}
	if err != nil {
		return err
	}
	return writeFile(w, format, tabular.FileName("items", time.Time{}, time.Time{}, format.Ext), doc)
}

// exportLines answers every line of the documents of a period, the last 30
// days when none is given, as a file.
func (a *api) exportLines(w http.ResponseWriter, r *http.Request) error {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return errBadQuery
	}
	if err := givenOnce(q, reportParams...); err != nil {
		return err
	}
	format, err := readExportFormat(q)
	if err != nil {
		return err
	}
	loc, err := readZone(q)
	if err != nil {
		return err
	}
	params, err := readReportParams(report.ExportDef, q, loc)
	if err != nil {
		return err
	}
	cur, err := a.reportCurrency(r)
	if err != nil {
		return err
	}
	period := params.Period()
	lines, err := a.o.Purchases.ExportLines(r.Context(), ledger.ExportLinesQuery{From: period.From, To: period.To})
	if errors.Is(err, ledger.ErrTooManyRows) {
		return errTooManyLines
	}
	if err != nil {
		return err
	}
	doc, err := report.LinesDocument(lines, params.From, params.To, cur, time.Now())
	if errors.Is(err, tabular.ErrTooManyRows) {
		return errTooManyLines
	}
	if err != nil {
		return err
	}
	return writeFile(w, format, tabular.FileName("lines", params.From, params.To, format.Ext), doc)
}
