package report

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/tabular"
)

func TestJSONValueWordsEachKindForAnApiBody(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 3, 20, 0, 0, 0, zone(t, "Asia/Tokyo"))
	tests := []struct {
		name string
		cell Cell
		want any
	}{
		{"money", num(Money, 1250), "12.50"},
		{"negative money", num(Money, -5), "-0.05"},
		{"count", num(Count, 7), int64(7)},
		{"quantity", num(Quantity, -3), int64(-3)},
		{"percent", num(Percent, 375), "37.5"},
		{"day", day(at), "2026-12-03"},
		{"moment", Cell{Kind: Moment, Time: at}, "2026-12-03T11:00:00Z"},
		{"text", text("Cola"), "Cola"},
		{"absent", absent(Percent), nil},
	}
	for _, tt := range tests {
		if got := JSONValue(tt.cell, usd); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s = %#v, want %#v", tt.name, got, tt.want)
		}
	}
}

func TestItemsDocumentHasOneRowPerItemWithEveryColumn(t *testing.T) {
	t.Parallel()
	price, threshold := int64(800), int64(5)
	archived := time.Date(2026, 11, 2, 23, 0, 0, 0, time.UTC)
	created := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	items := []catalog.ExportItem{
		{ID: 1, SKU: "C-1", Name: "=1+1", Description: "Fizzy", Unit: "pcs", Category: "Drinks",
			Tags: []string{"cold", "sweet"}, SellingPrice: &price, Currency: "USD", LowStockThreshold: &threshold,
			CreatedAt: created, UpdatedAt: created, Stock: 4, StockValue: 2000},
		{ID: 2, SKU: "C-2", Name: "Old", Unit: "pcs", ArchivedAt: &archived, CreatedAt: created, UpdatedAt: created},
	}
	doc, err := ItemsDocument(items, usd, created)
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, c := range doc.Sheet.Columns {
		labels = append(labels, c.Label)
	}
	wantLabels := []string{"ID", "SKU", "Name", "Description", "Unit", "Category", "Tags", "Selling price", "Currency",
		"Low-stock threshold", "Archived", "Created", "Updated", "Stock", "Stock value"}
	if !reflect.DeepEqual(labels, wantLabels) {
		t.Errorf("columns = %v, want %v", labels, wantLabels)
	}
	want := [][]any{
		{int64(1), "C-1", "=1+1", "Fizzy", "pcs", "Drinks", "cold; sweet", tabular.Decimal("8.00"), "USD", int64(5), nil,
			created, created, int64(4), tabular.Decimal("20.00")},
		{int64(2), "C-2", "Old", "", "pcs", "", "", nil, "", nil, tabular.Day(archived), created, created, int64(0), tabular.Decimal("0.00")},
	}
	if !reflect.DeepEqual(doc.Sheet.Rows, want) {
		t.Errorf("rows = %#v, want %#v", doc.Sheet.Rows, want)
	}
	got := records(t, doc)
	for _, rec := range got {
		if len(rec) > 2 && rec[1] == "C-1" && rec[2] != "'=1+1" {
			t.Errorf("name = %q, want the formula protected", rec[2])
		}
	}
}

func TestLinesDocumentHasOneRowPerLineWithBlanksForWhatIsNotThere(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	expected, unit := int64(9), int64(500)
	lines := ledger.ExportLines{
		{Kind: "purchase", DocumentID: 3, LineNo: 1, Date: at, SKU: "A", Name: "Apple", Quantity: 10, UnitAmount: &unit, Total: 5000},
		{Kind: "stocktake", DocumentID: 1, LineNo: 2, Date: at, SKU: "A", Name: "Apple", Quantity: 8, Expected: &expected, Total: -500, Voided: true},
	}
	from, to := at.AddDate(0, 0, -2), at
	doc, err := LinesDocument(lines, from, to, usd, at)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{
		{"purchase", int64(3), int64(1), at, "A", "Apple", int64(10), nil, tabular.Decimal("5.00"), tabular.Decimal("50.00"), "no"},
		{"stocktake", int64(1), int64(2), at, "A", "Apple", int64(8), int64(9), nil, tabular.Decimal("-5.00"), "yes"},
	}
	if !reflect.DeepEqual(doc.Sheet.Rows, want) {
		t.Errorf("rows = %#v, want %#v", doc.Sheet.Rows, want)
	}
	if doc.Settings[0] != [2]string{"Period", "2026-12-01 – 2026-12-03"} {
		t.Errorf("settings = %v, want the period first", doc.Settings)
	}
}

func TestExportDocumentsRefuseMoreRowsThanASheetHolds(t *testing.T) {
	t.Parallel()
	now := time.Now()
	if _, err := ItemsDocument(make([]catalog.ExportItem, tabular.MaxRows+1), usd, now); !errors.Is(err, tabular.ErrTooManyRows) {
		t.Errorf("ItemsDocument = %v, want ErrTooManyRows", err)
	}
	if _, err := LinesDocument(make(ledger.ExportLines, tabular.MaxRows+1), now, now, usd, now); !errors.Is(err, tabular.ErrTooManyRows) {
		t.Errorf("LinesDocument = %v, want ErrTooManyRows", err)
	}
}

func TestExportDefReadsTheDefaultThirtyDaysAndRefusesMoreThanFiveYears(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	p, errs := parse(t, ExportDef, "", now, time.UTC)
	if len(errs) != 0 || p.From.Format(dayLayout) != "2026-11-16" || p.To.Format(dayLayout) != "2026-12-15" {
		t.Errorf("default = %v %v, want the last 30 days", p, errs)
	}
	if _, errs := parse(t, ExportDef, "from=2020-01-01&to=2026-01-01", now, time.UTC); len(errs) != 1 || errs[0].Param != "to" {
		t.Errorf("long period errors = %v, want one on to", errs)
	}
}
