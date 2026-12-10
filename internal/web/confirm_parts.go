package web

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// The types below are what the pieces of the confirmation page take, in
// templates/shell/confirm-parts.html. The page builds them from its own data
// in the methods that follow; the pieces hold all the markup. Money is a
// *shownPrice, nil where there is none to show.

// confirmSaleRow is a sale the change re-costs: Old is what its goods cost
// before the change and New what they cost after it.
type confirmSaleRow struct {
	Number string
	Href   string
	At     time.Time
	Old    *shownPrice
	New    *shownPrice
}

// confirmSales is the table of the sales a change re-costs, "confirm-sales",
// a page of them at a time. Total is how many there are in all, From and To
// the places of the first and last shown, and Prev and Next the pages before
// and after, 0 where there is none. Pages turn by sending the form again.
type confirmSales struct {
	Currency string
	Total    int
	Pages    int
	From     int
	To       int
	Prev     int
	Next     int
	Rows     []confirmSaleRow
}

// confirmWasteRow is a waste the change re-costs, with what its goods cost
// before the change, Old, and after it, New.
type confirmWasteRow struct {
	Number string
	Href   string
	At     time.Time
	Old    *shownPrice
	New    *shownPrice
}

// confirmWastes is the table of the wastes a change re-costs, "confirm-wastes".
type confirmWastes struct {
	Currency string
	Rows     []confirmWasteRow
}

// confirmStocktakeRow is a stocktake the change re-costs, linked to its page. A
// stocktake never shows a cost, so it has none here.
type confirmStocktakeRow struct {
	Number string
	Href   string
	At     time.Time
}

// confirmStocktakes is the table of the stocktakes a change re-costs,
// "confirm-stocktakes".
type confirmStocktakes struct {
	Rows []confirmStocktakeRow
}

// recosts says the preview re-costs a sale, a waste or a stocktake.
func recosts(pv ledger.Preview) bool {
	return len(pv.Sales)+len(pv.Wastes)+len(pv.Stocktakes) > 0
}

// confirmItemRow is an item whose average cost changes, from Now to After;
// either is nil where the item holds no stock.
type confirmItemRow struct {
	Name  string
	SKU   string
	Now   *shownPrice
	After *shownPrice
}

// confirmItems is the table of the items whose average cost changes,
// "confirm-items".
type confirmItems struct {
	Currency string
	Rows     []confirmItemRow
}

// confirmBar is the sentence of what Confirm does and the buttons under it,
// "confirm-bar". Confirm is red when IsVoid. Cancel is a link to CancelHref
// when that is set, otherwise a button that sends the form again to go back
// to it.
type confirmBar struct {
	Sentence   string
	IsVoid     bool
	CancelHref string
}

// Crumbs is the trail above the page: the list, the parent a refund or return
// belongs to, the document, then what is asked of it.
func (p purchaseConfirmPage) Crumbs() []docCrumb {
	crumbs := []docCrumb{{Label: p.ListLabel(), Href: p.ListPath()}}
	if p.RefundID != 0 {
		crumbs = append(crumbs, docCrumb{Label: "Sale " + saleNumber(p.SaleID), Href: salePath(p.SaleID)})
	}
	if p.ReturnID != 0 {
		crumbs = append(crumbs, docCrumb{Label: "Purchase " + purchaseNumber(p.PurchaseID), Href: purchasePath(p.PurchaseID)})
	}
	crumbs = append(crumbs, docCrumb{Label: p.Crumb(), Href: p.DocPath()})
	return append(crumbs, docCrumb{Label: p.ActionName()})
}

// ActionName names what is asked of the document, for the last crumb.
func (p purchaseConfirmPage) ActionName() string {
	switch {
	case p.IsRestore:
		return "Restore"
	case p.IsVoid:
		return "Void"
	case p.IsRefund:
		return "Refund"
	case p.IsReturn:
		return "Return"
	}
	return "Edit"
}

// Subject names what the change is to, as the banner and the sentence call
// it: "Sale #0014", or for a new refund "a refund of Sale #0014".
func (p purchaseConfirmPage) subject() string {
	switch {
	case p.IsRefund:
		return "a refund of Sale\u00a0" + saleNumber(p.SaleID)
	case p.IsReturn:
		return "a return of Purchase\u00a0" + purchaseNumber(p.PurchaseID)
	}
	return p.Header.Kind + "\u00a0" + p.Header.Number
}

// verbing and verbs are what is done to the subject, as "Voiding" and
// "voids".
func (p purchaseConfirmPage) verbing() string {
	switch {
	case p.IsRestore:
		return "Restoring"
	case p.IsVoid:
		return "Voiding"
	}
	return "Saving"
}

func (p purchaseConfirmPage) verbs() string {
	switch {
	case p.IsRestore:
		return "restores"
	case p.IsVoid:
		return "voids"
	}
	return "saves"
}

// relatedCount is how many refunds or returns the change voids or restores
// with the document, and relatedName what they are called.
func (p purchaseConfirmPage) relatedCount() int { return len(p.Refunds) + len(p.Returns) }

func (p purchaseConfirmPage) relatedName() string {
	if len(p.Returns) > 0 {
		return plural(len(p.Returns), "return", "returns")
	}
	return plural(len(p.Refunds), "refund", "refunds")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// stockStep is the first thing a change does, said as the banner lists it.
func (p purchaseConfirmPage) stockStep() string {
	noun := p.Noun()
	switch {
	case p.IsRestore && noun == "stocktake":
		return "the stocktake is restored and its change in stock is applied again"
	case p.IsVoid && noun == "stocktake":
		return "the stocktake is voided and its change in stock is taken back"
	case p.IsRestore && (noun == "sale" || noun == "waste"):
		return "the " + noun + " is restored and its goods leave stock again"
	case p.IsRestore:
		return "the purchase is restored and its goods go back into stock"
	case p.IsVoid && noun == "purchase" || p.IsVoid && noun == "refund":
		return "the " + noun + " is voided and its goods leave stock"
	case p.IsVoid:
		return "the " + noun + " is voided and its goods go back in stock"
	case p.IsRefund:
		return "the refund is saved and its goods go back in stock"
	case p.IsReturn:
		return "the return is saved and its goods leave stock"
	}
	return "the " + noun + " is saved with your changes"
}

// Recosted is how many later sales, wastes and stocktakes the change re-costs.
func (p purchaseConfirmPage) Recosted() int { return p.AllSales + len(p.Wastes) + len(p.Stocktakes) }

// recostedPhrase counts what the change re-costs, as "2 later sales", "2 later
// sales and 1 later waste" or "2 later sales, 1 later waste and 1 later
// stocktake".
func (p purchaseConfirmPage) recostedPhrase() string {
	parts := []string{}
	if p.AllSales > 0 {
		parts = append(parts, plural(p.AllSales, "later sale", "later sales"))
	}
	if len(p.Wastes) > 0 {
		parts = append(parts, plural(len(p.Wastes), "later waste", "later wastes"))
	}
	if len(p.Stocktakes) > 0 {
		parts = append(parts, plural(len(p.Stocktakes), "later stocktake", "later stocktakes"))
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// recostStep says how the later documents are re-costed. A stocktake shows no
// cost, so it is only recalculated.
func (p purchaseConfirmPage) recostStep() string {
	if len(p.Stocktakes) > 0 {
		return p.recostedPhrase() + " " + pluralAre(p.Recosted()) + " recalculated from the purchases that remain"
	}
	return "the costs of " + p.recostedPhrase() + " are recalculated from the purchases that remain"
}

// Banner is the warning at the top: what the change re-costs, then the steps
// in the order they happen.
func (p purchaseConfirmPage) Banner() docBanner {
	subject := p.subject()
	switch {
	case p.Recosted() > 0:
		title := fmt.Sprintf("%s %s re-costs %s.", p.verbing(), subject, p.recostedPhrase())
		steps := []string{p.stockStep()}
		if p.relatedCount() > 0 {
			steps = append(steps, p.relatedStep())
		}
		steps = append(steps, p.recostStep())
		return docBanner{Title: title, Detail: "In this order: " + orderedSteps(steps) + ". Nothing is changed until you press Confirm."}
	case p.relatedCount() > 0:
		steps := []string{p.stockStep(), p.relatedStep()}
		return docBanner{
			Title:  fmt.Sprintf("%s %s re-costs no sale.", p.verbing(), subject),
			Detail: "In this order: " + orderedSteps(steps) + ". No later sale is re-costed. Nothing is changed until you press Confirm.",
		}
	}
	return docBanner{
		Title:  fmt.Sprintf("%s %s changes only the %s itself.", p.verbing(), subject, p.Noun()),
		Detail: "No later sale is re-costed. Nothing is changed until you press Confirm.",
	}
}

// relatedStep says what is done to the refunds or returns that go with the
// document.
func (p purchaseConfirmPage) relatedStep() string {
	done := "voided"
	if p.IsRestore {
		done = "restored"
	}
	return "its " + p.relatedName() + " " + pluralAre(p.relatedCount()) + " " + done + " with it"
}

func pluralAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// orderedSteps joins steps as "first A, then B, last C".
func orderedSteps(steps []string) string {
	if len(steps) == 1 {
		return steps[0]
	}
	parts := []string{"first " + steps[0]}
	for _, step := range steps[1 : len(steps)-1] {
		parts = append(parts, "then "+step)
	}
	last := "then "
	if len(steps) > 2 {
		last = "last "
	}
	parts = append(parts, last+steps[len(steps)-1])
	return strings.Join(parts, ", ")
}

// Related is the table of the refunds or returns the change voids or
// restores with the document, headed by what is done to them. Restoring
// shows them as voided with it.
func (p purchaseConfirmPage) Related() docRelated {
	name, done := "Refunds", "voided"
	if len(p.Returns) > 0 {
		name = "Returns"
	}
	if p.IsRestore {
		done = "restored"
	}
	return docRelated{
		Heading:      name + " that will be " + done,
		Purchase:     len(p.Returns) > 0,
		ParentVoided: p.IsRestore,
		Currency:     p.CurrencyCode(),
		Rows:         p.RelatedRows,
	}
}

// SalesTable is the page of re-costed sales.
func (p purchaseConfirmPage) SalesTable() confirmSales {
	table := confirmSales{
		Currency: p.CurrencyCode(),
		Total:    p.AllSales,
		Pages:    p.Pages,
		From:     (p.Page-1)*tablePageSize + 1,
		To:       (p.Page-1)*tablePageSize + len(p.Sales),
		Prev:     max(p.Page-1, 0),
		Rows:     make([]confirmSaleRow, 0, len(p.Sales)),
	}
	if p.Page < p.Pages {
		table.Next = p.Page + 1
	}
	for _, s := range p.Sales {
		table.Rows = append(table.Rows, confirmSaleRow{
			Number: saleNumber(s.SaleID), Href: salePath(s.SaleID), At: s.At,
			Old: p.Money(s.Old), New: p.Money(s.New),
		})
	}
	return table
}

// WastesTable is the wastes the change re-costs, each with its cost now and
// after.
func (p purchaseConfirmPage) WastesTable() confirmWastes {
	table := confirmWastes{Currency: p.CurrencyCode(), Rows: make([]confirmWasteRow, 0, len(p.Wastes))}
	for _, w := range p.Wastes {
		table.Rows = append(table.Rows, confirmWasteRow{
			Number: wasteNumber(w.WasteID), Href: wastePath(w.WasteID), At: w.At,
			Old: p.Money(w.Old), New: p.Money(w.New),
		})
	}
	return table
}

// StocktakesTable is the stocktakes the change re-costs, by number and date.
func (p purchaseConfirmPage) StocktakesTable() confirmStocktakes {
	table := confirmStocktakes{Rows: make([]confirmStocktakeRow, 0, len(p.Stocktakes))}
	for _, st := range p.Stocktakes {
		table.Rows = append(table.Rows, confirmStocktakeRow{
			Number: stocktakeNumber(st.StocktakeID), Href: stocktakePath(st.StocktakeID), At: st.At,
		})
	}
	return table
}

// ItemsTable is the items whose average cost changes.
func (p purchaseConfirmPage) ItemsTable() confirmItems {
	table := confirmItems{Currency: p.CurrencyCode(), Rows: make([]confirmItemRow, 0, len(p.Items))}
	for _, it := range p.Items {
		table.Rows = append(table.Rows, confirmItemRow{
			Name: it.Name, SKU: it.SKU, Now: p.Average(it.Now), After: p.Average(it.After),
		})
	}
	return table
}

// Bar is the sentence and the buttons that end the page. A void or restore
// has no form to go back to, so its Cancel links to the document.
func (p purchaseConfirmPage) Bar() confirmBar {
	bar := confirmBar{IsVoid: p.IsVoid && !p.IsRestore}
	if p.IsVoid {
		bar.CancelHref = p.DocPath()
	}
	subject := p.subject()
	switch {
	case p.relatedCount() > 0 && p.Recosted() > 0:
		bar.Sentence = fmt.Sprintf("Confirm %s %s, its %s, and re-costs %s.", p.verbs(), subject, p.relatedName(), p.recostedPhrase())
	case p.relatedCount() > 0:
		bar.Sentence = fmt.Sprintf("Confirm %s %s and its %s.", p.verbs(), subject, p.relatedName())
	case p.Recosted() > 0:
		bar.Sentence = fmt.Sprintf("Confirm %s %s and re-costs %s.", p.verbs(), subject, p.recostedPhrase())
	default:
		bar.Sentence = fmt.Sprintf("Confirm %s %s. Nothing else changes.", p.verbs(), subject)
	}
	return bar
}

// fillConfirmDocument reads the document the change is to, for the heading,
// and the refunds or returns a void or restore of it voids or restores too,
// for the table of them.
func (s *site) fillConfirmDocument(ctx context.Context, p *purchaseConfirmPage) error {
	switch p.Noun() {
	case "refund":
		refund, err := s.refunds.Get(ctx, p.RefundID)
		if err != nil {
			return fmt.Errorf("read refund %d to confirm: %w", p.RefundID, err)
		}
		p.Header = docHeader{Kind: "Refund", Number: refundNumber(refund.ID), At: refund.CreatedAt, MadeBy: refund.MadeByName, IsVoided: !refund.VoidedAt.IsZero(), VoidedAt: refund.VoidedAt}
	case "return":
		ret, err := s.purchaseReturns.Get(ctx, p.ReturnID)
		if err != nil {
			return fmt.Errorf("read return %d to confirm: %w", p.ReturnID, err)
		}
		p.Header = docHeader{Kind: "Return", Number: returnNumber(ret.ID), At: ret.CreatedAt, MadeBy: ret.MadeByName, IsVoided: !ret.VoidedAt.IsZero(), VoidedAt: ret.VoidedAt}
	case "stocktake":
		stocktake, err := s.stocktakes.Get(ctx, p.StocktakeID)
		if err != nil {
			return fmt.Errorf("read stocktake %d to confirm: %w", p.StocktakeID, err)
		}
		p.Header = docHeader{
			Kind: "Stocktake", Number: stocktakeNumber(stocktake.ID), At: stocktake.CreatedAt, MadeBy: stocktake.MadeByName,
			IsVoided: !stocktake.VoidedAt.IsZero(), VoidedAt: stocktake.VoidedAt,
		}
	case "waste":
		waste, err := s.wastes.Get(ctx, p.WasteID)
		if err != nil {
			return fmt.Errorf("read waste %d to confirm: %w", p.WasteID, err)
		}
		p.Header = docHeader{
			Kind: "Waste", Number: wasteNumber(waste.ID), At: waste.CreatedAt, MadeBy: waste.MadeByName,
			IsVoided: !waste.VoidedAt.IsZero(), VoidedAt: waste.VoidedAt,
		}
	case "sale":
		sale, err := s.sales.Get(ctx, p.SaleID)
		if err != nil {
			return fmt.Errorf("read sale %d to confirm: %w", p.SaleID, err)
		}
		p.Header = docHeader{Kind: "Sale", Number: saleNumber(sale.ID), At: sale.CreatedAt, MadeBy: sale.MadeByName, IsVoided: !sale.VoidedAt.IsZero(), VoidedAt: sale.VoidedAt}
		return s.fillConfirmRefunds(ctx, p, saleItemsOf(sale))
	default:
		purchase, err := s.purchases.Get(ctx, p.PurchaseID)
		if err != nil {
			return fmt.Errorf("read purchase %d to confirm: %w", p.PurchaseID, err)
		}
		p.Header = docHeader{Kind: "Purchase", Number: purchaseNumber(purchase.ID), At: purchase.CreatedAt, MadeBy: purchase.MadeByName, IsVoided: !purchase.VoidedAt.IsZero(), VoidedAt: purchase.VoidedAt}
		return s.fillConfirmReturns(ctx, p, itemsOf(purchase))
	}
	return nil
}

// fillConfirmRefunds reads the refunds the change voids or restores with its
// sale, whose lines name their items as the sale's do. The refunds and their
// lines are read for the whole sale, not one by one.
func (s *site) fillConfirmRefunds(ctx context.Context, p *purchaseConfirmPage, items purchaseItems) error {
	rows, err := s.refunds.ListForSale(ctx, p.SaleID)
	if err != nil {
		return fmt.Errorf("list refunds of sale %d to confirm: %w", p.SaleID, err)
	}
	stored, err := s.refunds.LinesOfSale(ctx, p.SaleID)
	if err != nil {
		return fmt.Errorf("read lines of refunds of sale %d to confirm: %w", p.SaleID, err)
	}
	byID := make(map[int64]ledger.RefundRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	p.RelatedRows = make([]docRelatedRow, 0, len(p.Refunds))
	for _, id := range p.Refunds {
		refund, ok := byID[id]
		if !ok {
			return fmt.Errorf("read refund %d to confirm: %w", id, ledger.ErrNoRefund)
		}
		isVoided := !refund.VoidedAt.IsZero()
		row := docRelatedRow{
			Number: refundNumber(id), Href: refundPath(p.SaleID, id), At: refund.CreatedAt, Amount: p.Money(refund.Total),
			IsVoided: isVoided, IsVoidedWithParent: p.IsRestore, Lines: []docRelatedLine{},
		}
		for _, l := range stored[id] {
			if !l.RemovedAt.IsZero() && !(isVoided && l.Version == refund.Version) {
				continue
			}
			row.Lines = append(row.Lines, docRelatedLine{Name: items[l.ItemID].Name, Unit: items[l.ItemID].Unit, Quantity: l.Quantity})
		}
		p.RelatedRows = append(p.RelatedRows, row)
	}
	return nil
}

// fillConfirmReturns reads the returns the change voids or restores with its
// purchase, whose lines name their items as the purchase's do. The returns
// and their lines are read for the whole purchase, not one by one.
func (s *site) fillConfirmReturns(ctx context.Context, p *purchaseConfirmPage, items purchaseItems) error {
	rows, err := s.purchaseReturns.ListForPurchase(ctx, p.PurchaseID)
	if err != nil {
		return fmt.Errorf("list returns of purchase %d to confirm: %w", p.PurchaseID, err)
	}
	stored, err := s.purchaseReturns.LinesOfPurchase(ctx, p.PurchaseID)
	if err != nil {
		return fmt.Errorf("read lines of returns of purchase %d to confirm: %w", p.PurchaseID, err)
	}
	byID := make(map[int64]ledger.PurchaseReturnRow, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}
	p.RelatedRows = make([]docRelatedRow, 0, len(p.Returns))
	for _, id := range p.Returns {
		ret, ok := byID[id]
		if !ok {
			return fmt.Errorf("read return %d to confirm: %w", id, ledger.ErrNoPurchaseReturn)
		}
		isVoided := !ret.VoidedAt.IsZero()
		row := docRelatedRow{
			Number: returnNumber(id), Href: purchaseReturnPath(p.PurchaseID, id), At: ret.CreatedAt, Amount: p.Money(ret.Total),
			IsVoided: isVoided, IsVoidedWithParent: p.IsRestore, Lines: []docRelatedLine{},
		}
		for _, l := range stored[id] {
			if !l.RemovedAt.IsZero() && !(isVoided && l.Version == ret.Version) {
				continue
			}
			row.Lines = append(row.Lines, docRelatedLine{Name: items[l.ItemID].Name, Unit: items[l.ItemID].Unit, Quantity: l.Quantity})
		}
		p.RelatedRows = append(p.RelatedRows, row)
	}
	return nil
}
