package web

import (
	"errors"
	"net/http"
	"slices"
	"strconv"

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
func (p salesPage) Badges() []filterBadge { return p.Filter.badges(salesPath, p.Users) }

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
// voided ones included. VoidedRefunds are the IDs of those its void voided
// with it. Is58 says it is laid out for 58 mm paper rather than 80 mm. Toasts
// say why a change to it was refused.
type salePage struct {
	viewer
	prices
	Sale          ledger.Sale
	Refunds       []ledger.RefundRow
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
	return saleReceipt{prices: p.prices, Sale: p.Sale, Refunds: p.Refunds, VoidedRefunds: p.VoidedRefunds}
}

// saleReceipt is a sale's receipt as the receipt partial draws it. Version
// is the past version it shows, 0 for the live receipt, which alone leads to
// the history. Refunds are the sale's refunds, listed on the live receipt, and
// VoidedRefunds the IDs of those its void voided with it.
type saleReceipt struct {
	prices
	Sale          ledger.Sale
	Refunds       []ledger.RefundRow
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
