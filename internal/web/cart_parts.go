package web

import (
	"strconv"
	"strings"
)

// The views of the pieces the sale form and the purchase form share, drawn
// by shell/cart-parts.html. A form builds one cartForm and the page template
// only adds what is its own (the notices, the breadcrumbs and the scan
// dialog).

// cartForm is the card round a sale or purchase form, "cart-form". IsSale
// picks the sale's script hook and wording, and HiddenName and HiddenValue are
// the hidden field the form posts: the key of a new document or the version
// of an edit. IsUpTo marks a sale's edit form, whose lines hold the most each
// could take, and IsAverageNow a purchase's, whose lines show the average cost
// on hand now alone. LookupPath is where the script finds items. Submit is the
// text of the Save button.
type cartForm struct {
	IsSale       bool
	IsWaste      bool
	IsStocktake  bool
	Action       string
	HiddenName   string
	HiddenValue  string
	LookupPath   string
	IsUpTo       bool
	IsAverageNow bool
	Currency     cartCurrency
	Header       docFormHeader
	Cart         cartView
	Details      cartDetails
	Submit       string
	CancelHref   string
}

// cartCurrency is what the form's script needs of the stored currency: its
// code, its symbol and how many decimals it has. HasCurrency says one is set;
// nothing can be saved while none is.
type cartCurrency struct {
	HasCurrency bool
	Code        string
	Symbol      string
	Exponent    int
}

// cartView is the cart itself: the search, the lines and the summary.
// Heading is "Items sold" or "Items bought" and Noun "sale" or "purchase".
// Reason is why the cart as a whole was refused. Blank is the row the script
// clones.
type cartView struct {
	IsSale      bool
	IsWaste     bool
	IsStocktake bool
	Heading     string
	Noun        string
	HasCurrency bool
	Code        string
	Reason      string
	Rows        []cartRow
	Blank       cartRow
}

// CountText is the number of lines, as the summary says it.
func (v cartView) CountText() string {
	if len(v.Rows) == 1 {
		return "1 line"
	}
	return strconv.Itoa(len(v.Rows)) + " lines"
}

// cartRow is one line of the cart as "cart-line" draws it: the line itself
// and what its cells need of the form. Symbol and Code are the currency's;
// IsNowOnly says the form is a purchase's edit form. On a stocktake's form
// Expected and Counted are the numbers of the line as sent, and the two Is...
// flags say its count or its cost box was refused. IsLocked says a waste's or
// stocktake's edit form shows the line as it is, its item being archived: its
// boxes are read-only, it is marked and it cannot be removed.
type cartRow struct {
	cartLine
	IsLocked       bool
	IsSale         bool
	IsWaste        bool
	IsStocktake    bool
	IsNowOnly      bool
	Symbol         string
	Code           string
	Expected       string
	Counted        string
	IsCountRefused bool
	IsCostRefused  bool
}

// AverageLabel names the average cost under an item of a purchase.
func (r cartRow) AverageLabel() string {
	if r.IsNowOnly {
		return "Average cost now"
	}
	return "Average cost"
}

// lockArchivedRows sets IsLocked on each row of an edit form whose item is
// archived, which the ledger refuses to change or remove.
func lockArchivedRows(rows []cartRow) {
	for i := range rows {
		rows[i].IsLocked = rows[i].IsKnown && rows[i].IsArchived
	}
}

// cartDetails are the fields under the cart, "cart-details": the client or
// supplier (PartyLabel and the combobox Party), the reference and the note,
// each with the reason it was refused, "" when it was not. IsDisabled says no
// currency is set. A field that is Autofocus takes the focus.
type cartDetails struct {
	PartyLabel      string
	Party           textCombobox
	PartyReason     string
	Reference       string
	ReferenceReason string
	ReferenceFocus  bool
	Note            string
	NotePlaceholder string
	NoteReason      string
	NoteFocus       bool
	IsDisabled      bool
	IsWaste         bool
	IsStocktake     bool
}

// cartRows are lines as the form draws them: each with the form's own flags
// and currency.
func cartRows(lines []cartLine, isSale, isNowOnly bool, c cartCurrency) []cartRow {
	rows := make([]cartRow, len(lines))
	for i, l := range lines {
		rows[i] = cartRow{cartLine: l, IsSale: isSale, IsNowOnly: isNowOnly, Symbol: c.Symbol, Code: c.Code}
	}
	return rows
}

// currencyOf is the currency a form's prices hold.
func currencyOf(p prices) cartCurrency {
	return cartCurrency{HasCurrency: p.HasCurrency(), Code: p.CurrencyCode(), Symbol: p.CurrencySymbol(), Exponent: p.CurrencyExponent()}
}

// newCartView is the cart of a form: its lines drawn by the form's own rules
// and a blank row for the script to clone. reason is why the cart as a whole
// was refused.
func newCartView(isSale, isNowOnly bool, lines []cartLine, c cartCurrency, reason string) cartView {
	v := cartView{
		IsSale: isSale, Heading: "Items bought", Noun: "purchase", HasCurrency: c.HasCurrency, Code: c.Code, Reason: reason,
		Rows:  cartRows(lines, isSale, isNowOnly, c),
		Blank: cartRow{IsSale: isSale, IsNowOnly: isNowOnly, Symbol: c.Symbol, Code: c.Code},
	}
	if isSale {
		v.Heading, v.Noun = "Items sold", "sale"
	}
	return v
}

// newWasteCartView is the cart of a waste form: lines of an item and a
// quantity only, with no price or cost anywhere. reason is why the cart as a
// whole was refused.
func newWasteCartView(lines []cartLine, c cartCurrency, reason string) cartView {
	rows := make([]cartRow, len(lines))
	for i, l := range lines {
		rows[i] = cartRow{cartLine: l, IsWaste: true}
	}
	return cartView{
		IsWaste: true, Heading: "Items wasted", Noun: "waste", HasCurrency: c.HasCurrency, Code: c.Code, Reason: reason,
		Rows: rows, Blank: cartRow{IsWaste: true},
	}
}

// countOf reads a count a stocktake line was sent with, ok being false when it
// is not a whole number.
func countOf(text string) (n int64, ok bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	return n, err == nil
}

// ChangeText is what the line's count changes the stock by, as "+3", "-2" or
// "0", or "—" while either number can't be read.
func (r cartRow) ChangeText() string {
	expected, isExpectedOK := countOf(r.Expected)
	counted, isCountedOK := countOf(r.Counted)
	if !isExpectedOK || !isCountedOK {
		return "—"
	}
	change := counted - expected
	if change > 0 {
		return "+" + strconv.FormatInt(change, 10)
	}
	return strconv.FormatInt(change, 10)
}

// ShowsCost says a stocktake line draws its cost box: it counted more than was
// expected, or its cost was refused, which the box must show.
func (r cartRow) ShowsCost() bool {
	expected, isExpectedOK := countOf(r.Expected)
	counted, isCountedOK := countOf(r.Counted)
	return r.IsCostRefused || (isExpectedOK && isCountedOK && counted > expected)
}

// ShowsCostHint says the cost box offers to leave the cost empty: the item
// holds some stock, so it can be valued at the average.
func (r cartRow) ShowsCostHint() bool {
	expected, isExpectedOK := countOf(r.Expected)
	return isExpectedOK && expected > 0
}

// newStocktakeCartView is the cart of a stocktake form: lines of an item, what
// was expected, what was counted and, where units were found, a cost. No other
// price or cost is shown. reason is why the cart as a whole was refused.
func newStocktakeCartView(lines []stocktakeLine, c cartCurrency, reason string) cartView {
	rows := make([]cartRow, len(lines))
	for i, l := range lines {
		rows[i] = cartRow{
			cartLine:       l.cartLine,
			IsStocktake:    true,
			Symbol:         c.Symbol,
			Code:           c.Code,
			Expected:       l.Expected,
			Counted:        l.Counted,
			IsCountRefused: l.isCountRefused,
			IsCostRefused:  l.isCostRefused,
		}
	}
	return cartView{
		IsStocktake: true, Heading: "Items counted", Noun: "stocktake", HasCurrency: c.HasCurrency, Code: c.Code, Reason: reason,
		Rows: rows, Blank: cartRow{IsStocktake: true, Symbol: c.Symbol, Code: c.Code},
	}
}
