package report

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// PrintLimit is the most rows a print view should hold; the caller cuts the
// rest and says so.
const PrintLimit = 2000

// DefaultPageSize is the page size Page uses when given none.
const DefaultPageSize = 20

// CellKind says what a cell holds and so how it is worded.
type CellKind int

// The kinds of cell.
const (
	Text     CellKind = iota
	Count             // a plain whole number
	Money             // minor units of the currency
	Quantity          // signed units
	Percent           // tenths of a percent
	Day               // a date
	Moment            // a date and time
)

// Column is one column of a report.
type Column struct {
	Key, Label string
	Kind       CellKind
}

// Cell is one value. Int holds Count, Money, Quantity and Percent, Time holds
// Day and Moment, Text holds Text. An Absent cell has no value.
type Cell struct {
	Kind   CellKind
	Int    int64
	Time   time.Time
	Text   string
	Absent bool
}

// Result is a report as a table: Columns, Rows of as many cells, and Totals
// with a cell for each column, Absent where the column has no total. Links
// holds the page each row leads to, "" for none.
type Result struct {
	Def      Def
	Params   Params
	Settings [][2]string
	Columns  []Column
	Rows     [][]Cell
	Totals   []Cell
	Links    []string
}

func text(s string) Cell           { return Cell{Kind: Text, Text: s} }
func num(k CellKind, n int64) Cell { return Cell{Kind: k, Int: n} }
func day(t time.Time) Cell         { return Cell{Kind: Day, Time: t} }
func absent(k CellKind) Cell       { return Cell{Kind: k, Absent: true} }

func itemLink(id int64) string { return "/items/" + strconv.FormatInt(id, 10) }

// Run reads the report from the ledger. Rows are all of them; the caller pages
// or cuts them.
func Run(ctx context.Context, p *ledger.Purchases, def Def, params Params) (Result, error) {
	if params.Location == nil {
		return Result{}, errors.New("report: no time zone")
	}
	if len(def.Groups) > 0 {
		if params.Group == "" {
			params.Group = def.DefaultGroup()
		}
		if !def.hasGroup(params.Group) {
			return Result{}, fmt.Errorf("report: %s has no grouping %q", def.Name, params.Group)
		}
	} else {
		params.Group = ""
	}
	if !def.HasPeriod {
		params.From, params.To = time.Time{}, time.Time{}
	}
	if def.HasPeriod && (params.From.IsZero() || params.To.IsZero() || params.From.After(params.To)) {
		return Result{}, errors.New("report: the period is missing or backwards")
	}
	r := Result{Def: def, Params: params, Settings: settings(def, params)}
	var err error
	switch def.Name {
	case Profit:
		err = r.profit(ctx, p)
	case SalesAndPurchases:
		err = r.sales(ctx, p)
	case StockMovement:
		err = r.movement(ctx, p)
	case StockValue:
		err = r.value(ctx, p)
	case Losses:
		err = r.losses(ctx, p)
	default:
		err = fmt.Errorf("report: unknown report %q", def.Name)
	}
	if err != nil {
		return Result{}, err
	}
	return r, nil
}

func settings(def Def, p Params) [][2]string {
	s := [][2]string{{"Report", def.Title}}
	if def.HasPeriod {
		s = append(s, [2]string{"Period", p.From.Format(dayLayout) + " – " + p.To.Format(dayLayout)})
	}
	if p.Group != "" {
		s = append(s, [2]string{"Grouped by", p.Group})
	}
	if p.Category != "" {
		s = append(s, [2]string{"Category", p.Category})
	}
	if p.Search != "" {
		s = append(s, [2]string{"Search", p.Search})
	}
	return s
}

// byItem says the grouping has a row for each item.
func (r *Result) byItem() bool { return r.Params.Group == "item" }

// nameColumns are the leading columns of a report by item or by day.
func (r *Result) nameColumns() []Column {
	if r.byItem() {
		return []Column{{"item", "Item", Text}, {"sku", "SKU", Text}}
	}
	return []Column{{"day", "Day", Day}}
}

func (r *Result) nameCells(id int64, name, sku string, at time.Time) []Cell {
	if r.byItem() {
		return []Cell{text(name), text(sku)}
	}
	return []Cell{day(at)}
}

func (r *Result) addRow(link string, cells ...Cell) {
	r.Rows = append(r.Rows, cells)
	r.Links = append(r.Links, link)
}

// totals fills the totals row: blank cells for the leading columns, then the
// given ones for the rest.
func (r *Result) setTotals(lead int, cells ...Cell) {
	r.Totals = nil
	for i := 0; i < lead; i++ {
		r.Totals = append(r.Totals, absent(r.Columns[i].Kind))
	}
	r.Totals = append(r.Totals, cells...)
}

func (r *Result) profit(ctx context.Context, p *ledger.Purchases) error {
	g := ledger.ProfitGroup(r.Params.Group)
	rep, err := p.ProfitReport(ctx, ledger.ProfitQuery{Period: r.Params.Period(), Group: g, Category: r.Params.Category})
	if err != nil {
		return err
	}
	var lead []Column
	switch g {
	case ledger.ProfitByDay:
		lead = []Column{{"day", "Day", Day}}
	case ledger.ProfitByWeek:
		lead = []Column{{"week", "Week starting", Day}}
	case ledger.ProfitByMonth:
		lead = []Column{{"month", "Month", Text}}
	case ledger.ProfitByItem:
		lead = []Column{{"item", "Item", Text}, {"sku", "SKU", Text}}
	default:
		lead = []Column{{"category", "Category", Text}}
	}
	r.Columns = append(lead,
		Column{"sales", "Sales", Count}, Column{"net_quantity", "Net quantity", Count},
		Column{"net_sales", "Net sales", Money}, Column{"cost_of_sold", "Cost of what was sold", Money},
		Column{"gross_profit", "Gross profit", Money}, Column{"margin", "Margin", Percent})
	figures := func(f ledger.ProfitFigures) []Cell {
		margin := absent(Percent)
		if f.Margin != nil {
			margin = num(Percent, *f.Margin)
		}
		return []Cell{num(Count, int64(f.Sales)), num(Count, f.NetQuantity), num(Money, f.NetSales),
			num(Money, f.CostOfSold), num(Money, f.GrossProfit), margin}
	}
	for _, row := range rep.Rows {
		var cells []Cell
		link := ""
		switch g {
		case ledger.ProfitByDay, ledger.ProfitByWeek:
			cells = []Cell{day(row.Start)}
		case ledger.ProfitByItem:
			cells = []Cell{text(row.Name), text(row.SKU)}
			link = itemLink(row.ItemID)
		default:
			cells = []Cell{text(row.Label)}
		}
		r.addRow(link, append(cells, figures(row.ProfitFigures)...)...)
	}
	r.setTotals(len(lead), figures(rep.Totals)...)
	return nil
}

func (r *Result) sales(ctx context.Context, p *ledger.Purchases) error {
	rep, err := p.SalesAndPurchases(ctx, ledger.SalesAndPurchasesQuery{
		ReportPeriod: r.Params.Period(), Group: ledger.Breakdown(r.Params.Group), Category: r.Params.Category,
	})
	if err != nil {
		return err
	}
	lead := r.nameColumns()
	r.Columns = append(lead, Column{"units_sold", "Units sold", Count}, Column{"net_sales", "Net sales", Money},
		Column{"units_bought", "Units bought", Count}, Column{"net_purchases", "Net purchases", Money})
	figures := func(f ledger.SalesAndPurchasesRow) []Cell {
		return []Cell{num(Count, f.UnitsSold), num(Money, f.NetSales), num(Count, f.UnitsBought), num(Money, f.NetPurchases)}
	}
	for _, row := range rep.Rows {
		link := ""
		if r.byItem() {
			link = itemLink(row.ItemID)
		}
		r.addRow(link, append(r.nameCells(row.ItemID, row.Name, row.SKU, row.Day), figures(row)...)...)
	}
	r.setTotals(len(lead), figures(rep.Totals)...)
	return nil
}

func (r *Result) movement(ctx context.Context, p *ledger.Purchases) error {
	rep, err := p.StockMovement(ctx, ledger.StockMovementQuery{
		ReportPeriod: r.Params.Period(), Category: r.Params.Category, Search: r.Params.Search,
	})
	if err != nil {
		return err
	}
	r.Columns = []Column{{"item", "Item", Text}, {"sku", "SKU", Text}, {"opening", "Opening", Count},
		{"bought", "Bought", Quantity}, {"sold", "Sold", Quantity}, {"other", "Other", Quantity}, {"closing", "Closing", Count}}
	figures := func(f ledger.StockMovementRow) []Cell {
		return []Cell{num(Count, f.Opening), num(Quantity, f.Bought), num(Quantity, f.Sold), num(Quantity, f.Other), num(Count, f.Closing)}
	}
	for _, row := range rep.Rows {
		r.addRow(itemLink(row.ItemID), append([]Cell{text(row.Name), text(row.SKU)}, figures(row)...)...)
	}
	r.setTotals(2, figures(rep.Totals)...)
	return nil
}

func (r *Result) value(ctx context.Context, p *ledger.Purchases) error {
	rep, err := p.StockValue(ctx, ledger.StockValueQuery{
		Location: r.Params.Location, Group: ledger.Breakdown(r.Params.Group), Category: r.Params.Category,
	})
	if err != nil {
		return err
	}
	var lead []Column
	if r.byItem() {
		lead = []Column{{"item", "Item", Text}, {"sku", "SKU", Text}}
	} else {
		lead = []Column{{"category", "Category", Text}}
	}
	r.Columns = append(lead, Column{"quantity", "Quantity", Count}, Column{"value", "Value", Money},
		Column{"last_movement", "Last movement", Day})
	for _, row := range rep.Rows {
		var cells []Cell
		link := ""
		if r.byItem() {
			cells = []Cell{text(row.Name), text(row.SKU)}
			link = itemLink(row.ItemID)
		} else {
			cells = []Cell{text(row.Name)}
		}
		last := absent(Day)
		if row.LastMovement != nil {
			last = day(dayStart(*row.LastMovement, r.Params.Location))
		}
		r.addRow(link, append(cells, num(Count, row.Quantity), num(Money, row.Value), last)...)
	}
	r.setTotals(len(lead), num(Count, rep.Totals.Quantity), num(Money, rep.Totals.Value), absent(Day))
	return nil
}

func (r *Result) losses(ctx context.Context, p *ledger.Purchases) error {
	rep, err := p.Losses(ctx, ledger.LossesQuery{
		ReportPeriod: r.Params.Period(), Group: ledger.Breakdown(r.Params.Group), Category: r.Params.Category,
	})
	if err != nil {
		return err
	}
	lead := r.nameColumns()
	r.Columns = append(lead, Column{"units_wasted", "Units wasted", Count}, Column{"cost_wasted", "Cost wasted", Money},
		Column{"stocktake_units", "Stocktake units", Quantity}, Column{"stocktake_cost", "Stocktake cost", Money},
		Column{"stock_lost", "Stock lost", Money})
	figures := func(f ledger.LossesRow) []Cell {
		return []Cell{num(Count, f.UnitsWasted), num(Money, f.CostWasted), num(Quantity, f.StocktakeUnits),
			num(Money, f.StocktakeCost), num(Money, f.StockLost)}
	}
	for _, row := range rep.Rows {
		link := ""
		if r.byItem() {
			link = itemLink(row.ItemID)
		}
		r.addRow(link, append(r.nameCells(row.ItemID, row.Name, row.SKU, row.Day), figures(row)...)...)
	}
	r.setTotals(len(lead), figures(rep.Totals)...)
	return nil
}

// Page returns the rows and links of page number page (from 1) of size rows,
// with the page it is and how many pages there are. A page out of range is
// moved to the nearest one, and a size under 1 is DefaultPageSize. An empty
// table has one empty page.
func Page(rows [][]Cell, links []string, page, size int) (pageRows [][]Cell, pageLinks []string, current, pages int) {
	if size < 1 {
		size = DefaultPageSize
	}
	pages = max((len(rows)+size-1)/size, 1)
	current = min(max(page, 1), pages)
	from := (current - 1) * size
	to := min(from+size, len(rows))
	pageRows = rows[from:to]
	if len(links) >= to {
		pageLinks = links[from:to]
	}
	return
}

// percentText is tenths of a percent as a number with one decimal: 375 is
// "37.5".
func percentText(tenths int64) string {
	sign := ""
	if tenths < 0 {
		sign, tenths = "-", -tenths
	}
	return sign + strconv.FormatInt(tenths/10, 10) + "." + strconv.FormatInt(tenths%10, 10)
}
