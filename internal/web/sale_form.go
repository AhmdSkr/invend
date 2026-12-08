package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// newSalePath is the new sale form, and saleLookupPath the endpoint its script
// finds items with: the purchase form's, answering here too.
const (
	newSalePath    = salesPath + "/new"
	saleLookupPath = newSalePath + "/lookup"
)

// The names of the fields a new sale is sent in that a new purchase does not
// send. The cart's lines are three parallel lists, as on a purchase.
const (
	fieldClient    = "client"
	fieldLinePrice = "line_price[]"
)

// Each refusal on the new sale form is worded here, never by the error's own
// text. A refused field or line says why beside it, in the ledger's own
// sentence. A line over its stock says how much the item has.
const (
	saleRefused      = "The sale was not saved. Check the marked lines and fields."
	saleTooLarge     = "The form was too large to read, so nothing was saved."
	saleCartUnread   = "The cart could not be read, so nothing was saved."
	saleNoCurrency   = "No currency is set yet, so no sale can be saved."
	saleKeyReused    = "This form was already used for a different sale, so nothing was saved. Save it again to record this one."
	saleBadKey       = "The form's key was missing or unreadable, so nothing was saved. Save it again."
	saleLineArchived = "This item is archived."
)

// saleFields are the values the header of a sale form shows: empty on a new
// form, or what a refused one sent.
type saleFields struct {
	Client    string
	Reference string
	Note      string
}

// saleFormPage is the new sale form, or the edit form of the sale SaleID,
// which carries the Version it was read at. Fields and Lines fill it: empty
// on a new form, the sale as it is on an edit form, or what a refused one
// sent, a line's Cost being its unit price. Reasons say why each refused
// header field was refused, by its name, and why the cart as a whole was.
// Clients are those of earlier sales. Key is the idempotency key a new form
// sends. NeedsCurrency and Toasts are as on itemsPage.
type saleFormPage struct {
	viewer
	prices
	SaleID        int64
	Version       int64
	Fields        saleFields
	Lines         []cartLine
	Reasons       map[string]string
	Clients       []string
	Key           string
	NeedsCurrency bool
	Toasts        []toast
}

func (saleFormPage) templateName() string { return "sale-form" }
func (saleFormPage) Section() string      { return "sales" }

func (p saleFormPage) Title() string {
	if p.IsNew() {
		return "New sale"
	}
	return "Edit sale " + saleNumber(p.SaleID)
}

// IsNew says the form makes a new sale rather than editing one.
func (p saleFormPage) IsNew() bool { return p.SaleID == 0 }

// NamesTime says a toast or a line's reason names a time, for local-time.js
// to show in the viewer's own zone.
func (p saleFormPage) NamesTime() bool {
	inToast := slices.ContainsFunc(p.Toasts, func(t toast) bool { return namesTime(t.Parts) })
	return inToast || slices.ContainsFunc(p.Lines, func(l cartLine) bool { return namesTime(l.Reason) })
}

// Action is where the form is sent.
func (p saleFormPage) Action() string {
	if p.IsNew() {
		return newSalePath
	}
	return saleEditPath(p.SaleID)
}

// CancelPath is where Cancel leads: the sales list from a new form, the
// receipt from an edit form.
func (p saleFormPage) CancelPath() string {
	if p.IsNew() {
		return salesPath
	}
	return salePath(p.SaleID)
}

// Reason is why field was refused, or "" when it was not.
func (p saleFormPage) Reason(field string) string { return p.Reasons[field] }

// Autofocus says field takes the focus when the form shows: the first
// refused one of the header.
func (p saleFormPage) Autofocus(field string) bool {
	return autofocusOn(p.Reasons, []string{fieldClient, fieldReference, fieldNote}, field)
}

// LookupPath is where the form's script finds items: on an edit form, the
// lookup that answers with what each item could add to that sale.
func (p saleFormPage) LookupPath() string {
	if p.IsNew() {
		return saleLookupPath
	}
	return saleLookupPathOf(p.SaleID)
}

// Crumbs is the trail above the form.
func (p saleFormPage) Crumbs() []docCrumb {
	if p.IsNew() {
		return []docCrumb{{Label: "Sales", Href: salesPath}, {Label: "New sale"}}
	}
	return []docCrumb{{Label: "Sales", Href: salesPath}, {Label: "Sale " + saleNumber(p.SaleID), Href: salePath(p.SaleID)}, {Label: "Edit"}}
}

// Form is the card the page draws: the cart, the details and the buttons.
func (p saleFormPage) Form() cartForm {
	c := currencyOf(p.prices)
	f := cartForm{
		IsSale: true, Action: p.Action(), HiddenName: fieldKey, HiddenValue: p.Key, LookupPath: p.LookupPath(), Currency: c,
		Header: docFormHeader{Title: "New sale"}, Cart: newCartView(true, false, p.Lines, c, p.Reason("lines")),
		Details: cartDetails{
			PartyLabel: "Client", Party: p.ClientCombobox(), PartyReason: p.Reason(fieldClient),
			Reference: p.Fields.Reference, ReferenceReason: p.Reason(fieldReference), ReferenceFocus: p.Autofocus(fieldReference),
			Note: p.Fields.Note, NotePlaceholder: "Anything worth remembering about this sale", NoteReason: p.Reason(fieldNote), NoteFocus: p.Autofocus(fieldNote),
			IsDisabled: !c.HasCurrency,
		},
		Submit: "Save sale", CancelHref: p.CancelPath(),
	}
	if !p.IsNew() {
		f.IsUpTo, f.HiddenName, f.HiddenValue = true, "version", strconv.FormatInt(p.Version, 10)
		f.Header = docFormHeader{Title: "Edit Sale", Number: saleNumber(p.SaleID)}
		f.Submit = "Save changes"
	}
	return f
}

// newSaleForm shows the empty new sale form with a fresh key, with why the
// last one was refused in a toast when one waits to be shown.
func (s *site) newSaleForm(w http.ResponseWriter, r *http.Request) {
	p := saleFormPage{viewer: viewerOf(r.Context()), Key: newFormKey()}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(newSalePath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillSaleForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, http.StatusOK, p)
}

// createSale stores the sale the form sent and goes to its receipt, also when
// the key was used before for this same sale. A refusal shows the form again
// with what was sent.
func (s *site) createSale(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, newSalePath, saleTooLarge)
		return
	}
	f := saleFieldsFrom(r)
	key := r.PostFormValue(fieldKey)
	lines, ok := cartFrom(r, fieldLinePrice)
	if !ok {
		s.refuse(w, r, &url.URL{Path: newSalePath}, saleCartUnread, "", nil)
		return
	}
	var err error
	switch {
	case idempotency.CheckKey(key) != nil:
		err = idempotency.ErrBadKey
	default:
		var made ledger.Sale
		if made, _, err = s.sales.Create(r.Context(), s.actorOf(r), key, newSaleOf(f, lines)); err == nil {
			http.Redirect(w, r, salePath(made.ID), http.StatusSeeOther)
			return
		}
	}
	s.refuseSale(w, r, saleFormPage{Fields: f, Lines: lines, Key: key}, err)
}

// saleFieldsFrom reads the header a sale form sent.
func saleFieldsFrom(r *http.Request) saleFields {
	return saleFields{
		Client:    r.PostFormValue(fieldClient),
		Reference: r.PostFormValue(fieldReference),
		Note:      r.PostFormValue(fieldNote),
	}
}

// newSaleOf is the sale a form's header f and cart lines make.
func newSaleOf(f saleFields, lines []cartLine) ledger.NewSale {
	sent := make([]ledger.NewSaleLine, len(lines))
	for i, l := range lines {
		sent[i] = ledger.NewSaleLine{ItemID: l.itemID, Quantity: l.quantity, UnitPrice: l.Cost}
	}
	return ledger.NewSale{Client: f.Client, Reference: f.Reference, Note: f.Note, Lines: sent}
}

// refuseSale shows the form p again with what was sent, each refused field's
// and line's reason beside it and one short toast saying the sale was not
// saved. A key that is the fault is replaced with a fresh one, as the same
// would be refused again; any other refusal keeps it. An error that is not a
// refusal is a failure.
func (s *site) refuseSale(w http.ResponseWriter, r *http.Request, p saleFormPage, err error) {
	var status int
	p.Reasons = map[string]string{}
	refused := ledger.LineErrors(err)
	switch invalid, isInvalid := errors.AsType[*ledger.ValidationError](err); {
	case errors.Is(err, ledger.ErrNoCurrency):
		status = http.StatusUnprocessableEntity
		p.Toasts = []toast{{Text: saleNoCurrency, IsError: true}}
	case isInvalid:
		status = http.StatusUnprocessableEntity
		addCartReasons(p.Reasons, p.Lines, invalid)
		addStockReasons(p.Lines, refused)
		p.Toasts = []toast{{Text: saleRefused, IsError: true}}
	case len(refused) > 0:
		status = http.StatusConflict
		addStockReasons(p.Lines, refused)
		p.Toasts = []toast{{Text: saleRefused, IsError: true}}
	case errors.Is(err, idempotency.ErrKeyReused):
		status = http.StatusUnprocessableEntity
		p.Key = newFormKey()
		p.Toasts = []toast{{Text: saleKeyReused, IsError: true}}
	case errors.Is(err, idempotency.ErrBadKey):
		status = http.StatusBadRequest
		p.Key = newFormKey()
		p.Toasts = []toast{{Text: saleBadKey, IsError: true}}
	default:
		s.fail(w, r, err)
		return
	}
	p.viewer = viewerOf(r.Context())
	if err := s.fillSaleForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, status, p)
}

// addStockReasons marks each line the ledger refused for an archived item or
// for a quantity over its stock, beside any reason the line already has.
func addStockReasons(lines []cartLine, refused []ledger.LineError) {
	for _, line := range refused {
		switch e := line.(type) {
		case *ledger.ArchivedError:
			addLineReason(lines, e.LineIndex(), saleLineArchived)
		case *ledger.StockError:
			addLineReason(lines, e.LineIndex(), "only "+strconv.FormatInt(e.OnHand, 10)+" "+e.Unit+" in stock")
		}
	}
}

// fillSaleForm reads what a sale form offers besides its fields: the currency
// prices are in, the clients of earlier sales, and for each line of the cart
// its item and the stock it has now. An edit form's lines instead say the most
// units each could take, worked out now, never from what was sent.
func (s *site) fillSaleForm(ctx context.Context, p *saleFormPage) error {
	var err error
	if p.prices, p.NeedsCurrency, err = s.readPrices(ctx); err != nil {
		return err
	}
	if p.Clients, err = s.sales.Clients(ctx); err != nil {
		return err
	}
	if err := s.fillCartLines(ctx, p.Lines); err != nil {
		return err
	}
	if p.IsNew() {
		return nil
	}
	return s.fillLineLimits(ctx, p)
}

// fillLineLimits sets each known line of the edit form p to the most units it
// could take: its own limit when it is a live line of the sale, otherwise
// that of a new line. A line of an archived item is left as it is. A sale that
// is gone or voided has no limits; the save is refused as it is anyway, so
// the lines keep the stock they were read with.
func (s *site) fillLineLimits(ctx context.Context, p *saleFormPage) error {
	ids := make([]int64, 0, len(p.Lines))
	for _, l := range p.Lines {
		if l.IsKnown && !l.IsArchived {
			ids = append(ids, l.itemID)
		}
	}
	limits, err := s.sales.Limits(ctx, p.SaleID, ids)
	if errors.Is(err, ledger.ErrNoSale) || errors.Is(err, ledger.ErrSaleVoided) {
		return nil
	}
	if err != nil {
		return err
	}
	units := saleLimitsByItem(limits)
	for i := range p.Lines {
		l := &p.Lines[i]
		l.IsUpTo = true
		if l.IsKnown && !l.IsArchived {
			l.OnHand = units[l.itemID]
		}
	}
	return nil
}
