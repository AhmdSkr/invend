package web

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// refundNumber is how a refund is named: its ID padded to four digits, as a
// sale's number is.
func refundNumber(id int64) string { return fmt.Sprintf("#%04d", id) }

// refundPath is the page of refund id of the sale saleID.
func refundPath(saleID, id int64) string {
	return salePath(saleID) + "/refunds/" + strconv.FormatInt(id, 10)
}

// newRefundPath is the form that makes a refund of the sale saleID.
func newRefundPath(saleID int64) string {
	return salePath(saleID) + "/refunds/new"
}

// refundLine is a line of a refund as its page shows it: the item it brings
// back, how many units, and the sale line's unit price.
type refundLine struct {
	SKU       string
	Name      string
	Unit      string
	Quantity  int64
	UnitPrice int64
	Amount    int64
}

// refundPage is the page of one refund. Lines are the lines it holds: for a
// voided refund the lines its void removed, so it shows what it held. Total
// is what they come to, in minor units. SaleAt is when its sale was made and
// SaleVoidedAt when it was voided, the zero time while the sale is live. VoidedWithSale says the void
// of its sale voided it. Is58 says it is laid out for 58 mm paper rather than
// 80 mm. Toasts say why a change to the refund was refused.
type refundPage struct {
	viewer
	prices
	Refund         ledger.Refund
	Lines          []refundLine
	Total          int64
	SaleAt         time.Time
	SaleVoidedAt   time.Time
	VoidedWithSale bool
	Is58           bool
	Toasts         []toast
}

func (refundPage) templateName() string { return "refund" }
func (p refundPage) Title() string      { return "Refund " + refundNumber(p.Refund.ID) }
func (refundPage) Section() string      { return "sales" }

// Receipt is the refund's receipt as its page draws it: the live one.
func (p refundPage) Receipt() refundReceipt {
	return refundReceipt{
		prices: p.prices, Refund: p.Refund, Lines: p.Lines, Total: p.Total,
		SaleAt: p.SaleAt, SaleVoidedAt: p.SaleVoidedAt, VoidedWithSale: p.VoidedWithSale,
	}
}

// Crumbs is the trail above the page: the sales, the sale and the refund.
func (p refundPage) Crumbs() []docCrumb {
	return []docCrumb{
		{Label: "Sales", Href: "/sales"},
		{Label: "Sale " + saleNumber(p.Refund.SaleID), Href: salePath(p.Refund.SaleID)},
		{Label: "Refund " + refundNumber(p.Refund.ID)},
	}
}

// refundReceipt is a refund's receipt as the receipt partial draws it. Version
// is the past version it shows, 0 for the live receipt, which alone leads to
// the history and offers Edit and Void. Lines and Total are those the receipt
// holds, SaleVoidedAt is when its sale was voided, zero while it is live and
// on a past version, and VoidedWithSale says the void of its sale voided it,
// which a past version never says. SaleAt is when the sale was made.
type refundReceipt struct {
	prices
	Refund         ledger.Refund
	Lines          []refundLine
	Total          int64
	SaleAt         time.Time
	SaleVoidedAt   time.Time
	VoidedWithSale bool
	Version        int64
}

// IsLive says this is the live receipt rather than a past version's.
func (p refundReceipt) IsLive() bool { return p.Version == 0 }

// IsVoided says the refund was voided.
func (p refundReceipt) IsVoided() bool { return !p.Refund.VoidedAt.IsZero() }

// IsVoidedWithSale says the void of the sale voided the refund, as that
// void's effects name it.
func (p refundReceipt) IsVoidedWithSale() bool { return p.IsVoided() && p.VoidedWithSale }

// CanChange says the refund can be edited and voided: it is the live receipt,
// and it and its sale are live.
func (p refundReceipt) CanChange() bool {
	return p.IsLive() && !p.IsVoided() && p.SaleVoidedAt.IsZero()
}

// SalePath and SaleNumber link the sale the refund belongs to and name it as
// its receipt does.
func (p refundReceipt) SalePath() string   { return salePath(p.Refund.SaleID) }
func (p refundReceipt) SaleNumber() string { return saleNumber(p.Refund.SaleID) }

// Path is the refund's own page.
func (p refundReceipt) Path() string { return refundPath(p.Refund.SaleID, p.Refund.ID) }

// Number is the refund's number.
func (p refundReceipt) Number() string { return refundNumber(p.Refund.ID) }

// AmountShown is a line's amount as shown.
func (p refundReceipt) AmountShown(l refundLine) *shownPrice { return p.Money(l.Amount) }

// TotalShown is the total as shown.
func (p refundReceipt) TotalShown() *shownPrice { return p.Money(p.Total) }

// Header is the heading of the receipt as the page shows it: the refund's
// number and status, its date and maker, the sale it belongs to, and the
// buttons. A refund voided with its sale names that sale in its badge. The
// live receipt of a refund that can be changed offers Edit and Void, any
// other live receipt History, and a past version Print alone.
func (p refundReceipt) Header() docHeader {
	h := docHeader{
		Kind: "Refund", Number: p.Number(), At: p.Refund.CreatedAt, MadeBy: p.Refund.MadeByName,
		IsVoided: p.IsVoided(), VoidedAt: p.Refund.VoidedAt, Version: p.Version, TitleInBar: true,
		Context: &docContext{
			Verb: "Refund of", Icon: "sales", At: p.SaleAt, IsVoided: !p.SaleVoidedAt.IsZero(), VoidedAt: p.SaleVoidedAt,
			Ref: p.saleRef(),
		},
		Actions: &docActions{PrintID: "receipt-print"},
	}
	if p.IsVoidedWithSale() {
		ref := p.saleRef()
		h.VoidedWith = &ref
	}
	if p.IsLive() {
		h.Actions = &docActions{
			Base: p.Path(), PrintID: "receipt-print", CanEdit: p.CanChange(), CanVoid: p.CanChange(),
			HasHistory: true, VoidDialog: "confirm-void",
		}
	}
	return h
}

// saleRef names the sale and links it.
func (p refundReceipt) saleRef() docRef {
	return docRef{Kind: "Sale", Number: p.SaleNumber(), Href: p.SalePath()}
}

// VoidedBanner is the notice of a voided refund: when and by whom it was
// voided, or for one voided with its sale, which sale and who voided that.
func (p refundReceipt) VoidedBanner() docBanner {
	b := docBanner{Noun: "refund", VoidedAt: p.Refund.VoidedAt, VoidedBy: p.Refund.VoidedByName, OnItsOwn: !p.IsVoidedWithSale()}
	if p.IsVoidedWithSale() {
		parent := p.saleRef()
		b.Parent, b.ParentNoun, b.VoidedAt = &parent, "sale", p.SaleVoidedAt
	}
	return b
}

// Notes is the note the refund holds.
func (p refundReceipt) Notes() docNotes { return docNotes{Note: p.Refund.Note} }

// LinesView is the lines the refund held, muted when it is voided.
func (p refundReceipt) LinesView() docLines {
	rows := make([]docLineRow, 0, len(p.Lines))
	for _, l := range p.Lines {
		rows = append(rows, docLineRow{
			Name: l.Name, SKU: l.SKU, Unit: l.Unit, Price: p.Money(l.UnitPrice),
			Quantity: l.Quantity, Amount: p.AmountShown(l),
		})
	}
	return docLines{Muted: p.IsVoided(), Currency: p.CurrencyCode(), Rows: rows}
}

// Summary is the total card under the lines.
func (p refundReceipt) Summary() docSummary {
	return docSummary{Muted: p.IsVoided(), Currency: p.CurrencyCode(), Total: p.TotalShown()}
}

// refundID reads the refund ID in the path, answering 404 for one that cannot
// name a refund, as saleID does for a sale.
func (s *site) refundID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("rid")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}

// openRefund reads the refund in the path and the sale in the path it
// belongs to: a refund of another sale is not found. ok is false when an
// error page was answered.
func (s *site) openRefund(w http.ResponseWriter, r *http.Request) (refund ledger.Refund, sale ledger.Sale, ok bool) {
	saleID, ok := s.saleID(w, r)
	if !ok {
		return ledger.Refund{}, ledger.Sale{}, false
	}
	id, ok := s.refundID(w, r)
	if !ok {
		return ledger.Refund{}, ledger.Sale{}, false
	}
	refund, err := s.refunds.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoRefund) || (err == nil && refund.SaleID != saleID) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return ledger.Refund{}, ledger.Sale{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return ledger.Refund{}, ledger.Sale{}, false
	}
	sale, err = s.sales.Get(r.Context(), saleID)
	if errors.Is(err, ledger.ErrNoSale) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return ledger.Refund{}, ledger.Sale{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return ledger.Refund{}, ledger.Sale{}, false
	}
	return refund, sale, true
}

// showRefund shows the refund in the path, which is a page of the sale in the
// path, laid out for 58 mm paper when the address says paper=58, with why a change to it was refused in a toast when one waits to be
// shown.
func (s *site) showRefund(w http.ResponseWriter, r *http.Request) {
	refund, sale, ok := s.openRefund(w, r)
	if !ok {
		return
	}
	p := refundPage{viewer: viewerOf(r.Context()), Refund: refund, SaleAt: sale.CreatedAt, SaleVoidedAt: sale.VoidedAt, Is58: r.URL.Query().Get("paper") == "58"}
	p.Lines, p.Total = heldRefundLines(refund, sale)
	var err error
	if p.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if !refund.VoidedAt.IsZero() {
		voided, err := s.sales.RefundsVoidedWithSale(r.Context(), sale.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p.VoidedWithSale = slices.Contains(voided, refund.ID)
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(refundPath(sale.ID, refund.ID))); ok {
		p.Toasts = []toast{{Text: re.message, Parts: re.parts, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// heldRefundLines are the lines the refund holds, each named by the item of
// the sale line it brings back, and what they come to, in minor units. The
// lines held are the live ones, or for a voided refund those its void
// removed, which went at the version that voided it.
func heldRefundLines(refund ledger.Refund, sale ledger.Sale) ([]refundLine, int64) {
	return heldLinesOfRefund(refund.Lines, !refund.VoidedAt.IsZero(), refund.Version, sale)
}

// heldLinesOfRefund is heldRefundLines for the lines of a refund read apart
// from it, given whether it is voided and its version.
func heldLinesOfRefund(stored []ledger.RefundLine, isVoided bool, version int64, sale ledger.Sale) ([]refundLine, int64) {
	named := make(map[int64]ledger.SaleLine, len(sale.Lines))
	for _, l := range sale.Lines {
		named[l.LineNo] = l
	}
	lines := make([]refundLine, 0, len(stored))
	var total int64
	for _, l := range stored {
		isHeld := l.RemovedAt.IsZero() || (isVoided && l.Version == version)
		if !isHeld {
			continue
		}
		item := named[l.SaleLineNo]
		lines = append(lines, refundLine{
			SKU: item.ItemSKU, Name: item.ItemName, Unit: item.ItemUnit,
			Quantity: l.Quantity, UnitPrice: l.UnitPrice, Amount: l.LineTotal,
		})
		total += l.LineTotal
	}
	return lines, total
}
