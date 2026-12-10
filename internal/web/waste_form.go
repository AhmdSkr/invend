package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// newWastePath is the new waste form. Its script finds items with the
// endpoint the sale form's does, which answers here too.
const newWastePath = wasteListPath + "/new"

// Each refusal on the new waste form is worded here, never by the error's own
// text. A refused field or line says why beside it, in the ledger's own
// sentence. A line over its stock says how much the item has.
const (
	wasteRefused    = "The waste was not saved. Check the marked lines and fields."
	wasteTooLarge   = "The form was too large to read, so nothing was saved."
	wasteCartUnread = "The cart could not be read, so nothing was saved."
	wasteNoCurrency = "No currency is set yet, so no waste can be saved."
	wasteKeyReused  = "This form was already used for a different waste, so nothing was saved. Save it again to record this one."
	wasteBadKey     = "The form's key was missing or unreadable, so nothing was saved. Save it again."
)

// wasteFormPage is the new waste form. Note and Lines fill it: empty on a new
// form, or what a refused one sent. Reasons say why the note was refused, by
// its name, and why the cart as a whole was. Key is the idempotency key the
// form sends. NeedsCurrency and Toasts are as on itemsPage.
type wasteFormPage struct {
	viewer
	prices
	Note          string
	Lines         []cartLine
	Reasons       map[string]string
	Key           string
	NeedsCurrency bool
	Toasts        []toast
}

func (wasteFormPage) templateName() string { return "waste-form" }
func (wasteFormPage) Title() string        { return "New waste" }
func (wasteFormPage) Section() string      { return "waste" }

// NamesTime says a toast or a line's reason names a time, for local-time.js
// to show in the viewer's own zone.
func (p wasteFormPage) NamesTime() bool {
	inToast := slices.ContainsFunc(p.Toasts, func(t toast) bool { return namesTime(t.Parts) })
	return inToast || slices.ContainsFunc(p.Lines, func(l cartLine) bool { return namesTime(l.Reason) })
}

// Reason is why field was refused, or "" when it was not.
func (p wasteFormPage) Reason(field string) string { return p.Reasons[field] }

// Crumbs is the trail above the form.
func (wasteFormPage) Crumbs() []docCrumb {
	return []docCrumb{{Label: "Waste", Href: wasteListPath}, {Label: "New waste"}}
}

// Form is the card the page draws: the cart, the note and the buttons. It
// shows no price or cost.
func (p wasteFormPage) Form() cartForm {
	c := currencyOf(p.prices)
	return cartForm{
		IsWaste: true, Action: newWastePath, HiddenName: fieldKey, HiddenValue: p.Key, LookupPath: newWastePath + "/lookup",
		Currency: c, Header: docFormHeader{Title: "New waste"}, Cart: newWasteCartView(p.Lines, c, p.Reason("lines")),
		Details: cartDetails{
			IsWaste: true, Note: p.Note, NotePlaceholder: "Why the goods are written off",
			NoteReason: p.Reason(fieldNote), NoteFocus: autofocusOn(p.Reasons, []string{fieldNote}, fieldNote),
			IsDisabled: !c.HasCurrency,
		},
		Submit: "Save", CancelHref: wasteListPath,
	}
}

// newWasteForm shows the empty new waste form with a fresh key, with why the
// last one was refused in a toast when one waits to be shown.
func (s *site) newWasteForm(w http.ResponseWriter, r *http.Request) {
	p := wasteFormPage{viewer: viewerOf(r.Context()), Key: newFormKey()}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(newWastePath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillWasteForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, http.StatusOK, p)
}

// createWaste stores the waste the form sent and goes to its page, also when
// the key was used before for this same waste. A refusal shows the form again
// with what was sent.
func (s *site) createWaste(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, newWastePath, wasteTooLarge)
		return
	}
	note := r.PostFormValue(fieldNote)
	key := r.PostFormValue(fieldKey)
	lines, ok := wasteCartFrom(r)
	if !ok {
		s.refuse(w, r, &url.URL{Path: newWastePath}, wasteCartUnread, "", nil)
		return
	}
	var err error
	if idempotency.CheckKey(key) != nil {
		err = idempotency.ErrBadKey
	} else {
		var made ledger.Waste
		if made, _, err = s.wastes.Create(r.Context(), s.actorOf(r), key, newWasteOf(note, lines)); err == nil {
			http.Redirect(w, r, wastePath(made.ID), http.StatusSeeOther)
			return
		}
	}
	s.refuseWaste(w, r, wasteFormPage{Note: note, Lines: lines, Key: key}, err)
}

// wasteCartFrom reads the cart a waste form sent: the lists line_item[] and
// line_quantity[], one entry each per line. ok is false when it can't be read
// at all: the lists differ in length or hold more lines than a page shows. A
// line holding an item or quantity that is not a whole number says so in its
// Reason and has 0 for it, which the ledger always refuses, so it still
// checks the rest of the cart and saves nothing.
func wasteCartFrom(r *http.Request) (lines []cartLine, ok bool) {
	items, quantities := r.PostForm[fieldLineItem], r.PostForm[fieldLineQty]
	if len(items) != len(quantities) || len(items) > maxCartRows {
		return nil, false
	}
	lines = make([]cartLine, len(items))
	for i := range items {
		l := cartLine{ItemText: items[i], Quantity: quantities[i]}
		id, idErr := strconv.ParseInt(strings.TrimSpace(items[i]), 10, 64)
		quantity, quantityErr := strconv.ParseInt(strings.TrimSpace(quantities[i]), 10, 64)
		if idErr != nil {
			l.isItemUnread = true
			l.addReason(purchaseItemUnread)
			id = 0
		}
		if quantityErr != nil {
			l.isQuantityUnread = true
			l.addReason(purchaseQuantityUnread)
			quantity = 0
		}
		l.itemID, l.quantity = id, quantity
		lines[i] = l
	}
	return lines, true
}

// newWasteOf is the waste a form's note and cart lines make.
func newWasteOf(note string, lines []cartLine) ledger.NewWaste {
	sent := make([]ledger.NewWasteLine, len(lines))
	for i, l := range lines {
		sent[i] = ledger.NewWasteLine{ItemID: l.itemID, Quantity: l.quantity}
	}
	return ledger.NewWaste{Note: note, Lines: sent}
}

// refuseWaste shows the form p again with what was sent, each refused field's
// and line's reason beside it and one short toast saying the waste was not
// saved. A key that is the fault is replaced with a fresh one, as the same
// would be refused again; any other refusal keeps it. An error that is not a
// refusal is a failure.
func (s *site) refuseWaste(w http.ResponseWriter, r *http.Request, p wasteFormPage, err error) {
	var status int
	p.Reasons = map[string]string{}
	refused := ledger.LineErrors(err)
	switch invalid, isInvalid := errors.AsType[*ledger.ValidationError](err); {
	case errors.Is(err, ledger.ErrNoCurrency):
		status = http.StatusUnprocessableEntity
		p.Toasts = []toast{{Text: wasteNoCurrency, IsError: true}}
	case isInvalid:
		status = http.StatusUnprocessableEntity
		addCartReasons(p.Reasons, p.Lines, invalid)
		addStockReasons(p.Lines, refused)
		p.Toasts = []toast{{Text: wasteRefused, IsError: true}}
	case len(refused) > 0:
		status = http.StatusConflict
		addStockReasons(p.Lines, refused)
		p.Toasts = []toast{{Text: wasteRefused, IsError: true}}
	case errors.Is(err, idempotency.ErrKeyReused):
		status = http.StatusUnprocessableEntity
		p.Key = newFormKey()
		p.Toasts = []toast{{Text: wasteKeyReused, IsError: true}}
	case errors.Is(err, idempotency.ErrBadKey):
		status = http.StatusBadRequest
		p.Key = newFormKey()
		p.Toasts = []toast{{Text: wasteBadKey, IsError: true}}
	default:
		s.fail(w, r, err)
		return
	}
	p.viewer = viewerOf(r.Context())
	if err := s.fillWasteForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, status, p)
}

// fillWasteForm reads what a waste form offers besides its fields: the
// currency, and for each line of the cart its item and the stock it has now.
func (s *site) fillWasteForm(ctx context.Context, p *wasteFormPage) error {
	var err error
	if p.prices, p.NeedsCurrency, err = s.readPrices(ctx); err != nil {
		return err
	}
	return s.fillCartLines(ctx, p.Lines)
}
