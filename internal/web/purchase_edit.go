package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// The fields a confirmation step sends besides the form it confirms: confirm
// says the sales it re-costs were shown and accepted, cancel goes back to the
// form, and page is the page of those sales to show.
const (
	fieldConfirm = "confirm"
	fieldCancel  = "cancel"
	fieldPage    = "page"
)

// Each refusal of an edit to a purchase is worded here, never by the error's
// own text. A refused line says why beside it; a refusal of a line the form
// does not hold, one the edit removes, is named in the toast.
const (
	purchaseNotSaved   = "The purchase was not saved."
	purchaseStale      = "This purchase was changed by someone else; here it is as it is now."
	purchaseVoidedEdit = "This purchase is voided, so it can't be edited."
)

// purchaseEditPath is the edit form of purchase id.
func purchaseEditPath(id int64) string {
	return purchasePath(id) + "/edit"
}

// sentField is one field of a form, sent again by the confirmation step.
type sentField struct {
	Name  string
	Value string
}

// purchaseConfirmPage asks to confirm a change to the purchase PurchaseID
// that re-costs later sales: an edit, a void when IsVoid, or a restore when
// IsRestore. When SaleID is set the change is to that sale instead, and a
// new refund of it when IsRefund; when RefundID is set too it is to that
// refund of the sale. A new return of the purchase is IsReturn; when ReturnID
// is set the change is to that return of the purchase. Sent is the
// form the change was asked with, which Confirm sends again to Action. Sales are the page Page of the
// AllSales sales it re-costs, Pages in all; Items are the items whose stock
// it changes; Refunds are the IDs of the refunds of the sale, and Returns of
// the returns of the purchase, that a void or restore of it voids or restores
// too.
type purchaseConfirmPage struct {
	viewer
	prices
	PurchaseID int64
	SaleID     int64
	RefundID   int64
	ReturnID   int64
	IsVoid     bool
	IsRestore  bool
	IsRefund   bool
	IsReturn   bool
	Action     string
	Sent       []sentField
	Sales      []ledger.PreviewSale
	AllSales   int
	Page       int
	Pages      int
	Items      []ledger.PreviewItem
	Refunds    []int64
	Returns    []int64
}

func (purchaseConfirmPage) templateName() string { return "purchase-confirm" }

func (p purchaseConfirmPage) Section() string {
	if p.SaleID != 0 {
		return "sales"
	}
	return "purchases"
}

// Noun names what the change is to, as the pages word it.
func (p purchaseConfirmPage) Noun() string {
	if p.RefundID != 0 {
		return "refund"
	}
	if p.ReturnID != 0 {
		return "return"
	}
	if p.SaleID != 0 {
		return "sale"
	}
	return "purchase"
}

// ListPath and ListLabel are the list of what the change is to, DocPath its
// receipt, and Crumb the receipt's name in the breadcrumbs.
func (p purchaseConfirmPage) ListPath() string {
	if p.SaleID != 0 {
		return salesPath
	}
	return purchasesPath
}

func (p purchaseConfirmPage) ListLabel() string {
	if p.SaleID != 0 {
		return "Sales"
	}
	return "Purchases"
}

func (p purchaseConfirmPage) DocPath() string {
	if p.RefundID != 0 {
		return refundPath(p.SaleID, p.RefundID)
	}
	if p.ReturnID != 0 {
		return purchaseReturnPath(p.PurchaseID, p.ReturnID)
	}
	if p.SaleID != 0 {
		return salePath(p.SaleID)
	}
	return purchasePath(p.PurchaseID)
}

func (p purchaseConfirmPage) Crumb() string {
	if p.RefundID != 0 {
		return "Refund " + refundNumber(p.RefundID)
	}
	if p.ReturnID != 0 {
		return "Return " + returnNumber(p.ReturnID)
	}
	if p.SaleID != 0 {
		return "Sale " + saleNumber(p.SaleID)
	}
	return purchaseNumber(p.PurchaseID)
}

func (p purchaseConfirmPage) Title() string {
	number := purchaseNumber(p.PurchaseID)
	if p.SaleID != 0 {
		number = saleNumber(p.SaleID)
	}
	if p.RefundID != 0 {
		number = refundNumber(p.RefundID)
	}
	if p.ReturnID != 0 {
		number = returnNumber(p.ReturnID)
	}
	if p.IsReturn {
		return "Return to supplier from " + p.Noun() + " " + number
	}
	if p.IsRefund {
		return "Refund " + p.Noun() + " " + number
	}
	if p.IsRestore {
		return "Restore " + p.Noun() + " " + number
	}
	if p.IsVoid {
		return "Void " + p.Noun() + " " + number
	}
	return "Edit " + p.Noun() + " " + number
}

// From and To are the places in AllSales, 1-based, of the first and last
// sale shown.
func (p purchaseConfirmPage) From() int { return (p.Page-1)*tablePageSize + 1 }
func (p purchaseConfirmPage) To() int   { return (p.Page-1)*tablePageSize + len(p.Sales) }

// PrevPage and NextPage are the pages before and after the one shown, 0
// where there is none.
func (p purchaseConfirmPage) PrevPage() int { return max(p.Page-1, 0) }

func (p purchaseConfirmPage) NextPage() int {
	if p.Page >= p.Pages {
		return 0
	}
	return p.Page + 1
}

// Average is the average cost of stock as shown, nil when it holds none.
func (p purchaseConfirmPage) Average(stock costing.Stock) *shownPrice {
	average, ok := costing.Average(stock)
	if !ok {
		return nil
	}
	return p.Money(average)
}

// SalePath and SaleNumber link a sale and name it as its receipt does.
func (purchaseConfirmPage) SalePath(id int64) string   { return salePath(id) }
func (purchaseConfirmPage) SaleNumber(id int64) string { return saleNumber(id) }

// RefundPath and RefundNumber link a refund the change voids or restores with
// its sale, and name it.
func (p purchaseConfirmPage) RefundPath(id int64) string { return refundPath(p.SaleID, id) }
func (purchaseConfirmPage) RefundNumber(id int64) string { return refundNumber(id) }

// PurchasePath and PurchaseNumber link the purchase a return the change is to
// belongs to, or whose returns a void or restore of it voids or restores too,
// and name it.
func (p purchaseConfirmPage) PurchasePath() string   { return purchasePath(p.PurchaseID) }
func (p purchaseConfirmPage) PurchaseNumber() string { return purchaseNumber(p.PurchaseID) }

// ReturnPath and ReturnNumber link a return of the purchase and name it.
func (p purchaseConfirmPage) ReturnPath(id int64) string { return purchaseReturnPath(p.PurchaseID, id) }
func (purchaseConfirmPage) ReturnNumber(id int64) string { return returnNumber(id) }

// editPurchaseForm shows the purchase's cart and fields to change, with the
// version they were read at. A voided purchase can't be edited, so its
// receipt is shown instead, saying so.
func (s *site) editPurchaseForm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.purchaseID(w, r)
	if !ok {
		return
	}
	purchase, err := s.purchases.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoPurchase) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !purchase.VoidedAt.IsZero() {
		s.refuse(w, r, &url.URL{Path: purchasePath(id)}, purchaseVoidedEdit, "", nil)
		return
	}
	live := liveLines(purchase)
	p := purchaseFormPage{
		viewer:     viewerOf(r.Context()),
		PurchaseID: id,
		Version:    purchase.Version,
		Fields:     purchaseFields{Supplier: purchase.Supplier, Reference: purchase.Reference, Note: purchase.Note},
		Lines:      make([]cartLine, len(live)),
	}
	for i, l := range live {
		p.Lines[i] = cartLine{
			ItemText: strconv.FormatInt(l.ItemID, 10),
			Quantity: strconv.FormatInt(l.Quantity, 10),
			itemID:   l.ItemID,
			quantity: l.Quantity,
		}
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(purchaseEditPath(id))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillPurchaseForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	// The costs are written as the form reads them back, once the currency
	// is read.
	if p.setting != nil {
		for i, l := range live {
			p.Lines[i].Cost = p.setting.Currency.Format(l.UnitCost)
		}
	}
	s.show(w, r, http.StatusOK, p)
}

// updatePurchase changes the purchase to what the edit form sent, at the
// version it was read at, and goes to its receipt. An edit that re-costs
// later sales is first shown as a confirmation step, which sends the same
// form again with confirm=1 to save it, or with cancel=1 to change it.
func (s *site) updatePurchase(w http.ResponseWriter, r *http.Request) {
	id, ok := s.purchaseID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, purchaseEditPath(id), purchaseTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	f := purchaseFieldsFrom(r)
	lines, ok := cartFrom(r, fieldLineCost)
	if !ok {
		s.refuse(w, r, &url.URL{Path: purchaseEditPath(id)}, purchaseCartUnread, "", nil)
		return
	}
	p := purchaseFormPage{viewer: viewerOf(r.Context()), PurchaseID: id, Version: version, Fields: f, Lines: lines}
	if r.PostFormValue(fieldCancel) != "" {
		if err := s.fillPurchaseForm(r.Context(), &p); err != nil {
			s.fail(w, r, err)
			return
		}
		s.show(w, r, http.StatusOK, p)
		return
	}
	in := ledger.PurchaseEdit{Version: version, Purchase: newPurchaseOf(f, lines)}
	if !isConfirmed(r) {
		preview, err := s.purchases.PreviewEdit(r.Context(), id, in)
		if err != nil {
			s.refusePurchaseEdit(w, r, p, err)
			return
		}
		if len(preview.Sales) > 0 {
			c := purchaseConfirmPage{PurchaseID: id, Action: purchaseEditPath(id), Sent: sentEdit(r, "version", fieldSupplier, fieldReference, fieldNote, fieldLineItem, fieldLineQty, fieldLineCost)}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.purchases.Edit(r.Context(), s.actorOf(r), id, in); err != nil {
		s.refusePurchaseEdit(w, r, p, err)
		return
	}
	http.Redirect(w, r, purchasePath(id), http.StatusSeeOther)
}

// isConfirmed says the form was sent from a confirmation step's Confirm.
func isConfirmed(r *http.Request) bool { return r.PostFormValue(fieldConfirm) == "1" }

// sentEdit is the edit form r sent, field by field, for the confirmation
// step to send again. Only the fields named are kept, which are the ones the
// form has, so the step never echoes what the request made up.
func sentEdit(r *http.Request, names ...string) []sentField {
	sent := []sentField{}
	for _, name := range names {
		for _, v := range r.PostForm[name] {
			sent = append(sent, sentField{Name: name, Value: v})
		}
	}
	return sent
}

// confirmPurchaseChange shows the confirmation step p of a change whose
// preview re-costs sales: the page of them the form asks for, and the items
// whose stock it changes.
func (s *site) confirmPurchaseChange(w http.ResponseWriter, r *http.Request, p purchaseConfirmPage, preview ledger.Preview) {
	p.viewer = viewerOf(r.Context())
	var err error
	if p.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	p.AllSales = len(preview.Sales)
	p.Pages = max(1, (p.AllSales+tablePageSize-1)/tablePageSize)
	page, err := strconv.Atoi(r.PostFormValue(fieldPage))
	if err != nil {
		page = 1
	}
	p.Page = min(max(page, 1), p.Pages)
	start := (p.Page - 1) * tablePageSize
	p.Sales = preview.Sales[start:min(start+tablePageSize, p.AllSales)]
	p.Items = preview.Items
	p.Refunds = preview.Refunds
	p.Returns = preview.Returns
	s.show(w, r, http.StatusOK, p)
}

// refusePurchaseEdit answers an edit the ledger refused: the error page for
// a purchase that does not exist; the edit form as the purchase is now, or
// its receipt when it is voided, each saying why in a toast; otherwise the
// form again with what was sent, each refused line marked with every reason.
// A refusal of a line the form does not hold names its item in the toast.
func (s *site) refusePurchaseEdit(w http.ResponseWriter, r *http.Request, p purchaseFormPage, err error) {
	id := p.PurchaseID
	switch {
	case errors.Is(err, ledger.ErrNoPurchase):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		// Nothing sent is kept: the form comes back with the purchase as it is now.
		s.refuse(w, r, &url.URL{Path: purchaseEditPath(id)}, purchaseStale, "", nil)
		return
	case errors.Is(err, ledger.ErrVoided):
		s.refuse(w, r, &url.URL{Path: purchasePath(id)}, purchaseVoidedEdit, "", nil)
		return
	}
	refused := ledger.LineErrors(err)
	stock := stockRefusals(err)
	isOutside := slices.ContainsFunc(refused, func(l ledger.LineError) bool { return l.LineIndex() < 0 })
	if len(stock) == 0 && !isOutside {
		s.refusePurchase(w, r, p, err)
		return
	}
	if err := s.fillPurchaseForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	current, getErr := s.purchases.Get(r.Context(), id)
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	named := itemsOf(current)
	outside := []messagePart{}
	isMarked := false
	for _, line := range refused {
		switch e := line.(type) {
		case *ledger.ArchivedError:
			if e.Line < 0 {
				outside = append(outside, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived, so its line can't be removed."})
				continue
			}
			addLineReason(p.Lines, e.Line, purchaseLineArchived)
			isMarked = true
		case *ledger.LimitError:
			addLineReason(p.Lines, e.Line, purchaseLineOverLimit)
			isMarked = true
		}
	}
	for _, sr := range stock {
		if i := slices.IndexFunc(p.Lines, func(l cartLine) bool { return l.itemID == sr.itemID }); i >= 0 {
			p.Lines[i].addTimedReason(sr.reason(p.Lines[i].Unit))
			isMarked = true
			continue
		}
		outside = append(outside, named.stockReason(sr)...)
	}
	text := purchaseNotSaved
	if isMarked {
		text = purchaseRefused
	}
	p.Reasons = map[string]string{}
	p.Toasts = []toast{{Text: text, Parts: outside, IsError: true}}
	s.show(w, r, http.StatusConflict, p)
}

// stockRefusal is a refusal of a change to a purchase for what it does to an
// item's stock later on: at the time at, the stock would fall to stock, a
// negative number, or go over a limit when isLimit.
type stockRefusal struct {
	itemID  int64
	at      time.Time
	stock   int64
	isLimit bool
}

// reason says why, in a phrase to end a sentence with that ends in the time,
// given the item's unit.
func (sr stockRefusal) reason(unit string) []messagePart {
	at := messagePart{At: sr.at}
	if sr.isLimit {
		return []messagePart{{Text: "stock would go over its limit on "}, at}
	}
	quantity := strconv.FormatInt(sr.stock, 10)
	if sr.stock < 0 {
		quantity = "−" + strconv.FormatInt(-sr.stock, 10)
	}
	if unit != "" {
		quantity += " " + unit
	}
	return []messagePart{{Text: "stock would fall to " + quantity + " on "}, at}
}

// stockRefusals returns every refusal in err's tree of what a change does to
// an item's stock later on, in the order found.
func stockRefusals(err error) []stockRefusal {
	found := []stockRefusal{}
	var walk func(err error)
	walk = func(err error) {
		switch e := err.(type) {
		case *ledger.ShortfallError:
			found = append(found, stockRefusal{itemID: e.ItemID, at: e.At, stock: e.Stock})
		case *ledger.TimelineLimitError:
			found = append(found, stockRefusal{itemID: e.ItemID, at: e.At, isLimit: true})
		case interface{ Unwrap() []error }:
			for _, child := range e.Unwrap() {
				walk(child)
			}
		case interface{ Unwrap() error }:
			walk(e.Unwrap())
		}
	}
	walk(err)
	return found
}

// namedItem is an item of a purchase's lines as a refusal names it.
type namedItem struct {
	SKU  string
	Name string
	Unit string
}

// purchaseItems are the items of a purchase's lines, by ID.
type purchaseItems map[int64]namedItem

// itemsOf are the items of every line of p, removed ones included.
func itemsOf(p ledger.Purchase) purchaseItems {
	items := purchaseItems{}
	for _, l := range p.Lines {
		items[l.ItemID] = namedItem{SKU: l.ItemSKU, Name: l.ItemName, Unit: l.ItemUnit}
	}
	return items
}

// stockReason is the sentence that names sr's item and says why, led by a
// space so that it follows a message.
func (items purchaseItems) stockReason(sr stockRefusal) []messagePart {
	parts := []messagePart{{Text: " " + items.label(sr.itemID, "") + ": "}}
	parts = append(parts, sr.reason(items[sr.itemID].Unit)...)
	return append(parts, messagePart{Text: "."})
}

// label names the item id by its name and SKU, or by sku alone, else its ID,
// when it is not one of the purchase's.
func (items purchaseItems) label(id int64, sku string) string {
	it, ok := items[id]
	switch {
	case ok:
		return it.Name + " (" + it.SKU + ")"
	case sku != "":
		return sku
	}
	return "Item " + strconv.FormatInt(id, 10)
}
