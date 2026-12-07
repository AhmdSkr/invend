package web

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// purchaseReturnPath is the page of return id of the purchase purchaseID.
func purchaseReturnPath(purchaseID, id int64) string {
	return purchasePath(purchaseID) + "/returns/" + strconv.FormatInt(id, 10)
}

// newPurchaseReturnPath is the form that makes a return of the purchase
// purchaseID.
func newPurchaseReturnPath(purchaseID int64) string {
	return purchasePath(purchaseID) + "/returns/new"
}

// purchaseReturnLine is a line of a return as its page shows it: the item it
// sends back, how many units, and the purchase line's unit cost.
type purchaseReturnLine struct {
	SKU      string
	Name     string
	Unit     string
	Quantity int64
	UnitCost int64
	Amount   int64
}

// purchaseReturnPage is the page of one return of a purchase. Lines are the
// lines it holds: for a voided return the lines its void removed, so it shows
// what it held. Total is what they come to, in minor units. PurchaseVoidedAt
// is when its purchase was voided, the zero time while the purchase is live.
// VoidedWithPurchase says the void of its purchase voided it. Is58 says it is
// laid out for 58 mm paper rather than 80 mm. Toasts say why a change to the
// return was refused.
type purchaseReturnPage struct {
	viewer
	prices
	Return             ledger.PurchaseReturn
	Lines              []purchaseReturnLine
	Total              int64
	PurchaseVoidedAt   time.Time
	VoidedWithPurchase bool
	Is58               bool
	Toasts             []toast
}

func (purchaseReturnPage) templateName() string { return "purchase-return" }
func (p purchaseReturnPage) Title() string      { return "Return " + returnNumber(p.Return.ID) }
func (purchaseReturnPage) Section() string      { return "purchases" }

// Receipt is the return's receipt as its page draws it: the live one.
func (p purchaseReturnPage) Receipt() returnReceipt {
	return returnReceipt{
		prices: p.prices, Return: p.Return, Lines: p.Lines, Total: p.Total,
		PurchaseVoidedAt: p.PurchaseVoidedAt, VoidedWithPurchase: p.VoidedWithPurchase,
	}
}

// returnReceipt is a return's receipt as the receipt partial draws it. Version
// is the past version it shows, 0 for the live receipt, which alone leads to
// the history and offers Edit and Void. Lines and Total are those the receipt
// holds, PurchaseVoidedAt is when its purchase was voided, zero while it is
// live and on a past version, and VoidedWithPurchase says the void of its
// purchase voided it, which a past version never says.
type returnReceipt struct {
	prices
	Return             ledger.PurchaseReturn
	Lines              []purchaseReturnLine
	Total              int64
	PurchaseVoidedAt   time.Time
	VoidedWithPurchase bool
	Version            int64
}

// IsLive says this is the live receipt rather than a past version's.
func (p returnReceipt) IsLive() bool { return p.Version == 0 }

// IsVoided says the return was voided.
func (p returnReceipt) IsVoided() bool { return !p.Return.VoidedAt.IsZero() }

// IsVoidedWithPurchase says the void of the purchase voided the return, as
// that void's effects name it.
func (p returnReceipt) IsVoidedWithPurchase() bool { return p.IsVoided() && p.VoidedWithPurchase }

// CanChange says the return can be edited and voided: it is the live receipt,
// and it and its purchase are live.
func (p returnReceipt) CanChange() bool {
	return p.IsLive() && !p.IsVoided() && p.PurchaseVoidedAt.IsZero()
}

// PurchasePath and PurchaseNumber link the purchase the return belongs to
// and name it as its receipt does.
func (p returnReceipt) PurchasePath() string   { return purchasePath(p.Return.PurchaseID) }
func (p returnReceipt) PurchaseNumber() string { return purchaseNumber(p.Return.PurchaseID) }

// Path is the return's own page.
func (p returnReceipt) Path() string {
	return purchaseReturnPath(p.Return.PurchaseID, p.Return.ID)
}

// Number is the return's number.
func (p returnReceipt) Number() string { return returnNumber(p.Return.ID) }

// AmountShown is a line's amount as shown.
func (p returnReceipt) AmountShown(l purchaseReturnLine) *shownPrice { return p.Money(l.Amount) }

// TotalShown is the total as shown.
func (p returnReceipt) TotalShown() *shownPrice { return p.Money(p.Total) }

// returnID reads the return ID in the path, answering 404 for one that cannot
// name a return, as purchaseID does for a purchase.
func (s *site) returnID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("rid")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}

// openPurchaseReturn reads the return in the path and the purchase in the
// path it belongs to: a return of another purchase is not found. ok is false
// when an error page was answered.
func (s *site) openPurchaseReturn(w http.ResponseWriter, r *http.Request) (ret ledger.PurchaseReturn, purchase ledger.Purchase, ok bool) {
	purchaseID, ok := s.purchaseID(w, r)
	if !ok {
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	id, ok := s.returnID(w, r)
	if !ok {
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	ret, err := s.purchaseReturns.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoPurchaseReturn) || (err == nil && ret.PurchaseID != purchaseID) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	purchase, err = s.purchases.Get(r.Context(), purchaseID)
	if errors.Is(err, ledger.ErrNoPurchase) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	return ret, purchase, true
}

// showPurchaseReturn shows the return in the path, which is a page of the
// purchase in the path, laid out for 58 mm paper when the address says
// paper=58, with why a change to it was refused in a toast when one waits to
// be shown.
func (s *site) showPurchaseReturn(w http.ResponseWriter, r *http.Request) {
	ret, purchase, ok := s.openPurchaseReturn(w, r)
	if !ok {
		return
	}
	p := purchaseReturnPage{viewer: viewerOf(r.Context()), Return: ret, PurchaseVoidedAt: purchase.VoidedAt, Is58: r.URL.Query().Get("paper") == "58"}
	p.Lines, p.Total = heldReturnLines(ret, purchase)
	var err error
	if p.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if !ret.VoidedAt.IsZero() {
		voided, err := s.purchases.ReturnsVoidedWithPurchase(r.Context(), purchase.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p.VoidedWithPurchase = slices.Contains(voided, ret.ID)
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(purchaseReturnPath(purchase.ID, ret.ID))); ok {
		p.Toasts = []toast{{Text: re.message, Parts: re.parts, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// heldReturnLines are the lines the return holds, each named by the item of
// the purchase line it sends back, and what they come to, in minor units. The
// lines held are the live ones, or for a voided return those its void
// removed, which went at the moment it was voided. The total is worked out
// from them, as the ledger's counts only live lines.
func heldReturnLines(ret ledger.PurchaseReturn, purchase ledger.Purchase) ([]purchaseReturnLine, int64) {
	isVoided := !ret.VoidedAt.IsZero()
	named := make(map[int64]ledger.Line, len(purchase.Lines))
	for _, l := range purchase.Lines {
		named[l.LineNo] = l
	}
	lines := make([]purchaseReturnLine, 0, len(ret.Lines))
	var total int64
	for _, l := range ret.Lines {
		isHeld := l.RemovedAt.IsZero() || (isVoided && l.RemovedAt.Equal(ret.VoidedAt))
		if !isHeld {
			continue
		}
		item := named[l.PurchaseLineNo]
		lines = append(lines, purchaseReturnLine{
			SKU: item.ItemSKU, Name: item.ItemName, Unit: item.ItemUnit,
			Quantity: l.Quantity, UnitCost: l.UnitCost, Amount: l.LineTotal,
		})
		total += l.LineTotal
	}
	return lines, total
}
