package ledger

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	randomSteps = flag.Int("ledger.steps", 200, "how many random changes the random ledger test makes")
	randomSeed  = flag.Uint64("ledger.seed", 1, "the seed of the random ledger test; a seed replays exactly")
)

// shopCurrency is the currency openShop sets.
var shopCurrency = currency.Currency{Code: "USD", Exponent: 2}

// shownActions is how many of the latest actions a failure prints.
const shownActions = 15

// change is one request the random test is about to make. isStale says it was
// deliberately made against an old version of its document.
type change struct {
	text    string
	isStale bool
	run     func() error
}

// randomAction is one kind of change. next makes up a request of it, and
// returns false when there is no document to make one for. isRequired says the
// test fails unless the action succeeds at least once.
type randomAction struct {
	name       string
	weight     int
	isRequired bool
	next       func() (change, bool)
}

// randomShop makes random changes to a shop through the stores. It keeps the
// IDs of every document it created, in the order created.
type randomShop struct {
	t   *testing.T
	rng *rand.Rand
	d   *db.DB

	purchases  *Purchases
	sales      *Sales
	refunds    *Refunds
	returns    *PurchaseReturns
	wastes     *Wastes
	stocktakes *Stocktakes
	items      *catalog.Items

	purchaseIDs, saleIDs, refundIDs, returnIDs, wasteIDs, stocktakeIDs []int64

	// archived is the ID of the one item that is archived, or 0.
	archived int64
}

func newRandomShop(t *testing.T, seed uint64) *randomShop {
	t.Helper()
	d, purchases := openShop(t)
	return &randomShop{
		t: t, rng: rand.New(rand.NewPCG(seed, 0)), d: d,
		purchases: purchases, sales: NewSales(d), refunds: NewRefunds(d), returns: NewPurchaseReturns(d),
		wastes: NewWastes(d), stocktakes: NewStocktakes(d), items: catalog.NewItems(d),
	}
}

// chance is true percent times in a hundred.
func (s *randomShop) chance(percent int) bool { return s.rng.IntN(100) < percent }

// upTo is a number from 1 to n.
func (s *randomShop) upTo(n int64) int64 { return 1 + s.rng.Int64N(n) }

// price is a small price, most of them ones an average cannot divide evenly.
func (s *randomShop) price() string {
	prices := []string{"0.01", "0.02", "0.03", "0.07", "0.10", "0.33", "0.99", "1.00", "1.01", "3.33", "10.00"}
	return prices[s.rng.IntN(len(prices))]
}

// cost is a price, or now and then nothing at all.
func (s *randomShop) cost() string {
	if s.chance(5) {
		return "0"
	}
	return s.price()
}

// shuffledItems is the IDs of the shop's items in a random order.
func (s *randomShop) shuffledItems() []int64 {
	ids := []int64{1, 2, 3}
	s.rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	return ids
}

func (s *randomShop) onHand(itemID int64) int64 {
	s.t.Helper()
	return stockOf(s.t, s.d, itemID).Quantity
}

// version is current, or now and then the version before it.
func (s *randomShop) version(current int64) (version int64, isStale bool) {
	if current > 1 && s.chance(3) {
		return current - 1, true
	}
	return current, false
}

// must fails the test if a read the test relies on fails.
func must[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return v
}

// pick returns a random document of ids that fits. Now and then it returns any
// document, so that some requests are ones that must be refused.
func pick[T any](s *randomShop, ids []int64, get func(int64) T, fits func(T) bool) (T, bool) {
	var none T
	if len(ids) == 0 {
		return none, false
	}
	takesAny := s.chance(5)
	for range 12 {
		doc := get(ids[s.rng.IntN(len(ids))])
		if takesAny || fits(doc) {
			return doc, true
		}
	}
	return none, false
}

func (s *randomShop) purchase(id int64) Purchase {
	s.t.Helper()
	got, err := s.purchases.Get(s.t.Context(), id)
	return must(s.t, got, err)
}

func (s *randomShop) sale(id int64) Sale {
	s.t.Helper()
	got, err := s.sales.Get(s.t.Context(), id)
	return must(s.t, got, err)
}

func (s *randomShop) refund(id int64) Refund {
	s.t.Helper()
	got, err := s.refunds.Get(s.t.Context(), id)
	return must(s.t, got, err)
}

func (s *randomShop) purchaseReturn(id int64) PurchaseReturn {
	s.t.Helper()
	got, err := s.returns.Get(s.t.Context(), id)
	return must(s.t, got, err)
}

func (s *randomShop) waste(id int64) Waste {
	s.t.Helper()
	got, err := s.wastes.Get(s.t.Context(), id)
	return must(s.t, got, err)
}

func (s *randomShop) stocktake(id int64) Stocktake {
	s.t.Helper()
	got, err := s.stocktakes.Get(s.t.Context(), id)
	return must(s.t, got, err)
}

func (s *randomShop) createPurchase() (change, bool) {
	var in NewPurchase
	for _, item := range s.shuffledItems()[:s.upTo(3)] {
		in.Lines = append(in.Lines, buy(item, s.upTo(6), s.cost()))
	}
	return change{text: fmt.Sprintf("%+v", in.Lines), run: func() error {
		got, _, err := s.purchases.Create(s.t.Context(), actor, "", in)
		if err == nil {
			s.purchaseIDs = append(s.purchaseIDs, got.ID)
		}
		return err
	}}, true
}

func (s *randomShop) editPurchase() (change, bool) {
	p, ok := pick(s, s.purchaseIDs, s.purchase, func(p Purchase) bool { return p.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	var lines []NewLine
	held := map[int64]bool{}
	for _, l := range p.Lines {
		if !l.RemovedAt.IsZero() {
			continue
		}
		held[l.ItemID] = true
		// A line with returns is rarely removed, as that is refused.
		if (l.Returned == 0 && s.chance(15)) || s.chance(2) {
			continue
		}
		line := buy(l.ItemID, l.Quantity, shopCurrency.Format(l.UnitCost))
		if s.chance(50) {
			line.Quantity = max(l.Returned, 1) + s.rng.Int64N(6)
		}
		if s.chance(3) {
			line.Quantity = l.Returned - 1
		}
		if s.chance(50) {
			line.UnitCost = s.cost()
		}
		lines = append(lines, line)
	}
	for _, item := range s.shuffledItems() {
		if !held[item] && (len(lines) == 0 || s.chance(15)) {
			lines = append(lines, buy(item, s.upTo(6), s.cost()))
		}
	}
	version, isStale := s.version(p.Version)
	return change{text: fmt.Sprintf("purchase %d at version %d to %+v", p.ID, version, lines), isStale: isStale, run: func() error {
		_, err := s.purchases.Edit(s.t.Context(), actor, p.ID, edit(version, lines...))
		return err
	}}, true
}

// voidOrRestore is a request to void or restore the document id, read at
// current.
func (s *randomShop) voidOrRestore(what string, id, current int64, apply func(id, version int64) error) (change, bool) {
	version, isStale := s.version(current)
	return change{text: fmt.Sprintf("%s %d at version %d", what, id, version), isStale: isStale, run: func() error {
		return apply(id, version)
	}}, true
}

func (s *randomShop) voidPurchase() (change, bool) {
	p, ok := pick(s, s.purchaseIDs, s.purchase, func(p Purchase) bool { return p.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("purchase", p.ID, p.Version, func(id, version int64) error {
		_, err := s.purchases.Void(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) restorePurchase() (change, bool) {
	p, ok := pick(s, s.purchaseIDs, s.purchase, func(p Purchase) bool { return !p.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("purchase", p.ID, p.Version, func(id, version int64) error {
		_, err := s.purchases.Restore(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) createSale() (change, bool) {
	var in NewSale
	wanted := s.upTo(2)
	for _, item := range s.shuffledItems() {
		onHand := s.onHand(item)
		switch {
		case int64(len(in.Lines)) == wanted:
		case s.chance(4):
			in.Lines = append(in.Lines, sell(item, onHand+1, s.price()))
		case onHand > 0:
			in.Lines = append(in.Lines, sell(item, s.upTo(min(onHand, 5)), s.price()))
		}
	}
	if len(in.Lines) == 0 {
		return change{}, false
	}
	return change{text: fmt.Sprintf("%+v", in.Lines), run: func() error {
		got, _, err := s.sales.Create(s.t.Context(), actor, "", in)
		if err == nil {
			s.saleIDs = append(s.saleIDs, got.ID)
		}
		return err
	}}, true
}

func (s *randomShop) editSale() (change, bool) {
	sale, ok := pick(s, s.saleIDs, s.sale, func(sale Sale) bool { return sale.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	// most holds the most units each item could take; a voided sale has none.
	most := map[int64]int64{}
	if sale.VoidedAt.IsZero() {
		got, err := s.sales.Limits(s.t.Context(), sale.ID, []int64{1, 2, 3})
		limits := must(s.t, got, err)
		for _, l := range limits.Extra {
			most[l.ItemID] = l.Units
		}
		for _, l := range limits.Lines {
			most[l.ItemID] = l.Units
		}
	}
	var lines []NewSaleLine
	held := map[int64]bool{}
	for _, l := range sale.Lines {
		if !l.RemovedAt.IsZero() {
			continue
		}
		held[l.ItemID] = true
		if (l.Refunded == 0 && s.chance(15)) || s.chance(2) {
			continue
		}
		line := sell(l.ItemID, l.Quantity, shopCurrency.Format(l.UnitPrice))
		least := max(l.Refunded, 1)
		if s.chance(65) && most[l.ItemID] >= least {
			line.Quantity = least + s.rng.Int64N(min(most[l.ItemID]-least+1, 5))
		}
		if s.chance(4) {
			line.Quantity = most[l.ItemID] + 1
		}
		if s.chance(25) {
			line.UnitPrice = s.price()
		}
		lines = append(lines, line)
	}
	for _, item := range s.shuffledItems() {
		if !held[item] && most[item] > 0 && (len(lines) == 0 || s.chance(20)) {
			lines = append(lines, sell(item, s.upTo(min(most[item], 4)), s.price()))
		}
	}
	version, isStale := s.version(sale.Version)
	in := SaleEdit{Version: version, Sale: NewSale{Lines: lines}}
	return change{text: fmt.Sprintf("sale %d at version %d to %+v", sale.ID, version, lines), isStale: isStale, run: func() error {
		_, err := s.sales.Edit(s.t.Context(), actor, sale.ID, in)
		return err
	}}, true
}

func (s *randomShop) voidSale() (change, bool) {
	sale, ok := pick(s, s.saleIDs, s.sale, func(sale Sale) bool { return sale.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("sale", sale.ID, sale.Version, func(id, version int64) error {
		_, err := s.sales.Void(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) restoreSale() (change, bool) {
	sale, ok := pick(s, s.saleIDs, s.sale, func(sale Sale) bool { return !sale.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("sale", sale.ID, sale.Version, func(id, version int64) error {
		_, err := s.sales.Restore(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) createRefund() (change, bool) {
	sale, ok := pick(s, s.saleIDs, s.sale, func(sale Sale) bool {
		return sale.VoidedAt.IsZero() && slices.ContainsFunc(sale.Lines, func(l SaleLine) bool {
			return l.RemovedAt.IsZero() && l.Refunded < l.Quantity
		})
	})
	if !ok {
		return change{}, false
	}
	in := NewRefund{SaleID: sale.ID}
	for _, l := range sale.Lines {
		left := l.Quantity - l.Refunded
		if !l.RemovedAt.IsZero() || left < 1 || (len(in.Lines) > 0 && s.chance(50)) {
			continue
		}
		quantity := s.upTo(left)
		if s.chance(4) {
			quantity = left + 1
		}
		in.Lines = append(in.Lines, NewRefundLine{SaleLineNo: l.LineNo, Quantity: quantity})
	}
	return change{text: fmt.Sprintf("of sale %d: %+v", sale.ID, in.Lines), run: func() error {
		got, _, err := s.refunds.Create(s.t.Context(), actor, "", in)
		if err == nil {
			s.refundIDs = append(s.refundIDs, got.ID)
		}
		return err
	}}, true
}

func (s *randomShop) editRefund() (change, bool) {
	refund, ok := pick(s, s.refundIDs, s.refund, func(r Refund) bool { return r.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	own := map[int64]int64{}
	for _, l := range refund.Lines {
		if l.RemovedAt.IsZero() {
			own[l.SaleLineNo] = l.Quantity
		}
	}
	var in EditRefund
	for _, l := range s.sale(refund.SaleID).Lines {
		most := l.Quantity - l.Refunded + own[l.LineNo]
		isHeld := own[l.LineNo] > 0
		if !l.RemovedAt.IsZero() || most < 1 || (isHeld && s.chance(15)) || (!isHeld && s.chance(70)) {
			continue
		}
		quantity := s.upTo(most)
		if s.chance(4) {
			quantity = most + 1
		}
		in.Lines = append(in.Lines, NewRefundLine{SaleLineNo: l.LineNo, Quantity: quantity})
	}
	version, isStale := s.version(refund.Version)
	text := fmt.Sprintf("refund %d of sale %d at version %d to %+v", refund.ID, refund.SaleID, version, in.Lines)
	return change{text: text, isStale: isStale, run: func() error {
		_, err := s.refunds.Edit(s.t.Context(), actor, refund.ID, version, in)
		return err
	}}, true
}

func (s *randomShop) voidRefund() (change, bool) {
	refund, ok := pick(s, s.refundIDs, s.refund, func(r Refund) bool { return r.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("refund", refund.ID, refund.Version, func(id, version int64) error {
		_, err := s.refunds.Void(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) createReturn() (change, bool) {
	p, ok := pick(s, s.purchaseIDs, s.purchase, func(p Purchase) bool {
		return p.VoidedAt.IsZero() && slices.ContainsFunc(p.Lines, func(l Line) bool {
			return l.RemovedAt.IsZero() && l.Returned < l.Quantity && s.onHand(l.ItemID) > 0
		})
	})
	if !ok {
		return change{}, false
	}
	in := NewPurchaseReturn{PurchaseID: p.ID}
	for _, l := range p.Lines {
		left := l.Quantity - l.Returned
		if !l.RemovedAt.IsZero() || left < 1 {
			continue
		}
		// No more than the item holds now, though an earlier sale can still
		// run short.
		most := min(left, s.onHand(l.ItemID))
		switch {
		case s.chance(4):
			in.Lines = append(in.Lines, NewPurchaseReturnLine{PurchaseLineNo: l.LineNo, Quantity: left + 1})
		case most > 0 && (len(in.Lines) == 0 || s.chance(50)):
			in.Lines = append(in.Lines, NewPurchaseReturnLine{PurchaseLineNo: l.LineNo, Quantity: s.upTo(most)})
		}
	}
	return change{text: fmt.Sprintf("of purchase %d: %+v", p.ID, in.Lines), run: func() error {
		got, _, err := s.returns.Create(s.t.Context(), actor, "", in)
		if err == nil {
			s.returnIDs = append(s.returnIDs, got.ID)
		}
		return err
	}}, true
}

func (s *randomShop) editReturn() (change, bool) {
	ret, ok := pick(s, s.returnIDs, s.purchaseReturn, func(r PurchaseReturn) bool { return r.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	own := map[int64]int64{}
	for _, l := range ret.Lines {
		if l.RemovedAt.IsZero() {
			own[l.PurchaseLineNo] = l.Quantity
		}
	}
	var in EditPurchaseReturn
	for _, l := range s.purchase(ret.PurchaseID).Lines {
		left := l.Quantity - l.Returned + own[l.LineNo]
		isHeld := own[l.LineNo] > 0
		if !l.RemovedAt.IsZero() || left < 1 || (isHeld && s.chance(15)) || (!isHeld && s.chance(70)) {
			continue
		}
		most := min(left, own[l.LineNo]+s.onHand(l.ItemID))
		switch {
		case s.chance(4):
			in.Lines = append(in.Lines, NewPurchaseReturnLine{PurchaseLineNo: l.LineNo, Quantity: left + 1})
		case most > 0:
			in.Lines = append(in.Lines, NewPurchaseReturnLine{PurchaseLineNo: l.LineNo, Quantity: s.upTo(most)})
		}
	}
	version, isStale := s.version(ret.Version)
	text := fmt.Sprintf("return %d of purchase %d at version %d to %+v", ret.ID, ret.PurchaseID, version, in.Lines)
	return change{text: text, isStale: isStale, run: func() error {
		_, err := s.returns.Edit(s.t.Context(), actor, ret.ID, version, in)
		return err
	}}, true
}

func (s *randomShop) voidReturn() (change, bool) {
	ret, ok := pick(s, s.returnIDs, s.purchaseReturn, func(r PurchaseReturn) bool { return r.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("return", ret.ID, ret.Version, func(id, version int64) error {
		_, err := s.returns.Void(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) createWaste() (change, bool) {
	in := NewWaste{Note: "broken"}
	wanted := s.upTo(2)
	for _, item := range s.shuffledItems() {
		onHand := s.onHand(item)
		switch {
		case int64(len(in.Lines)) == wanted:
		case s.chance(4):
			in.Lines = append(in.Lines, discard(item, onHand+1))
		case onHand > 0:
			in.Lines = append(in.Lines, discard(item, s.upTo(min(onHand, 3))))
		}
	}
	if len(in.Lines) == 0 {
		return change{}, false
	}
	return change{text: fmt.Sprintf("%+v", in.Lines), run: func() error {
		got, _, err := s.wastes.Create(s.t.Context(), actor, "", in)
		if err == nil {
			s.wasteIDs = append(s.wasteIDs, got.ID)
		}
		return err
	}}, true
}

func (s *randomShop) editWaste() (change, bool) {
	waste, ok := pick(s, s.wasteIDs, s.waste, func(w Waste) bool { return w.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	most := map[int64]int64{}
	if waste.VoidedAt.IsZero() {
		got, err := s.wastes.Limits(s.t.Context(), waste.ID, []int64{1, 2, 3})
		limits := must(s.t, got, err)
		for _, l := range limits.Extra {
			most[l.ItemID] = l.Units
		}
		for _, l := range limits.Lines {
			most[l.ItemID] = l.Units
		}
	}
	var lines []NewWasteLine
	held := map[int64]bool{}
	for _, l := range waste.Lines {
		if !l.RemovedAt.IsZero() {
			continue
		}
		held[l.ItemID] = true
		if s.chance(15) {
			continue
		}
		quantity := l.Quantity
		if s.chance(75) && most[l.ItemID] > 0 {
			quantity = s.upTo(min(most[l.ItemID], 4))
		}
		if s.chance(4) {
			quantity = most[l.ItemID] + 1
		}
		lines = append(lines, discard(l.ItemID, quantity))
	}
	for _, item := range s.shuffledItems() {
		if !held[item] && most[item] > 0 && (len(lines) == 0 || s.chance(20)) {
			lines = append(lines, discard(item, s.upTo(min(most[item], 3))))
		}
	}
	version, isStale := s.version(waste.Version)
	in := WasteEdit{Version: version, Note: "broken", Lines: lines}
	return change{text: fmt.Sprintf("waste %d at version %d to %+v", waste.ID, version, lines), isStale: isStale, run: func() error {
		_, err := s.wastes.Edit(s.t.Context(), actor, waste.ID, in)
		return err
	}}, true
}

func (s *randomShop) voidWaste() (change, bool) {
	waste, ok := pick(s, s.wasteIDs, s.waste, func(w Waste) bool { return w.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("waste", waste.ID, waste.Version, func(id, version int64) error {
		_, err := s.wastes.Void(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) restoreWaste() (change, bool) {
	waste, ok := pick(s, s.wasteIDs, s.waste, func(w Waste) bool { return !w.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("waste", waste.ID, waste.Version, func(id, version int64) error {
		_, err := s.wastes.Restore(s.t.Context(), actor, id, version)
		return err
	})
}

// count is a line that counted a few more or fewer than expected, or exactly
// that. Units found get a unit cost when the item had none to take an average
// from, and half the time otherwise.
func (s *randomShop) count(itemID, expected int64) NewStocktakeLine {
	counted := expected
	if s.chance(80) {
		counted = max(expected+s.rng.Int64N(8)-3, 0)
	}
	unitCost := ""
	if counted > expected && (expected == 0 || s.chance(50)) {
		unitCost = s.cost()
	}
	return tally(itemID, expected, counted, unitCost)
}

func (s *randomShop) createStocktake() (change, bool) {
	in := NewStocktake{Note: "counted"}
	for _, item := range s.shuffledItems()[:s.upTo(2)] {
		expected := s.onHand(item)
		if s.chance(4) {
			expected++
		}
		in.Lines = append(in.Lines, s.count(item, expected))
	}
	return change{text: fmt.Sprintf("%+v", in.Lines), run: func() error {
		got, _, err := s.stocktakes.Create(s.t.Context(), actor, "", in)
		if err == nil {
			s.stocktakeIDs = append(s.stocktakeIDs, got.ID)
		}
		return err
	}}, true
}

func (s *randomShop) editStocktake() (change, bool) {
	st, ok := pick(s, s.stocktakeIDs, s.stocktake, func(st Stocktake) bool { return st.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	var lines []NewStocktakeLine
	held := map[int64]bool{}
	for _, l := range st.Lines {
		if !l.RemovedAt.IsZero() {
			continue
		}
		held[l.ItemID] = true
		switch {
		case s.chance(15):
		case s.chance(60):
			lines = append(lines, s.count(l.ItemID, l.Expected))
		default:
			lines = append(lines, tally(l.ItemID, l.Expected, l.Counted, l.UnitCost))
		}
	}
	var added []int64
	for _, item := range s.shuffledItems() {
		if !held[item] && (len(lines)+len(added) == 0 || s.chance(25)) {
			added = append(added, item)
		}
	}
	// A voided stocktake has no place to count an added item at.
	if len(added) > 0 && st.VoidedAt.IsZero() {
		got, err := s.stocktakes.ExpectedBefore(s.t.Context(), st.ID, added)
		expected := must(s.t, got, err)
		for _, item := range added {
			before := expected[item]
			if s.chance(4) {
				before++
			}
			lines = append(lines, s.count(item, before))
		}
	}
	version, isStale := s.version(st.Version)
	in := StocktakeEdit{Version: version, Note: "counted", Lines: lines}
	return change{text: fmt.Sprintf("stocktake %d at version %d to %+v", st.ID, version, lines), isStale: isStale, run: func() error {
		_, err := s.stocktakes.Edit(s.t.Context(), actor, st.ID, in)
		return err
	}}, true
}

func (s *randomShop) voidStocktake() (change, bool) {
	st, ok := pick(s, s.stocktakeIDs, s.stocktake, func(st Stocktake) bool { return st.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("stocktake", st.ID, st.Version, func(id, version int64) error {
		_, err := s.stocktakes.Void(s.t.Context(), actor, id, version)
		return err
	})
}

func (s *randomShop) restoreStocktake() (change, bool) {
	st, ok := pick(s, s.stocktakeIDs, s.stocktake, func(st Stocktake) bool { return !st.VoidedAt.IsZero() })
	if !ok {
		return change{}, false
	}
	return s.voidOrRestore("stocktake", st.ID, st.Version, func(id, version int64) error {
		_, err := s.stocktakes.Restore(s.t.Context(), actor, id, version)
		return err
	})
}

// archiveItem archives an item while none is, so that some requests meet an
// archived item.
func (s *randomShop) archiveItem() (change, bool) {
	if s.archived != 0 {
		return change{}, false
	}
	id := s.shuffledItems()[0]
	return change{text: fmt.Sprintf("item %d", id), run: func() error {
		_, err := s.items.Archive(s.t.Context(), actor, id)
		if err == nil {
			s.archived = id
		}
		return err
	}}, true
}

func (s *randomShop) unarchiveItem() (change, bool) {
	id := s.archived
	if id == 0 {
		return change{}, false
	}
	return change{text: fmt.Sprintf("item %d", id), run: func() error {
		_, err := s.items.Unarchive(s.t.Context(), actor, id)
		if err == nil {
			s.archived = 0
		}
		return err
	}}, true
}

func (s *randomShop) actions() []randomAction {
	required := func(name string, weight int, next func() (change, bool)) randomAction {
		return randomAction{name: name, weight: weight, isRequired: true, next: next}
	}
	return []randomAction{
		required("purchase create", 14, s.createPurchase),
		required("purchase edit", 6, s.editPurchase),
		required("purchase void", 4, s.voidPurchase),
		required("purchase restore", 5, s.restorePurchase),
		required("sale create", 13, s.createSale),
		required("sale edit", 6, s.editSale),
		required("sale void", 4, s.voidSale),
		required("sale restore", 6, s.restoreSale),
		required("refund create", 7, s.createRefund),
		required("refund edit", 5, s.editRefund),
		required("refund void", 4, s.voidRefund),
		required("return create", 7, s.createReturn),
		required("return edit", 5, s.editReturn),
		required("return void", 3, s.voidReturn),
		required("waste create", 6, s.createWaste),
		required("waste edit", 4, s.editWaste),
		required("waste void", 3, s.voidWaste),
		required("waste restore", 4, s.restoreWaste),
		required("stocktake create", 6, s.createStocktake),
		required("stocktake edit", 5, s.editStocktake),
		required("stocktake void", 4, s.voidStocktake),
		required("stocktake restore", 6, s.restoreStocktake),
		{name: "item archive", weight: 3, next: s.archiveItem},
		{name: "item unarchive", weight: 20, next: s.unarchiveItem},
	}
}

// choose picks an action by weight and makes up a request of it, picking again
// while there is nothing to make one for.
func (s *randomShop) choose(actions []randomAction) (randomAction, change) {
	total := 0
	for _, a := range actions {
		total += a.weight
	}
	for {
		n := s.rng.IntN(total)
		for _, a := range actions {
			if n -= a.weight; n >= 0 {
				continue
			}
			if c, ok := a.next(); ok {
				return a, c
			}
			break
		}
	}
}

// isRefusal says err is the stores refusing the request for a reason of the
// domain, which writes nothing, rather than failing. A stale document is one
// only for a request made against an old version.
func isRefusal(err error, isStale bool) bool {
	if isStale {
		return errors.Is(err, ErrStale)
	}
	if _, ok := errors.AsType[*ValidationError](err); ok {
		return true
	}
	return slices.ContainsFunc([]error{
		ErrNotEnoughStock, ErrStockLimit, ErrArchived, ErrStaleCount, costing.ErrNoAverage,
		ErrVoided, ErrSaleVoided, ErrRefundVoided, ErrPurchaseReturnVoided, ErrWasteVoided, ErrStocktakeVoided,
		ErrPurchaseNotVoided, ErrSaleNotVoided, ErrWasteNotVoided, ErrStocktakeNotVoided,
	}, func(refusal error) bool { return errors.Is(err, refusal) })
}

func TestCheckFindsNothingAfterRandomChanges(t *testing.T) {
	t.Parallel()
	seed, steps := *randomSeed, *randomSteps
	t.Logf("seed %d, %d steps", seed, steps)
	s := newRandomShop(t, seed)
	actions := s.actions()
	succeeded := map[string]int{}
	refused := 0
	latest := []string{}
	step := 0
	defer func() {
		if t.Failed() {
			t.Logf("failed at step %d; replay with -ledger.seed=%d -ledger.steps=%d\nlatest actions, oldest first:\n%s",
				step, seed, step, strings.Join(latest, "\n"))
		}
	}()

	for step = 1; step <= steps; step++ {
		action, c := s.choose(actions)
		latest = append(latest, fmt.Sprintf("%5d  %s: %s", step, action.name, c.text))
		if len(latest) > shownActions {
			latest = latest[1:]
		}

		err := c.run()

		switch {
		case err == nil && c.isStale:
			t.Fatalf("step %d: a change to an old version was accepted", step)
		case err == nil:
			succeeded[action.name]++
		case isRefusal(err, c.isStale):
			refused++
			latest[len(latest)-1] += "\n         refused: " + strings.ReplaceAll(err.Error(), "\n", "; ")
		default:
			t.Fatalf("step %d: unexpected error: %v", step, err)
		}
		if found := mustCheck(t, s.d).Mismatches; len(found) != 0 {
			t.Fatalf("step %d: Check found %d mismatches: %+v", step, len(found), found)
		}
		if step%500 == 0 {
			t.Logf("step %d of %d done", step, steps)
		}
	}

	total := 0
	for _, a := range actions {
		total += succeeded[a.name]
		t.Logf("%-17s %d succeeded", a.name, succeeded[a.name])
		if a.isRequired && succeeded[a.name] == 0 {
			t.Errorf("%s never succeeded", a.name)
		}
	}
	t.Logf("%d succeeded, %d refused", total, refused)
}
