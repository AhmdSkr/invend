package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/idempotency"
	"github.com/AhmdSkr/invend/internal/ledger"
	jsonproblem "github.com/AhmdSkr/invend/internal/problem" // named apart from the page type problem
)

// newPurchasePath is the new purchase form, and lookupPath the endpoint its
// script finds items with.
const (
	newPurchasePath = purchasesPath + "/new"
	lookupPath      = newPurchasePath + "/lookup"
)

// The names of the fields a new purchase is sent in. The cart's lines are
// three parallel lists, one entry each per line.
const (
	fieldSupplier  = "supplier"
	fieldReference = "reference"
	fieldNote      = "note"
	fieldKey       = "key"
	fieldLineItem  = "line_item[]"
	fieldLineQty   = "line_quantity[]"
	fieldLineCost  = "line_cost[]"
)

const (
	// lookupLimit is how many items one search finds.
	lookupLimit = 20
	// maxCartRows is the most lines a refused form shows again. A purchase
	// takes at most 200, which the ledger refuses; this only bounds the page.
	maxCartRows = 1000
)

// Each refusal on the new purchase form is worded here, never by the error's
// own text, which carries the wrapping of the layers below. A refused field
// or line says why beside it, in the ledger's own sentence.
const (
	purchaseRefused        = "The purchase was not saved. Check the marked lines and fields."
	purchaseTooLarge       = "The form was too large to read, so nothing was saved."
	purchaseCartUnread     = "The cart could not be read, so nothing was saved."
	purchaseNoCurrency     = "No currency is set yet, so no purchase can be saved."
	purchaseKeyReused      = "This form was already used for a different purchase, so nothing was saved. Save it again to record this one."
	purchaseBadKey         = "The form's key was missing or unreadable, so nothing was saved. Save it again."
	purchaseLineArchived   = "This item is archived."
	purchaseLineOverLimit  = "This line takes the item's stock over its limit."
	purchaseItemUnread     = "This line's item could not be read."
	purchaseQuantityUnread = "A quantity is a whole number."
	lookupBothGiven        = "Give q or sku, not both."
	lookupTooLong          = "A search is at most 200 characters."
	lookupNoSKU            = "No active item has this SKU."
	lookupFailed           = "The server could not answer this request."
)

// purchaseFields are the values the header of a purchase form shows: empty
// on a new form, or what a refused one sent.
type purchaseFields struct {
	Supplier  string
	Reference string
	Note      string
}

// cartLine is one line of the cart as the form shows it. ItemText, Quantity
// and Cost are exactly what was sent. The rest is read: SKU, Name and Unit
// from the item, OnHand and Value from the stock it has now (Value in minor
// units). IsKnown says the item exists; Reason says why the line was refused.
type cartLine struct {
	ItemText   string
	Quantity   string
	Cost       string
	SKU        string
	Name       string
	Unit       string
	OnHand     int64
	Value      int64
	IsKnown    bool
	IsArchived bool
	Reason     string

	itemID int64
	// isItemUnread and isQuantityUnread say the web layer already gave the
	// reason for that field, so the ledger's is not shown a second time.
	isItemUnread, isQuantityUnread bool
}

// purchaseFormPage is the new purchase form. Fields and Lines fill it: empty
// on a new form, or what a refused one sent. Reasons say why each refused
// header field was refused, by its name, and why the cart as a whole was.
// Suppliers are those of earlier purchases. Key is the idempotency key the
// form sends. NeedsCurrency and Toasts are as on itemsPage.
type purchaseFormPage struct {
	viewer
	prices
	Fields        purchaseFields
	Lines         []cartLine
	Reasons       map[string]string
	Suppliers     []string
	Key           string
	NeedsCurrency bool
	Toasts        []toast
}

func (purchaseFormPage) templateName() string { return "purchase-form" }
func (purchaseFormPage) Title() string        { return "New purchase" }
func (purchaseFormPage) Section() string      { return "purchases" }

// HasCurrency says a cost can be entered: none can until a currency is set.
func (p purchaseFormPage) HasCurrency() bool { return p.setting != nil }

// CurrencySymbol is the stored currency's symbol; empty when none is set.
func (p purchaseFormPage) CurrencySymbol() string {
	if p.setting == nil {
		return ""
	}
	return p.setting.Symbol
}

// CurrencyExponent is how many decimals the stored currency has; 0 when none
// is set.
func (p purchaseFormPage) CurrencyExponent() int {
	if p.setting == nil {
		return 0
	}
	return p.setting.Currency.Exponent
}

// Reason is why field was refused, or "" when it was not.
func (p purchaseFormPage) Reason(field string) string { return p.Reasons[field] }

// Autofocus says field takes the focus when the form shows: the first
// refused one of the header.
func (p purchaseFormPage) Autofocus(field string) bool {
	for _, f := range []string{fieldSupplier, fieldReference, fieldNote} {
		if p.Reasons[f] != "" {
			return f == field
		}
	}
	return false
}

// LookupPath is where the form's script finds items.
func (purchaseFormPage) LookupPath() string { return lookupPath }

// BlankLine is a line with nothing in it, which the form's template row is
// drawn from.
func (purchaseFormPage) BlankLine() cartLine { return cartLine{} }

// newPurchaseForm shows the empty new purchase form with a fresh key, with
// why the last one was refused in a toast when one waits to be shown.
func (s *site) newPurchaseForm(w http.ResponseWriter, r *http.Request) {
	p := purchaseFormPage{viewer: viewerOf(r.Context()), Key: newPurchaseKey()}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(newPurchasePath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillPurchaseForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, http.StatusOK, p)
}

// createPurchase stores the purchase the form sent and goes to its receipt,
// also when the key was used before for this same purchase. A refusal shows
// the form again with what was sent.
func (s *site) createPurchase(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, newPurchasePath, purchaseTooLarge)
		return
	}
	f := purchaseFields{
		Supplier:  r.PostFormValue(fieldSupplier),
		Reference: r.PostFormValue(fieldReference),
		Note:      r.PostFormValue(fieldNote),
	}
	key := r.PostFormValue(fieldKey)
	lines, sent, ok := cartFrom(r)
	if !ok {
		s.refuse(w, r, &url.URL{Path: newPurchasePath}, purchaseCartUnread, "", nil)
		return
	}
	var err error
	switch {
	case idempotency.CheckKey(key) != nil:
		err = idempotency.ErrBadKey
	default:
		in := ledger.NewPurchase{Supplier: f.Supplier, Reference: f.Reference, Note: f.Note, Lines: sent}
		var made ledger.Purchase
		if made, _, err = s.purchases.Create(r.Context(), s.actorOf(r), key, in); err == nil {
			http.Redirect(w, r, purchasePath(made.ID), http.StatusSeeOther)
			return
		}
	}
	s.refusePurchase(w, r, purchaseFormPage{Fields: f, Lines: lines, Key: key}, err)
}

// cartFrom reads the cart a form sent. ok is false when it can't be read at
// all: the lists of items, quantities and costs differ in length, or hold
// more lines than a page shows. sent is the lines as the ledger takes them.
// A line holding an item or quantity that is not a whole number says so in
// its Reason and is sent with 0 for it, which the ledger always refuses, so
// it still checks the rest of the cart and saves nothing.
func cartFrom(r *http.Request) (lines []cartLine, sent []ledger.NewLine, ok bool) {
	items, quantities, costs := r.PostForm[fieldLineItem], r.PostForm[fieldLineQty], r.PostForm[fieldLineCost]
	if len(items) != len(quantities) || len(items) != len(costs) || len(items) > maxCartRows {
		return nil, nil, false
	}
	lines = make([]cartLine, len(items))
	sent = make([]ledger.NewLine, len(items))
	for i := range items {
		l := cartLine{ItemText: items[i], Quantity: quantities[i], Cost: costs[i]}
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
		l.itemID = id
		lines[i] = l
		sent[i] = ledger.NewLine{ItemID: id, Quantity: quantity, UnitCost: costs[i]}
	}
	return lines, sent, true
}

// refusePurchase shows the form p again with what was sent, each refused
// field's and line's reason beside it and one short toast saying the purchase
// was not saved. A key that is the fault is replaced with a fresh one, as the
// same would be refused again; any other refusal keeps it. An error that is
// not a refusal is a failure.
func (s *site) refusePurchase(w http.ResponseWriter, r *http.Request, p purchaseFormPage, err error) {
	var status int
	p.Reasons = map[string]string{}
	switch invalid, isInvalid := errors.AsType[*ledger.ValidationError](err); {
	case errors.Is(err, ledger.ErrNoCurrency):
		status = http.StatusUnprocessableEntity
		p.Toasts = []toast{{Text: purchaseNoCurrency, IsError: true}}
	case isInvalid:
		status = http.StatusUnprocessableEntity
		p.addReasons(invalid)
		p.Toasts = []toast{{Text: purchaseRefused, IsError: true}}
	case errors.Is(err, ledger.ErrArchived):
		status = http.StatusConflict
		archived, _ := errors.AsType[*ledger.ArchivedError](err)
		p.addLineReason(archived.ItemID, purchaseLineArchived)
		p.Toasts = []toast{{Text: purchaseRefused, IsError: true}}
	case errors.Is(err, ledger.ErrStockLimit):
		status = http.StatusConflict
		limit, _ := errors.AsType[*ledger.LimitError](err)
		p.addLineReason(limit.ItemID, purchaseLineOverLimit)
		p.Toasts = []toast{{Text: purchaseRefused, IsError: true}}
	case errors.Is(err, idempotency.ErrKeyReused):
		status = http.StatusUnprocessableEntity
		p.Key = newPurchaseKey()
		p.Toasts = []toast{{Text: purchaseKeyReused, IsError: true}}
	case errors.Is(err, idempotency.ErrBadKey):
		status = http.StatusBadRequest
		p.Key = newPurchaseKey()
		p.Toasts = []toast{{Text: purchaseBadKey, IsError: true}}
	default:
		s.fail(w, r, err)
		return
	}
	p.viewer = viewerOf(r.Context())
	if err := s.fillPurchaseForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, status, p)
}

// addReasons records why the ledger refused each field: the header's by the
// field's name, the cart's as a whole under "lines", and each line's on the
// line, which the ledger names by its place in the cart. A field of a line
// that the web layer already gave a reason for is skipped.
func (p *purchaseFormPage) addReasons(invalid *ledger.ValidationError) {
	for _, fe := range invalid.Fields {
		rest, isCart := strings.CutPrefix(fe.Field, "lines")
		switch {
		case !isCart:
			if had, ok := p.Reasons[fe.Field]; ok {
				p.Reasons[fe.Field] = had + " " + fe.Reason
				continue
			}
			p.Reasons[fe.Field] = fe.Reason
		case rest == "":
			p.Reasons["lines"] = sentence(fe.Reason)
		default:
			place, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
			n, err := strconv.Atoi(place)
			if err != nil || n < 0 || n >= len(p.Lines) {
				continue
			}
			l := &p.Lines[n]
			field := strings.TrimPrefix(rest, "/"+place+"/")
			if (field == "item_id" && l.isItemUnread) || (field == "quantity" && l.isQuantityUnread) {
				continue
			}
			l.addReason(fe.Reason)
		}
	}
}

// addLineReason says why the line of item itemID was refused.
func (p *purchaseFormPage) addLineReason(itemID int64, reason string) {
	for i := range p.Lines {
		if p.Lines[i].itemID == itemID {
			p.Lines[i].addReason(reason)
		}
	}
}

// addReason adds a sentence to why the line was refused.
func (l *cartLine) addReason(reason string) {
	if l.Reason != "" {
		l.Reason += " "
	}
	l.Reason += sentence(reason)
}

// sentence is a ledger reason as a sentence: capitalised, with a full stop.
func sentence(reason string) string {
	r, size := utf8.DecodeRuneInString(reason)
	if size == 0 {
		return reason
	}
	text := strings.ToUpper(string(r)) + reason[size:]
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text
}

// fillPurchaseForm reads what a purchase form offers besides its fields: the
// currency costs are in, the suppliers of earlier purchases, and for each
// line of the cart its item and the stock it has now.
func (s *site) fillPurchaseForm(ctx context.Context, p *purchaseFormPage) error {
	var err error
	if p.prices, p.NeedsCurrency, err = s.readPrices(ctx); err != nil {
		return err
	}
	if p.Suppliers, err = s.purchases.Suppliers(ctx); err != nil {
		return err
	}
	ids := make([]int64, 0, len(p.Lines))
	for _, l := range p.Lines {
		if l.itemID > 0 {
			ids = append(ids, l.itemID)
		}
	}
	items, err := s.purchases.CartItems(ctx, ids)
	if err != nil {
		return err
	}
	found := make(map[int64]ledger.CartItem, len(items))
	for _, it := range items {
		found[it.ID] = it
	}
	for i := range p.Lines {
		if it, ok := found[p.Lines[i].itemID]; ok {
			l := &p.Lines[i]
			l.SKU, l.Name, l.Unit, l.OnHand, l.Value, l.IsKnown, l.IsArchived = it.SKU, it.Name, it.Unit, it.Quantity, it.Value, true, it.IsArchived
		}
	}
	return nil
}

// newPurchaseKey is a fresh idempotency key: 16 random bytes as 32 hex
// characters, within the 1 to 64 visible ASCII characters a key may be.
func newPurchaseKey() string {
	var b [16]byte
	// Reading random bytes does not fail.
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// cartItemJSON is an item as the lookup answers: Unit is empty when it has
// none, and Value is in minor units.
type cartItemJSON struct {
	ID       int64  `json:"id"`
	SKU      string `json:"sku"`
	Name     string `json:"name"`
	Unit     string `json:"unit"`
	Quantity int64  `json:"quantity"`
	Value    int64  `json:"value"`
}

func jsonOf(it ledger.CartItem) cartItemJSON {
	return cartItemJSON{ID: it.ID, SKU: it.SKU, Name: it.Name, Unit: it.Unit, Quantity: it.Quantity, Value: it.Value}
}

// lookupCartItems finds items for the cart's script, as JSON that is never
// kept. ?q= lists up to 20 active items whose SKU or name holds it, ignoring
// ASCII case, as {"items": [...]}; ?sku= answers the one active item with
// that SKU, ignoring ASCII case, or a 404 problem. Each item has the stock it
// has now. Either over 200 characters, or both given, is a 400.
func (s *site) lookupCartItems(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	if query.Has("q") && query.Has("sku") {
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusBadRequest, Detail: lookupBothGiven})
		return
	}
	var answer any
	var err error
	if query.Has("sku") {
		var item ledger.CartItem
		if item, err = s.purchases.ItemBySKU(r.Context(), query.Get("sku")); err == nil {
			answer = jsonOf(item)
		}
	} else {
		var items []ledger.CartItem
		if items, err = s.purchases.SearchItems(r.Context(), query.Get("q"), lookupLimit); err == nil {
			found := make([]cartItemJSON, len(items))
			for i, it := range items {
				found[i] = jsonOf(it)
			}
			answer = struct {
				Items []cartItemJSON `json:"items"`
			}{found}
		}
	}
	switch {
	case errors.Is(err, ledger.ErrSearchTooLong):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusBadRequest, Detail: lookupTooLong})
	case errors.Is(err, ledger.ErrNoItem):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusNotFound, Detail: lookupNoSKU})
	case err != nil:
		s.log.ErrorContext(r.Context(), "look up items for a purchase", "error", err)
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusInternalServerError, Detail: lookupFailed})
	default:
		body, err := json.Marshal(answer)
		if err != nil {
			s.log.ErrorContext(r.Context(), "encode the items found for a purchase", "error", err)
			jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusInternalServerError, Detail: lookupFailed})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}
