package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// The history of a purchase or a sale is shown as an item's is: its versions
// newest first, a page at a time, and each version on a page of its own,
// read-only. Only what the ledger records is shown, and a sale's cost never.

// documentKind is what the history pages call purchases, sales, refunds or
// returns.
type documentKind struct {
	// Noun names one in a sentence, Label in a heading, and Plural is the
	// section's name.
	Noun   string
	Label  string
	Plural string
	// path is the list, and number writes one's number as the pages do.
	path   string
	number func(id int64) string
	// parent is the kind a refund or a return belongs to, nil for the rest,
	// and segment is where its pages sit under its parent's.
	parent  *documentKind
	segment string
}

var (
	purchaseDocs  = documentKind{Noun: "purchase", Label: "Purchase", Plural: "Purchases", path: purchasesPath, number: purchaseNumber}
	saleDocs      = documentKind{Noun: "sale", Label: "Sale", Plural: "Sales", path: salesPath, number: saleNumber}
	refundDocs    = documentKind{Noun: "refund", Label: "Refund", Plural: "Sales", path: salesPath, number: refundNumber, parent: &saleDocs, segment: "refunds"}
	returnDocs    = documentKind{Noun: "return", Label: "Return", Plural: "Purchases", path: purchasesPath, number: returnNumber, parent: &purchaseDocs, segment: "returns"}
	wasteDocs     = documentKind{Noun: "waste", Label: "Waste", Plural: "Waste", path: wasteListPath, number: wasteNumber}
	stocktakeDocs = documentKind{
		Noun: "stocktake", Label: "Stocktake", Plural: "Stocktakes", path: stocktakesPath, number: stocktakeNumber,
	}
)

// stocktakesPath is the stocktake list.
const stocktakesPath = "/stocktakes"

// stocktakeNumber is how a stocktake is named: its ID padded to four digits.
func stocktakeNumber(id int64) string { return fmt.Sprintf("#%04d", id) }

// stocktakePath is the page of the stocktake with the ID id.
func stocktakePath(id int64) string { return stocktakesPath + "/" + strconv.FormatInt(id, 10) }

// document is one purchase, sale, refund or return. ParentID is the sale a
// refund belongs to or the purchase a return belongs to, 0 for the others.
type document struct {
	documentKind
	ID       int64
	ParentID int64
}

// Parent is the sale or the purchase a refund or a return belongs to, nil
// for a document that belongs to none.
func (d document) Parent() *document {
	if d.parent == nil {
		return nil
	}
	return &document{documentKind: *d.parent, ID: d.ParentID}
}

// crumbs is the trail to the document: its list, the document it belongs to
// when it belongs to one, and the document itself.
func (d document) crumbs() []docCrumb {
	out := []docCrumb{{Label: d.Plural, Href: d.ListHref()}}
	if parent := d.Parent(); parent != nil {
		out = append(out, docCrumb{Label: parent.Label + " " + parent.Number(), Href: parent.Href()})
	}
	return append(out, docCrumb{Label: d.Label + " " + d.Number(), Href: d.Href()})
}

// Number is the document's number as the pages show it.
func (d document) Number() string { return d.number(d.ID) }

// Href is the document's live receipt.
func (d document) Href() string {
	id := strconv.FormatInt(d.ID, 10)
	if parent := d.Parent(); parent != nil {
		return parent.Href() + "/" + d.segment + "/" + id
	}
	return d.path + "/" + id
}

// HistoryHref is the document's history.
func (d document) HistoryHref() string { return d.Href() + "/history" }

// ListHref is the list the document is in.
func (d document) ListHref() string { return d.path }

// versionHref is the page of the document's version n.
func (d document) versionHref(n int64) string {
	return d.HistoryHref() + "/" + strconv.FormatInt(n, 10)
}

// section is the sidebar entry the document's pages sit under.
func (d document) section() string { return strings.TrimPrefix(d.path, "/") }

// documentVersion is what a history row needs of a version of a purchase, a
// sale, a refund, a return or a waste. live holds the lines live at it by line
// number. purchase, sale, refund, ret or waste is the document as the version
// held it, the others nil. costs, set for a waste alone, are the cost each
// changed line had before and has in the version, by line number. madeWith is the void or the
// restore of its sale or purchase that made a version of a refund or a return.
type documentVersion struct {
	number   int64
	at       time.Time
	action   *catalog.VersionAction
	recostBy *ledger.RecostBy
	madeWith *ledger.RecostBy
	header   []ledger.FieldChange
	lines    []ledger.LineChange
	live     map[int64]documentLine
	purchase *ledger.Purchase
	sale     *ledger.Sale
	refund   *ledger.Refund
	ret      *ledger.PurchaseReturn
	waste    *ledger.Waste
	costs    map[int64]lineCosts
	// stocktake is the stocktake as the version held it, nil for the rest. counts
	// are the counts of each changed line by line number, and typedCost says
	// which changed lines had their typed unit cost changed.
	stocktake *ledger.Stocktake
	counts    map[int64]lineCounts
	typedCost map[int64]bool
}

// lineCosts is the cost of a waste line before a version and in it, as the
// ledger writes money; empty where the line had none.
type lineCosts struct {
	old string
	new string
}

// lineCounts are what a stocktake line expected and what it counted before a
// version and in it, which are 0 for a line the version added or removed.
type lineCounts struct {
	expected int64
	old      int64
	new      int64
}

// documentLine is a line as one version held it. amount is its unit cost on
// a purchase, its unit price on a sale and its cost on a waste.
type documentLine struct {
	unit     string
	quantity int64
	amount   int64
	cause    string
}

func versionOfPurchase(v ledger.PurchaseVersion) documentVersion {
	live := make(map[int64]documentLine, len(v.Purchase.Lines))
	for _, l := range v.Purchase.Lines {
		live[l.LineNo] = documentLine{unit: l.ItemUnit, quantity: l.Quantity, amount: l.UnitCost, cause: l.Cause}
	}
	return documentVersion{
		number: v.Purchase.Version, at: v.Purchase.UpdatedAt, action: v.Action, recostBy: v.RecostBy,
		header: v.Header, lines: v.Lines, live: live, purchase: &v.Purchase,
	}
}

func versionOfSale(v ledger.SaleVersion) documentVersion {
	live := make(map[int64]documentLine, len(v.Sale.Lines))
	for _, l := range v.Sale.Lines {
		live[l.LineNo] = documentLine{unit: l.ItemUnit, quantity: l.Quantity, amount: l.UnitPrice, cause: l.Cause}
	}
	return documentVersion{
		number: v.Sale.Version, at: v.Sale.UpdatedAt, action: v.Action, recostBy: v.RecostBy,
		header: v.Header, lines: v.Lines, live: live, sale: &v.Sale,
	}
}

// versionOfWaste is version v of a waste: its lines' changes lose the cost
// words, which come with each line's cost before and after, and a changed
// line whose cost moved is flagged as re-costed.
func versionOfWaste(v ledger.WasteVersion) documentVersion {
	live := make(map[int64]documentLine, len(v.Waste.Lines))
	for _, l := range v.Waste.Lines {
		live[l.LineNo] = documentLine{unit: l.ItemUnit, quantity: l.Quantity, amount: l.LineCost, cause: l.Cause}
	}
	lines := make([]ledger.LineChange, 0, len(v.Lines))
	costs := make(map[int64]lineCosts, len(v.Lines))
	for _, c := range v.Lines {
		change := c.LineChange
		isMoved := c.OldCost != "" && c.NewCost != "" && c.OldCost != c.NewCost
		change.CostChanged = change.Kind == ledger.LineChanged && isMoved
		lines = append(lines, change)
		costs[c.LineNo] = lineCosts{old: c.OldCost, new: c.NewCost}
	}
	return documentVersion{
		number: v.Waste.Version, at: v.Waste.UpdatedAt, action: v.Action, recostBy: v.RecostBy,
		header: v.Header, lines: lines, live: live, waste: &v.Waste, costs: costs,
	}
}

// versionOfRefund is version v of a refund; units are the units of its sale's
// items by sale line number, which name the unit of each refunded line.
func versionOfRefund(v ledger.RefundVersion, units map[int64]string) documentVersion {
	live := make(map[int64]documentLine, len(v.Refund.Lines))
	for _, l := range v.Refund.Lines {
		live[l.LineNo] = documentLine{unit: units[l.SaleLineNo], quantity: l.Quantity, amount: l.UnitPrice}
	}
	return documentVersion{
		number: v.Refund.Version, at: v.Refund.UpdatedAt, action: v.Action, madeWith: v.By,
		header: v.Header, lines: v.Lines, live: live, refund: &v.Refund,
	}
}

// versionOfReturn is version v of a return; units are the units of its
// purchase's items by purchase line number.
func versionOfReturn(v ledger.PurchaseReturnVersion, units map[int64]string) documentVersion {
	live := make(map[int64]documentLine, len(v.PurchaseReturn.Lines))
	for _, l := range v.PurchaseReturn.Lines {
		live[l.LineNo] = documentLine{unit: units[l.PurchaseLineNo], quantity: l.Quantity, amount: l.UnitCost}
	}
	return documentVersion{
		number: v.PurchaseReturn.Version, at: v.PurchaseReturn.UpdatedAt, action: v.Action, madeWith: v.By,
		header: v.Header, lines: v.Lines, live: live, ret: &v.PurchaseReturn,
	}
}

func purchaseVersions(versions []ledger.PurchaseVersion) []documentVersion {
	out := make([]documentVersion, 0, len(versions))
	for _, v := range versions {
		out = append(out, versionOfPurchase(v))
	}
	return out
}

func saleVersions(versions []ledger.SaleVersion) []documentVersion {
	out := make([]documentVersion, 0, len(versions))
	for _, v := range versions {
		out = append(out, versionOfSale(v))
	}
	return out
}

// readVersions reads a page of a document's versions, newest first, and how
// many it has in all.
type readVersions func(ctx context.Context, offset, limit int) ([]documentVersion, int, error)

// readVersion reads version n of a document, the one before it or nil, and
// the document's current version.
type readVersion func(ctx context.Context, n int64) (documentVersion, *documentVersion, int64, error)

// purchaseHistory shows a page of the versions of the purchase in the path.
func (s *site) purchaseHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := s.purchaseID(w, r)
	if !ok {
		return
	}
	s.showDocumentHistory(w, r, document{documentKind: purchaseDocs, ID: id},
		func(ctx context.Context, offset, limit int) ([]documentVersion, int, error) {
			versions, total, err := s.purchases.Versions(ctx, id, offset, limit)
			return purchaseVersions(versions), total, err
		})
}

// saleHistory shows a page of the versions of the sale in the path.
func (s *site) saleHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := s.saleID(w, r)
	if !ok {
		return
	}
	s.showDocumentHistory(w, r, document{documentKind: saleDocs, ID: id},
		func(ctx context.Context, offset, limit int) ([]documentVersion, int, error) {
			versions, total, err := s.sales.Versions(ctx, id, offset, limit)
			return saleVersions(versions), total, err
		})
}

// purchaseVersion shows version n of the purchase in the path.
func (s *site) purchaseVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := s.purchaseID(w, r)
	if !ok {
		return
	}
	s.showDocumentVersion(w, r, document{documentKind: purchaseDocs, ID: id},
		func(ctx context.Context, n int64) (documentVersion, *documentVersion, int64, error) {
			cur, prev, latest, err := s.purchases.Version(ctx, id, n)
			if err != nil {
				return documentVersion{}, nil, 0, err
			}
			if prev == nil {
				return versionOfPurchase(cur), nil, latest, nil
			}
			before := versionOfPurchase(*prev)
			return versionOfPurchase(cur), &before, latest, nil
		})
}

// saleVersion shows version n of the sale in the path.
func (s *site) saleVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := s.saleID(w, r)
	if !ok {
		return
	}
	s.showDocumentVersion(w, r, document{documentKind: saleDocs, ID: id},
		func(ctx context.Context, n int64) (documentVersion, *documentVersion, int64, error) {
			cur, prev, latest, err := s.sales.Version(ctx, id, n)
			if err != nil {
				return documentVersion{}, nil, 0, err
			}
			if prev == nil {
				return versionOfSale(cur), nil, latest, nil
			}
			before := versionOfSale(*prev)
			return versionOfSale(cur), &before, latest, nil
		})
}

// isUnknownDocument says err is a purchase, sale, refund, return, waste or version
// that does not exist.
func isUnknownDocument(err error) bool {
	isUnknownPurchase := errors.Is(err, ledger.ErrNoPurchase)
	isUnknownSale := errors.Is(err, ledger.ErrNoSale)
	isUnknownRefund := errors.Is(err, ledger.ErrNoRefund)
	isUnknownReturn := errors.Is(err, ledger.ErrNoPurchaseReturn)
	isUnknownVersion := errors.Is(err, ledger.ErrNoVersion)
	isUnknownWaste := errors.Is(err, ledger.ErrNoWaste)
	isUnknownStocktake := errors.Is(err, ledger.ErrNoStocktake)
	isUnknownKind := isUnknownStocktake || isUnknownWaste || isUnknownPurchase || isUnknownSale
	return isUnknownKind || isUnknownRefund || isUnknownReturn || isUnknownVersion
}

// showDocumentHistory shows a page of d's versions, newest first, to any
// signed-in user, as itemHistory shows an item's: each page reads one
// version more than it shows, so its last row is compared with the version
// before it, and htmx turning pages gets the list alone.
func (s *site) showDocumentHistory(w http.ResponseWriter, r *http.Request, d document, read readVersions) {
	ctx := r.Context()
	// The first page is read straight away: its count places the pager, and
	// its first row is the document as it is now.
	versions, total, err := read(ctx, 0, tablePageSize+1)
	if isUnknownDocument(err) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(versions) == 0 {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	current := versions[0]
	p := documentHistoryPage{
		viewer:      viewerOf(ctx),
		Doc:         d,
		Latest:      current.number,
		LastChanged: sinceText(time.Now(), current.madeAt()),
		Pager:       newPager(r, historyTable, total),
	}
	if p.Pager.Offset() > 0 {
		if versions, _, err = read(ctx, p.Pager.Offset(), p.Pager.Limit()+1); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	var older *documentVersion
	if len(versions) > tablePageSize {
		older = &versions[tablePageSize]
		versions = versions[:tablePageSize]
	}
	data, err := s.loadDocumentData(ctx, versions, p.IsRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Rows = documentRows(d, versions, older, data)
	s.showTables(w, r, http.StatusOK, p, historyTable)
}

// showDocumentVersion shows version n of d, read-only, to any signed-in user. An
// unknown document, or a version not recorded, is not found.
func (s *site) showDocumentVersion(w http.ResponseWriter, r *http.Request, d document, read readVersion) {
	n, ok := s.versionNumber(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	cur, prev, latest, err := read(ctx, n)
	if isUnknownDocument(err) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data, err := s.loadDocumentData(ctx, []documentVersion{cur}, viewerOf(ctx).IsRoot)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := documentVersionPage{
		viewer:      viewerOf(ctx),
		Doc:         d,
		Number:      n,
		Latest:      latest,
		Row:         documentVersionRow(d, cur, prev, data),
		HistoryHref: historyAt(d.Href(), n, latest),
		Is58:        r.URL.Query().Get("paper") == "58",
	}
	if cur.purchase != nil {
		p.Purchase = &purchaseReceipt{prices: data.Money, Purchase: *cur.purchase, Version: n}
	}
	if cur.sale != nil {
		p.Sale = &saleReceipt{prices: data.Money, Sale: *cur.sale, Version: n}
	}
	if cur.refund != nil {
		receipt, err := s.refundReceiptAt(ctx, cur, prev, data.Money)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p.Refund = &receipt
	}
	if cur.ret != nil {
		receipt, err := s.returnReceiptAt(ctx, cur, prev, data.Money)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p.Return = &receipt
	}
	if cur.waste != nil {
		p.Waste = wasteReceiptAt(cur, prev, data.Money)
	}
	if cur.stocktake != nil {
		p.Stocktake = stocktakeReceiptAt(cur, prev)
	}
	if prev != nil {
		p.PrevHref = d.versionHref(n - 1)
	}
	if n < latest {
		p.NextHref = d.versionHref(n + 1)
	}
	s.show(w, r, http.StatusOK, p)
}

// loadDocumentData reads what rows of versions name, for a viewer who is
// root or not: the names of the users who made them, and the stored
// currency for their money. A re-costing's own maker is never named.
func (s *site) loadDocumentData(ctx context.Context, versions []documentVersion, root bool) (feedData, error) {
	userIDs := []int64{}
	for _, v := range versions {
		if v.action != nil {
			userIDs = append(userIDs, v.action.UserID)
		}
	}
	return s.loadMakerData(ctx, userIDs, root)
}

// madeAt is when v was made: its action's time, the time of the action whose
// re-costing, refund, return, void or restore made it, or the document's own
// when none was recorded.
func (v documentVersion) madeAt() time.Time {
	switch {
	case v.action != nil:
		return v.action.At
	case v.recostBy != nil:
		return v.recostBy.Action.At
	case v.madeWith != nil:
		return v.madeWith.Action.At
	}
	return v.at
}

// documentHistoryPage lists one purchase's, sale's, refund's or return's
// versions, newest first,
// a page at a time. Latest is the current version, and LastChanged says how
// long ago it was made.
type documentHistoryPage struct {
	viewer
	Doc         document
	Latest      int64
	LastChanged string
	Rows        []documentRow
	Pager       pager
}

func (documentHistoryPage) templateName() string { return "document-history" }

// Crumbs is the trail above the history.
func (p documentHistoryPage) Crumbs() []docCrumb {
	return append(p.Doc.crumbs(), docCrumb{Label: "History"})
}

func (p documentHistoryPage) Title() string {
	return "History of " + p.Doc.Noun + " " + p.Doc.Number()
}
func (p documentHistoryPage) Section() string { return p.Doc.section() }

// NeverChanged says the document has only the version it was made as.
func (p documentHistoryPage) NeverChanged() bool { return p.Latest == 1 }

// documentVersionPage shows one version of a purchase, a sale, a refund or a
// return, read-only: its receipt as the version held it, in Purchase, Sale,
// Refund or Return, the others nil.
// Row says who made it, how and when, and what it changed. PrevHref and
// NextHref lead to the versions either side, empty where there is none.
// HistoryHref is the history page that lists this version. Is58 lays the
// receipt out for 58 mm paper.
type documentVersionPage struct {
	viewer
	Doc         document
	Number      int64
	Latest      int64
	Row         documentRow
	PrevHref    string
	NextHref    string
	HistoryHref string
	Purchase    *purchaseReceipt
	Sale        *saleReceipt
	Refund      *refundReceipt
	Return      *returnReceipt
	Waste       *wasteReceipt
	Stocktake   *stocktakeReceipt
	Is58        bool
}

func (documentVersionPage) templateName() string { return "document-version" }

// Crumbs is the trail above the version: the history it is one of leads back.
func (p documentVersionPage) Crumbs() []docCrumb {
	return append(p.Doc.crumbs(),
		docCrumb{Label: "History", Href: p.Doc.HistoryHref()},
		docCrumb{Label: "v" + strconv.FormatInt(p.Number, 10)})
}

// Banner is the notice on a past version.
func (p documentVersionPage) Banner() docBanner {
	return docBanner{Version: p.Number, Versions: p.Latest, CurrentHref: p.Doc.Href()}
}

func (p documentVersionPage) Title() string {
	return "v" + strconv.FormatInt(p.Number, 10) + " of " + p.Doc.Noun + " " + p.Doc.Number()
}
func (p documentVersionPage) Section() string { return p.Doc.section() }

// IsCurrent says this is the document's current version.
func (p documentVersionPage) IsCurrent() bool { return p.Number == p.Latest }

// PrevNumber and NextNumber are the versions either side of this one.
func (p documentVersionPage) PrevNumber() int64 { return p.Number - 1 }
func (p documentVersionPage) NextNumber() int64 { return p.Number + 1 }

// documentRow is one version of a purchase or a sale: the feed's version
// row, with the time the version voided the document, zero when it did not,
// and the lines it added, removed or changed.
type documentRow struct {
	feedRow
	VoidedAt time.Time
	// Restored says the version took the document out of the void.
	Restored bool
	// CostRecalculated says a re-costing made the version of a stocktake, which
	// shows no cost and so no changed line.
	CostRecalculated bool
	Lines            []lineChangeRow
}

// documentHeadline is a version's sentence split for the page: Lead is its
// first word, shown in semibold, and Parts the rest.
type documentHeadline struct {
	Lead  string
	Parts []sentencePart
}

// Headline is the version's sentence with its verb set apart. A sentence
// that opens with a link has no verb to set apart.
func (r documentRow) Headline() documentHeadline {
	if len(r.Verb) == 0 || r.Verb[0].Href != "" {
		return documentHeadline{Parts: r.Verb}
	}
	lead, rest, _ := strings.Cut(r.Verb[0].Text, " ")
	parts := slices.Clone(r.Verb)
	parts[0].Text = ""
	if rest != "" || len(r.Verb) > 1 {
		parts[0].Text = " " + rest
	}
	return documentHeadline{Lead: lead, Parts: parts}
}

// HasChanges says the version changed anything.
func (r documentRow) HasChanges() bool {
	isChanged := len(r.Changes) > 0 || !r.VoidedAt.IsZero() || r.Restored || len(r.Lines) > 0
	return isChanged || r.CostRecalculated
}

// lineChangeRow is one line a version added, removed or changed. An added or
// a removed line shows its quantity in Unit and its unit cost or price as
// held, when IsShown; a changed one shows its Fields old to new. CostChanged
// says a sale line was re-costed by a version that is a re-cost, and the cost
// itself is never shown. On a waste, which shows its cost, Amount is the
// line's cost rather than a unit amount, IsLineCost says so, and a changed
// line's Fields carry its cost before and after.
type lineChangeRow struct {
	Title       string
	SKU         string
	Name        string
	IsShown     bool
	Quantity    int64
	Unit        string
	Amount      *shownPrice
	IsLineCost  bool
	Fields      []fieldChange
	CostChanged bool
	// Context is a stocktake line's counts in words, and UnitCostChanged says
	// its typed unit cost changed, which is never shown.
	Context         string
	UnitCostChanged bool
}

// lineTitles are the words for each kind of line change.
var lineTitles = map[string]string{
	ledger.LineAdded:   "Added",
	ledger.LineRemoved: "Removed",
	ledger.LineChanged: "Changed",
}

// causes are the words for the action that made a version.
var causes = map[string]string{
	"purchase.create":   "Created",
	"purchase.edit":     "Edited",
	"purchase.void":     "Voided",
	"purchase.restore":  "Restored",
	"waste.create":      "Created",
	"waste.edit":        "Edited",
	"waste.void":        "Voided",
	"waste.restore":     "Restored",
	"stocktake.create":  "Created",
	"stocktake.edit":    "Edited",
	"stocktake.void":    "Voided",
	"stocktake.restore": "Restored",
	"sale.create":       "Created",
	"sale.edit":         "Edited",
	"sale.void":         "Voided",
	"sale.restore":      "Restored",
	"refund.create":     "Created",
	"refund.edit":       "Edited",
	"refund.void":       "Voided",
	"return.create":     "Created",
	"return.edit":       "Edited",
	"return.void":       "Voided",
}

// madeWithCauses are the words for the void or the restore of a sale or a
// purchase that made a version of its refund or return.
var madeWithCauses = map[string]string{
	"purchase.void":    "Voided with ",
	"purchase.restore": "Restored with ",
	"sale.void":        "Voided with ",
	"sale.restore":     "Restored with ",
}

// recostCauses say which change of a purchase, a sale, a refund or a return
// re-costed a sale.
var recostCauses = map[string]string{
	"purchase.edit":     "the edit of",
	"purchase.void":     "the void of",
	"purchase.restore":  "the restore of",
	"sale.edit":         "the edit of",
	"sale.void":         "the void of",
	"sale.restore":      "the restore of",
	"waste.create":      "the creation of",
	"waste.edit":        "the edit of",
	"waste.void":        "the void of",
	"waste.restore":     "the restore of",
	"stocktake.create":  "the creation of",
	"stocktake.edit":    "the edit of",
	"stocktake.void":    "the void of",
	"stocktake.restore": "the restore of",
	"refund.create":     "the creation of",
	"refund.edit":       "the edit of",
	"refund.void":       "the void of",
	"return.create":     "the creation of",
	"return.edit":       "the edit of",
	"return.void":       "the void of",
}

// headerLabels name the header fields a version changed.
var headerLabels = map[string]string{
	"supplier":  "Supplier",
	"client":    "Client",
	"reference": "Reference",
	"note":      "Note",
}

// lineFieldLabels name the line fields a version changed.
var lineFieldLabels = map[string]string{
	"quantity":   "Quantity",
	"unit_cost":  "Unit cost",
	"unit_price": "Unit price",
	"refunded":   "Refunded",
	"returned":   "Returned",
	"counted":    "Counted",
}

// documentRows builds a document's history page from its versions, newest
// first. olderOfLast is the version before the last one given, from the
// next page, or nil when there is none.
func documentRows(d document, versions []documentVersion, olderOfLast *documentVersion, data feedData) []documentRow {
	rows := []documentRow{}
	for i, v := range versions {
		var prev *documentVersion
		switch {
		case i+1 < len(versions):
			prev = &versions[i+1]
		case olderOfLast != nil:
			prev = olderOfLast
		}
		if prev != nil && prev.number != v.number-1 {
			prev = nil
		}
		rows = append(rows, documentVersionRow(d, v, prev, data))
	}
	return rows
}

// documentVersionRow is version v of d, compared with prev, the version
// before it, or nil for none. Who made it and how come from its action; a
// version a re-costing made names the action whose cascade made it instead,
// and no user.
func documentVersionRow(d document, v documentVersion, prev *documentVersion, data feedData) documentRow {
	n := v.number
	tag := "v" + strconv.FormatInt(n, 10)
	row := documentRow{
		feedRow: feedRow{
			Key:         tag,
			At:          v.madeAt(),
			Kind:        feedKindVersion,
			ViewHref:    d.versionHref(n),
			VersionTile: &versionTile{Version: n, Anchor: tag, Href: d.versionHref(n), Tone: toneEdit},
			Changes:     []fieldChange{},
			Effects:     []effectGroup{},
		},
		Lines: lineChangeRows(v, prev, data.Money),
	}
	switch {
	case v.action != nil:
		who := userName(data, v.action.UserID, data.Root)
		row.Verb = []sentencePart{{Text: causeOf(v.action.Name) + " by "}, {Text: who.Name, Href: who.Href, Truncate: true}}
		row.Via = viaLabel(v.action.Via)
		row.ShowVia = v.action.Via != ""
	case v.recostBy != nil:
		row.Verb = recostSentence(d, *v.recostBy)
	case v.madeWith != nil:
		row.Verb = madeWithSentence(*v.madeWith)
	default:
		row.Unrecorded = true
		row.VersionTile.Tone = toneNone
		row.Verb = []sentencePart{{Text: "Changed"}}
		if n <= 1 {
			row.Verb = []sentencePart{{Text: "Created"}}
		}
	}
	row.ChangesFrom = n - 1
	if n <= 1 {
		row.Created = true
		row.ChangesFrom = 0
		row.VersionTile.Tone = toneCreated
	}
	for _, c := range v.header {
		if c.Field == "voided_at" {
			row.addVoided(c)
			continue
		}
		label, ok := headerLabels[c.Field]
		if !ok {
			label = c.Field
		}
		row.Changes = appendText(row.Changes, label, c.Old, c.New)
	}
	row.CostRecalculated = v.stocktake != nil && v.recostBy != nil
	if note := createdNote(v); n <= 1 && note != "" {
		row.Changes = append(row.Changes, createdNoteChange(note))
	}
	row.Hint = documentHint(row)
	row.Plain = tag + ": " + plainSentence(row.feedRow)
	return row
}

// addVoided records c, a change of the time the document was voided: the
// time, shown as the pages show times, or the text as recorded when it is
// not one.
func (r *documentRow) addVoided(c ledger.FieldChange) {
	if c.New == "" && c.Old != "" {
		r.Restored = true
		return
	}
	if c.New == "" {
		r.Changes = append(r.Changes, fieldChange{Label: "Voided", Kind: changeInline, Old: c.Old, New: c.New})
		return
	}
	at, err := time.Parse(time.RFC3339, c.New)
	if err != nil {
		r.Changes = append(r.Changes, fieldChange{Label: "Voided", Kind: changeText, New: c.New})
		return
	}
	r.VoidedAt = at
}

// causeOf is the word for the action called name.
func causeOf(name string) string {
	if cause, ok := causes[name]; ok {
		return cause
	}
	return "Changed"
}

// recostSentence names what made a version of the sale or purchase owner that
// no action of its own made: the refund or the return that wrote it, linked
// to the version of it that did, or the action whose cascade re-costed a
// sale, linked to the version of the document it made. A refund or a return
// that re-costed a later sale is named like any other action, and linked to
// its own sale or purchase, not to owner.
func recostSentence(owner document, by ledger.RecostBy) []sentencePart {
	switch {
	case by.Resource == "refunds" && !by.IsCascade:
		d := document{documentKind: refundDocs, ID: by.ResourceID, ParentID: owner.ID}
		return ownWriteSentence(d, by)
	case by.Resource == "returns" && !by.IsCascade:
		d := document{documentKind: returnDocs, ID: by.ResourceID, ParentID: owner.ID}
		return ownWriteSentence(d, by)
	}
	cause, ok := recostCauses[by.Action.Name]
	if !ok {
		cause = "a change to"
	}
	var d document
	switch by.Resource {
	case "refunds":
		d = document{documentKind: refundDocs, ID: by.ResourceID, ParentID: by.ParentID}
	case "returns":
		d = document{documentKind: returnDocs, ID: by.ResourceID, ParentID: by.ParentID}
	case "sales":
		d = document{documentKind: saleDocs, ID: by.ResourceID}
	case "waste":
		d = document{documentKind: wasteDocs, ID: by.ResourceID}
	case "stocktakes":
		d = document{documentKind: stocktakeDocs, ID: by.ResourceID}
	default:
		d = document{documentKind: purchaseDocs, ID: by.ResourceID}
	}
	// A waste's history does not know the sale or the purchase a refund or a
	// return belongs to, so it names the document without a link.
	if d.parent != nil && d.ParentID == 0 {
		return []sentencePart{{Text: "Re-cost by " + cause + " " + d.Label + " " + d.Number()}}
	}
	return []sentencePart{
		{Text: "Re-cost by " + cause + " "},
		{Text: d.Label + " " + d.Number(), Href: d.versionHref(by.Version)},
	}
}

// ownWriteSentence names the refund or return d that wrote a version of its
// sale or purchase, linked to its version; one that voided it says so.
func ownWriteSentence(d document, by ledger.RecostBy) []sentencePart {
	parts := []sentencePart{{Text: d.Label + " " + d.Number(), Href: d.versionHref(by.Version)}}
	if by.Action.Name == "refund.void" || by.Action.Name == "return.void" {
		parts = append(parts, sentencePart{Text: " voided"})
	}
	return parts
}

// madeWithSentence names the void or the restore of a sale or a purchase that
// voided or restored its refund or return, linked to the version of the sale
// or purchase it made.
func madeWithSentence(by ledger.RecostBy) []sentencePart {
	cause, ok := madeWithCauses[by.Action.Name]
	if !ok {
		cause = "Changed with "
	}
	kind := purchaseDocs
	if by.Resource == "sales" {
		kind = saleDocs
	}
	d := document{documentKind: kind, ID: by.ResourceID}
	return []sentencePart{
		{Text: cause},
		{Text: d.Label + " " + d.Number(), Href: d.versionHref(by.Version)},
	}
}

// lineChangeRows lists the lines v added, removed or changed, in line
// order. An added line is shown as v holds it and a removed one as prev
// held it; quantities carry the item's unit and money the stored currency.
func lineChangeRows(v documentVersion, prev *documentVersion, money prices) []lineChangeRow {
	out := []lineChangeRow{}
	// A version with an action of its own was an edit or a void, whose line
	// changes are what it did; only a version a re-cost made says a cost
	// was re-calculated.
	isOwnWrite := v.recostBy != nil && !v.recostBy.IsCascade && (v.recostBy.Resource == "refunds" || v.recostBy.Resource == "returns")
	isRecost := v.recostBy != nil && !isOwnWrite
	for _, c := range v.lines {
		title, ok := lineTitles[c.Kind]
		if !ok {
			title = c.Kind
		}
		held, isHeld := v.live[c.LineNo]
		if c.Kind == ledger.LineRemoved {
			held, isHeld = documentLine{}, false
			if prev != nil {
				held, isHeld = prev.live[c.LineNo]
			}
		}
		// A line the restore brought back is shown as the void's lines are,
		// with what it holds.
		// A refund's or a return's line has no cause of its own: the restore
		// of its sale or purchase that made the version says it.
		isRestoredWith := v.madeWith != nil && strings.HasSuffix(v.madeWith.Action.Name, ".restore")
		isRestored := c.Kind == ledger.LineChanged && isHeld && (held.cause == "restore" || isRestoredWith)
		if isRestored {
			title = "Restored"
		}
		row := lineChangeRow{
			Title: title, SKU: c.ItemSKU, Name: c.ItemName, Unit: held.unit,
			Fields: []fieldChange{}, CostChanged: c.CostChanged && isRecost,
		}
		if isHeld && v.stocktake == nil && (c.Kind != ledger.LineChanged || isRestored) {
			row.IsShown = true
			row.Quantity = held.quantity
			row.Amount = money.Money(held.amount)
			row.IsLineCost = v.waste != nil
		}
		for _, f := range c.Fields {
			row.Fields = append(row.Fields, lineField(f, held.unit, money))
		}
		if cost, ok := v.costs[c.LineNo]; ok && c.Kind == ledger.LineChanged && cost.old != cost.new {
			row.Fields = append(row.Fields, fieldChange{
				Label: "Cost", Kind: changeInline, Old: moneyText(money, cost.old), New: moneyText(money, cost.new),
			})
		}
		if counts, ok := v.counts[c.LineNo]; ok {
			row.Context = stocktakeContext(c.Kind, isRestored, counts, held.unit)
			row.UnitCostChanged = c.Kind == ledger.LineChanged && v.typedCost[c.LineNo]
		}
		out = append(out, row)
	}
	return out
}

// lineField is a change of a line's field: a quantity in unit, or money as
// the pages show it.
func lineField(f ledger.FieldChange, unit string, money prices) fieldChange {
	label, ok := lineFieldLabels[f.Field]
	if !ok {
		label = f.Field
	}
	out := fieldChange{Label: label, Kind: changeInline, Old: f.Old, New: f.New}
	switch f.Field {
	case "quantity", "counted":
		out.Old, out.New = quantityText(f.Old, unit), quantityText(f.New, unit)
	case "unit_cost", "unit_price":
		out.Old, out.New = moneyText(money, f.Old), moneyText(money, f.New)
	}
	return out
}

// quantityText is a quantity followed by its unit.
func quantityText(quantity, unit string) string {
	if quantity == "" || unit == "" {
		return quantity
	}
	return quantity + noBreakSpace + unit
}

// moneyText is an amount the ledger wrote in the stored currency, as the
// pages show money; as written when it can't be read back.
func moneyText(money prices, amount string) string {
	if amount == "" || money.setting == nil {
		return amount
	}
	minorUnits, err := money.setting.Currency.Parse(amount)
	if err != nil {
		return amount
	}
	return priceText(money, &minorUnits)
}

// documentHint is a version row's few words: the header fields it changed,
// whether it voided the document, and how many lines it touched.
func documentHint(row documentRow) string {
	parts := changeLabels(row.Changes)
	if !row.VoidedAt.IsZero() {
		parts = append(parts, "Voided")
	}
	if row.Restored {
		parts = append(parts, "Restored")
	}
	if row.CostRecalculated {
		parts = append(parts, "Cost re-calculated")
	}
	if n := len(row.Lines); n > 0 {
		parts = append(parts, counted(n, "line", "lines"))
	}
	return strings.Join(parts, ", ")
}

// createdNoteChange shows note as one text, or as unchanged words when it has
// line breaks, which the page keeps as breaks.
func createdNoteChange(note string) fieldChange {
	if !strings.Contains(note, lineBreak) {
		return fieldChange{Label: "Note", Kind: changeText, New: note}
	}
	return fieldChange{Label: "Note", Kind: changeWords, New: note, Words: wordDiff(note, note)}
}

// createdNote is the note a waste or stocktake version holds, which its first
// version shows as a text of its own as no header change carries it.
func createdNote(v documentVersion) string {
	switch {
	case v.stocktake != nil:
		return v.stocktake.Note
	case v.waste != nil:
		return v.waste.Note
	}
	return ""
}
