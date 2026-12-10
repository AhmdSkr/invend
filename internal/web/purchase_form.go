package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/costing"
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
	lookupNoSKU            = "No item has this SKU."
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
// and Cost are exactly what was sent; Cost is the unit cost of a purchase's
// line and the unit price of a sale's. The rest is read: SKU, Name and Unit
// from the item, OnHand and Value from the stock it has now (Value in minor
// units). IsKnown says the item exists; Reason says why the line was refused.
// Average is the item's average cost on hand now as a purchase's edit form
// draws it; empty on a new form, whose script works it out. IsUpTo says a sale
// edit form drew the line, whose OnHand is then the most units the line could
// take.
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
	IsUpTo     bool
	Reason     []messagePart
	Average    string

	itemID, quantity int64
	// isItemUnread and isQuantityUnread say the web layer already gave the
	// reason for that field, so the ledger's is not shown a second time.
	isItemUnread, isQuantityUnread bool
}

// purchaseFormPage is the new purchase form, or the edit form of the
// purchase PurchaseID, which carries the Version it was read at. Fields and
// Lines fill it: empty on a new form, the purchase as it is on an edit form,
// or what a refused one sent. Reasons say why each refused header field was
// refused, by its name, and why the cart as a whole was. Suppliers are those
// of earlier purchases. Key is the idempotency key a new form sends.
// NeedsCurrency and Toasts are as on itemsPage.
type purchaseFormPage struct {
	viewer
	prices
	PurchaseID    int64
	Version       int64
	Fields        purchaseFields
	Lines         []cartLine
	Reasons       map[string]string
	Suppliers     []string
	Key           string
	NeedsCurrency bool
	Toasts        []toast
}

func (purchaseFormPage) templateName() string { return "purchase-form" }
func (purchaseFormPage) Section() string      { return "purchases" }

func (p purchaseFormPage) Title() string {
	if p.IsNew() {
		return "New purchase"
	}
	return "Edit purchase " + purchaseNumber(p.PurchaseID)
}

// IsNew says the form makes a new purchase rather than editing one.
func (p purchaseFormPage) IsNew() bool { return p.PurchaseID == 0 }

// NamesTime says a toast or a line's reason names a time, for local-time.js
// to show in the viewer's own zone.
func (p purchaseFormPage) NamesTime() bool {
	inToast := slices.ContainsFunc(p.Toasts, func(t toast) bool { return namesTime(t.Parts) })
	return inToast || slices.ContainsFunc(p.Lines, func(l cartLine) bool { return namesTime(l.Reason) })
}

// Action is where the form is sent.
func (p purchaseFormPage) Action() string {
	if p.IsNew() {
		return newPurchasePath
	}
	return purchaseEditPath(p.PurchaseID)
}

// CancelPath is where Cancel leads: the purchases list from a new form, the
// receipt from an edit form.
func (p purchaseFormPage) CancelPath() string {
	if p.IsNew() {
		return purchasesPath
	}
	return purchasePath(p.PurchaseID)
}

// HasCurrency says a cost or price can be entered: none can until a currency
// is set. It serves the cart forms, which embed prices.
func (p prices) HasCurrency() bool { return p.setting != nil }

// CurrencySymbol is the stored currency's symbol; empty when none is set.
func (p prices) CurrencySymbol() string {
	if p.setting == nil {
		return ""
	}
	return p.setting.Symbol
}

// CurrencyExponent is how many decimals the stored currency has; 0 when none
// is set.
func (p prices) CurrencyExponent() int {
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
	return autofocusOn(p.Reasons, []string{fieldSupplier, fieldReference, fieldNote}, field)
}

// autofocusOn says field is the first of fields that reasons refused.
func autofocusOn(reasons map[string]string, fields []string, field string) bool {
	for _, f := range fields {
		if reasons[f] != "" {
			return f == field
		}
	}
	return false
}

// LookupPath is where the form's script finds items.
func (purchaseFormPage) LookupPath() string { return lookupPath }

// Crumbs is the trail above the form.
func (p purchaseFormPage) Crumbs() []docCrumb {
	if p.IsNew() {
		return []docCrumb{{Label: "Purchases", Href: purchasesPath}, {Label: "New purchase"}}
	}
	return []docCrumb{{Label: "Purchases", Href: purchasesPath}, {Label: "Purchase " + purchaseNumber(p.PurchaseID), Href: purchasePath(p.PurchaseID)}, {Label: "Edit"}}
}

// Form is the card the page draws: the cart, the details and the buttons.
func (p purchaseFormPage) Form() cartForm {
	c := currencyOf(p.prices)
	f := cartForm{
		Action: p.Action(), HiddenName: fieldKey, HiddenValue: p.Key, LookupPath: p.LookupPath(), Currency: c,
		Header: docFormHeader{Title: "New purchase"}, Cart: newCartView(false, !p.IsNew(), p.Lines, c, p.Reason("lines")),
		Details: cartDetails{
			PartyLabel: "Supplier", Party: p.SupplierCombobox(), PartyReason: p.Reason(fieldSupplier),
			Reference: p.Fields.Reference, ReferenceReason: p.Reason(fieldReference), ReferenceFocus: p.Autofocus(fieldReference),
			Note: p.Fields.Note, NotePlaceholder: "Anything worth remembering about this delivery", NoteReason: p.Reason(fieldNote), NoteFocus: p.Autofocus(fieldNote),
			IsDisabled: !c.HasCurrency,
		},
		Submit: "Save purchase", CancelHref: p.CancelPath(),
	}
	if !p.IsNew() {
		f.IsAverageNow, f.HiddenName, f.HiddenValue = true, "version", strconv.FormatInt(p.Version, 10)
		f.Header = docFormHeader{Title: "Edit Purchase", Number: purchaseNumber(p.PurchaseID)}
		f.Submit = "Save changes"
	}
	return f
}

// newPurchaseForm shows the empty new purchase form with a fresh key, with
// why the last one was refused in a toast when one waits to be shown.
func (s *site) newPurchaseForm(w http.ResponseWriter, r *http.Request) {
	p := purchaseFormPage{viewer: viewerOf(r.Context()), Key: newFormKey()}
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
	f := purchaseFieldsFrom(r)
	key := r.PostFormValue(fieldKey)
	lines, ok := cartFrom(r, fieldLineCost)
	if !ok {
		s.refuse(w, r, &url.URL{Path: newPurchasePath}, purchaseCartUnread, "", nil)
		return
	}
	var err error
	switch {
	case idempotency.CheckKey(key) != nil:
		err = idempotency.ErrBadKey
	default:
		var made ledger.Purchase
		if made, _, err = s.purchases.Create(r.Context(), s.actorOf(r), key, newPurchaseOf(f, lines)); err == nil {
			http.Redirect(w, r, purchasePath(made.ID), http.StatusSeeOther)
			return
		}
	}
	s.refusePurchase(w, r, purchaseFormPage{Fields: f, Lines: lines, Key: key}, err)
}

// purchaseFieldsFrom reads the header a purchase form sent.
func purchaseFieldsFrom(r *http.Request) purchaseFields {
	return purchaseFields{
		Supplier:  r.PostFormValue(fieldSupplier),
		Reference: r.PostFormValue(fieldReference),
		Note:      r.PostFormValue(fieldNote),
	}
}

// newPurchaseOf is the purchase a form's header f and cart lines make.
func newPurchaseOf(f purchaseFields, lines []cartLine) ledger.NewPurchase {
	sent := make([]ledger.NewLine, len(lines))
	for i, l := range lines {
		sent[i] = ledger.NewLine{ItemID: l.itemID, Quantity: l.quantity, UnitCost: l.Cost}
	}
	return ledger.NewPurchase{Supplier: f.Supplier, Reference: f.Reference, Note: f.Note, Lines: sent}
}

// cartFrom reads the cart a form sent, its money in the list named by
// moneyField: line_cost[] for a purchase and line_price[] for a sale. ok is
// false when it can't be read at all: the lists of items, quantities and
// money differ in length, or hold more lines than a page shows. A line
// holding an item or quantity that is not a whole number says so in its
// Reason and has 0 for it, which the ledger always refuses, so it still
// checks the rest of the cart and saves nothing.
func cartFrom(r *http.Request, moneyField string) (lines []cartLine, ok bool) {
	items, quantities, money := r.PostForm[fieldLineItem], r.PostForm[fieldLineQty], r.PostForm[moneyField]
	if len(items) != len(quantities) || len(items) != len(money) || len(items) > maxCartRows {
		return nil, false
	}
	lines = make([]cartLine, len(items))
	for i := range items {
		l := cartLine{ItemText: items[i], Quantity: quantities[i], Cost: money[i]}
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

// refusePurchase shows the form p again with what was sent, each refused
// field's and line's reason beside it and one short toast saying the purchase
// was not saved. A key that is the fault is replaced with a fresh one, as the
// same would be refused again; any other refusal keeps it. An error that is
// not a refusal is a failure.
func (s *site) refusePurchase(w http.ResponseWriter, r *http.Request, p purchaseFormPage, err error) {
	var status int
	p.Reasons = map[string]string{}
	refused := ledger.LineErrors(err)
	switch invalid, isInvalid := errors.AsType[*ledger.ValidationError](err); {
	case errors.Is(err, ledger.ErrNoCurrency):
		status = http.StatusUnprocessableEntity
		p.Toasts = []toast{{Text: purchaseNoCurrency, IsError: true}}
	case isInvalid:
		status = http.StatusUnprocessableEntity
		addCartReasons(p.Reasons, p.Lines, invalid)
		p.Toasts = []toast{{Text: purchaseRefused, IsError: true}}
	case len(refused) > 0:
		status = http.StatusConflict
		for _, line := range refused {
			switch line.(type) {
			case *ledger.ArchivedError:
				addLineReason(p.Lines, line.LineIndex(), purchaseLineArchived)
			case *ledger.LimitError:
				addLineReason(p.Lines, line.LineIndex(), purchaseLineOverLimit)
			}
		}
		p.Toasts = []toast{{Text: purchaseRefused, IsError: true}}
	case errors.Is(err, idempotency.ErrKeyReused):
		status = http.StatusUnprocessableEntity
		p.Key = newFormKey()
		p.Toasts = []toast{{Text: purchaseKeyReused, IsError: true}}
	case errors.Is(err, idempotency.ErrBadKey):
		status = http.StatusBadRequest
		p.Key = newFormKey()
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

// addCartReasons records why the ledger refused each field: the header's in
// reasons by the field's name, the cart's as a whole under "lines", and each
// line's on the line in lines, which the ledger names by its place in the
// cart. A field of a line that the web layer already gave a reason for is
// skipped.
func addCartReasons(reasons map[string]string, lines []cartLine, invalid *ledger.ValidationError) {
	for _, fe := range invalid.Fields {
		rest, isCart := strings.CutPrefix(fe.Field, "lines")
		switch {
		case !isCart:
			if had, ok := reasons[fe.Field]; ok {
				reasons[fe.Field] = had + " " + sentence(fe.Reason)
				continue
			}
			reasons[fe.Field] = sentence(fe.Reason)
		case rest == "":
			reasons["lines"] = sentence(fe.Reason)
		default:
			place, _, _ := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
			n, err := strconv.Atoi(place)
			if err != nil || n < 0 || n >= len(lines) {
				continue
			}
			l := &lines[n]
			field := strings.TrimPrefix(rest, "/"+place+"/")
			if (field == "item_id" && l.isItemUnread) || (field == "quantity" && l.isQuantityUnread) {
				continue
			}
			l.addReason(fe.Reason)
		}
	}
}

// addLineReason says why the line at index i of lines, 0-based, was refused.
func addLineReason(lines []cartLine, i int, reason string) {
	if i < 0 || i >= len(lines) {
		return
	}
	lines[i].addReason(reason)
}

// addReason adds a sentence to why the line was refused.
func (l *cartLine) addReason(reason string) {
	l.addTimedReason([]messagePart{{Text: reason}})
}

// addTimedReason adds a sentence whose parts may name times to why the line
// was refused: capitalised, with a full stop.
func (l *cartLine) addTimedReason(reason []messagePart) {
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

// sentence is a ledger reason as a sentence: capitalised, with a full stop.
func sentence(reason string) string {
	if reason == "" || strings.HasSuffix(reason, ".") {
		return capitalised(reason)
	}
	return capitalised(reason) + "."
}

// capitalised is text with its first letter upper case.
func capitalised(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return text
	}
	return strings.ToUpper(string(r)) + text[size:]
}

// fillPurchaseForm reads what a purchase form offers besides its fields: the
// currency costs are in, the suppliers of earlier purchases, and for each
// line of the cart its item and the stock it has now. An edit form also
// shows each line's average cost on hand now.
func (s *site) fillPurchaseForm(ctx context.Context, p *purchaseFormPage) error {
	var err error
	if p.prices, p.NeedsCurrency, err = s.readPrices(ctx); err != nil {
		return err
	}
	if p.Suppliers, err = s.purchases.Suppliers(ctx); err != nil {
		return err
	}
	if err := s.fillCartLines(ctx, p.Lines); err != nil {
		return err
	}
	if p.IsNew() || p.setting == nil {
		return nil
	}
	for i := range p.Lines {
		l := &p.Lines[i]
		l.Average = "none"
		if average, ok := costing.Average(costing.Stock{Quantity: l.OnHand, Value: l.Value}); ok {
			l.Average = p.setting.Currency.Display(average)
		}
	}
	return nil
}

// fillCartLines reads for each of lines its item and the stock it has now.
func (s *site) fillCartLines(ctx context.Context, lines []cartLine) error {
	ids := make([]int64, 0, len(lines))
	for _, l := range lines {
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
	for i := range lines {
		if it, ok := found[lines[i].itemID]; ok {
			l := &lines[i]
			l.SKU, l.Name, l.Unit, l.OnHand, l.Value, l.IsKnown, l.IsArchived = it.SKU, it.Name, it.Unit, it.Quantity, it.Value, true, it.IsArchived
		}
	}
	return nil
}

// newFormKey is a fresh idempotency key: 16 random bytes as 32 hex
// characters, within the 1 to 64 visible ASCII characters a key may be.
func newFormKey() string {
	var b [16]byte
	// Reading random bytes does not fail.
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// cartItemJSON is an item as the lookup answers: Unit is empty when it has
// none, and Value and Price are in minor units. Price is the item's listed
// selling price, null when it has none; a purchase ignores it. Archived says
// the item is archived, which the cart shows but never adds.
type cartItemJSON struct {
	ID       int64  `json:"id"`
	SKU      string `json:"sku"`
	Name     string `json:"name"`
	Unit     string `json:"unit"`
	Quantity int64  `json:"quantity"`
	Value    int64  `json:"value"`
	Price    *int64 `json:"price"`
	Archived bool   `json:"archived"`
}

func jsonOf(it ledger.CartItem) cartItemJSON {
	return cartItemJSON{ID: it.ID, SKU: it.SKU, Name: it.Name, Unit: it.Unit, Quantity: it.Quantity, Value: it.Value, Price: it.Price, Archived: it.IsArchived}
}

// lookupCartItems finds items for the cart's script, on a purchase's form and
// a sale's, as JSON that is never
// kept. ?q= lists up to 20 items whose SKU or name holds it, ignoring ASCII
// case, the active ones first and then the archived, as {"items": [...]}; ?sku=
// answers the one item with that SKU, ignoring ASCII case, archived or not, or
// a 404 problem. Each item says whether it is archived and has the stock it
// has now. Either over 200 characters, or both given, is a 400.
func (s *site) lookupCartItems(w http.ResponseWriter, r *http.Request) {
	s.answerLookup(w, r, nil)
}

// answerLookup answers a lookup as lookupCartItems does. When restock is not
// nil it is given the items found, even none, and sets the quantity each is
// answered with in place of the stock it has now; its error is answered as any
// other failure of the lookup.
func (s *site) answerLookup(w http.ResponseWriter, r *http.Request, restock func(context.Context, []ledger.CartItem) error) {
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
			one := []ledger.CartItem{item}
			if restock != nil {
				err = restock(r.Context(), one)
			}
			answer = jsonOf(one[0])
		}
	} else {
		var items []ledger.CartItem
		if items, err = s.purchases.SearchItems(r.Context(), query.Get("q"), lookupLimit); err == nil && restock != nil {
			err = restock(r.Context(), items)
		}
		if err == nil {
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
	case errors.Is(err, ledger.ErrNoSale):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusNotFound, Detail: noSuchPage})
	case errors.Is(err, ledger.ErrNoWaste):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusNotFound, Detail: noSuchPage})
	case errors.Is(err, ledger.ErrWasteVoided):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusConflict, Detail: wasteVoidedEdit})
	case errors.Is(err, ledger.ErrNoStocktake):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusNotFound, Detail: noSuchPage})
	case errors.Is(err, ledger.ErrStocktakeVoided):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusConflict, Detail: stocktakeVoidedEdit})
	case errors.Is(err, ledger.ErrSaleVoided):
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusConflict, Detail: saleVoidedEdit})
	case err != nil:
		s.log.ErrorContext(r.Context(), "look up items for the cart", "error", err)
		jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusInternalServerError, Detail: lookupFailed})
	default:
		body, err := json.Marshal(answer)
		if err != nil {
			s.log.ErrorContext(r.Context(), "encode the items found for the cart", "error", err)
			jsonproblem.Write(w, &jsonproblem.Problem{Status: http.StatusInternalServerError, Detail: lookupFailed})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}
