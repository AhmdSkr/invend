package report

import (
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/tabular"
)

// enDash stands for a value that is not there.
const enDash = "–"

// Format words a cell for a page: money with the currency's symbol, a signed
// quantity with a leading + as the item ledger writes it, a percent as 37.5%,
// a day as 2 Jan 2006, a moment with its time, and an absent cell as an en
// dash.
func (r Result) Format(c Cell, cur currency.Currency) string {
	if c.Absent {
		return enDash
	}
	switch c.Kind {
	case Money:
		return currency.DefaultSymbol(cur.Code) + " " + cur.Display(c.Int)
	case Count:
		return strconv.FormatInt(c.Int, 10)
	case Quantity:
		if c.Int == 0 {
			return "0"
		}
		return signed(c.Int)
	case Percent:
		return percentText(c.Int) + "%"
	case Day:
		return c.Time.Format("2 Jan 2006")
	case Moment:
		return c.Time.Format("2 Jan 2006, 15:04 MST")
	}
	return c.Text
}

func signed(n int64) string {
	if n > 0 {
		return "+" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// plain words a cell as a file does: no symbol, no sign, no grouping.
func plain(c Cell, cur currency.Currency) string {
	switch {
	case c.Absent:
		return ""
	case c.Kind == Money:
		return cur.Format(c.Int)
	case c.Kind == Count || c.Kind == Quantity:
		return strconv.FormatInt(c.Int, 10)
	case c.Kind == Percent:
		return percentText(c.Int)
	case c.Kind == Day:
		return c.Time.Format(dayLayout)
	case c.Kind == Moment:
		return c.Time.UTC().Format(time.RFC3339)
	}
	return c.Text
}

// value is a cell as the document writes it.
func value(c Cell, cur currency.Currency) any {
	if c.Absent {
		return nil
	}
	switch c.Kind {
	case Money:
		return tabular.Decimal(cur.Format(c.Int))
	case Count, Quantity:
		return c.Int
	case Percent:
		return tabular.Decimal(percentText(c.Int))
	case Day:
		return tabular.Day(c.Time)
	case Moment:
		return c.Time
	}
	return c.Text
}

// FileName is the download name of the report in the given format extension,
// such as profit-2026-12-01-2026-12-15.csv; a report with no period has no
// dates.
func (r Result) FileName(ext string) string {
	return tabular.FileName(string(r.Def.Name), r.Params.From, r.Params.To, ext)
}

// Document is the report ready to write, with the settings, then when it was
// made and in what currency, and a total for each column that has one. It
// returns tabular.ErrTooManyRows, and nothing else, for more rows than a sheet
// can hold.
func (r Result) Document(cur currency.Currency, generated time.Time) (tabular.Document, error) {
	if len(r.Rows) > tabular.MaxRows {
		return tabular.Document{}, tabular.ErrTooManyRows
	}
	settings := append(append([][2]string(nil), r.Settings...),
		[2]string{"Generated", generated.UTC().Format(time.RFC3339)},
		[2]string{"Currency", cur.Code})
	var totals [][2]string
	for i, c := range r.Totals {
		if !c.Absent && i < len(r.Columns) {
			totals = append(totals, [2]string{"Total " + r.Columns[i].Label, plain(c, cur)})
		}
	}
	cols := make([]tabular.Column, len(r.Columns))
	for i, c := range r.Columns {
		cols[i] = tabular.Column{Key: c.Key, Label: c.Label}
	}
	rows := make([][]any, len(r.Rows))
	for i, row := range r.Rows {
		out := make([]any, len(row))
		for j, c := range row {
			out[j] = value(c, cur)
		}
		rows[i] = out
	}
	return tabular.Document{
		Title: r.Def.Title, Generated: generated, Settings: settings, Totals: totals,
		Sheet: tabular.Sheet{Name: r.Def.Title, Columns: cols, Rows: rows},
	}, nil
}
