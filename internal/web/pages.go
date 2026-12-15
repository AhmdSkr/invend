package web

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// viewer is who a page inside the layout is shown to. Every layout page
// embeds one: the layout reads it for the navbar and for which sidebar
// entries to offer. A zero viewer gets the signed-out shell.
type viewer struct {
	Username string
	IsRoot   bool
}

// page is the data of one page. Each type names its template file, so a
// handler cannot pair a page with data of the wrong shape.
type page interface {
	templateName() string
}

// signInPage is the sign-in form. Username is kept after a failed attempt so
// only the key has to be typed again.
type signInPage struct {
	Username string
	Error    string
}

func (signInPage) templateName() string { return "sign-in" }
func (signInPage) Title() string        { return "Sign in" }

// setupPage creates the root account on first run. Currency is the code
// chosen, kept after a failed attempt only when it is one the form offers.
type setupPage struct {
	Username string
	Currency string
	Error    string
}

func (setupPage) templateName() string { return "setup" }
func (setupPage) Title() string        { return "Set up" }

// Codes are the currency codes the form offers.
func (setupPage) Codes() []string { return currency.Codes() }

// newKey is a key just issued, the only time it is ever shown. Owner is
// whose key it is. IsOwn says it is the viewer's own, which the key page
// shows; a key root issued to someone else is shown above the users table.
type newKey struct {
	Owner string
	Key   string
	IsOwn bool
}

// QR draws the key as a QR code, for a phone to read it from the screen.
func (k newKey) QR() (template.HTML, error) { return qrSVG(k.Key) }

// toast is a message about the whole page, shown in a corner above it: Text,
// then Parts, which may name times. IsError marks a refusal or failure; any
// other is a success.
type toast struct {
	Text    string
	Parts   []messagePart
	IsError bool
}

// messagePart is a part of a message: text, or when At is set a time, which
// shows as the pages show times, in the viewer's own zone once local-time.js
// runs. Text is always escaped.
type messagePart struct {
	Text string
	At   time.Time
}

// namesTime says whether any of parts is a time.
func namesTime(parts []messagePart) bool {
	return slices.ContainsFunc(parts, func(p messagePart) bool { return !p.At.IsZero() })
}

// keyPage shows the viewer their own new key. Next is where Continue goes.
type keyPage struct {
	viewer
	newKey
	Next string
}

func (keyPage) templateName() string { return "key" }
func (keyPage) Title() string        { return "Account" }
func (keyPage) Section() string      { return "account" }

// homePage is the signed-in start page, empty until there is stock to show.
type homePage struct {
	viewer
}

func (homePage) templateName() string { return "home" }
func (homePage) Title() string        { return "Home" }
func (homePage) Section() string      { return "home" }

// accountPage lists the signed-in user's sessions and API tokens. Toasts
// are its messages. TokenLabel, TokenScope and TokenExpiry fill the new
// token form: its defaults, or what a refused one sent.
type accountPage struct {
	viewer
	// Version is the user's version, which the replace-key form sends back.
	Version     int64
	Sessions    []sessionRow
	Tokens      tokenList
	Toasts      []toast
	TokenLabel  string
	TokenScope  string
	TokenExpiry string
	// History is the viewer's own history, a page at a time; HistoryLatest
	// says how long ago its newest action was, empty when there is none.
	History       feedList
	HistoryPager  pager
	HistoryLatest string
}

// HistoryEmpty is what the history shows before the viewer has any.
func (accountPage) HistoryEmpty() feedEmpty {
	return feedEmpty{
		Icon: "account", Title: "No history yet",
		Text: "What you do, and what others do to your account, will show here.",
	}
}

// sessionRow is one session as the account page shows it.
type sessionRow struct {
	ID       int64
	Device   string
	Started  time.Time
	LastUsed time.Time
	Current  bool // the session viewing the page, which has no End button
}

func (accountPage) templateName() string { return "account" }
func (accountPage) Title() string        { return "Account" }
func (accountPage) Section() string      { return "account" }

// HasOtherSessions says whether "End all other sessions" has anything to end.
func (p accountPage) HasOtherSessions() bool {
	for _, s := range p.Sessions {
		if !s.Current {
			return true
		}
	}
	return false
}

// errorPage reports a failed request: an icon, the status, a heading, one
// sentence and where to go next. Signed in, it shows inside the layout; with a
// zero viewer it shows on its own card, with no navigation, so it also serves
// visitors who are not signed in. Message replaces the status's own sentence,
// except on a server error, which never says more than that one happened.
type errorPage struct {
	viewer
	Status  int
	Message string
	// custom, when set, presents the status in place of its usual entry in
	// problems, for a status that means more than one thing, such as a gone
	// key and a gone token.
	custom *problem
}

func (errorPage) templateName() string { return "error" }
func (p errorPage) Title() string      { return p.problem().title }
func (errorPage) Section() string      { return "" }

// ShortTitle is the heading cut to fit the top bar on a phone, beside the
// menu button and the viewer's name; the card and the tab show the full one.
func (p errorPage) ShortTitle() string { return p.problem().short }

// problem is how the error page presents one status: its heading, the short
// form of it for the top bar, an icon from shell/icons.html, the theme colour
// the icon is tinted with, and the sentence shown when the handler gives
// none.
type problem struct {
	title   string
	short   string
	icon    string
	tone    string
	message string
}

// problems holds every status the error page is shown for. Any other gets
// the fallback for its class.
var problems = map[int]problem{
	http.StatusBadRequest:            {title: "Request not understood", short: "Bad request", icon: "alert", tone: "warning", message: "The request could not be read."},
	http.StatusUnauthorized:          {title: "Sign in needed", short: "Sign in needed", icon: "lock", tone: "primary", message: "Sign in to see this page."},
	http.StatusForbidden:             {title: "Not allowed", short: "Not allowed", icon: "blocked", tone: "error", message: "This request was refused."},
	http.StatusNotFound:              {title: "Page not found", short: "Not found", icon: "search", tone: "primary", message: noSuchPage},
	http.StatusMethodNotAllowed:      {title: "Not available this way", short: "Not available", icon: "alert", tone: "warning", message: "This page cannot be opened this way."},
	http.StatusGone:                  {title: "Key no longer available", short: "Key gone", icon: "key", tone: "warning", message: keyGone},
	http.StatusRequestEntityTooLarge: {title: "Request too large", short: "Too large", icon: "alert", tone: "warning", message: "The request is too large."},
	http.StatusTooManyRequests:       {title: "Too many attempts", short: "Too many tries", icon: "clock", tone: "warning", message: tooManyAttempts},
	http.StatusInternalServerError:   {title: "Something went wrong", short: "Server error", icon: "warning", tone: "error", message: serverFault},
}

// otherProblem is the fallback for a refused request with no entry of its own.
var otherProblem = problem{title: "Request not completed", short: "Not completed", icon: "alert", tone: "warning", message: "The request could not be completed."}

// serverFault is all a server error ever tells the client.
const serverFault = "The server could not finish this request. Try again in a moment."

func (p errorPage) problem() problem {
	if p.custom != nil {
		return *p.custom
	}
	if pr, ok := problems[p.Status]; ok {
		return pr
	}
	if p.Status >= http.StatusInternalServerError {
		return problems[http.StatusInternalServerError]
	}
	return otherProblem
}

// Icon names the icon in shell/icons.html that fits the status.
func (p errorPage) Icon() string { return p.problem().icon }

// Tone is the theme colour the icon is tinted with.
func (p errorPage) Tone() string { return p.problem().tone }

// Explanation is the page's one sentence. A server error always gets the
// same fixed one, whatever the handler passed, so no detail of the fault
// reaches the client.
func (p errorPage) Explanation() string {
	if p.Message == "" || p.Status >= http.StatusInternalServerError {
		return p.problem().message
	}
	return p.Message
}

// action is a link the error page offers, the first one as the primary button.
type action struct {
	Label     string
	Href      string
	IsPrimary bool
}

// Actions are where the page offers to go next. Signed out, that is only
// signing in: every other page leads there anyway. A gone key leads to the
// account page, where a new one is issued, and root also to the users page;
// anything else leads home.
func (p errorPage) Actions() []action {
	if p.Username == "" {
		return []action{{Label: "Sign in", Href: "/sign-in", IsPrimary: true}}
	}
	if p.Status != http.StatusGone {
		return []action{{Label: "Back to home", Href: "/", IsPrimary: true}}
	}
	actions := []action{{Label: "Go to Account", Href: "/account", IsPrimary: true}}
	if p.IsRoot {
		actions = append(actions, action{Label: "Go to Users", Href: "/users"})
	}
	return append(actions, action{Label: "Back to home", Href: "/"})
}

// usersPage lists every user, for root to manage. Toasts are its messages.
// AddName refills the add form after a refused add, so a typo is fixed rather
// than retyped. NewKey is a key root just issued to someone, shown above the
// table this once.
type usersPage struct {
	viewer
	Users   []auth.User
	Pager   pager
	Toasts  []toast
	AddName string
	NewKey  *newKey
}

func (usersPage) templateName() string { return "users" }
func (usersPage) Title() string        { return "Users" }
func (usersPage) Section() string      { return "users" }

// tokenPage shows the viewer an API token they just made, the only time it
// is ever shown.
type tokenPage struct {
	viewer
	Label  string
	Scope  auth.Scope
	Secret string
}

func (tokenPage) templateName() string { return "token" }
func (tokenPage) Title() string        { return "Account" }
func (tokenPage) Section() string      { return "account" }

// ScopeName is the token's scope as the pages word it.
func (p tokenPage) ScopeName() string { return scopeName(p.Scope) }

// tokenList is one user's API tokens, a page at a time, as the account
// page and root's page of a user's tokens both show them. Base is the path
// a token's revoke posts under, as Base/<id>/revoke. Owner names whose
// tokens they are, empty for the viewer's own.
type tokenList struct {
	Rows  []tokenRow
	Pager pager
	Base  string
	Owner string
}

// tokenRow is one API token as the tokens table shows it. Status is as of
// when the page was made.
type tokenRow struct {
	ID       int64
	Label    string
	Scope    auth.Scope
	Created  time.Time
	Expires  time.Time // zero for a token that never expires
	LastUsed time.Time // zero for one never used
	Status   auth.TokenStatus
}

// ScopeName is the token's scope as the pages word it.
func (r tokenRow) ScopeName() string { return scopeName(r.Scope) }

// Live says the token still works, so it can be revoked.
func (r tokenRow) Live() bool { return r.Status == auth.TokenLive }

// StatusName is the status as the table words it.
func (r tokenRow) StatusName() string {
	switch r.Status {
	case auth.TokenLive:
		return "Live"
	case auth.TokenExpired:
		return "Expired"
	}
	return "Revoked"
}

// StatusTone is the cell-tint colour of the status: a working token in the
// success colour, an expired one in warning, a revoked one in neutral.
func (r tokenRow) StatusTone() string {
	switch r.Status {
	case auth.TokenLive:
		return "cell-success"
	case auth.TokenExpired:
		return "cell-warning"
	}
	return "cell-neutral"
}

func scopeName(s auth.Scope) string {
	if s == auth.ScopeReadWrite {
		return "Read and write"
	}
	return "Read"
}

// userTokensPage lists one user's API tokens, for root to revoke them.
type userTokensPage struct {
	viewer
	User   auth.User
	Tokens tokenList
}

func (userTokensPage) templateName() string { return "user-tokens" }
func (p userTokensPage) Title() string      { return "Tokens of " + p.User.Name }
func (userTokensPage) Section() string      { return "users" }

// prices shows prices in the stored currency, for a page that embeds it.
// setting is nil while no currency is set, when no price can be stored.
type prices struct {
	setting *catalog.CurrencySetting
}

// shownPrice is a price as the "price" template draws it: the symbol, then
// the amount grouped for reading.
type shownPrice struct {
	Symbol string
	Amount string
}

// Price is minor units of the stored currency as shown, nil when there is
// no price to show.
func (p prices) Price(minorUnits *int64) *shownPrice {
	if minorUnits == nil || p.setting == nil {
		return nil
	}
	return &shownPrice{Symbol: p.setting.Symbol, Amount: p.setting.Currency.Display(*minorUnits)}
}

// CurrencyCode is the stored currency's code, for a price column's header;
// empty when none is set.
func (p prices) CurrencyCode() string {
	if p.setting == nil {
		return ""
	}
	return p.setting.Currency.Code
}

// itemsPage lists items, a page at a time, as Filter picks them. Categories
// are the ones the filter offers: those of active items, and of archived
// ones too while the list includes them. NeedsCurrency shows root the banner that
// leads to the currency page. Toasts are its messages. IsFragment says htmx
// asked for the results alone, which then carry the toasts out of band.
// OnHand is what each listed item that can be low has on hand, by ID.
type itemsPage struct {
	viewer
	prices
	Items         []catalog.Item
	OnHand        map[int64]int64
	Pager         pager
	Filter        catalog.Filter
	Categories    []string
	NeedsCurrency bool
	Toasts        []toast
	IsFragment    bool
}

func (itemsPage) templateName() string { return "items" }
func (itemsPage) Title() string        { return "Items" }
func (itemsPage) Section() string      { return "items" }

// query is the filter as the page's address carries it.
func (p itemsPage) query() url.Values {
	q := url.Values{}
	if p.Filter.Q != "" {
		q.Set("q", p.Filter.Q)
	}
	if p.Filter.Category != "" {
		q.Set("category", p.Filter.Category)
	}
	if p.Filter.IncludeArchived {
		q.Set("archived", "include")
	}
	if p.Filter.LowStock {
		q.Set("low_stock", "true")
	}
	return q
}

// IsLow says the listed item is low on stock.
func (p itemsPage) IsLow(item catalog.Item) bool { return isLow(item, p.OnHand[item.ID]) }

// IsOut says the listed item is low and has nothing on hand.
func (p itemsPage) IsOut(item catalog.Item) bool { return p.IsLow(item) && p.OnHand[item.ID] == 0 }

// Badges are the filters in use, each with the link that drops it.
func (p itemsPage) Badges() []filterBadge {
	out := []filterBadge{}
	q := p.query()
	add := func(key, control, label, value string) {
		out = append(out, filterBadge{Label: label, Value: value, Href: hrefWithout(itemsPath, q, key), Control: control})
	}
	if p.Filter.Q != "" {
		add("q", "items-q", "Search", p.Filter.Q)
	}
	if p.Filter.Category != "" {
		add("category", "items-category-box", "Category", p.Filter.Category)
	}
	if p.Filter.IncludeArchived {
		add("archived", "items-archived", "Archived", "Included")
	}
	if p.Filter.LowStock {
		add("low_stock", "items-low-stock", "Low stock", "")
	}
	return out
}

// BadgeRow is the filters in use, as the shared badges row shows them.
func (p itemsPage) BadgeRow() filterBadges {
	return filterBadges{Badges: p.Badges(), ClearHref: itemsPath}
}

// CategoryChoices are the categories the filter offers, with the one asked
// for even when no listed item has it, so the select shows what the list is
// filtered by.
func (p itemsPage) CategoryChoices() []string {
	return withChoice(p.Categories, p.Filter.Category)
}

// CategoryCombobox is the search box over the category filter.
func (itemsPage) CategoryCombobox() combobox {
	return combobox{ID: "items-category", Label: "Category", Chip: "Category", Placeholder: "All categories", IsSmall: true}
}

// withChoice is choices with current added when it is not among them, so a
// select can show it picked.
func withChoice(choices []string, current string) []string {
	if current == "" || slices.Contains(choices, current) {
		return choices
	}
	return append(slices.Clone(choices), current)
}

// itemPage shows one item and the changes that can be made to it, with what
// it has on hand, its history's figures and a page of its stock movements.
// Views are the links that choose the view. NeedsCurrency and Toasts are as on
// itemsPage. IsFragment says htmx asked for the movements alone.
type itemPage struct {
	viewer
	prices
	Item          catalog.Item
	Stock         ledger.ItemStockInfo
	Movements     []movementRow
	View          ledger.View
	Views         []choiceLink
	Figures       itemFigures
	Pager         pager
	NeedsCurrency bool
	Toasts        []toast
	IsFragment    bool
}

func (itemPage) templateName() string { return "item" }
func (p itemPage) Title() string      { return p.Item.Name }
func (itemPage) Section() string      { return "items" }

// Average is the cost of one unit on hand as shown, nil when there is no
// stock or no currency.
func (p itemPage) Average() *shownPrice {
	minor, ok := costing.Average(costing.Stock{Quantity: p.Stock.Quantity, Value: p.Stock.Value})
	if !ok {
		return nil
	}
	return p.Money(minor)
}

// isLow says item, with quantity on hand, is low on stock: it is not
// archived, has a threshold, and has no more than that on hand.
func isLow(item catalog.Item, quantity int64) bool {
	threshold := item.LowStockThreshold
	return !item.IsArchived() && threshold != nil && quantity <= *threshold
}

// IsLow says the item is low on stock.
func (p itemPage) IsLow() bool { return isLow(p.Item, p.Stock.Quantity) }

// IsOut says the item is low and has nothing on hand.
func (p itemPage) IsOut() bool { return p.IsLow() && p.Stock.Quantity == 0 }

// HasNoStock says there is no stock to average and a currency to show it in,
// so the average reads "No stock" rather than a dash.
func (p itemPage) HasNoStock() bool { return p.setting != nil && p.Stock.Quantity <= 0 }

// movementRow is one row of an item's stock movements as the table draws it.
// Path is empty for a kind that has no page of its own.
type movementRow struct {
	Label    string
	Path     string
	At       time.Time
	Quantity string
	// Tone colours the quantity: "in" for stock coming in, "out" for stock
	// going out, empty for a kind with no colour.
	Tone    string
	Balance int64
	// PerUnit is the unit cost of a purchase or return row or the unit price
	// of a sale or refund row; a sale's cost is never carried.
	PerUnit *int64
}

// movementRows turns ledger rows into table rows. Purchases and sales link
// to their receipts, and refunds and returns to their pages under the sale or
// purchase they belong to; waste and stocktakes link to their own pages and
// carry no cost; any other kind is named plainly, with no link.
func movementRows(rows []ledger.LedgerRow) []movementRow {
	out := make([]movementRow, len(rows))
	for i, r := range rows {
		name, path, number := r.Kind, "", strconv.FormatInt(r.DocumentID, 10)
		perUnit, tone := r.UnitCost, ""
		switch r.Kind {
		case "purchase":
			tone = "in"
			path = purchasePath(r.DocumentID)
			number = purchaseNumber(r.DocumentID)
		case "sale":
			tone = "out"
			path = salePath(r.DocumentID)
			number = saleNumber(r.DocumentID)
			perUnit = r.UnitPrice
		case "refund":
			tone = "in"
			path = refundPath(r.ParentID, r.DocumentID)
			number = refundNumber(r.DocumentID)
			perUnit = r.UnitPrice
		case "return":
			tone = "out"
			path = purchaseReturnPath(r.ParentID, r.DocumentID)
			number = returnNumber(r.DocumentID)
		case "waste":
			tone = "out"
			path = wastePath(r.DocumentID)
			number = wasteNumber(r.DocumentID)
			perUnit = nil
		case "stocktake":
			path = stocktakePath(r.DocumentID)
			number = stocktakeNumber(r.DocumentID)
			perUnit = nil
		}
		if name != "" {
			name = strings.ToUpper(name[:1]) + name[1:]
		}
		out[i] = movementRow{
			Label:    name + " " + number,
			Path:     path,
			At:       r.At,
			Quantity: fmt.Sprintf("%+d", r.Quantity),
			Tone:     tone,
			Balance:  r.Balance,
			PerUnit:  perUnit,
		}
	}
	return out
}

// itemHistoryPage lists one item's versions, newest first, a page at a
// time. Name and SKU are the item's current ones. Latest is the item's
// current version, and LastChanged says how long ago it was made.
type itemHistoryPage struct {
	viewer
	ItemID      int64
	Name        string
	SKU         string
	Latest      int64
	LastChanged string
	Feed        feedList
	Pager       pager
}

func (itemHistoryPage) templateName() string { return "item-history" }
func (p itemHistoryPage) Title() string      { return "History of " + p.Name }
func (itemHistoryPage) Section() string      { return "items" }

// NeverChanged says the item has only the version it was created as.
func (p itemHistoryPage) NeverChanged() bool { return p.Latest == 1 }

// itemVersionPage shows one version of an item, read-only. Item is the item
// as that version held it, and Number that version; Latest is the item's
// current version. Row says who made it, how and when, and what it changed.
// PrevHref and NextHref lead to the versions either side, empty where none
// is recorded. HistoryHref is the history page that lists this version.
type itemVersionPage struct {
	viewer
	prices
	Item        catalog.Item
	Number      int64
	Latest      int64
	Row         feedRow
	PrevHref    string
	NextHref    string
	HistoryHref string
}

func (itemVersionPage) templateName() string { return "item-version" }
func (p itemVersionPage) Title() string {
	return "v" + strconv.FormatInt(p.Number, 10) + " of " + p.Item.Name
}
func (itemVersionPage) Section() string { return "items" }

// IsCurrent says this is the item's current version.
func (p itemVersionPage) IsCurrent() bool { return p.Number == p.Latest }

// PrevNumber and NextNumber are the versions either side of this one.
func (p itemVersionPage) PrevNumber() int64 { return p.Number - 1 }
func (p itemVersionPage) NextNumber() int64 { return p.Number + 1 }

// itemFormPage is the new item form, or the edit form of item ItemID, read
// at Version. ItemName and ItemSKU are the stored ones, heading the edit
// form and leading back to the item.
// Fields fill the form; Reasons say why each refused field was refused, by
// its field name; ImageReason says a refused new form's image was not kept.
// Categories, Units and TagSuggestions are the ones in use, which the
// pickers offer. NeedsCurrency and Toasts are as on itemsPage.
type itemFormPage struct {
	viewer
	prices
	ItemID         int64
	ItemName       string
	ItemSKU        string
	Version        int64
	Fields         itemFields
	Reasons        map[string]string
	ImageReason    string
	Categories     []string
	Units          []string
	TagSuggestions []string
	NeedsCurrency  bool
	Toasts         []toast
}

func (itemFormPage) templateName() string { return "item-form" }
func (itemFormPage) Section() string      { return "items" }

func (p itemFormPage) Title() string {
	if p.IsNew() {
		return "New item"
	}
	return "Edit item"
}

// IsNew says the form creates an item rather than editing one.
func (p itemFormPage) IsNew() bool { return p.ItemID == 0 }

// Reason is why field was refused, or "" when it was not.
func (p itemFormPage) Reason(field string) string { return p.Reasons[field] }

// formFields are the item form's fields in the order it shows them.
var formFields = []string{
	catalog.FieldName, catalog.FieldSKU, catalog.FieldCategory, catalog.FieldUnit,
	catalog.FieldTags, catalog.FieldDescription, catalog.FieldSellingPrice,
	catalog.FieldLowStockThreshold,
}

// Autofocus says field takes the focus when the form shows: the first
// refused field, or else the name on a fresh new form.
func (p itemFormPage) Autofocus(field string) bool {
	for _, f := range formFields {
		if p.Reasons[f] != "" {
			return f == field
		}
	}
	return p.IsNew() && field == catalog.FieldName
}

// HasCurrency says a price can be entered: none can until a currency is set.
func (p itemFormPage) HasCurrency() bool { return p.setting != nil }

// PriceExample is a price written as the field reads it, in the stored
// currency: 12.50 in USD, 1250 in JPY.
func (p itemFormPage) PriceExample() string {
	if p.setting == nil {
		return ""
	}
	return p.setting.Currency.Format(1250)
}

// CategoryPicker is the category picker, offering the categories in use
// and the form's own even when no active item has it.
func (p itemFormPage) CategoryPicker() picker {
	return picker{
		Field: catalog.FieldCategory, Label: "Category", None: "No category", NewHint: "Or type a new category",
		MaxLength: 100, Choices: withChoice(p.Categories, p.Fields.Category), Value: p.Fields.Category,
		Reason: p.Reason(catalog.FieldCategory), Autofocus: p.Autofocus(catalog.FieldCategory),
	}
}

// UnitPicker is the unit picker, as CategoryPicker but with no empty
// choice: every item has a unit.
func (p itemFormPage) UnitPicker() picker {
	return picker{
		Field: catalog.FieldUnit, Label: "Unit", NewHint: "Or type a new unit, e.g. box, kg",
		MaxLength: 50, Choices: withChoice(p.Units, p.Fields.Unit), Value: p.Fields.Unit,
		Reason: p.Reason(catalog.FieldUnit), Autofocus: p.Autofocus(catalog.FieldUnit),
	}
}

// picker is a field picked from the values in use or typed new, as the
// item form draws it: a select named Field, and a box named new_<Field>
// that wins when filled. None labels the empty choice; a picker without
// None offers none. Reason is why the field was refused, if it was, and
// Autofocus says it takes the focus.
type picker struct {
	Field     string
	Label     string
	None      string
	NewHint   string
	MaxLength int
	Choices   []string
	Value     string
	Reason    string
	Autofocus bool
}

// Combobox is the picker's search box.
func (p picker) Combobox() combobox {
	return combobox{ID: p.Field, Label: p.Label, Placeholder: p.None, MaxLength: p.MaxLength, IsInvalid: p.Reason != ""}
}

// combobox is the search box combobox.js shows in place of a select. ID
// names its list of options, and Label names the list. Placeholder shows
// while nothing is picked; MaxLength, when not 0, caps what can be typed.
// IsInvalid marks it refused, and IsSmall draws it small. Chip, when set, is
// the name drawn in front of the box, as a filter bar's other controls have.
type combobox struct {
	ID          string
	Label       string
	Chip        string
	Placeholder string
	MaxLength   int
	IsInvalid   bool
	IsSmall     bool
}

// textCombobox is the search box of a field that takes any value, as the
// combobox-text template draws it. ID is the input's id and Name and Value are
// what the form sends; Label names the list of Choices, the suggestions.
// MaxLength, when not 0, caps what can be typed. IsInvalid marks the field
// refused and DescribedBy is the id of the message that says why.
type textCombobox struct {
	ID          string
	Name        string
	Value       string
	Label       string
	Placeholder string
	MaxLength   int
	Choices     []string
	IsInvalid   bool
	DescribedBy string
	IsRequired  bool
	IsDisabled  bool
	Autofocus   bool
}

// SupplierCombobox is the purchase form's supplier field.
func (p purchaseFormPage) SupplierCombobox() textCombobox {
	return textCombobox{
		ID: fieldSupplier, Name: fieldSupplier, Value: p.Fields.Supplier, Label: "Suppliers", Placeholder: "Who it was bought from",
		MaxLength: 200, Choices: p.Suppliers, IsInvalid: p.Reason(fieldSupplier) != "", DescribedBy: fieldSupplier + "-error",
		IsDisabled: !p.HasCurrency(), Autofocus: p.Autofocus(fieldSupplier),
	}
}

// ClientCombobox is the sale form's client field.
func (p saleFormPage) ClientCombobox() textCombobox {
	return textCombobox{
		ID: fieldClient, Name: fieldClient, Value: p.Fields.Client, Label: "Clients", Placeholder: "Who it was sold to",
		MaxLength: 200, Choices: p.Clients, IsInvalid: p.Reason(fieldClient) != "", DescribedBy: fieldClient + "-error",
		IsDisabled: !p.HasCurrency(), Autofocus: p.Autofocus(fieldClient),
	}
}

// feedList is a feed's rows, as the feed-list template draws them, with the
// name the list is announced by.
type feedList struct {
	Label string
	Rows  []feedRow
}

// feedEmpty is what a feed shows when it has no rows: an icon from
// shell/icons.html, a title, a sentence, and a link named Action, when Href
// is set.
type feedEmpty struct {
	Icon   string
	Title  string
	Text   string
	Href   string
	Action string
}

// choice is one option of a select.
type choice struct {
	Value string
	Label string
}

// filterBadge is a filter the list is narrowed by, with the link that drops
// it. Control is the ID of that filter's control, which filter-focus.js
// focuses after a removal by keyboard. Value is empty for a filter that is only on or off. Mono shows the value in mono, as an ID is.
type filterBadge struct {
	Label string
	Value string
	Href  string
	Mono  bool

	Control string
}

// hrefWithout is path with the query q less the one key, so a badge's link
// drops its filter and keeps the others.
func hrefWithout(path string, q url.Values, key string) string {
	rest := url.Values{}
	for k, v := range q {
		if k != key {
			rest[k] = v
		}
	}
	if len(rest) == 0 {
		return path
	}
	return path + "?" + rest.Encode()
}

// filterBadges is the row under a filter bar: the filters in use and the link
// that drops them all. It shows nothing while Badges is empty.
type filterBadges struct {
	Badges    []filterBadge
	ClearHref string
}

// auditPage is root's audit: every recorded action, newest first, a page at
// a time, narrowed by Filter. Latest says how long ago the newest action the
// filter picks was taken, empty when there is none. Users and Resources are
// what the filter offers; Badges are the filters in use. Toasts say why a
// filter that could not be read was dropped.
type auditPage struct {
	viewer
	Filter    auditFilter
	Feed      feedList
	Pager     pager
	Latest    string
	Users     []choice
	Resources []choice
	Badges    []filterBadge
	Toasts    []toast
}

// BadgeRow is the filters in use, as the shared badges row shows them.
func (p auditPage) BadgeRow() filterBadges {
	return filterBadges{Badges: p.Badges, ClearHref: auditPath}
}

func (auditPage) templateName() string { return "audit" }
func (auditPage) Title() string        { return "Audit" }
func (auditPage) Section() string      { return "audit" }

// Empty is what the page shows when no action matches.
func (p auditPage) Empty() feedEmpty {
	if len(p.Badges) == 0 {
		return feedEmpty{Icon: "audit", Title: "No actions yet", Text: "What people and programs do will show here."}
	}
	return feedEmpty{
		Icon: "audit", Title: "No actions match these filters", Text: "Remove a filter above to see more.",
		Href: auditPath, Action: "Clear all filters",
	}
}

// currencyPage shows root the currency and the forms that change it. Setting
// is nil until a currency is set. Code and Symbol fill the forms: the stored
// ones, or what a refused change sent; a code is kept only when it is one the
// form offers. Toasts are its messages.
type currencyPage struct {
	viewer
	Setting *catalog.CurrencySetting
	Code    string
	Symbol  string
	Toasts  []toast
}

func (currencyPage) templateName() string { return "currency" }
func (currencyPage) Title() string        { return "Currency" }
func (currencyPage) Section() string      { return "currency" }

// Codes are the currency codes the code form offers.
func (currencyPage) Codes() []string { return currency.Codes() }

// Version is the version the forms carry: 0 before a currency is set.
func (p currencyPage) Version() int64 {
	if p.Setting == nil {
		return 0
	}
	return p.Setting.Version
}

// IsLocked says the code can no longer change, as a price or a cost is stored.
func (p currencyPage) IsLocked() bool { return p.Setting != nil && p.Setting.InUse }
