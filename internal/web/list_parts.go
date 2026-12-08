package web

import (
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// The types below are what the shared pieces of the sales and purchases
// lists take, in templates/shell/list-parts.html. A list page fills them from
// its rows; the pieces hold all the markup. Money is a *shownPrice, as
// prices.Money makes it.

// listRow is one sale or purchase as the lists show it. Kind is "Sale" or
// "Purchase" and Number "#0031". Party is the client or supplier. Total is
// what the document held. Adjusted is the money refunded or returned, nil
// when none is, and AdjustedWord says which ("refunded" or "returned").
// VoidedAt is when a voided one was voided. FullyLabel is "Fully refunded" or
// "Fully returned" for a document wholly taken back, else empty.
type listRow struct {
	Kind         string
	Number       string
	Href         string
	At           time.Time
	Party        string
	Reference    string
	Lines        int
	Total        *shownPrice
	Adjusted     *shownPrice
	AdjustedWord string
	FullyLabel   string
	MadeBy       string
	IsVoided     bool
	VoidedAt     time.Time
}

// LinesText is the line count with its noun, "1 line" or "3 lines".
func (r listRow) LinesText() string {
	if r.Lines == 1 {
		return "1 line"
	}
	return strconv.Itoa(r.Lines) + " lines"
}

// listTable is the results of a list, "list-results": the column heading of
// the party ("Client" or "Supplier"), the currency code of the total heading
// (empty while no currency is set), the rows, and the sentence an empty list
// says.
type listTable struct {
	Kind         string
	PartyHeading string
	CurrencyCode string
	Empty        string
	Rows         []listRow
}

// saleListRow is a sale row as the lists show it.
func (p prices) saleListRow(r ledger.SaleRow) listRow {
	row := listRow{
		Kind: "Sale", Number: saleNumber(r.ID), Href: "/sales/" + strconv.FormatInt(r.ID, 10),
		At: r.CreatedAt, Party: r.Client, Reference: r.Reference, Lines: r.Lines,
		Total: p.Money(r.Total), AdjustedWord: "refunded", MadeBy: r.MadeByName,
		IsVoided: !r.VoidedAt.IsZero(), VoidedAt: r.VoidedAt,
	}
	if r.Refunded > 0 {
		row.Adjusted = p.Money(r.Refunded)
	}
	if r.IsFullyRefunded {
		row.FullyLabel = "Fully refunded"
	}
	return row
}

// purchaseListRow is a purchase row as the lists show it.
func (p prices) purchaseListRow(r ledger.PurchaseRow) listRow {
	row := listRow{
		Kind: "Purchase", Number: purchaseNumber(r.ID), Href: "/purchases/" + strconv.FormatInt(r.ID, 10),
		At: r.CreatedAt, Party: r.Supplier, Reference: r.Reference, Lines: r.Lines,
		Total: p.Money(r.Total), AdjustedWord: "returned", MadeBy: r.MadeByName,
		IsVoided: !r.VoidedAt.IsZero(), VoidedAt: r.VoidedAt,
	}
	if r.Returned > 0 {
		row.Adjusted = p.Money(r.Returned)
	}
	if r.IsFullyReturned {
		row.FullyLabel = "Fully returned"
	}
	return row
}

// Table is the sales results, as the shared list pieces show them.
func (p salesPage) Table() listTable {
	rows := make([]listRow, 0, len(p.Rows))
	for _, r := range p.Rows {
		rows = append(rows, p.saleListRow(r))
	}
	empty := "No sales yet."
	if p.IsFiltered() {
		empty = "No sales match this filter."
	}
	return listTable{Kind: "Sale", PartyHeading: "Client", CurrencyCode: p.CurrencyCode(), Empty: empty, Rows: rows}
}

// Table is the purchases results, as the shared list pieces show them.
func (p purchasesPage) Table() listTable {
	rows := make([]listRow, 0, len(p.Rows))
	for _, r := range p.Rows {
		rows = append(rows, p.purchaseListRow(r))
	}
	empty := "No purchases yet."
	if p.IsFiltered() {
		empty = "No purchases match this filter."
	}
	return listTable{Kind: "Purchase", PartyHeading: "Supplier", CurrencyCode: p.CurrencyCode(), Empty: empty, Rows: rows}
}
