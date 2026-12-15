package report

import (
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/tabular"
)

// ExportDef describes the period the lines download is read with: the same
// days, default and limits as a report's, and nothing else.
var ExportDef = Def{Name: "lines", Title: "Lines", HasPeriod: true}

// JSONValue is a cell as a JSON body shows it: money as a decimal string in the
// currency's decimals, a count or quantity as a number, a percent as a decimal
// string with one decimal, a day as YYYY-MM-DD, a moment as RFC 3339 in UTC,
// text as it is and an absent cell as nil.
func JSONValue(c Cell, cur currency.Currency) any {
	switch {
	case c.Absent:
		return nil
	case c.Kind == Count || c.Kind == Quantity:
		return c.Int
	}
	return plain(c, cur)
}

// ItemsDocument is every item, one row each, ready to write. It returns
// tabular.ErrTooManyRows, and nothing else, for more items than a sheet can
// hold.
func ItemsDocument(items []catalog.ExportItem, cur currency.Currency, generated time.Time) (tabular.Document, error) {
	if len(items) > tabular.MaxRows {
		return tabular.Document{}, tabular.ErrTooManyRows
	}
	rows := make([][]any, len(items))
	for i, it := range items {
		var price, threshold, archived any
		if it.SellingPrice != nil {
			price = tabular.Decimal(cur.Format(*it.SellingPrice))
		}
		if it.LowStockThreshold != nil {
			threshold = *it.LowStockThreshold
		}
		if it.ArchivedAt != nil {
			archived = tabular.Day(it.ArchivedAt.UTC())
		}
		rows[i] = []any{
			it.ID, it.SKU, it.Name, it.Description, it.Unit, it.Category, strings.Join(it.Tags, "; "),
			price, it.Currency, threshold, archived, it.CreatedAt, it.UpdatedAt,
			it.Stock, tabular.Decimal(cur.Format(it.StockValue)),
		}
	}
	return tabular.Document{
		Title: "Items", Generated: generated,
		Settings: exportSettings(cur, generated),
		Sheet: tabular.Sheet{Name: "Items", Columns: []tabular.Column{
			{Key: "id", Label: "ID"}, {Key: "sku", Label: "SKU"}, {Key: "name", Label: "Name"},
			{Key: "description", Label: "Description"}, {Key: "unit", Label: "Unit"},
			{Key: "category", Label: "Category"}, {Key: "tags", Label: "Tags"},
			{Key: "selling_price", Label: "Selling price"}, {Key: "currency", Label: "Currency"},
			{Key: "low_stock_threshold", Label: "Low-stock threshold"}, {Key: "archived", Label: "Archived"},
			{Key: "created", Label: "Created"}, {Key: "updated", Label: "Updated"},
			{Key: "stock", Label: "Stock"}, {Key: "stock_value", Label: "Stock value"},
		}, Rows: rows},
	}, nil
}

// LinesDocument is every line of the documents in the days from to to, both
// included, one row each, ready to write. It returns tabular.ErrTooManyRows,
// and nothing else, for more lines than a sheet can hold.
func LinesDocument(lines ledger.ExportLines, from, to time.Time, cur currency.Currency, generated time.Time) (tabular.Document, error) {
	if len(lines) > tabular.MaxRows {
		return tabular.Document{}, tabular.ErrTooManyRows
	}
	rows := make([][]any, len(lines))
	for i, l := range lines {
		var expected, unit any
		if l.Expected != nil {
			expected = *l.Expected
		}
		if l.UnitAmount != nil {
			unit = tabular.Decimal(cur.Format(*l.UnitAmount))
		}
		voided := "no"
		if l.Voided {
			voided = "yes"
		}
		rows[i] = []any{
			l.Kind, l.DocumentID, l.LineNo, l.Date, l.SKU, l.Name, l.Quantity, expected, unit,
			tabular.Decimal(cur.Format(l.Total)), voided,
		}
	}
	settings := append([][2]string{{"Period", from.Format(dayLayout) + " – " + to.Format(dayLayout)}},
		exportSettings(cur, generated)...)
	return tabular.Document{
		Title: "Lines", Generated: generated, Settings: settings,
		Sheet: tabular.Sheet{Name: "Lines", Columns: []tabular.Column{
			{Key: "kind", Label: "Kind"}, {Key: "document", Label: "Document"}, {Key: "line", Label: "Line"},
			{Key: "date", Label: "Date"}, {Key: "sku", Label: "SKU"}, {Key: "item", Label: "Item"},
			{Key: "quantity", Label: "Quantity"}, {Key: "expected", Label: "Expected"},
			{Key: "unit_amount", Label: "Unit amount"}, {Key: "line_total", Label: "Line total"},
			{Key: "voided", Label: "Voided"},
		}, Rows: rows},
	}, nil
}

func exportSettings(cur currency.Currency, generated time.Time) [][2]string {
	return [][2]string{
		{"Generated", generated.UTC().Format(time.RFC3339)},
		{"Currency", cur.Code},
	}
}
