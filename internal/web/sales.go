package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// salesTable is the name of the paged sales table.
const salesTable = "sales"

// salesPath is the sales list.
const salesPath = "/sales"

// salesPage lists sales, a page at a time, as Filter picks them. The filter
// is the purchases list's, and its refusals are the same. Users are the
// choices of the made-by filter. Toasts say why a filter that could not be
// used was dropped. IsFragment says htmx asked for the results alone, which
// then carry the toasts out of band.
type salesPage struct {
	viewer
	prices
	Rows       []ledger.SaleRow
	Pager      pager
	Filter     purchaseFilter
	Users      []choice
	Toasts     []toast
	IsFragment bool
}

func (salesPage) templateName() string { return "sales" }
func (salesPage) Title() string        { return "Sales" }
func (salesPage) Section() string      { return "sales" }

// IsFiltered says the list is narrowed.
func (p salesPage) IsFiltered() bool { return len(p.Filter.query()) > 0 }

// Badges are the filters in use, each with the link that drops it.
func (p salesPage) Badges() []filterBadge { return p.Filter.badges(salesPath, "sales", p.Users) }

// BadgeRow is the filters in use, as the shared badges row shows them.
func (p salesPage) BadgeRow() filterBadges {
	return filterBadges{Badges: p.Badges(), ClearHref: salesPath}
}

// listSales shows a page of the sales the query picks, narrowed as the
// purchases list is: q searches, item narrows to an item's sales (an SKU or
// a name), from and to are days in UTC, made_by is a user's ID and
// voided=include lists voided sales too. htmx searching or turning pages
// gets the results alone. A filter that can't be used is dropped, and a
// toast says so.
func (s *site) listSales(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()
	p := salesPage{viewer: viewerOf(ctx), IsFragment: wantsTable(r, salesTable)}
	var err error
	if p.prices, _, err = s.readPrices(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	f, err := s.readPurchaseFilter(ctx, query, &p.Toasts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The first page is read straight away, as on the purchases list: its
	// count places the pager for any other.
	rows, total, err := s.sales.List(ctx, f.forLedger(), 0, tablePageSize)
	if errors.Is(err, ledger.ErrSearchTooLong) {
		p.Toasts = append(p.Toasts, toast{Text: purchasesSearchTooLong, IsError: true})
		f.Q = ""
		rows, total, err = s.sales.List(ctx, f.forLedger(), 0, tablePageSize)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Filter = f
	// The pager's links are built from the filter as read, so a dropped
	// value is not carried to the next page.
	clean := f.query()
	if n := query.Get(pageParam(salesTable)); n != "" {
		clean.Set(pageParam(salesTable), n)
	}
	cleanReq := r.WithContext(ctx)
	cleanURL := *r.URL
	cleanURL.RawQuery = clean.Encode()
	cleanReq.URL = &cleanURL
	p.Pager = newPager(cleanReq, salesTable, total)
	if p.Pager.Offset() > 0 {
		if rows, _, err = s.sales.List(ctx, f.forLedger(), p.Pager.Offset(), p.Pager.Limit()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	p.Rows = rows
	users, err := s.users.All(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Users = userChoices(users, f.MadeBy)
	s.showTables(w, r, http.StatusOK, p, salesTable)
}

// salePage is the receipt of one sale. Refunds are the refunds made of it,
// voided ones included, and RefundLines the lines each held by refund ID.
// VoidedRefunds are the IDs of those its void voided with it. Is58 says it is laid out for 58 mm paper rather than 80 mm. Toasts
// say why a change to it was refused.
type salePage struct {
	viewer
	prices
	Sale          ledger.Sale
	Refunds       []ledger.RefundRow
	RefundLines   map[int64][]refundLine
	VoidedRefunds []int64
	Is58          bool
	Toasts        []toast
}

func (salePage) templateName() string { return "sale" }
func (p salePage) Title() string      { return "Sale " + saleNumber(p.Sale.ID) }
func (salePage) Section() string      { return "sales" }

// IsVoided says the sale was voided.
func (p salePage) IsVoided() bool { return !p.Sale.VoidedAt.IsZero() }

// Receipt is the live receipt, as the receipt partial draws it.
func (p salePage) Receipt() saleReceipt {
	return saleReceipt{prices: p.prices, Sale: p.Sale, Refunds: p.Refunds, RefundLines: p.RefundLines, VoidedRefunds: p.VoidedRefunds}
}

// Crumbs is the trail above the receipt.
func (p salePage) Crumbs() []docCrumb {
	return []docCrumb{{Label: "Sales", Href: salesPath}, {Label: "Sale " + saleNumber(p.Sale.ID)}}
}

// saleReceipt is a sale's receipt as the receipt partial draws it. Version
// is the past version it shows, 0 for the live receipt, which alone leads to
// the history. Refunds are the sale's refunds, listed on the live receipt,
// RefundLines the lines each held by refund ID, and VoidedRefunds the IDs of
// those its void voided with it.
type saleReceipt struct {
	prices
	Sale          ledger.Sale
	Refunds       []ledger.RefundRow
	RefundLines   map[int64][]refundLine
	VoidedRefunds []int64
	Version       int64
}

// IsLive says this is the live receipt rather than a past version's.
func (p saleReceipt) IsLive() bool { return p.Version == 0 }

// Lines are the lines the receipt shows, in line order: the lines not
// removed, or for a voided sale the lines the void removed, which are the
// ones it held just before. A void removes them at its own version.
func (p saleReceipt) Lines() []ledger.SaleLine {
	lines := make([]ledger.SaleLine, 0, len(p.Sale.Lines))
	isVoided := !p.Sale.VoidedAt.IsZero()
	for _, l := range p.Sale.Lines {
		isShown := l.RemovedAt.IsZero()
		if isVoided {
			isShown = !l.RemovedAt.IsZero() && l.Version == p.Sale.Version
		}
		if isShown {
			lines = append(lines, l)
		}
	}
	return lines
}

// Total is what the lines the receipt shows come to, as shown.
func (p saleReceipt) Total() *shownPrice {
	var total int64
	for _, l := range p.Lines() {
		total += l.Quantity * l.UnitPrice
	}
	return p.Money(total)
}

// LineAmount is a line's quantity times its unit price, as shown.
func (p saleReceipt) LineAmount(l ledger.SaleLine) *shownPrice {
	return p.Money(l.Quantity * l.UnitPrice)
}

// refundedAmount is what the lines the receipt shows have had refunded: each
// line's refunded units times its unit price, in minor units.
func (p saleReceipt) refundedAmount() int64 {
	var refunded int64
	for _, l := range p.Lines() {
		refunded += l.Refunded * l.UnitPrice
	}
	return refunded
}

// HasLiveRefunds says the sale has a refund that is not voided, which its void
// voids with it.
func (p saleReceipt) HasLiveRefunds() bool {
	return slices.ContainsFunc(p.Refunds, func(r ledger.RefundRow) bool { return r.VoidedAt.IsZero() })
}

// HasRestorableRefunds says the voided sale has a refund its void voided with
// it, which its restore restores.
func (p saleReceipt) HasRestorableRefunds() bool { return len(p.VoidedRefunds) > 0 }

// HasRefunds says some unit of the lines the receipt shows was refunded.
func (p saleReceipt) HasRefunds() bool {
	return slices.ContainsFunc(p.Lines(), func(l ledger.SaleLine) bool { return l.Refunded > 0 })
}

// Refunded is the money refunded of the sale, as shown.
func (p saleReceipt) Refunded() *shownPrice { return p.Money(p.refundedAmount()) }

// Net is the sale's total less what was refunded, as shown.
func (p saleReceipt) Net() *shownPrice {
	var total int64
	for _, l := range p.Lines() {
		total += l.Quantity * l.UnitPrice
	}
	return p.Money(total - p.refundedAmount())
}

// NetUnits is how many units of the line were sold and not refunded.
func (saleReceipt) NetUnits(l ledger.SaleLine) int64 { return l.Quantity - l.Refunded }

// RefundPath and RefundNumber are the page of a refund and its name, as the
// refund's own page words them.
func (saleReceipt) RefundPath(row ledger.RefundRow) string { return refundPath(row.SaleID, row.ID) }
func (saleReceipt) RefundNumber(row ledger.RefundRow) string {
	return "Refund " + refundNumber(row.ID)
}

// Header is the heading of the receipt: the live receipt leads to the sale's
// history and, while the sale is live, to Edit and Void, or once voided to
// Restore. A past version offers Print alone.
func (p saleReceipt) Header() docHeader {
	isVoided := !p.Sale.VoidedAt.IsZero()
	actions := &docActions{PrintID: "receipt-print"}
	if p.IsLive() {
		actions = &docActions{
			Base: salePath(p.Sale.ID), PrintID: "receipt-print", CanEdit: !isVoided, CanVoid: !isVoided,
			CanRestore: isVoided, HasHistory: true, VoidDialog: "confirm-void", RestoreDialog: "confirm-restore",
		}
	}
	return docHeader{
		Kind: "Sale", Number: saleNumber(p.Sale.ID), At: p.Sale.CreatedAt, MadeBy: p.Sale.MadeByName,
		IsVoided: isVoided, VoidedAt: p.Sale.VoidedAt, Version: p.Version, TitleInBar: true, Actions: actions,
	}
}

// Banner is the notice of a voided sale: who voided it and when, and the
// refunds that went with it.
func (p saleReceipt) Banner() docBanner {
	return docBanner{
		Noun: "sale", VoidedAt: p.Sale.VoidedAt, VoidedBy: p.Sale.VoidedByName,
		Extra: voidedRefundsSentence(p.VoidedRefunds),
	}
}

// voidedRefundsSentence names the refunds a sale's void voided with it, or is
// empty when it voided none.
func voidedRefundsSentence(ids []int64) string {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, refundNumber(id))
	}
	switch len(names) {
	case 0:
		return ""
	case 1:
		return "Refund " + names[0] + " was voided with it."
	}
	last := len(names) - 1
	return "Refunds " + strings.Join(names[:last], ", ") + " and " + names[last] + " were voided with it."
}

// Notes are the client, the reference and the note.
func (p saleReceipt) Notes() docNotes {
	return docNotes{Party: "Client", Name: p.Sale.Client, Reference: p.Sale.Reference, Note: p.Sale.Note}
}

// DocLines are the lines the receipt shows, as the shared lines piece takes
// them; the refunded columns come with the first refunded unit.
func (p saleReceipt) DocLines() docLines {
	lines := p.Lines()
	rows := make([]docLineRow, 0, len(lines))
	for _, l := range lines {
		rows = append(rows, docLineRow{
			Name: l.ItemName, SKU: l.ItemSKU, Unit: l.ItemUnit, Price: p.Money(l.UnitPrice),
			Quantity: l.Quantity, Back: l.Refunded, Net: p.NetUnits(l), Amount: p.LineAmount(l),
			IsAllBack: l.Quantity > 0 && l.Refunded == l.Quantity,
		})
	}
	return docLines{HasBack: p.HasRefunds(), Muted: !p.Sale.VoidedAt.IsZero(), Currency: p.CurrencyCode(), Rows: rows}
}

// Summary is the card of totals under the lines.
func (p saleReceipt) Summary() docSummary {
	return docSummary{
		HasBack: p.HasRefunds(), Muted: !p.Sale.VoidedAt.IsZero(), Currency: p.CurrencyCode(),
		Total: p.Total(), Back: p.Refunded(), Net: p.Net(),
	}
}

// HasUnitsLeft says some unit of the lines the receipt shows is not refunded.
func (p saleReceipt) HasUnitsLeft() bool {
	return slices.ContainsFunc(p.Lines(), func(l ledger.SaleLine) bool { return l.Refunded < l.Quantity })
}

// Related is the table of the sale's refunds. Its Refund button is for a live
// sale with units left to refund. A refund the sale's void took says it was
// voided with the sale; one voided earlier on its own says only Voided.
func (p saleReceipt) Related() docRelated {
	isVoided := !p.Sale.VoidedAt.IsZero()
	rows := make([]docRelatedRow, 0, len(p.Refunds))
	for _, r := range p.Refunds {
		lines := make([]docRelatedLine, 0, len(p.RefundLines[r.ID]))
		for _, l := range p.RefundLines[r.ID] {
			lines = append(lines, docRelatedLine{Name: l.Name, Unit: l.Unit, Quantity: l.Quantity})
		}
		rows = append(rows, docRelatedRow{
			Number: refundNumber(r.ID), Href: refundPath(r.SaleID, r.ID), At: r.CreatedAt,
			Amount: p.Money(r.Total), IsVoided: !r.VoidedAt.IsZero(), Lines: lines,
			IsVoidedWithParent: isVoided && slices.Contains(p.VoidedRefunds, r.ID),
		})
	}
	return docRelated{
		CanAdd: p.HasUnitsLeft(), ParentVoided: isVoided,
		NewHref: salePath(p.Sale.ID) + "/refunds/new", Currency: p.CurrencyCode(), Rows: rows,
	}
}

// showSale shows the receipt of the sale in the path, laid out for 58 mm
// paper when the address says paper=58, with why a change to it was refused
// in a toast when one waits to be shown.
func (s *site) showSale(w http.ResponseWriter, r *http.Request) {
	id, ok := s.saleID(w, r)
	if !ok {
		return
	}
	sale, err := s.sales.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoSale) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := salePage{viewer: viewerOf(r.Context()), Sale: sale, Is58: r.URL.Query().Get("paper") == "58"}
	if p.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if p.Refunds, err = s.refunds.ListForSale(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	if p.RefundLines, err = s.heldRefundLinesOf(r.Context(), sale, p.Refunds); err != nil {
		s.fail(w, r, err)
		return
	}
	if !sale.VoidedAt.IsZero() {
		if p.VoidedRefunds, err = s.sales.RefundsVoidedWithSale(r.Context(), id); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(salePath(id))); ok {
		p.Toasts = []toast{{Text: re.message, Parts: re.parts, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// heldRefundLinesOf reads the lines each of the sale's refunds holds, by
// refund ID, each named by the item of the sale line it brings back.
func (s *site) heldRefundLinesOf(ctx context.Context, sale ledger.Sale, rows []ledger.RefundRow) (map[int64][]refundLine, error) {
	stored, err := s.refunds.LinesOfSale(ctx, sale.ID)
	if err != nil {
		return nil, err
	}
	held := make(map[int64][]refundLine, len(rows))
	for _, row := range rows {
		held[row.ID], _ = heldLinesOfRefund(stored[row.ID], !row.VoidedAt.IsZero(), row.Version, sale)
	}
	return held, nil
}

// saleID reads the sale ID in the path, answering 404 for one that cannot
// name a sale. Only the canonical form names one, as for purchaseID.
func (s *site) saleID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}
