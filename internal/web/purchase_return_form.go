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

// fieldReturnQuantity leads the name of each quantity a return form sends:
// the number of the purchase line it returns follows it.
const fieldReturnQuantity = "quantity_"

// Each refusal on the return form is worded here, never by the error's own
// text. A refused line says why beside it, in the ledger's own sentence.
const (
	returnRefused     = "The return was not saved. Check the marked lines and fields."
	returnNotSaved    = "The return was not saved."
	returnTooLarge    = "The form was too large to read, so nothing was saved."
	returnNoQuantity  = "Enter how many units to return on at least one line."
	returnNotWhole    = "Enter a whole number of units, 0 or more."
	returnKeyReused   = "This form was already used for a different return, so nothing was saved. Save it again to record this one."
	returnBadKey      = "The form's key was missing or unreadable, so nothing was saved. Save it again."
	returnVoidedPurch = "This purchase is voided, so it can't be returned."
	returnAllReturned = "All of this line is returned."
	returnArchived    = "This item is archived."

	returnStale              = "This return was changed by someone else, so it was not saved; here it is as it is now."
	returnVoidedEdit         = "This return is voided, so it can't be edited."
	returnPurchaseVoidedEdit = "This return's purchase is voided, so it can't be edited."
)

// purchaseReturnFormLine is a line of the return form: a live line of the
// purchase, how many units were Bought, how many were Done, returned by
// other returns, how many are Left to return, and the Quantity the
// form holds, as text, 0 on a new form or what a refused one sent. Reason
// says why the line was refused.
type purchaseReturnFormLine struct {
	LineNo     int64
	SKU        string
	Name       string
	Unit       string
	Bought     int64
	Done       int64
	Left       int64
	IsArchived bool
	Quantity   string
	Reason     []messagePart

	itemID int64
	isHeld bool
}

// Field is the name of the line's quantity, and its input's ID.
func (l purchaseReturnFormLine) Field() string {
	return fieldReturnQuantity + strconv.FormatInt(l.LineNo, 10)
}

// CanTake says the line takes units: it has some left, and its item is not
// archived.
func (l purchaseReturnFormLine) CanTake() bool { return l.Left > 0 && !l.IsArchived }

// IsFixed says the line is shown but can't be changed though the return holds
// units on it: its item is archived. Its input is read-only, not disabled, so
// that the form still sends it and the edit keeps the line as it is.
func (l purchaseReturnFormLine) IsFixed() bool { return l.IsArchived && l.isHeld }

// WhyNone says why a line takes no units, empty when it takes some.
func (l purchaseReturnFormLine) WhyNone() string {
	switch {
	case l.IsArchived:
		return returnArchived
	case l.Left < 1:
		return returnAllReturned
	}
	return ""
}

// addReason adds a sentence, which may name times, to why the line was
// refused: capitalised, with a full stop.
func (l *purchaseReturnFormLine) addReason(reason ...messagePart) {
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

// purchaseReturnFormPage is the form that makes a return of the purchase
// PurchaseID, or when ReturnID is set changes that return, read at Version.
// Lines are the purchase's live lines, and Note what the note holds. Reasons
// say why the note was refused, by its name, and why the lines as a whole
// were. PurchaseAt is when the purchase was made, and ReturnAt and MadeBy
// when the return was and who made it, on an edit. Key is the idempotency key a new return's form sends. Toasts are as
// on itemsPage.
type purchaseReturnFormPage struct {
	viewer
	PurchaseID int64
	ReturnID   int64
	Version    int64
	PurchaseAt time.Time
	ReturnAt   time.Time
	MadeBy     string
	Note       string
	Lines      []purchaseReturnFormLine
	Reasons    map[string]string
	Key        string
	Toasts     []toast
}

func (purchaseReturnFormPage) templateName() string { return "purchase-return-form" }
func (p purchaseReturnFormPage) Title() string {
	if p.IsNew() {
		return "New return"
	}
	return "Edit return " + returnNumber(p.ReturnID)
}
func (purchaseReturnFormPage) Section() string { return "purchases" }

// IsNew says the form makes a return rather than changing one.
func (p purchaseReturnFormPage) IsNew() bool { return p.ReturnID == 0 }

// ReturnPath and ReturnNumber link the return the form changes and name it.
func (p purchaseReturnFormPage) ReturnPath() string {
	return purchaseReturnPath(p.PurchaseID, p.ReturnID)
}
func (p purchaseReturnFormPage) ReturnNumber() string { return returnNumber(p.ReturnID) }

// PurchasePath links the purchase.
func (p purchaseReturnFormPage) PurchasePath() string { return purchasePath(p.PurchaseID) }

// NamesTime says the heading, a toast or a line's reason names a time, for local-time.js
// to show in the viewer's own zone.
func (p purchaseReturnFormPage) NamesTime() bool {
	inToast := slices.ContainsFunc(p.Toasts, func(t toast) bool { return namesTime(t.Parts) })
	return !p.PurchaseAt.IsZero() || inToast || slices.ContainsFunc(p.Lines, func(l purchaseReturnFormLine) bool { return namesTime(l.Reason) })
}

// Action is where the form is sent, and CancelPath where Cancel leads.
func (p purchaseReturnFormPage) Action() string {
	if p.IsNew() {
		return newPurchaseReturnPath(p.PurchaseID)
	}
	return purchaseReturnEditPath(p.PurchaseID, p.ReturnID)
}

func (p purchaseReturnFormPage) CancelPath() string {
	if p.IsNew() {
		return purchasePath(p.PurchaseID)
	}
	return purchaseReturnPath(p.PurchaseID, p.ReturnID)
}

// Crumbs is the trail above the form.
func (p purchaseReturnFormPage) Crumbs() []docCrumb {
	purchase := docCrumb{Label: "Purchase " + p.PurchaseNumber(), Href: p.PurchasePath()}
	if p.IsNew() {
		return []docCrumb{{Label: "Purchases", Href: "/purchases"}, purchase, {Label: "New return"}}
	}
	return []docCrumb{
		{Label: "Purchases", Href: "/purchases"}, purchase,
		{Label: "Return " + p.ReturnNumber(), Href: p.ReturnPath()}, {Label: "Edit"},
	}
}

// Header is the heading of the form: its title and the purchase it is for,
// and on an edit the return's number, date and maker.
func (p purchaseReturnFormPage) Header() docFormHeader {
	context := &docContext{
		Verb: "New return of", Icon: "purchases", At: p.PurchaseAt,
		Ref: docRef{Kind: "Purchase", Number: p.PurchaseNumber(), Href: p.PurchasePath()},
	}
	if p.IsNew() {
		return docFormHeader{Title: "New return", Context: context}
	}
	context.Verb = "Return of"
	return docFormHeader{Title: "Edit Return", Number: p.ReturnNumber(), At: p.ReturnAt, MadeBy: p.MadeBy, Context: context}
}

// PurchaseNumber names the purchase as its receipt does.
func (p purchaseReturnFormPage) PurchaseNumber() string { return purchaseNumber(p.PurchaseID) }

// Reason is why field was refused, or "" when it was not.
func (p purchaseReturnFormPage) Reason(field string) string { return p.Reasons[field] }

// openReturnPurchase reads the purchase in the path for a return of it. A
// purchase that does not exist is the error page, and a voided one its
// receipt, which says so in a toast; ok is false for both.
func (s *site) openReturnPurchase(w http.ResponseWriter, r *http.Request) (purchase ledger.Purchase, ok bool) {
	id, ok := s.purchaseID(w, r)
	if !ok {
		return ledger.Purchase{}, false
	}
	purchase, err := s.purchases.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoPurchase) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return ledger.Purchase{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return ledger.Purchase{}, false
	}
	if !purchase.VoidedAt.IsZero() {
		s.refuse(w, r, &url.URL{Path: purchasePath(id)}, returnVoidedPurch, "", nil)
		return ledger.Purchase{}, false
	}
	return purchase, true
}

// returnFormOf is the form that returns the live lines of purchase, each as
// it stands now with 0 units asked for. For a live return of the purchase,
// held, it is the form that changes it: each line asks for the units the
// return holds on it, and the units left to return count those.
func (s *site) returnFormOf(r *http.Request, purchase ledger.Purchase, held ledger.PurchaseReturn) (purchaseReturnFormPage, error) {
	live := liveLines(purchase)
	ids := make([]int64, 0, len(live))
	for _, l := range live {
		ids = append(ids, l.ItemID)
	}
	items, err := s.purchases.CartItems(r.Context(), ids)
	if err != nil {
		return purchaseReturnFormPage{}, err
	}
	archived := make(map[int64]bool, len(items))
	for _, it := range items {
		archived[it.ID] = it.IsArchived
	}
	p := purchaseReturnFormPage{
		viewer:     viewerOf(r.Context()),
		PurchaseID: purchase.ID,
		ReturnID:   held.ID,
		Version:    held.Version,
		PurchaseAt: purchase.CreatedAt,
		ReturnAt:   held.CreatedAt,
		MadeBy:     held.MadeByName,
		Note:       held.Note,
		Lines:      make([]purchaseReturnFormLine, len(live)),
		Reasons:    map[string]string{},
	}
	own := make(map[int64]int64, len(held.Lines))
	for _, l := range held.Lines {
		if l.RemovedAt.IsZero() {
			own[l.PurchaseLineNo] = l.Quantity
		}
	}
	for i, l := range live {
		p.Lines[i] = purchaseReturnFormLine{
			LineNo: l.LineNo, SKU: l.ItemSKU, Name: l.ItemName, Unit: l.ItemUnit,
			Bought: l.Quantity, Done: l.Returned - own[l.LineNo], Left: l.Quantity - l.Returned + own[l.LineNo], IsArchived: archived[l.ItemID],
			Quantity: strconv.FormatInt(own[l.LineNo], 10), itemID: l.ItemID, isHeld: own[l.LineNo] > 0,
		}
	}
	return p, nil
}

// newPurchaseReturnForm shows the form that returns goods of the purchase in
// the path, with a fresh key, and with why the last one was refused in a
// toast when one waits to be shown. A voided purchase can't be returned, so
// its receipt is shown instead, saying so.
func (s *site) newPurchaseReturnForm(w http.ResponseWriter, r *http.Request) {
	purchase, ok := s.openReturnPurchase(w, r)
	if !ok {
		return
	}
	p, err := s.returnFormOf(r, purchase, ledger.PurchaseReturn{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Key = newFormKey()
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(newPurchaseReturnPath(purchase.ID))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// createPurchaseReturn stores the return the form sent and goes to its page,
// also when the key was used before for this same return. A return that
// re-costs later sales is first shown as a confirmation step, which sends the
// same form again with confirm=1 to save it, or with cancel=1 to change it. A
// refusal shows the form again with what was sent.
func (s *site) createPurchaseReturn(w http.ResponseWriter, r *http.Request) {
	purchase, ok := s.openReturnPurchase(w, r)
	if !ok {
		return
	}
	id := purchase.ID
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, newPurchaseReturnPath(id), returnTooLarge)
		return
	}
	p, err := s.returnFormOf(r, purchase, ledger.PurchaseReturn{})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Note = r.PostFormValue(fieldNote)
	p.Key = r.PostFormValue(fieldKey)
	in, sentAt, isRead := readReturnLines(r, p.Lines)
	in.PurchaseID, in.Note = id, p.Note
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
	case idempotency.CheckKey(p.Key) != nil:
		s.refuseReturn(w, r, refused, idempotency.ErrBadKey)
		return
	}
	if !isConfirmed(r) {
		preview, err := s.purchaseReturns.PreviewCreate(r.Context(), s.actorOf(r), p.Key, in)
		if err != nil {
			s.refuseReturn(w, r, refused, err)
			return
		}
		if recosts(preview) {
			names := []string{fieldKey, fieldNote}
			for _, l := range p.Lines {
				names = append(names, l.Field())
			}
			c := purchaseConfirmPage{
				PurchaseID: id,
				IsReturn:   true,
				Action:     newPurchaseReturnPath(id),
				Sent:       sentEdit(r, names...),
			}
			s.confirmPurchaseChange(w, r, c, preview)
			return
		}
	}
	made, _, err := s.purchaseReturns.Create(r.Context(), s.actorOf(r), p.Key, in)
	if err != nil {
		s.refuseReturn(w, r, refused, err)
		return
	}
	http.Redirect(w, r, purchaseReturnPath(id, made.ID), http.StatusSeeOther)
}

// readReturnLines reads the quantity the form sent for each of lines, in
// place, and returns the return they make: a line asking for 0 or sending
// nothing is left out. sentAt holds, for each line of the return, the place
// of its form line in lines. isRead is false when a quantity is not a whole
// number, 0 or more, which is then the reason of its line.
func readReturnLines(r *http.Request, lines []purchaseReturnFormLine) (in ledger.NewPurchaseReturn, sentAt []int, isRead bool) {
	in.Lines = []ledger.NewPurchaseReturnLine{}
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
			l.addReason(messagePart{Text: returnNotWhole})
			isRead = false
			continue
		case n == 0:
			continue
		}
		in.Lines = append(in.Lines, ledger.NewPurchaseReturnLine{PurchaseLineNo: l.LineNo, Quantity: n})
		sentAt = append(sentAt, i)
	}
	return in, sentAt, isRead
}

// returnRefusal is what answering a refused return needs: the form as it was
// sent, the purchase it is for, and for each line of the return asked for the
// place of its form line.
type returnRefusal struct {
	page     purchaseReturnFormPage
	purchase ledger.Purchase
	sentAt   []int
}

// showRefusedReturn shows the form p again with what was sent and toasts.
func (s *site) showRefusedReturn(w http.ResponseWriter, r *http.Request, p purchaseReturnFormPage, status int, toasts []toast) {
	p.Toasts = toasts
	s.show(w, r, status, p)
}

// refuseReturn answers a return the ledger refused: the error page for a
// purchase that does not exist, the receipt, saying so in a toast, for one
// that is voided, otherwise the form again with what was sent, each refused
// line marked with every reason and one short toast saying the return was not
// saved. A key that is the fault is replaced with a fresh one, as the same
// would be refused again. An error that is not a refusal is a failure.
func (s *site) refuseReturn(w http.ResponseWriter, r *http.Request, f returnRefusal, err error) {
	p := f.page
	id := p.PurchaseID
	switch {
	case errors.Is(err, ledger.ErrNoPurchase):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrNoPurchaseReturn):
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	case errors.Is(err, ledger.ErrStale):
		// Nothing sent is kept: the form comes back with the return as it is now.
		s.refuse(w, r, &url.URL{Path: purchaseReturnEditPath(id, p.ReturnID)}, returnStale, "", nil)
		return
	case errors.Is(err, ledger.ErrPurchaseReturnVoided):
		s.refuse(w, r, &url.URL{Path: purchaseReturnPath(id, p.ReturnID)}, returnVoidedEdit, "", nil)
		return
	case errors.Is(err, ledger.ErrVoided) && !p.IsNew():
		s.refuse(w, r, &url.URL{Path: purchaseReturnPath(id, p.ReturnID)}, returnPurchaseVoidedEdit, "", nil)
		return
	case errors.Is(err, ledger.ErrVoided):
		s.refuse(w, r, &url.URL{Path: purchasePath(id)}, returnVoidedPurch, "", nil)
		return
	case errors.Is(err, idempotency.ErrKeyReused):
		p.Key = newFormKey()
		s.showRefusedReturn(w, r, p, http.StatusUnprocessableEntity, []toast{{Text: returnKeyReused, IsError: true}})
		return
	case errors.Is(err, idempotency.ErrBadKey):
		p.Key = newFormKey()
		s.showRefusedReturn(w, r, p, http.StatusBadRequest, []toast{{Text: returnBadKey, IsError: true}})
		return
	}
	// A refused line of the return is marked on its form line.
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
			markAt(e.Line, messagePart{Text: returnArchived})
			continue
		}
		// A line the request left out, which the edit would remove.
		if i := slices.IndexFunc(p.Lines, func(l purchaseReturnFormLine) bool { return l.itemID == e.ItemID }); i >= 0 {
			p.Lines[i].addReason(messagePart{Text: returnArchived})
			isMarked = true
		}
	}
	named := itemsOf(f.purchase)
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
	text := returnNotSaved
	if isInvalid || isMarked {
		text = returnRefused
	}
	s.showRefusedReturn(w, r, p, status, []toast{{Text: text, Parts: outside, IsError: true}})
}
