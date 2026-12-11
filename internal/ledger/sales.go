package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strconv"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

var (
	//go:embed queries/sale_item.sql
	saleItemSQL string
	//go:embed queries/insert_sale.sql
	insertSaleSQL string
	//go:embed queries/insert_sale_line.sql
	insertSaleLineSQL string
)

const (
	saleValidationSubject = "sale"
	// saleResource is what a sale's audit actions and idempotency keys name.
	saleResource = "sales"
	// saleHashTag names this kind of request in its idempotency hash.
	saleHashTag = "sale.create.v1"
)

var clientRule = fieldcheck.Rule{Label: "a client", MaxLen: 200}

// errPriceNeedsCurrency is the reason a sale's price is refused while no
// currency is set; the error Create returns then also matches ErrNoCurrency.
var errPriceNeedsCurrency = errors.New("no price can be entered until root sets the currency")

// NewSale is what creating a sale takes. Text is checked and trimmed as
// Create describes; text left empty is stored as absent.
type NewSale struct {
	Client    string
	Reference string
	Note      string
	Lines     []NewSaleLine
}

// NewSaleLine is one line of a new sale. UnitPrice is the price of one unit
// as typed, read in the stored currency as a cost is.
type NewSaleLine struct {
	ItemID    int64
	Quantity  int64
	UnitPrice string
}

// Sales stores sales and their lines.
type Sales struct{ db *db.DB }

func NewSales(d *db.DB) *Sales { return &Sales{db: d} }

// Create stores a new sale at version 1, takes each line's goods out of stock
// at their average cost, and records one action, all in one transaction: a
// refusal writes nothing.
//
// key is the request's idempotency key, or "" for none. A key used before for
// the same request returns that sale with replayed true and writes nothing;
// the same key for another request is idempotency.ErrKeyReused, and a key of
// the wrong shape is idempotency.ErrBadKey. A refused request keeps no key.
//
// A new request is refused in this order. Bad values come first, all
// reported together in a *ValidationError: client up to 200, reference up to
// 100 and note up to 500 characters, trimmed, with no control character (a
// note may hold line breaks and tabs); 1 to 200 lines; each line's item must
// exist and appear once; a quantity of 1
// to costing.MaxQuantity; and a unit price read in the stored currency, of at
// least 1 minor unit and within the limits of a unit cost and of a line. With
// no currency set the error also matches ErrNoCurrency. Then every line is
// checked and the sale is refused naming each one that refuses it, in line
// order, joined with errors.Join: an *ArchivedError for an archived item and
// a *StockError for a quantity over what the item holds. When a field is bad
// too, the error also holds those refusals for every line whose item was read
// and whose quantity is valid, so each refused line has all its reasons.
func (s *Sales) Create(ctx context.Context, who audit.Actor, key string, in NewSale) (Sale, bool, error) {
	hash := saleRequestHash(in)
	var sale Sale
	var replayed bool
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		id, isReplay, err := idempotency.Do(ctx, tx, who.UserID, key, saleResource, hash, func() (int64, error) {
			return createSale(ctx, tx, who, in)
		})
		if err != nil {
			return err
		}
		if sale, err = loadSale(ctx, tx, id); err != nil {
			return err
		}
		replayed = isReplay
		return nil
	})
	if err != nil {
		return Sale{}, false, fmt.Errorf("create sale: %w", err)
	}
	return sale, replayed, nil
}

// saleRequestHash is the hash of the request's fields as read, in a fixed
// order, so a form and the API agree.
func saleRequestHash(in NewSale) []byte {
	h := idempotency.NewHash(saleHashTag).String(in.Client).String(in.Reference).String(hashedNote(in.Note)).Count(len(in.Lines))
	for _, l := range in.Lines {
		h.Int64(l.ItemID).Int64(l.Quantity).String(l.UnitPrice)
	}
	return h.Sum()
}

// saleLineToStore is a sale's line that passed its checks.
type saleLineToStore struct {
	itemID, quantity, unitPrice int64
	sku, unit                   string
	isArchived                  bool
	// isCheckable says the item was read and the quantity is valid, so the
	// line can be checked against its item's stock.
	isCheckable bool
}

// saleHeader is the sale's text, checked and trimmed.
type saleHeader struct{ client, reference, note string }

// createSale checks the sale, takes its goods out of stock, stores it and
// records the action, and returns its ID.
func createSale(ctx context.Context, tx *sql.Tx, who audit.Actor, in NewSale) (int64, error) {
	lines, h, err := checkSale(ctx, tx, in)
	if err != nil {
		// A bad field does not hide the lines that can still be checked: the
		// refusal also names each archived item and each line over its stock.
		// With no currency set the sale cannot be entered at all, so that
		// refusal stands alone.
		_, isInvalid := errors.AsType[*ValidationError](err)
		if !isInvalid || errors.Is(err, ErrNoCurrency) {
			return 0, err
		}
		refusals, _, _, checkErr := refuseLines(ctx, tx, lines, true)
		if checkErr != nil {
			return 0, checkErr
		}
		return 0, errors.Join(append([]error{err}, refusals...)...)
	}

	// Every line is checked before the sale is refused, so the refusal names
	// each archived item and each line over its stock, in line order.
	refusals, stocks, costs, err := refuseLines(ctx, tx, lines, false)
	if err != nil {
		return 0, err
	}
	if len(refusals) > 0 {
		return 0, errors.Join(refusals...)
	}
	for i, l := range lines {
		if err := costing.Apply(ctx, tx, l.itemID, stocks[i]); err != nil {
			return 0, err
		}
	}

	now, err := newDocumentTime(ctx, tx)
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, insertSaleSQL,
		nullText(h.client), nullText(h.reference), nullText(h.note), now).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert sale: %w", err)
	}
	for i, l := range lines {
		_, err := tx.ExecContext(ctx, insertSaleLineSQL, id, i+1, l.itemID, l.quantity, l.unitPrice, costs[i], now)
		if err != nil {
			return 0, fmt.Errorf("insert line %d: %w", i+1, err)
		}
	}

	version := int64(1)
	_, err = audit.Record(ctx, tx, who, audit.Action{
		Name:       "sale.create",
		Resource:   saleResource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// refuseLines checks the lines of a sale against their items and returns what
// refuses them, in line order, with the stock each line leaves and its cost. A
// line whose item is archived is still costed, so it can carry both refusals.
// With onlyCheckable, a line that was not read or has a bad quantity is left
// out, as its fields are already refused.
func refuseLines(ctx context.Context, tx *sql.Tx, lines []saleLineToStore, onlyCheckable bool) ([]error, []costing.Stock, []int64, error) {
	refusals := []error{}
	stocks := make([]costing.Stock, len(lines))
	costs := make([]int64, len(lines))
	for i, l := range lines {
		if onlyCheckable && !l.isCheckable {
			continue
		}
		if l.isArchived {
			refusals = append(refusals, &ArchivedError{Line: i, ItemID: l.itemID, SKU: l.sku})
		}
		stock, err := costing.Load(ctx, tx, l.itemID)
		if err != nil {
			return nil, nil, nil, err
		}
		next, cost, err := costing.TakeOutgoing(stock, l.quantity)
		switch {
		case errors.Is(err, costing.ErrNotEnoughStock):
			refusals = append(refusals, &StockError{Line: i, ItemID: l.itemID, SKU: l.sku, Unit: l.unit, OnHand: stock.Quantity})
		case err != nil:
			return nil, nil, nil, fmt.Errorf("cost line of item %d: %w", l.itemID, err)
		}
		stocks[i], costs[i] = next, cost
	}
	return refusals, stocks, costs, nil
}

// checkSale checks every field of in and reads its lines' items. It returns a
// *ValidationError listing every refused field, or the lines ready to store.
// With a refused field the lines are still returned, each saying whether it
// can be checked against its stock.
func checkSale(ctx context.Context, tx *sql.Tx, in NewSale) ([]saleLineToStore, saleHeader, error) {
	fe := fieldcheck.Collector{Subject: saleValidationSubject}
	h := saleHeader{
		client:    fe.Check("client", in.Client, func(s string) (string, error) { return fieldcheck.Text(s, clientRule) }),
		reference: fe.Check("reference", in.Reference, func(s string) (string, error) { return fieldcheck.Text(s, referenceRule) }),
		note:      fe.Check("note", in.Note, func(s string) (string, error) { return fieldcheck.Text(s, noteRule) }),
	}

	cur, hasCurrency, err := readCurrency(ctx, tx)
	if err != nil {
		return nil, h, err
	}
	hasLines := len(in.Lines) >= 1 && len(in.Lines) <= maxLines
	if !hasLines {
		fe.Add("lines", errors.New("a sale has 1 to "+strconv.Itoa(maxLines)+" lines"))
	}
	var lines []saleLineToStore
	if len(in.Lines) <= maxLines {
		seen := make(map[int64]bool, len(in.Lines))
		for i, l := range in.Lines {
			lines = append(lines, checkSaleLine(ctx, tx, &fe, i, l, seen, cur, hasCurrency))
		}
	}
	// With no currency no price can be read, and the first line's is the one
	// reported.
	isMissingCurrency := !hasCurrency && hasLines
	if isMissingCurrency {
		fe.Add(linePath(0, "unit_price"), errPriceNeedsCurrency)
	}
	err = fe.Err()
	if ve, ok := errors.AsType[*ValidationError](err); ok && isMissingCurrency {
		return lines, h, &needsCurrencyError{ve}
	}
	if err != nil {
		return lines, h, err
	}
	return lines, h, nil
}

// checkSaleLine checks line i, recording what is refused under its field,
// and returns what was read of it. seen holds the items of the lines before
// it.
func checkSaleLine(
	ctx context.Context, tx *sql.Tx, fe *fieldcheck.Collector, i int, l NewSaleLine,
	seen map[int64]bool, cur currency.Currency, hasCurrency bool,
) saleLineToStore {
	out := saleLineToStore{itemID: l.ItemID, quantity: l.Quantity}

	err := tx.QueryRowContext(ctx, saleItemSQL, l.ItemID).Scan(&out.sku, &out.unit, &out.isArchived)
	isItemOK := false
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fe.Add(linePath(i, "item_id"), errors.New("there is no such item"))
	case err != nil:
		fe.Add(linePath(i, "item_id"), fmt.Errorf("read item: %w", err))
	case seen[l.ItemID]:
		fe.Add(linePath(i, "item_id"), errors.New("an item appears once in a sale"))
	default:
		isItemOK = true
	}
	seen[l.ItemID] = true

	// A quantity over its limit is a bad value, not a lack of stock, so it is
	// refused here, before any costing.
	isQuantityOK := 1 <= l.Quantity && l.Quantity <= costing.MaxQuantity
	if !isQuantityOK {
		fe.Add(linePath(i, "quantity"), errors.New("a quantity is 1 to "+strconv.FormatInt(costing.MaxQuantity, 10)))
	}
	out.isCheckable = isItemOK && isQuantityOK

	if !hasCurrency {
		return out
	}
	unitPrice, err := cur.Parse(l.UnitPrice)
	if err != nil {
		fe.Add(linePath(i, "unit_price"), err)
		return out
	}
	if unitPrice < 1 {
		fe.Add(linePath(i, "unit_price"), errors.New("a unit price is at least "+cur.Format(1)))
		return out
	}
	out.unitPrice = unitPrice
	quantity := l.Quantity
	if !isQuantityOK {
		quantity = 1 // only the unit price is left to check
	}
	// A price has the limits of a cost: of one unit and of a line.
	_, err = costing.LineCost(quantity, unitPrice)
	switch {
	case errors.Is(err, costing.ErrUnitCostLimit):
		fe.Add(linePath(i, "unit_price"), errors.New("a unit price is at most "+cur.Format(costing.MaxUnitCost)))
	case errors.Is(err, costing.ErrLineValueLimit):
		fe.Add(linePath(i, ""), errors.New("a line totals at most "+cur.Format(costing.MaxLineValue)))
	case err != nil:
		fe.Add(linePath(i, "unit_price"), err)
	}
	return out
}
