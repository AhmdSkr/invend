package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// purchasesTable is the name of the paged purchases table.
const purchasesTable = "purchases"

// purchasesPath is the purchases list.
const purchasesPath = "/purchases"

// dayLayout is how the date filters are written.
const dayLayout = "2006-01-02"

// Why a filter on the purchases page was dropped, each said in a toast.
const (
	purchasesSearchTooLong = "A search is at most 200 characters. The list is not searched."
	purchasesItemNone      = "No item matches the item filter, so it was dropped."
	purchasesItemMany      = "Several items match the item filter, so it was dropped. Type an exact SKU."
	purchasesItemTooLong   = "The item filter is at most 200 characters, so it was dropped."
	purchasesFromUnread    = "The From date is not a date (year-month-day), so it was dropped."
	purchasesToUnread      = "The To date is not a date (year-month-day), so it was dropped."
	purchasesMadeByUnread  = "The made-by filter is not a user ID, so it was dropped."
)

// itemScanPage and itemScanPages bound how many items are read to find the
// one an item filter names: a thousand, a hundred at a time.
const (
	itemScanPage  = 100
	itemScanPages = 10
)

// purchaseFilter is what the purchases list is narrowed by, as the form
// holds it. An empty field is any. Item is what was typed, an SKU or a
// name, and ItemID the item it names.
type purchaseFilter struct {
	Q             string
	Item          string
	ItemID        int64
	From          string
	To            string
	MadeBy        int64
	IncludeVoided bool
}

// query is the filter as the page's address carries it.
func (f purchaseFilter) query() url.Values {
	q := url.Values{}
	if f.Q != "" {
		q.Set("q", f.Q)
	}
	if f.Item != "" {
		q.Set("item", f.Item)
	}
	if f.From != "" {
		q.Set("from", f.From)
	}
	if f.To != "" {
		q.Set("to", f.To)
	}
	if f.MadeBy != 0 {
		q.Set("made_by", strconv.FormatInt(f.MadeBy, 10))
	}
	if f.IncludeVoided {
		q.Set("voided", "include")
	}
	return q
}

// forLedger is the filter as the ledger reads it. From and To were checked
// when the filter was read.
func (f purchaseFilter) forLedger() ledger.Filter {
	out := ledger.Filter{Q: f.Q, ItemID: f.ItemID, MadeBy: f.MadeBy, IncludeVoided: f.IncludeVoided}
	out.From, _ = time.Parse(dayLayout, f.From)
	out.To, _ = time.Parse(dayLayout, f.To)
	return out
}

// MadeByValue is the made-by filter as the form's select holds it.
func (f purchaseFilter) MadeByValue() string {
	if f.MadeBy == 0 {
		return ""
	}
	return strconv.FormatInt(f.MadeBy, 10)
}

// purchasesPage lists purchases, a page at a time, as Filter picks them.
// Users are the choices of the made-by filter. Toasts say why a filter that
// could not be used was dropped. IsFragment says htmx asked for the results
// alone, which then carry the toasts out of band.
type purchasesPage struct {
	viewer
	prices
	Rows       []ledger.PurchaseRow
	Pager      pager
	Filter     purchaseFilter
	Users      []choice
	Toasts     []toast
	IsFragment bool
}

func (purchasesPage) templateName() string { return "purchases" }
func (purchasesPage) Title() string        { return "Purchases" }
func (purchasesPage) Section() string      { return "purchases" }

// IsFiltered says the list is narrowed.
func (p purchasesPage) IsFiltered() bool { return len(p.Filter.query()) > 0 }

// Badges are the filters in use, each with the link that drops it.
func (p purchasesPage) Badges() []filterBadge {
	return p.Filter.badges(purchasesPath, "purchases", p.Users)
}

// badges are the filters in use on the list at path, each with the link that
// drops it. The IDs of the list's filter controls start with prefix. Users
// are the choices of the made-by filter.
func (f purchaseFilter) badges(path, prefix string, users []choice) []filterBadge {
	out := []filterBadge{}
	q := f.query()
	add := func(key, control, label, value string) {
		out = append(out, filterBadge{
			Label: label, Value: value, Href: hrefWithout(path, q, key), Control: prefix + "-" + control,
		})
	}
	if f.Q != "" {
		add("q", "q", "Search", f.Q)
	}
	if f.Item != "" {
		add("item", "item", "Item", f.Item)
	}
	if f.MadeBy != 0 {
		who := "user #" + f.MadeByValue()
		if i := slices.IndexFunc(users, func(c choice) bool { return c.Value == f.MadeByValue() }); i >= 0 {
			who = users[i].Label
		}
		add("made_by", "made-by", "Made by", who)
	}
	if f.From != "" {
		add("from", "from", "From", f.From)
	}
	if f.To != "" {
		add("to", "to", "To", f.To)
	}
	if f.IncludeVoided {
		add("voided", "voided", "Voided", "included")
	}
	return out
}

// BadgeRow is the filters in use, as the shared badges row shows them.
func (p purchasesPage) BadgeRow() filterBadges {
	return filterBadges{Badges: p.Badges(), ClearHref: purchasesPath}
}

// purchasePage is the receipt of one purchase. Returns are the returns made of
// it, voided ones included. VoidedReturns are the IDs of those its void voided
// with it. ReturnLines are the lines each return holds, by the return's ID.
// Is58 says it is laid out for 58 mm paper rather than 80 mm. Toasts say why
// a change to it was refused.
type purchasePage struct {
	viewer
	prices
	Purchase      ledger.Purchase
	Returns       []ledger.PurchaseReturnRow
	VoidedReturns []int64
	ReturnLines   map[int64][]purchaseReturnLine
	Is58          bool
	Toasts        []toast
}

func (purchasePage) templateName() string { return "purchase" }
func (p purchasePage) Title() string      { return "Purchase " + purchaseNumber(p.Purchase.ID) }
func (purchasePage) Section() string      { return "purchases" }

// IsVoided says the purchase was voided.
func (p purchasePage) IsVoided() bool { return !p.Purchase.VoidedAt.IsZero() }

// Crumbs are the trail above the receipt.
func (p purchasePage) Crumbs() []docCrumb {
	return []docCrumb{{Label: "Purchases", Href: purchasesPath}, {Label: "Purchase " + purchaseNumber(p.Purchase.ID)}}
}

// Receipt is the live receipt, as the receipt partial draws it.
func (p purchasePage) Receipt() purchaseReceipt {
	return purchaseReceipt{prices: p.prices, Purchase: p.Purchase, Returns: p.Returns, VoidedReturns: p.VoidedReturns, ReturnLines: p.ReturnLines}
}

// purchaseReceipt is a purchase's receipt as the receipt partial draws it.
// Version is the past version it shows, 0 for the live receipt, which alone
// leads to the history and offers changes. Returns are the purchase's returns,
// listed on the live receipt, VoidedReturns the IDs of those its void voided
// with it and ReturnLines the lines each return holds, by the return's ID.
type purchaseReceipt struct {
	prices
	Purchase      ledger.Purchase
	Returns       []ledger.PurchaseReturnRow
	VoidedReturns []int64
	ReturnLines   map[int64][]purchaseReturnLine
	Version       int64
}

// IsLive says this is the live receipt rather than a past version's.
func (p purchaseReceipt) IsLive() bool { return p.Version == 0 }

// IsVoided says the purchase was voided.
func (p purchaseReceipt) IsVoided() bool { return !p.Purchase.VoidedAt.IsZero() }

// Lines are the lines the receipt shows, in line order: the lines not
// removed, or for a voided purchase the lines the void removed, which are
// the ones it held just before. A void removes them at its own version.
func (p purchaseReceipt) Lines() []ledger.Line {
	if p.Purchase.VoidedAt.IsZero() {
		return liveLines(p.Purchase)
	}
	lines := make([]ledger.Line, 0, len(p.Purchase.Lines))
	for _, l := range p.Purchase.Lines {
		isVoided := !l.RemovedAt.IsZero() && l.Version == p.Purchase.Version
		if isVoided {
			lines = append(lines, l)
		}
	}
	return lines
}

// totalAmount is what the lines the receipt shows cost, in minor units.
func (p purchaseReceipt) totalAmount() int64 {
	var total int64
	for _, l := range p.Lines() {
		total += l.Quantity * l.UnitCost
	}
	return total
}

// Total is what the lines the receipt shows cost, as shown.
func (p purchaseReceipt) Total() *shownPrice { return p.Money(p.totalAmount()) }

// returnedAmount is what the lines the receipt shows have had returned: each
// line's returned units times its unit cost, in minor units.
func (p purchaseReceipt) returnedAmount() int64 {
	var returned int64
	for _, l := range p.Lines() {
		returned += l.Returned * l.UnitCost
	}
	return returned
}

// HasLiveReturns says the purchase has a return that is not voided, which its
// void voids with it.
func (p purchaseReceipt) HasLiveReturns() bool {
	return slices.ContainsFunc(p.Returns, func(r ledger.PurchaseReturnRow) bool { return r.VoidedAt.IsZero() })
}

// HasRestorableReturns says the voided purchase has a return its void voided
// with it, which its restore restores.
func (p purchaseReceipt) HasRestorableReturns() bool { return len(p.VoidedReturns) > 0 }

// HasReturns says some unit of the lines the receipt shows was returned.
func (p purchaseReceipt) HasReturns() bool {
	return slices.ContainsFunc(p.Lines(), func(l ledger.Line) bool { return l.Returned > 0 })
}

// Returned is the money returned of the purchase, as shown.
func (p purchaseReceipt) Returned() *shownPrice { return p.Money(p.returnedAmount()) }

// Net is the purchase's total less what was returned, as shown.
func (p purchaseReceipt) Net() *shownPrice { return p.Money(p.totalAmount() - p.returnedAmount()) }

// NetUnits is how many units of the line were bought and not returned.
func (purchaseReceipt) NetUnits(l ledger.Line) int64 { return l.Quantity - l.Returned }

// ReturnPath and ReturnNumber are the page of a return and its name, as the
// return's own page words them.
func (purchaseReceipt) ReturnPath(row ledger.PurchaseReturnRow) string {
	return purchaseReturnPath(row.PurchaseID, row.ID)
}

func (purchaseReceipt) ReturnNumber(row ledger.PurchaseReturnRow) string {
	return "Return " + returnNumber(row.ID)
}

// canReturn says some unit of the purchase's lines is left to return.
func (p purchaseReceipt) canReturn() bool {
	return slices.ContainsFunc(p.Lines(), func(l ledger.Line) bool { return l.Returned < l.Quantity })
}

// DocHeader is the heading of the receipt's screen layout. The live receipt
// leads to the history and offers Edit, Void or Restore; a past version
// offers Print alone.
func (p purchaseReceipt) DocHeader() docHeader {
	pur := p.Purchase
	actions := docActions{PrintID: "receipt-print"}
	if p.IsLive() {
		isLive := !p.IsVoided()
		actions = docActions{
			Base: purchasePath(pur.ID), PrintID: "receipt-print", CanEdit: isLive, CanVoid: isLive,
			CanRestore: !isLive, HasHistory: true, VoidDialog: "confirm-void", RestoreDialog: "confirm-restore",
		}
	}
	return docHeader{
		Kind: "Purchase", Number: purchaseNumber(pur.ID), At: pur.CreatedAt, MadeBy: pur.MadeByName,
		IsVoided: p.IsVoided(), VoidedAt: p.Purchase.VoidedAt, Version: p.Version, TitleInBar: true, Actions: &actions,
	}
}

// DocBanner is the notice of a voided purchase: when and by whom, and which
// of its returns the void took with it.
func (p purchaseReceipt) DocBanner() docBanner {
	b := docBanner{Noun: "purchase", VoidedAt: p.Purchase.VoidedAt, VoidedBy: p.Purchase.VoidedByName}
	switch len(p.VoidedReturns) {
	case 0:
	case 1:
		b.Extra = "Return " + returnNumber(p.VoidedReturns[0]) + " was voided with it."
	default:
		b.Extra = "Its " + strconv.Itoa(len(p.VoidedReturns)) + " returns were voided with it."
	}
	return b
}

// DocNotes are the supplier, reference and note of the purchase.
func (p purchaseReceipt) DocNotes() docNotes {
	pur := p.Purchase
	return docNotes{Party: "Supplier", Name: pur.Supplier, Reference: pur.Reference, Note: pur.Note}
}

// DocLines are the lines the receipt shows, muted when the purchase is voided.
func (p purchaseReceipt) DocLines() docLines {
	lines := p.Lines()
	rows := make([]docLineRow, 0, len(lines))
	for _, l := range lines {
		rows = append(rows, docLineRow{
			Name: l.ItemName, SKU: l.ItemSKU, Unit: l.ItemUnit, Price: p.Money(l.UnitCost),
			Quantity: l.Quantity, Back: l.Returned, Net: p.NetUnits(l), Amount: p.LineCost(l),
			IsAllBack: l.Returned > 0 && l.Returned >= l.Quantity,
		})
	}
	return docLines{Purchase: true, HasBack: p.HasReturns(), Muted: p.IsVoided(), Currency: p.CurrencyCode(), Rows: rows}
}

// DocSummary is the card of totals under the lines.
func (p purchaseReceipt) DocSummary() docSummary {
	return docSummary{
		Purchase: true, HasBack: p.HasReturns(), Muted: p.IsVoided(), Currency: p.CurrencyCode(),
		Total: p.Total(), Back: p.Returned(), Net: p.Net(),
	}
}

// DocRelated is the table of the purchase's returns, each with the lines it
// holds. The button shows while the purchase is live with units left to
// return. A return the purchase's void took says it was voided with the
// purchase; one voided earlier on its own says only Voided.
func (p purchaseReceipt) DocRelated() docRelated {
	rows := make([]docRelatedRow, 0, len(p.Returns))
	for _, r := range p.Returns {
		lines := make([]docRelatedLine, 0, len(p.ReturnLines[r.ID]))
		for _, l := range p.ReturnLines[r.ID] {
			lines = append(lines, docRelatedLine{Name: l.Name, Unit: l.Unit, Quantity: l.Quantity})
		}
		rows = append(rows, docRelatedRow{
			Number: returnNumber(r.ID), Href: purchaseReturnPath(r.PurchaseID, r.ID), At: r.CreatedAt,
			Amount: p.Money(r.Total), IsVoided: !r.VoidedAt.IsZero(), Lines: lines,
			IsVoidedWithParent: p.IsVoided() && slices.Contains(p.VoidedReturns, r.ID),
		})
	}
	return docRelated{
		Purchase: true, CanAdd: p.canReturn() && !p.IsVoided(), ParentVoided: p.IsVoided(),
		NewHref: newPurchaseReturnPath(p.Purchase.ID), Currency: p.CurrencyCode(), Rows: rows,
	}
}

// liveLines are the lines of p not removed, in line order.
func liveLines(p ledger.Purchase) []ledger.Line {
	lines := make([]ledger.Line, 0, len(p.Lines))
	for _, l := range p.Lines {
		if l.RemovedAt.IsZero() {
			lines = append(lines, l)
		}
	}
	return lines
}

// LineCost is a line's quantity times its unit cost, as shown.
func (p purchaseReceipt) LineCost(l ledger.Line) *shownPrice { return p.Money(l.Quantity * l.UnitCost) }

// purchaseNumber is the number a purchase is shown by: its id after a #,
// padded with zeros to four digits.
func purchaseNumber(id int64) string { return fmt.Sprintf("#%04d", id) }

// purchasePath is the receipt of purchase id.
func purchasePath(id int64) string {
	return purchasesPath + "/" + strconv.FormatInt(id, 10)
}

// Money is minor units of the stored currency as shown, nil while no
// currency is set.
func (p prices) Money(minorUnits int64) *shownPrice { return p.Price(&minorUnits) }

// listPurchases shows a page of the purchases the query picks: q searches,
// item narrows to an item's purchases (an SKU or a name), from and to are
// days in UTC, made_by is a user's ID and voided=include lists voided
// purchases too. htmx searching or turning pages gets the results alone. A
// filter that can't be used is dropped, and a toast says so.
func (s *site) listPurchases(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	query := r.URL.Query()
	p := purchasesPage{viewer: viewerOf(ctx), IsFragment: wantsTable(r, purchasesTable)}
	var err error
	if p.prices, _, err = s.readPrices(ctx); err != nil {
		s.fail(w, r, err)
		return
	}
	f, err := s.readPurchaseFilter(ctx, query, &p.Toasts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The first page is read straight away, as on the items list: its count
	// places the pager for any other.
	rows, total, err := s.purchases.List(ctx, f.forLedger(), 0, tablePageSize)
	if errors.Is(err, ledger.ErrSearchTooLong) {
		p.Toasts = append(p.Toasts, toast{Text: purchasesSearchTooLong, IsError: true})
		f.Q = ""
		rows, total, err = s.purchases.List(ctx, f.forLedger(), 0, tablePageSize)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Filter = f
	// The pager's links are built from the filter as read, so a dropped
	// value is not carried to the next page.
	clean := f.query()
	if n := query.Get(pageParam(purchasesTable)); n != "" {
		clean.Set(pageParam(purchasesTable), n)
	}
	cleanReq := r.WithContext(ctx)
	cleanURL := *r.URL
	cleanURL.RawQuery = clean.Encode()
	cleanReq.URL = &cleanURL
	p.Pager = newPager(cleanReq, purchasesTable, total)
	if p.Pager.Offset() > 0 {
		if rows, _, err = s.purchases.List(ctx, f.forLedger(), p.Pager.Offset(), p.Pager.Limit()); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	p.Rows = rows
	users, err := s.users.All(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p.Users = userChoices(users, f.MadeBy)
	s.showTables(w, r, http.StatusOK, p, purchasesTable)
}

// readPurchaseFilter reads the filter in q. A value that can't be used is
// dropped, and a toast is added to toasts to say why; an empty one is no
// filter.
func (s *site) readPurchaseFilter(ctx context.Context, q url.Values, toasts *[]toast) (purchaseFilter, error) {
	f := purchaseFilter{Q: q.Get("q"), IncludeVoided: q.Get("voided") == "include"}
	drop := func(why string) { *toasts = append(*toasts, toast{Text: why, IsError: true}) }
	if raw := strings.TrimSpace(q.Get("item")); raw != "" {
		id, why, err := s.resolveItem(ctx, raw)
		switch {
		case err != nil:
			return purchaseFilter{}, err
		case why != "":
			drop(why)
		default:
			f.Item, f.ItemID = raw, id
		}
	}
	for _, day := range []struct {
		name string
		into *string
		why  string
	}{{"from", &f.From, purchasesFromUnread}, {"to", &f.To, purchasesToUnread}} {
		raw := q.Get(day.name)
		if raw == "" {
			continue
		}
		if _, err := time.Parse(dayLayout, raw); err != nil {
			drop(day.why)
			continue
		}
		*day.into = raw
	}
	if raw := q.Get("made_by"); raw != "" {
		if id, ok := positiveID(raw); ok {
			f.MadeBy = id
		} else {
			drop(purchasesMadeByUnread)
		}
	}
	return f, nil
}

// resolveItem finds the item that text, an SKU or a name, names: the one
// whose SKU it is, ignoring ASCII case, else the only item whose SKU or name
// holds it, archived ones included. why is a refusal for text that names no
// one item; only a failure to read is an error.
func (s *site) resolveItem(ctx context.Context, text string) (id int64, why string, err error) {
	f := catalog.Filter{Q: text, IncludeArchived: true}
	var first []catalog.Item
	total := 0
	for page := range itemScanPages {
		items, n, err := s.items.List(ctx, f, page*itemScanPage, itemScanPage)
		if errors.Is(err, catalog.ErrSearchTooLong) {
			return 0, purchasesItemTooLong, nil
		}
		if err != nil {
			return 0, "", err
		}
		if page == 0 {
			first, total = items, n
		}
		if i := slices.IndexFunc(items, func(it catalog.Item) bool { return strings.EqualFold(it.SKU, text) }); i >= 0 {
			return items[i].ID, "", nil
		}
		if (page+1)*itemScanPage >= total {
			break
		}
	}
	switch {
	case total == 0:
		return 0, purchasesItemNone, nil
	case total == 1:
		return first[0].ID, "", nil
	}
	return 0, purchasesItemMany, nil
}

// showPurchase shows the receipt of the purchase in the path, laid out for
// 58 mm paper when the address says paper=58, with why a change to it was
// refused in a toast when one waits to be shown.
func (s *site) showPurchase(w http.ResponseWriter, r *http.Request) {
	id, ok := s.purchaseID(w, r)
	if !ok {
		return
	}
	purchase, err := s.purchases.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoPurchase) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := purchasePage{viewer: viewerOf(r.Context()), Purchase: purchase, Is58: r.URL.Query().Get("paper") == "58"}
	if p.prices, _, err = s.readPrices(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	if p.Returns, err = s.purchaseReturns.ListForPurchase(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	if p.ReturnLines, err = s.heldPurchaseReturnLines(r.Context(), purchase, p.Returns); err != nil {
		s.fail(w, r, err)
		return
	}
	if !purchase.VoidedAt.IsZero() {
		if p.VoidedReturns, err = s.purchases.ReturnsVoidedWithPurchase(r.Context(), id); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(purchasePath(id))); ok {
		p.Toasts = []toast{{Text: re.message, Parts: re.parts, IsError: true}}
	}
	s.show(w, r, http.StatusOK, p)
}

// heldPurchaseReturnLines reads the lines each of the purchase's returns
// holds, by the return's ID, as the return's own page shows them.
func (s *site) heldPurchaseReturnLines(ctx context.Context, purchase ledger.Purchase, returns []ledger.PurchaseReturnRow) (map[int64][]purchaseReturnLine, error) {
	stored, err := s.purchaseReturns.LinesOfPurchase(ctx, purchase.ID)
	if err != nil {
		return nil, err
	}
	held := make(map[int64][]purchaseReturnLine, len(returns))
	for _, row := range returns {
		held[row.ID], _ = heldLinesOfReturn(stored[row.ID], !row.VoidedAt.IsZero(), row.Version, purchase)
	}
	return held, nil
}

// purchaseID reads the purchase ID in the path, answering 404 for one that
// cannot name a purchase. Only the canonical form names one, so
// /purchases/007 is not another address of purchase 7.
func (s *site) purchaseID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return 0, false
	}
	return id, true
}
