package web

import "time"

// The types below are what the shared pieces of a document page take, in
// templates/shell/doc-parts.html. A page fills them from its own data and
// picks which pieces to show; the pieces hold all the markup. Money is a
// *shownPrice, as prices.Money makes it, and every quantity comes with its
// unit.

// docRef names a document and where its page is, as in "Sale #0013": Kind is
// "Sale", Number "#0013".
type docRef struct {
	Kind   string
	Number string
	Href   string
}

// docHeader is the heading of a document page, "doc-header". IsVoided shows
// the Voided badge, with VoidedAt, when set, as its date, and VoidedWith, set for a refund or return voided with
// its sale or purchase, makes that badge name and link the parent instead.
// Version, when not zero, adds the Version badge of a past version. MadeBy is
// left empty when nobody is known. Context and Actions are optional and sit
// inside the heading when set. TitleInBar says the page's bar already names
// the document, so a live page leaves its own title out; a past version, whose
// bar names only the kind of document, keeps it.
type docHeader struct {
	Kind       string
	Number     string
	At         time.Time
	MadeBy     string
	IsVoided   bool
	VoidedAt   time.Time
	VoidedWith *docRef
	Version    int64
	TitleInBar bool
	Context    *docContext
	Actions    *docActions
}

// docActions is the bar of buttons under a heading, "doc-actions". Base is
// the document's path, which the Edit and History links extend. PrintID is
// the id of the Print button when a script shows it, and VoidDialog and
// RestoreDialog are the ids of the confirmation dialogs the Void and Restore
// buttons open. A past version sets none of the Can and Has flags and gets
// Print alone.
type docActions struct {
	Base          string
	PrintID       string
	CanEdit       bool
	CanVoid       bool
	CanRestore    bool
	HasHistory    bool
	VoidDialog    string
	RestoreDialog string
}

// docContext is the bar that says which sale or purchase a refund or return
// belongs to, "doc-context". Verb is its first words ("Refund of", "Return
// of", "New refund of"), Icon the shell icon to lead with ("sales" or
// "purchases"), Ref the parent, At the parent's date and IsVoided whether the
// parent is voided, with VoidedAt, when set, as the date of its void.
type docContext struct {
	Verb     string
	Icon     string
	Ref      docRef
	At       time.Time
	IsVoided bool
	VoidedAt time.Time
}

// docBanner is the notice a page shows, whichever of "doc-banner-voided",
// "doc-banner-version", "doc-banner-recost" or "doc-banner-error" it is given
// to. Voided uses Noun ("sale", "refund"...), VoidedAt, VoidedBy and Extra,
// a sentence for documents the void took with it. OnItsOwn marks a refund or
// return voided by itself, not with its parent. A refund or return voided
// with its parent sets Parent, ParentNoun and the parent's VoidedAt and
// VoidedBy. Version uses Version, Versions (how many there are) and
// CurrentHref. Recost uses Title and Detail, and the error toast Message.
type docBanner struct {
	Noun        string
	ParentNoun  string
	Parent      *docRef
	VoidedAt    time.Time
	VoidedBy    string
	Extra       string
	OnItsOwn    bool
	Version     int64
	Versions    int64
	CurrentHref string
	Title       string
	Detail      string
	Message     string
}

// docNotes is the block of what was typed in beside the lines, "doc-notes".
// Party is the label of Name: "Client" on a sale, "Supplier" on a purchase.
// A refund or return carries a Note only. Empty fields are left out, and the
// note keeps its line breaks.
type docNotes struct {
	Party     string
	Name      string
	Reference string
	Note      string
}

// docLines is a document's lines, "doc-lines". Purchase picks the purchase
// wording (Unit cost, Bought, Returned) over the sale wording (Price, Sold,
// Refunded); a return page uses the purchase wording and a refund page the
// sale one. HasBack adds the columns of what was given back and the net.
// Muted dims the lines of a voided document. Currency is what the money
// headings carry in brackets. Waste shows a waste's lines as an item, its
// quantity and its cost, with no unit price. Stocktake shows a stocktake's
// lines as an item, what was expected, what was counted and the change, with
// no money at all.
type docLines struct {
	Purchase  bool
	Waste     bool
	Stocktake bool
	HasBack   bool
	Muted     bool
	Currency  string
	Rows      []docLineRow
}

// docLineRow is a line of docLines. Quantity is the units sold or bought,
// Back the units refunded or returned, Net what is left of them. Price is
// the unit price or cost and Amount the line's amount. IsAllBack tags a line
// given back in full. A stocktake's line has Expected, Counted and ChangeText,
// the change written with its sign, and no money.
type docLineRow struct {
	Name       string
	SKU        string
	Unit       string
	Price      *shownPrice
	Quantity   int64
	Back       int64
	Net        int64
	Amount     *shownPrice
	IsAllBack  bool
	Expected   int64
	Counted    int64
	ChangeText string
}

// docSummary is the card of totals under the lines, "doc-summary". Total
// alone, or with HasBack the total, Back (what was refunded or returned) and
// Net. Purchase says Returned instead of Refunded and Muted dims the card of
// a voided document. Waste names the total a cost.
type docSummary struct {
	Purchase bool
	Waste    bool
	HasBack  bool
	Muted    bool
	Currency string
	Total    *shownPrice
	Back     *shownPrice
	Net      *shownPrice
}

// docRelated is the table of the refunds of a sale or the returns of a
// purchase, "doc-related". Purchase picks the return wording. CanAdd says
// something is left to refund or return, and NewHref is the form's path; the
// button shows only when CanAdd is set and the parent is live. ParentVoided
// mutes every row and hides the button; each row says whether it was voided
// with its parent. Heading is the table's heading, empty for "Refunds" or
// "Returns".
type docRelated struct {
	Heading      string
	Purchase     bool
	CanAdd       bool
	ParentVoided bool
	NewHref      string
	Currency     string
	Rows         []docRelatedRow
}

// docRelatedRow is a refund or return of docRelated. Lines are its own
// lines, each an item and its quantity; no sum across items is shown, as
// units of different items do not add. IsVoidedWithParent says its parent's
// void took it, so it reads "Voided with sale" or "Voided with purchase"; a
// row only IsVoided was voided on its own and reads "Voided".
type docRelatedRow struct {
	Number             string
	Href               string
	At                 time.Time
	Amount             *shownPrice
	IsVoided           bool
	IsVoidedWithParent bool
	Lines              []docRelatedLine
}

// docRelatedLine is one item of a docRelatedRow and how many units of it.
type docRelatedLine struct {
	Name     string
	Unit     string
	Quantity int64
}

// docFormHeader is the heading of a form, "doc-form-header". Title is
// "New refund" or "Edit Refund", with Number ("#0014") after it on an edit.
// An edit sets At and MadeBy; a new document has no date yet.
type docFormHeader struct {
	Title   string
	Number  string
	At      time.Time
	MadeBy  string
	Context *docContext
}

// docForm is the card round a refund or return form, "doc-form". HiddenName
// and HiddenValue are the hidden field the form posts, the key of a new
// document or the version of an edit. LinesHeading is "Units to refund" or
// "Units to return"; Submit is the text of the Save button.
type docForm struct {
	Action          string
	HiddenName      string
	HiddenValue     string
	Header          docFormHeader
	LinesHeading    string
	Lines           []docFormLine
	Note            string
	NotePlaceholder string
	Submit          string
	CancelHref      string
}

// docFormLine is a line of the form, "doc-form-line". Field names the
// number input. Total, Done and Left are the units sold or bought, already
// given back and still open to give back, and Value is what the input holds
// as typed, and IsText says it is not a number. Purchase picks the purchase
// wording. Error, when set, is shown under the input, which is then marked.
// IsDisabled takes the line's input away, with WhyDisabled as the reason.
type docFormLine struct {
	Field       string
	Name        string
	SKU         string
	Unit        string
	Purchase    bool
	Total       int64
	Done        int64
	Left        int64
	Value       string
	IsText      bool
	Error       string
	IsDisabled  bool
	WhyDisabled string
}

// docTimelineItem is one version in a document's history, "doc-timeline-item".
// Verb is the headline as parts, By and Via who made it and how, and Changes
// what it changed.
type docTimelineItem struct {
	Version  int64
	Verb     []docVerbPart
	By       string
	Via      string
	At       time.Time
	ViewHref string
	Changes  []docChange
}

// docVerbPart is a piece of a headline: a link when Href is set, bold when
// IsBold, plain text otherwise. The pieces are joined by spaces.
type docVerbPart struct {
	Text   string
	Href   string
	IsBold bool
}

// docChange is one thing a version changed, as it was and as it became.
type docChange struct {
	Label string
	Was   docChangeValue
	Now   docChangeValue
}

// docChangeValue is one side of a docChange: a Price, a Quantity with its
// Unit when IsQuantity, or plain Text.
type docChangeValue struct {
	Price      *shownPrice
	IsQuantity bool
	Quantity   int64
	Unit       string
	Text       string
}

// docCrumb is a step of the trail above a document; the last has no Href.
type docCrumb struct {
	Label string
	Href  string
}
