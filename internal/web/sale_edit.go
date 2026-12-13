package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// Each refusal of an edit to a sale is worded here, never by the error's own
// text. A refused line says why beside it; a refusal of a line the form does
// not hold, one the edit removes, is named in the toast.
const (
	saleNotSaved   = "The sale was not saved."
	saleStale      = "This sale was changed by someone else, so it was not saved; here it is as it is now."
	saleVoidedEdit = "This sale is voided, so it can't be edited."
)

// saleEditPath is the edit form of sale id.
func saleEditPath(id int64) string {
	return salePath(id) + "/edit"
}

// editSaleForm shows the sale's cart and fields to change, with the version
// they were read at. A voided sale can't be edited, so its receipt is shown
// instead, saying so.
func (s *site) editSaleForm(w http.ResponseWriter, r *http.Request) {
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
	if !sale.VoidedAt.IsZero() {
		s.refuse(w, r, &url.URL{Path: salePath(id)}, saleVoidedEdit, "", nil)
		return
	}
	live := liveSaleLines(sale)
	p := saleFormPage{
		viewer:  viewerOf(r.Context()),
		SaleID:  id,
		Version: sale.Version,
		Fields:  saleFields{Client: sale.Client, Reference: sale.Reference, Note: sale.Note},
		Lines:   make([]cartLine, len(live)),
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
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(saleEditPath(id))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillSaleForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	// The prices are written as the form reads them back, once the currency
	// is read.
	if p.setting != nil {
		for i, l := range live {
			p.Lines[i].Cost = p.setting.Currency.Format(l.UnitPrice)
		}
	}
	s.show(w, r, http.StatusOK, p)
}

// liveSaleLines are the lines of sale not removed, in line order.
func liveSaleLines(sale ledger.Sale) []ledger.SaleLine {
	return slices.DeleteFunc(slices.Clone(sale.Lines), func(l ledger.SaleLine) bool { return !l.RemovedAt.IsZero() })
}

// updateSale changes the sale to what the edit form sent, at the version it
// was read at, and goes to its receipt. An edit that re-costs later sales is
// first shown as a confirmation step, which sends the same form again with
// confirm=1 to save it, or with cancel=1 to change it.
func (s *site) updateSale(w http.ResponseWriter, r *http.Request) {
	id, ok := s.saleID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, saleEditPath(id), saleTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	f := saleFieldsFrom(r)
	lines, ok := cartFrom(r, fieldLinePrice)
	if !ok {
		s.refuse(w, r, &url.URL{Path: saleEditPath(id)}, saleCartUnread, "", nil)
		return
	}
	p := saleFormPage{viewer: viewerOf(r.Context()), SaleID: id, Version: version, Fields: f, Lines: lines}
	if r.PostFormValue(fieldCancel) != "" {
		if err := s.fillSaleForm(r.Context(), &p); err != nil {
			s.fail(w, r, err)
			return
		}
		s.show(w, r, http.StatusOK, p)
		return
	}
	in := ledger.SaleEdit{Version: version, Sale: newSaleOf(f, lines)}
	if !isConfirmed(r) {
		preview, err := s.sales.PreviewEdit(r.Context(), id, in)
		if err != nil {
			s.refuseSaleEdit(w, r, p, err)
			return
		}
		if recosts(preview) {
			c := purchaseConfirmPage{
				SaleID: id,
				Action: saleEditPath(id),
				Sent:   sentEdit(r, "version", fieldClient, fieldReference, fieldNote, fieldLineItem, fieldLineQty, fieldLinePrice),
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.sales.Edit(r.Context(), s.actorOf(r), id, in); err != nil {
		s.refuseSaleEdit(w, r, p, err)
		return
	}
	http.Redirect(w, r, salePath(id), http.StatusSeeOther)
}

// refuseSaleEdit answers an edit the ledger refused: the error page for a
// sale that does not exist; the edit form as the sale is now, or its receipt
// when it is voided, each saying why in a toast; otherwise the form again with
// what was sent, each refused line marked with every reason. A refusal of a
// line the form does not hold names its item in the toast.
func (s *site) refuseSaleEdit(w http.ResponseWriter, r *http.Request, p saleFormPage, err error) {
	id := p.SaleID
	switch {
	case errors.Is(err, ledger.ErrNoSale):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		// Nothing sent is kept: the form comes back with the sale as it is now.
		s.refuse(w, r, &url.URL{Path: saleEditPath(id)}, saleStale, "", nil)
		return
	case errors.Is(err, ledger.ErrSaleVoided):
		s.refuse(w, r, &url.URL{Path: salePath(id)}, saleVoidedEdit, "", nil)
		return
	}
	refused := ledger.LineErrors(err)
	stock := stockRefusals(err)
	noAverage := noAverageRefusals(err)
	isOutside := slices.ContainsFunc(refused, func(l ledger.LineError) bool { return l.LineIndex() < 0 })
	if len(stock) == 0 && len(noAverage) == 0 && !isOutside {
		s.refuseSale(w, r, p, err)
		return
	}
	if err := s.fillSaleForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	current, getErr := s.sales.Get(r.Context(), id)
	if getErr != nil {
		s.fail(w, r, getErr)
		return
	}
	named := saleItemsOf(current)
	outside := []messagePart{}
	for _, line := range refused {
		if e, ok := line.(*ledger.ArchivedError); ok && e.Line < 0 {
			outside = append(outside, messagePart{Text: " " + named.label(e.ItemID, e.SKU) + " is archived, so its line can't be removed."})
		}
	}
	addStockReasons(p.Lines, refused)
	isMarked := slices.ContainsFunc(refused, func(l ledger.LineError) bool { return l.LineIndex() >= 0 })
	for _, sr := range stock {
		if i := slices.IndexFunc(p.Lines, func(l cartLine) bool { return l.itemID == sr.itemID }); i >= 0 {
			p.Lines[i].addTimedReason(sr.reason(p.Lines[i].Unit))
			isMarked = true
			continue
		}
		outside = append(outside, named.stockReason(sr)...)
	}
	outside = append(outside, named.noAverageReasons(noAverage)...)
	text := saleNotSaved
	if isMarked {
		text = saleRefused
	}
	p.Reasons = map[string]string{}
	p.Toasts = []toast{{Text: text, Parts: outside, IsError: true}}
	s.show(w, r, http.StatusConflict, p)
}
