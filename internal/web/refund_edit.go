package web

import (
	"net/http"
	"net/url"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// refundEditPath is the edit form of refund id of the sale saleID.
func refundEditPath(saleID, id int64) string {
	return refundPath(saleID, id) + "/edit"
}

// openRefundEdit reads the refund and sale in the path for a change to the
// refund. A refund or sale that does not exist is the error page, and a
// refund that is voided, or whose sale is, its page, which says so in a
// toast; ok is false for all of these.
func (s *site) openRefundEdit(w http.ResponseWriter, r *http.Request) (refund ledger.Refund, sale ledger.Sale, ok bool) {
	refund, sale, ok = s.openRefund(w, r)
	if !ok {
		return ledger.Refund{}, ledger.Sale{}, false
	}
	to := &url.URL{Path: refundPath(sale.ID, refund.ID)}
	if !refund.VoidedAt.IsZero() {
		s.refuse(w, r, to, refundVoidedEdit, "", nil)
		return ledger.Refund{}, ledger.Sale{}, false
	}
	if !sale.VoidedAt.IsZero() {
		s.refuse(w, r, to, refundSaleVoidedEdit, "", nil)
		return ledger.Refund{}, ledger.Sale{}, false
	}
	return refund, sale, true
}

// editRefundForm shows the form that changes the refund in the path, filled
// with the refund as it is now and carrying its version, with why the last
// save was refused in a toast when one waits to be shown. A voided refund, or
// one of a voided sale, can't be edited, so its page is shown instead, saying
// so.
func (s *site) editRefundForm(w http.ResponseWriter, r *http.Request) {
	refund, sale, ok := s.openRefundEdit(w, r)
	if !ok {
		return
	}
	p, err := s.refundFormOf(r, sale, refund)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(refundEditPath(sale.ID, refund.ID))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// updateRefund changes the refund to what the edit form sent, at the version
// it was read at, and goes to its page. A line set to 0 or left out is
// removed. An edit that re-costs later sales is first shown as a confirmation
// step, which sends the same form again with confirm=1 to save it, or with
// cancel=1 to change it. A refusal shows the form again with what was sent.
func (s *site) updateRefund(w http.ResponseWriter, r *http.Request) {
	refund, sale, ok := s.openRefundEdit(w, r)
	if !ok {
		return
	}
	id := refund.ID
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, refundEditPath(sale.ID, id), refundTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	p, err := s.refundFormOf(r, sale, refund)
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
	lines, sentAt, isRead := readRefundLines(r, p.Lines)
	in := ledger.EditRefund{Note: p.Note, Lines: lines.Lines}
	if r.PostFormValue(fieldCancel) != "" {
		for i := range p.Lines {
			p.Lines[i].Reason = nil
		}
		s.show(w, r, http.StatusOK, p)
		return
	}
	refused := refundRefusal{page: p, sale: sale, sentAt: sentAt}
	switch {
	case !isRead:
		s.showRefusedRefund(w, r, p, http.StatusUnprocessableEntity, []toast{{Text: refundRefused, IsError: true}})
		return
	case len(in.Lines) == 0:
		s.showRefusedRefund(w, r, p, http.StatusUnprocessableEntity, []toast{{Text: refundNoQuantity, IsError: true}})
		return
	}
	if !isConfirmed(r) {
		preview, err := s.refunds.PreviewEdit(r.Context(), id, version, in)
		if err != nil {
			s.refuseRefund(w, r, refused, err)
			return
		}
		if len(preview.Sales) > 0 {
			names := []string{"version", fieldNote}
			for _, l := range p.Lines {
				names = append(names, l.Field())
			}
			c := purchaseConfirmPage{
				SaleID:   sale.ID,
				RefundID: id,
				Action:   refundEditPath(sale.ID, id),
				Sent:     sentEdit(r, names...),
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	if _, err := s.refunds.Edit(r.Context(), s.actorOf(r), id, version, in); err != nil {
		s.refuseRefund(w, r, refused, err)
		return
	}
	http.Redirect(w, r, refundPath(sale.ID, id), http.StatusSeeOther)
}
