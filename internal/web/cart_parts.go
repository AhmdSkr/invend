package web

import "strconv"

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
// IsNowOnly says the form is a purchase's edit form.
type cartRow struct {
	cartLine
	IsSale    bool
	IsNowOnly bool
	Symbol    string
	Code      string
}

// AverageLabel names the average cost under an item of a purchase.
func (r cartRow) AverageLabel() string {
	if r.IsNowOnly {
		return "Average cost now"
	}
	return "Average cost"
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
