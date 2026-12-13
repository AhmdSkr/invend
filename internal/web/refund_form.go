package web

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// fieldRefundQuantity leads the name of each quantity a refund form sends:
// the number of the sale line it refunds follows it.
const fieldRefundQuantity = "quantity_"

// Each refusal on the refund form is worded here, never by the error's own
// text. A refused line says why beside it, in the ledger's own sentence.
const (
	refundRefused     = "The refund was not saved. Check the marked lines and fields."
	refundNotSaved    = "The refund was not saved."
	refundTooLarge    = "The form was too large to read, so nothing was saved."
	refundNoQuantity  = "Enter how many units to refund on at least one line."
	refundNotWhole    = "Enter a whole number of units, 0 or more."
	refundKeyReused   = "This form was already used for a different refund, so nothing was saved. Save it again to record this one."
	refundBadKey      = "The form's key was missing or unreadable, so nothing was saved. Save it again."
	refundVoidedSale  = "This sale is voided, so it can't be refunded."
	refundAllRefunded = "All of this line is refunded."
	refundArchived    = "This item is archived."

	refundStale          = "This refund was changed by someone else, so it was not saved; here it is as it is now."
	refundVoidedEdit     = "This refund is voided, so it can't be edited."
	refundSaleVoidedEdit = "This refund's sale is voided, so it can't be edited."
)

// refundFormLine is a line of the refund form: a live line of the sale, how
// many of its units were Sold, how many of them other refunds took (Done),
// how many are Left to refund, and the Quantity the form holds, as text, 0 on
// a new form or what a refused one sent. Reason says why the line was refused.
type refundFormLine struct {
	LineNo     int64
	SKU        string
	Name       string
	Unit       string
	Sold       int64
	Done       int64
	Left       int64
	IsArchived bool
	Quantity   string
	Reason     []messagePart

	itemID int64
	isHeld bool
}

// Field is the name of the line's quantity, and its input's ID.
func (l refundFormLine) Field() string { return fieldRefundQuantity + strconv.FormatInt(l.LineNo, 10) }

// IsText says what the form holds is not a whole number, as a refused one may
// send, so its input shows it as typed.
func (l refundFormLine) IsText() bool {
	_, err := strconv.ParseInt(l.Quantity, 10, 64)
	return err != nil
}

// CanTake says the line takes units: it has some left, and its item is not
// archived.
func (l refundFormLine) CanTake() bool { return l.Left > 0 && !l.IsArchived }

// IsFixed says the line is shown but can't be changed though the refund holds
// units on it: its item is archived. Its input is read-only, not disabled, so
// that the form still sends it and the edit keeps the line as it is.
func (l refundFormLine) IsFixed() bool { return l.IsArchived && l.isHeld }

// WhyNone says why a line takes no units, empty when it takes some.
func (l refundFormLine) WhyNone() string {
	switch {
	case l.IsArchived:
		return refundArchived
	case l.Left < 1:
		return refundAllRefunded
	}
	return ""
}

// addReason adds a sentence, which may name times, to why the line was
// refused: capitalised, with a full stop.
func (l *refundFormLine) addReason(reason ...messagePart) {
	if len(reason) == 0 {
		return
	}
	if len(l.Reason) > 0 {
		l.Reason = append(l.Reason, messagePart{Text: " "})
	}
	parts := slices.Clone(reason)
	parts[0].Text = capitalised(parts[0].Text)
	last := parts[len(parts)-1]
	if !last.At.IsZero() || !strings.HasSuffix(last.Text, ".") {
		parts = append(parts, messagePart{Text: "."})
	}
	l.Reason = append(l.Reason, parts...)
}

// refundFormPage is the form that makes a refund of the sale SaleID, made at
// SaleAt, or when RefundID is set changes that refund, read at Version, which
// was made at MadeAt by MadeBy. Lines are the sale's live lines, and Note what
// the note holds. Reasons say why the note was
// refused, by its name, and why the lines as a whole were. Key is the
// idempotency key a new refund's form sends. Toasts are as on itemsPage.
type refundFormPage struct {
	viewer
	SaleID   int64
	RefundID int64
	Version  int64
	SaleAt   time.Time
	MadeAt   time.Time
	MadeBy   string
	Note     string
	Lines    []refundFormLine
	Reasons  map[string]string
	Key      string
	Toasts   []toast
}

func (refundFormPage) templateName() string { return "refund-form" }
func (p refundFormPage) Title() string {
	if p.IsNew() {
		return "New refund"
	}
	return "Edit refund " + refundNumber(p.RefundID)
}
func (refundFormPage) Section() string { return "sales" }

// IsNew says the form makes a refund rather than changing one.
func (p refundFormPage) IsNew() bool { return p.RefundID == 0 }

// RefundPath and RefundNumber link the refund the form changes and name it.
func (p refundFormPage) RefundPath() string   { return refundPath(p.SaleID, p.RefundID) }
func (p refundFormPage) RefundNumber() string { return refundNumber(p.RefundID) }

// NamesTime says the heading, a toast or a line's reason names a time, for local-time.js
// to show in the viewer's own zone.
func (p refundFormPage) NamesTime() bool {
	if !p.SaleAt.IsZero() || !p.MadeAt.IsZero() {
		return true
	}
	inToast := slices.ContainsFunc(p.Toasts, func(t toast) bool { return namesTime(t.Parts) })
	return inToast || slices.ContainsFunc(p.Lines, func(l refundFormLine) bool { return namesTime(l.Reason) })
}

// Action is where the form is sent, and CancelPath where Cancel leads.
func (p refundFormPage) Action() string {
	if p.IsNew() {
		return newRefundPath(p.SaleID)
	}
	return refundEditPath(p.SaleID, p.RefundID)
}

func (p refundFormPage) CancelPath() string {
	if p.IsNew() {
		return salePath(p.SaleID)
	}
	return refundPath(p.SaleID, p.RefundID)
}

// SalePath links the sale.
func (p refundFormPage) SalePath() string { return salePath(p.SaleID) }

// SaleNumber names the sale as its receipt does.
func (p refundFormPage) SaleNumber() string { return saleNumber(p.SaleID) }

// Header is the heading of the form: its title, for a change the refund's
// date and maker, and the sale it is of.
func (p refundFormPage) Header() docFormHeader {
	sale := docRef{Kind: "Sale", Number: p.SaleNumber(), Href: p.SalePath()}
	if p.IsNew() {
		return docFormHeader{
			Title:   "New refund",
			Context: &docContext{Verb: "New refund of", Icon: "sales", Ref: sale, At: p.SaleAt},
		}
	}
	return docFormHeader{
		Title: "Edit Refund", Number: p.RefundNumber(), At: p.MadeAt, MadeBy: p.MadeBy,
		Context: &docContext{Verb: "Refund of", Icon: "sales", Ref: sale, At: p.SaleAt},
	}
}

// Crumbs is the trail above the form.
func (p refundFormPage) Crumbs() []docCrumb {
	crumbs := []docCrumb{{Label: "Sales", Href: "/sales"}, {Label: "Sale " + p.SaleNumber(), Href: p.SalePath()}}
	if p.IsNew() {
		return append(crumbs, docCrumb{Label: "New refund"})
	}
	return append(crumbs, docCrumb{Label: "Refund " + p.RefundNumber(), Href: p.RefundPath()}, docCrumb{Label: "Edit"})
}

// Reason is why field was refused, or "" when it was not.
func (p refundFormPage) Reason(field string) string { return p.Reasons[field] }

// openRefundSale reads the sale in the path for a refund of it. A sale that
// does not exist is the error page, and a voided one its receipt, which says
// so in a toast; ok is false for both.
func (s *site) openRefundSale(w http.ResponseWriter, r *http.Request) (sale ledger.Sale, ok bool) {
	id, ok := s.saleID(w, r)
	if !ok {
		return ledger.Sale{}, false
	}
	sale, err := s.sales.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoSale) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return ledger.Sale{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return ledger.Sale{}, false
	}
	if !sale.VoidedAt.IsZero() {
		s.refuse(w, r, &url.URL{Path: salePath(id)}, refundVoidedSale, "", nil)
		return ledger.Sale{}, false
	}
	return sale, true
}

// refundFormOf is the form that refunds the live lines of sale, each as it
// stands now with 0 units asked for. For a live refund of the sale, held, it
// is the form that changes it: each line asks for the units the refund holds
// on it, and the units left to refund count those.
func (s *site) refundFormOf(r *http.Request, sale ledger.Sale, held ledger.Refund) (refundFormPage, error) {
	live := liveSaleLines(sale)
	ids := make([]int64, 0, len(live))
	for _, l := range live {
		ids = append(ids, l.ItemID)
	}
	items, err := s.purchases.CartItems(r.Context(), ids)
	if err != nil {
		return refundFormPage{}, err
	}
	archived := make(map[int64]bool, len(items))
	for _, it := range items {
		archived[it.ID] = it.IsArchived
	}
	p := refundFormPage{
		viewer:   viewerOf(r.Context()),
		SaleID:   sale.ID,
		RefundID: held.ID,
		Version:  held.Version,
		SaleAt:   sale.CreatedAt,
		MadeAt:   held.CreatedAt,
		MadeBy:   held.MadeByName,
		Note:     held.Note,
		Lines:    make([]refundFormLine, len(live)),
		Reasons:  map[string]string{},
	}
	own := make(map[int64]int64, len(held.Lines))
	for _, l := range held.Lines {
		if l.RemovedAt.IsZero() {
			own[l.SaleLineNo] = l.Quantity
		}
	}
	for i, l := range live {
		p.Lines[i] = refundFormLine{
			LineNo: l.LineNo, SKU: l.ItemSKU, Name: l.ItemName, Unit: l.ItemUnit,
			Sold: l.Quantity, Done: l.Refunded - own[l.LineNo],
			Left: l.Quantity - l.Refunded + own[l.LineNo], IsArchived: archived[l.ItemID],
			Quantity: strconv.FormatInt(own[l.LineNo], 10), itemID: l.ItemID, isHeld: own[l.LineNo] > 0,
		}
	}
	return p, nil
}

// newRefundForm shows the form that refunds the sale in the path, with a
// fresh key, and with why the last one was refused in a toast when one waits
// to be shown. A voided sale can't be refunded, so its receipt is shown
// instead, saying so.
func (s *site) newRefundForm(w http.ResponseWriter, r *http.Request) {
	sale, ok := s.openRefundSale(w, r)
	if !ok {
		return
	}
	p, err := s.refundFormOf(r, sale, ledger.Refund{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Key = newFormKey()
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(newRefundPath(sale.ID))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// createRefund stores the refund the form sent and goes to its page, also
// when the key was used before for this same refund. A refund that re-costs
// later sales is first shown as a confirmation step, which sends the same
// form again with confirm=1 to save it, or with cancel=1 to change it. A
// refusal shows the form again with what was sent.
func (s *site) createRefund(w http.ResponseWriter, r *http.Request) {
	sale, ok := s.openRefundSale(w, r)
	if !ok {
		return
	}
	id := sale.ID
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, newRefundPath(id), refundTooLarge)
		return
	}
	p, err := s.refundFormOf(r, sale, ledger.Refund{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Note = r.PostFormValue(fieldNote)
	p.Key = r.PostFormValue(fieldKey)
	in, sentAt, isRead := readRefundLines(r, p.Lines)
	in.SaleID, in.Note = id, p.Note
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
	case idempotency.CheckKey(p.Key) != nil:
		s.refuseRefund(w, r, refused, idempotency.ErrBadKey)
		return
	}
	if !isConfirmed(r) {
		preview, err := s.refunds.PreviewCreate(r.Context(), s.actorOf(r), p.Key, in)
		if err != nil {
			s.refuseRefund(w, r, refused, err)
			return
		}
		if recosts(preview) {
			names := []string{fieldKey, fieldNote}
			for _, l := range p.Lines {
				names = append(names, l.Field())
			}
			c := purchaseConfirmPage{
				SaleID:   id,
				IsRefund: true,
				Action:   newRefundPath(id),
				Sent:     sentEdit(r, names...),
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	made, _, err := s.refunds.Create(r.Context(), s.actorOf(r), p.Key, in)
	if err != nil {
		s.refuseRefund(w, r, refused, err)
		return
	}
	http.Redirect(w, r, refundPath(id, made.ID), http.StatusSeeOther)
}

// readRefundLines reads the quantity the form sent for each of lines, in
// place, and returns the refund they make: a line asking for 0 or sending
// nothing is left out. sentAt holds, for each line of the refund, the place of
// its form line in lines. isRead is false when a quantity is not a whole
// number, 0 or more, which is then the reason of its line.
func readRefundLines(r *http.Request, lines []refundFormLine) (in ledger.NewRefund, sentAt []int, isRead bool) {
	in.Lines = []ledger.NewRefundLine{}
	sentAt = []int{}
	isRead = true
	for i := range lines {
		l := &lines[i]
		sent, has := r.PostForm[l.Field()]
		if !has || len(sent) == 0 {
			continue
		}
		text := strings.TrimSpace(sent[0])
		l.Quantity = text
		n, err := strconv.ParseInt(text, 10, 64)
		switch {
		case text == "":
			l.Quantity = "0"
			continue
		case err != nil || n < 0:
			l.addReason(messagePart{Text: refundNotWhole})
			isRead = false
			continue
		case n == 0:
			continue
		}
		in.Lines = append(in.Lines, ledger.NewRefundLine{SaleLineNo: l.LineNo, Quantity: n})
		sentAt = append(sentAt, i)
	}
	return in, sentAt, isRead
}

// refundRefusal is what answering a refused refund needs: the form as it was
// sent, the sale it is for, and for each line of the refund asked for the
// place of its form line.
type refundRefusal struct {
	page   refundFormPage
	sale   ledger.Sale
	sentAt []int
}

// showRefusedRefund shows the form p again with what was sent and toasts.
func (s *site) showRefusedRefund(w http.ResponseWriter, r *http.Request, p refundFormPage, status int, toasts []toast) {
	p.Toasts = toasts
	s.show(w, r, status, p)
}

// refuseRefund answers a refund the ledger refused: the error page for a sale
// that does not exist, the receipt, saying so in a toast, for one that is
// voided, otherwise the form again with what was sent, each refused line
// marked with every reason and one short toast saying the refund was not
// saved. A key that is the fault is replaced with a fresh one, as the same
// would be refused again. An error that is not a refusal is a failure.
func (s *site) refuseRefund(w http.ResponseWriter, r *http.Request, f refundRefusal, err error) {
	p := f.page
	id := p.SaleID
	switch {
	case errors.Is(err, ledger.ErrNoSale):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrNoRefund):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		// Nothing sent is kept: the form comes back with the refund as it is now.
		s.refuse(w, r, &url.URL{Path: refundEditPath(id, p.RefundID)}, refundStale, "", nil)
		return
	case errors.Is(err, ledger.ErrRefundVoided):
		s.refuse(w, r, &url.URL{Path: refundPath(id, p.RefundID)}, refundVoidedEdit, "", nil)
		return
	case errors.Is(err, ledger.ErrSaleVoided) && !p.IsNew():
		s.refuse(w, r, &url.URL{Path: refundPath(id, p.RefundID)}, refundSaleVoidedEdit, "", nil)
		return
	case errors.Is(err, ledger.ErrSaleVoided):
		s.refuse(w, r, &url.URL{Path: salePath(id)}, refundVoidedSale, "", nil)
		return
	case errors.Is(err, idempotency.ErrKeyReused):
		p.Key = newFormKey()
		s.showRefusedRefund(w, r, p, http.StatusUnprocessableEntity, []toast{{Text: refundKeyReused, IsError: true}})
		return
	case errors.Is(err, idempotency.ErrBadKey):
		p.Key = newFormKey()
		s.showRefusedRefund(w, r, p, http.StatusBadRequest, []toast{{Text: refundBadKey, IsError: true}})
		return
	}
	// A refused line of the refund is marked on its form line.
	isMarked := false
	markAt := func(i int, reason ...messagePart) {
		if i >= 0 && i < len(f.sentAt) {
			p.Lines[f.sentAt[i]].addReason(reason...)
			isMarked = true
		}
	}
	status := http.StatusConflict
	invalid, isInvalid := errors.AsType[*ledger.ValidationError](err)
	if isInvalid {
		status = http.StatusUnprocessableEntity
		for _, fe := range invalid.Fields {
			rest, isLines := strings.CutPrefix(fe.Field, "lines")
			if !isLines {
				p.Reasons[fe.Field] = sentence(fe.Reason)
				continue
			}
			place, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
			n, convErr := strconv.Atoi(place)
			if place == "" || convErr != nil {
				p.Reasons["lines"] = sentence(fe.Reason)
				continue
			}
			markAt(n, messagePart{Text: fe.Reason})
		}
	}
	for _, line := range ledger.LineErrors(err) {
		e, ok := line.(*ledger.ArchivedError)
		if !ok {
			continue
		}
		if e.Line >= 0 {
			markAt(e.Line, messagePart{Text: refundArchived})
			continue
		}
		// A line the request left out, which the edit would remove.
		if i := slices.IndexFunc(p.Lines, func(l refundFormLine) bool { return l.itemID == e.ItemID }); i >= 0 {
			p.Lines[i].addReason(messagePart{Text: refundArchived})
			isMarked = true
		}
	}
	named := saleItemsOf(f.sale)
	outside := []messagePart{}
	for _, sr := range stockRefusals(err) {
		j := slices.IndexFunc(f.sentAt, func(at int) bool { return p.Lines[at].itemID == sr.itemID })
		if j >= 0 {
			markAt(j, sr.reason(p.Lines[f.sentAt[j]].Unit)...)
			continue
		}
		outside = append(outside, named.stockReason(sr)...)
	}
	outside = append(outside, named.noAverageReasons(noAverageRefusals(err))...)
	isRefused := isInvalid || isMarked || len(outside) > 0
	if !isRefused {
		s.fail(w, r, err)
		return
	}
	text := refundNotSaved
	if isInvalid || isMarked {
		text = refundRefused
	}
	s.showRefusedRefund(w, r, p, status, []toast{{Text: text, Parts: outside, IsError: true}})
}
