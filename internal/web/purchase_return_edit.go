package web

import (
	"net/http"
	"net/url"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// purchaseReturnEditPath is the edit form of return id of the purchase
// purchaseID.
func purchaseReturnEditPath(purchaseID, id int64) string {
	return purchaseReturnPath(purchaseID, id) + "/edit"
}

// openPurchaseReturnEdit reads the return and purchase in the path for a
// change to the return. A return or purchase that does not exist is the error
// page, and a return that is voided, or whose purchase is, its page, which
// says so in a toast; ok is false for all of these.
func (s *site) openPurchaseReturnEdit(w http.ResponseWriter, r *http.Request) (ret ledger.PurchaseReturn, purchase ledger.Purchase, ok bool) {
	ret, purchase, ok = s.openPurchaseReturn(w, r)
	if !ok {
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	to := &url.URL{Path: purchaseReturnPath(purchase.ID, ret.ID)}
	if !ret.VoidedAt.IsZero() {
		s.refuse(w, r, to, returnVoidedEdit, "", nil)
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	if !purchase.VoidedAt.IsZero() {
		s.refuse(w, r, to, returnPurchaseVoidedEdit, "", nil)
		return ledger.PurchaseReturn{}, ledger.Purchase{}, false
	}
	return ret, purchase, true
}

// editPurchaseReturnForm shows the form that changes the return in the path,
// filled with the return as it is now and carrying its version, with why the
// last save was refused in a toast when one waits to be shown. A voided
// return, or one of a voided purchase, can't be edited, so its page is shown
// instead, saying so.
func (s *site) editPurchaseReturnForm(w http.ResponseWriter, r *http.Request) {
	ret, purchase, ok := s.openPurchaseReturnEdit(w, r)
	if !ok {
		return
	}
	p, err := s.returnFormOf(r, purchase, ret)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(purchaseReturnEditPath(purchase.ID, ret.ID))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// updatePurchaseReturn changes the return to what the edit form sent, at the
// version it was read at, and goes to its page. A line set to 0 or left out
// is removed. An edit that re-costs later sales is first shown as a
// confirmation step, which sends the same form again with confirm=1 to save
// it, or with cancel=1 to change it. A refusal shows the form again with what
// was sent.
func (s *site) updatePurchaseReturn(w http.ResponseWriter, r *http.Request) {
	ret, purchase, ok := s.openPurchaseReturnEdit(w, r)
	if !ok {
		return
	}
	id := ret.ID
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, purchaseReturnEditPath(purchase.ID, id), returnTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	p, err := s.returnFormOf(r, purchase, ret)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Version = version
	p.Note = r.PostFormValue(fieldNote)
	// A line the form does not send is one the edit removes.
	for i := range p.Lines {
		p.Lines[i].Quantity = "0"
	}
	lines, sentAt, isRead := readReturnLines(r, p.Lines)
	in := ledger.EditPurchaseReturn{Note: p.Note, Lines: lines.Lines}
	if r.PostFormValue(fieldCancel) != "" {
		for i := range p.Lines {
			p.Lines[i].Reason = nil
		}
		s.show(w, r, http.StatusOK, p)
		return
	}
	refused := returnRefusal{page: p, purchase: purchase, sentAt: sentAt}
	switch {
	case !isRead:
		s.showRefusedReturn(w, r, p, http.StatusUnprocessableEntity, []toast{{Text: returnRefused, IsError: true}})
		return
	case len(in.Lines) == 0:
		s.showRefusedReturn(w, r, p, http.StatusUnprocessableEntity, []toast{{Text: returnNoQuantity, IsError: true}})
		return
	}
	if !isConfirmed(r) {
		preview, err := s.purchaseReturns.PreviewEdit(r.Context(), id, version, in)
		if err != nil {
			s.refuseReturn(w, r, refused, err)
			return
		}
		if len(preview.Sales) > 0 {
			names := []string{"version", fieldNote}
			for _, l := range p.Lines {
				names = append(names, l.Field())
			}
			c := purchaseConfirmPage{
				PurchaseID: purchase.ID,
				ReturnID:   id,
				Action:     purchaseReturnEditPath(purchase.ID, id),
				Sent:       sentEdit(r, names...),
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.purchaseReturns.Edit(r.Context(), s.actorOf(r), id, version, in); err != nil {
		s.refuseReturn(w, r, refused, err)
		return
	}
	http.Redirect(w, r, purchaseReturnPath(purchase.ID, id), http.StatusSeeOther)
}
