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
	//go:embed queries/insert_stocktake.sql
	insertStocktakeSQL string
	//go:embed queries/insert_stocktake_line.sql
	insertStocktakeLineSQL string
)

const (
	stocktakeValidationSubject = "stocktake"
	// stocktakeHashTag names this kind of request in its idempotency hash.
	stocktakeHashTag = "stocktake.create.v1"
)

// ErrStaleCount means a stocktake counted against stock an item no longer
// holds.
var ErrStaleCount = errors.New("a count was made against stock that has since changed")

// stocktakeNoteRule is the note's rule, which a stocktake requires as a waste
// does.
var stocktakeNoteRule = wasteNoteRule

// errStocktakeNeedsCurrency is the reason a stocktake is refused while no
// currency is set; the error Create returns then also matches ErrNoCurrency.
var errStocktakeNeedsCurrency = errors.New("no stocktake can be entered until root sets the currency")

// StaleCountLine names a line of a stocktake whose Expected is not what the
// item holds: LineNo is the line's number, from 1, and Stock the item's
// quantity at that moment.
type StaleCountLine struct {
	LineNo   int
	ItemID   int64
	Expected int64
	Stock    int64
}

// StaleCountError names every line of a stocktake whose Expected is not what
// its item holds, in line order.
type StaleCountError struct {
	Lines []StaleCountLine
}

func (e *StaleCountError) Error() string {
	return strconv.Itoa(len(e.Lines)) + " counts were made against stock that has since changed"
}

func (e *StaleCountError) Unwrap() error { return ErrStaleCount }

// NewStocktake is what creating a stocktake takes. The note is checked and
// trimmed as Create describes.
type NewStocktake struct {
	Note  string
	Lines []NewStocktakeLine
}

// NewStocktakeLine is one line of a new stocktake: what the books held, what
// was counted, and the cost of each unit found as typed, read in the stored
// currency as a purchase's unit cost is, or empty for none.
type NewStocktakeLine struct {
	ItemID   int64
	Expected int64
	Counted  int64
	UnitCost string
}

// Stocktakes stores stocktakes and their lines.
type Stocktakes struct{ db *db.DB }

func NewStocktakes(d *db.DB) *Stocktakes { return &Stocktakes{db: d} }

// Create stores a new stocktake at version 1, moves each line's stock by the
// difference between what was counted and what was expected, and records one
// action, all in one transaction: a refusal writes nothing.
//
// key is the request's idempotency key, or "" for none. A key used before for
// the same request returns that stocktake with replayed true and writes
// nothing; the same key for another request is idempotency.ErrKeyReused, and a
// key of the wrong shape is idempotency.ErrBadKey. A refused request keeps no
// key.
//
// A new request is refused in this order. Bad values come first, all
// reported together in a *ValidationError: a note of 1 to 500 characters,
// trimmed, with no control character but line breaks and tabs; 1 to 200
// lines; each line's item must exist and appear once; an expected and a
// counted number of 0 to costing.MaxQuantity; and a unit cost, when given,
// read in the stored currency within the limits of a unit cost and of a line.
// With no currency set the error also matches ErrNoCurrency. Then the
// request is refused for its archived items, an *ArchivedError for each, and
// for its stale counts, one *StaleCountError naming every line whose expected
// number is not what the item holds, joined with errors.Join. When a field is
// bad too, the error also holds those refusals for every line whose item was
// read and whose numbers are valid. Then costs are checked and refused in a
// *ValidationError naming every line that breaks a rule: a unit cost on a line
// whose change is zero or less, and no unit cost on a line that found units of
// an item that holds none. Last, a line that takes an item's stock past a
// limit is refused with a *LimitError, one for each.
func (s *Stocktakes) Create(ctx context.Context, who audit.Actor, key string, in NewStocktake) (Stocktake, bool, error) {
	hash := stocktakeRequestHash(in)
	var stocktake Stocktake
	var replayed bool
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		id, isReplay, err := idempotency.Do(ctx, tx, who.UserID, key, stocktakeResource, hash, func() (int64, error) {
			return createStocktake(ctx, tx, who, in)
		})
		if err != nil {
			return err
		}
		if stocktake, err = loadStocktake(ctx, tx, id); err != nil {
			return err
		}
		replayed = isReplay
		return nil
	})
	if err != nil {
		return Stocktake{}, false, fmt.Errorf("create stocktake: %w", err)
	}
	return stocktake, replayed, nil
}

// stocktakeRequestHash is the hash of the request's fields as read, in a
// fixed order, so a form and the API agree.
func stocktakeRequestHash(in NewStocktake) []byte {
	h := idempotency.NewHash(stocktakeHashTag).String(hashedNote(in.Note)).Count(len(in.Lines))
	for _, l := range in.Lines {
		h.Int64(l.ItemID).Int64(l.Expected).Int64(l.Counted).String(l.UnitCost)
	}
	return h.Sum()
}

// stocktakeLineToStore is a stocktake's line that passed its checks.
type stocktakeLineToStore struct {
	itemID, expected, counted, unitCost int64
	// hasUnitCost is false for a line with no cost typed; a cost of 0 is one.
	hasUnitCost bool
	sku         string
	isArchived  bool
	// isCheckable says the item was read and both numbers are valid, so the
	// line can be checked against its item's stock.
	isCheckable bool
}

// change is what the line adds to its item's stock, which is negative for
// units not found.
func (l stocktakeLineToStore) change() int64 { return l.counted - l.expected }

// stocktakeMove is what a line writes: the item's new stock and the cost of the
// units that moved.
type stocktakeMove struct {
	stock costing.Stock
	cost  int64
}

// createStocktake checks the stocktake, moves its stock, stores it and records
// the action, and returns its ID.
func createStocktake(ctx context.Context, tx *sql.Tx, who audit.Actor, in NewStocktake) (int64, error) {
	lines, note, err := checkStocktake(ctx, tx, in)
	if err != nil {
		// A bad field does not hide the lines that can still be checked: the
		// refusal also names each archived item and each stale count. With no
		// currency set the stocktake cannot be entered at all, so that
		// refusal stands alone.
		_, isInvalid := errors.AsType[*ValidationError](err)
		if !isInvalid || errors.Is(err, ErrNoCurrency) {
			return 0, err
		}
		refusals, _, checkErr := refuseStocktakeLines(ctx, tx, lines, true)
		if checkErr != nil {
			return 0, checkErr
		}
		return 0, errors.Join(append([]error{err}, refusals...)...)
	}

	refusals, stocks, err := refuseStocktakeLines(ctx, tx, lines, false)
	if err != nil {
		return 0, err
	}
	if len(refusals) > 0 {
		return 0, errors.Join(refusals...)
	}
	if err := checkStocktakeCosts(lines, stocks); err != nil {
		return 0, err
	}
	stored, err := costStocktakeLines(lines, stocks)
	if err != nil {
		return 0, err
	}
	for i, l := range lines {
		if l.change() == 0 {
			continue // nothing moves
		}
		if err := costing.Apply(ctx, tx, l.itemID, stored[i].stock); err != nil {
			return 0, err
		}
	}

	now, err := newDocumentTime(ctx, tx)
	if err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, insertStocktakeSQL, note, now).Scan(&id); err != nil {
		return 0, fmt.Errorf("insert stocktake: %w", err)
	}
	for i, l := range lines {
		var unitCost any
		if l.hasUnitCost {
			unitCost = l.unitCost
		}
		_, err := tx.ExecContext(ctx, insertStocktakeLineSQL,
			id, i+1, l.itemID, l.expected, l.counted, unitCost, stored[i].cost, now)
		if err != nil {
			return 0, fmt.Errorf("insert line %d: %w", i+1, err)
		}
	}

	version := int64(1)
	_, err = audit.Record(ctx, tx, who, audit.Action{
		Name:       "stocktake.create",
		Resource:   stocktakeResource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// refuseStocktakeLines checks the lines of a stocktake against their items and
// returns what refuses them: an *ArchivedError for each archived item in line
// order, then one *StaleCountError for every line whose expected number is not
// what its item holds. It also returns the stock each line's item holds now.
// With onlyCheckable, a line that was not read or has a bad number is left
// out, as its fields are already refused.
func refuseStocktakeLines(
	ctx context.Context, tx *sql.Tx, lines []stocktakeLineToStore, onlyCheckable bool,
) ([]error, []costing.Stock, error) {
	refusals := []error{}
	stale := []StaleCountLine{}
	stocks := make([]costing.Stock, len(lines))
	for i, l := range lines {
		if onlyCheckable && !l.isCheckable {
			continue
		}
		if l.isArchived {
			refusals = append(refusals, &ArchivedError{Line: i, ItemID: l.itemID, SKU: l.sku})
		}
		stock, err := costing.Load(ctx, tx, l.itemID)
		if err != nil {
			return nil, nil, err
		}
		stocks[i] = stock
		if stock.Quantity != l.expected {
			stale = append(stale, StaleCountLine{LineNo: i + 1, ItemID: l.itemID, Expected: l.expected, Stock: stock.Quantity})
		}
	}
	if len(stale) > 0 {
		refusals = append(refusals, &StaleCountError{Lines: stale})
	}
	return refusals, stocks, nil
}

// checkStocktakeCosts refuses, in one *ValidationError, every line that
// breaks a rule of costs. stocks is what each line's item holds, which is its
// expected number once the counts are known to be fresh.
func checkStocktakeCosts(lines []stocktakeLineToStore, stocks []costing.Stock) error {
	fe := fieldcheck.Collector{Subject: stocktakeValidationSubject}
	for i, l := range lines {
		change := l.change()
		if l.hasUnitCost && change <= 0 {
			fe.Add(linePath(i, "unit_cost"), errors.New("a cost is only for units found, so only a line that counted more takes one"))
		}
		isCostMissing := !l.hasUnitCost && change > 0 && stocks[i].Quantity == 0
		if isCostMissing {
			fe.Add(linePath(i, "unit_cost"), errors.New("a cost is required"))
		}
	}
	return fe.Err()
}

// costStocktakeLines works out each line's new stock and cost. A line that
// found units with a typed cost takes them in at it, one that found units
// without takes them in at the average, one that lost units takes them out at
// the average, and one with no change moves nothing. Every line that would
// take its item's stock past a limit is refused, in line order, with a
// *LimitError.
func costStocktakeLines(lines []stocktakeLineToStore, stocks []costing.Stock) ([]stocktakeMove, error) {
	stored := make([]stocktakeMove, len(lines))
	refusals := []error{}
	for i, l := range lines {
		change := l.change()
		stock := stocks[i]
		var next costing.Stock
		var cost int64
		var err error
		switch {
		case change == 0:
			next = stock
		case change < 0:
			next, cost, err = costing.TakeOutgoing(stock, -change)
		case l.hasUnitCost:
			next, err = costing.AddIncoming(stock, change, l.unitCost)
			if err == nil {
				cost, err = costing.LineCost(change, l.unitCost)
			}
		default:
			next, cost, err = costing.AddAtAverage(stock, change)
		}
		switch {
		case errors.Is(err, costing.ErrQuantityLimit):
			refusals = append(refusals, &LimitError{Line: i, ItemID: l.itemID, SKU: l.sku, Limit: LimitQuantity, cause: err})
		case errors.Is(err, costing.ErrValueLimit):
			refusals = append(refusals, &LimitError{Line: i, ItemID: l.itemID, SKU: l.sku, Limit: LimitValue, cause: err})
		case err != nil:
			return nil, fmt.Errorf("cost line of item %d: %w", l.itemID, err)
		}
		stored[i] = stocktakeMove{stock: next, cost: cost}
	}
	if len(refusals) > 0 {
		return nil, errors.Join(refusals...)
	}
	return stored, nil
}

// checkStocktake checks every field of in and reads its lines' items. It
// returns a *ValidationError listing every refused field, or the lines ready
// to store and the note, trimmed. With a refused field the lines are still
// returned, each saying whether it can be checked against its stock.
func checkStocktake(ctx context.Context, tx *sql.Tx, in NewStocktake) ([]stocktakeLineToStore, string, error) {
	fe := fieldcheck.Collector{Subject: stocktakeValidationSubject}
	note := fe.Check("note", in.Note, func(s string) (string, error) { return fieldcheck.Text(s, stocktakeNoteRule) })

	cur, hasCurrency, err := readCurrency(ctx, tx)
	if err != nil {
		return nil, note, err
	}
	hasLines := len(in.Lines) >= 1 && len(in.Lines) <= maxLines
	if !hasLines {
		fe.Add("lines", errors.New("a stocktake has 1 to "+strconv.Itoa(maxLines)+" lines"))
	}
	lines := []stocktakeLineToStore{}
	if len(in.Lines) <= maxLines {
		seen := make(map[int64]bool, len(in.Lines))
		for i, l := range in.Lines {
			lines = append(lines, checkStocktakeLine(ctx, tx, &fe, i, l, seen, cur, hasCurrency))
		}
	}
	// With no currency no cost can be stored.
	isMissingCurrency := !hasCurrency && hasLines
	if isMissingCurrency {
		fe.Add("lines", errStocktakeNeedsCurrency)
	}
	err = fe.Err()
	if ve, ok := errors.AsType[*ValidationError](err); ok && isMissingCurrency {
		return lines, note, &needsCurrencyError{ve}
	}
	if err != nil {
		return lines, note, err
	}
	return lines, note, nil
}

// checkStocktakeLine checks line i, recording what is refused under its
// field, and returns what was read of it. seen holds the items of the lines
// before it.
func checkStocktakeLine(
	ctx context.Context, tx *sql.Tx, fe *fieldcheck.Collector, i int, l NewStocktakeLine,
	seen map[int64]bool, cur currency.Currency, hasCurrency bool,
) stocktakeLineToStore {
	out := stocktakeLineToStore{itemID: l.ItemID, expected: l.Expected, counted: l.Counted}

	err := tx.QueryRowContext(ctx, saleItemSQL, l.ItemID).Scan(&out.sku, new(string), &out.isArchived)
	isItemOK := false
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fe.Add(linePath(i, "item_id"), errors.New("there is no such item"))
	case err != nil:
		fe.Add(linePath(i, "item_id"), fmt.Errorf("read item: %w", err))
	case seen[l.ItemID]:
		fe.Add(linePath(i, "item_id"), errors.New("an item appears once in a stocktake"))
	default:
		isItemOK = true
	}
	seen[l.ItemID] = true

	limit := "0 to " + strconv.FormatInt(costing.MaxQuantity, 10)
	isExpectedOK := 0 <= l.Expected && l.Expected <= costing.MaxQuantity
	if !isExpectedOK {
		fe.Add(linePath(i, "expected"), errors.New("an expected count is "+limit))
	}
	isCountedOK := 0 <= l.Counted && l.Counted <= costing.MaxQuantity
	if !isCountedOK {
		fe.Add(linePath(i, "counted"), errors.New("a counted number is "+limit))
	}
	out.isCheckable = isItemOK && isExpectedOK && isCountedOK

	if l.UnitCost == "" || !hasCurrency {
		return out
	}
	unitCost, err := cur.Parse(l.UnitCost)
	if err != nil {
		fe.Add(linePath(i, "unit_cost"), err)
		return out
	}
	out.unitCost, out.hasUnitCost = unitCost, true
	quantity := int64(1) // only the unit cost is left to check
	if isExpectedOK && isCountedOK && l.Counted > l.Expected {
		quantity = l.Counted - l.Expected
	}
	_, err = costing.LineCost(quantity, unitCost)
	switch {
	case errors.Is(err, costing.ErrUnitCostLimit):
		fe.Add(linePath(i, "unit_cost"), errors.New("a unit cost is at most "+cur.Format(costing.MaxUnitCost)))
	case errors.Is(err, costing.ErrLineValueLimit):
		fe.Add(linePath(i, ""), errors.New("a line costs at most "+cur.Format(costing.MaxLineValue)))
	case err != nil:
		fe.Add(linePath(i, "unit_cost"), err)
	}
	return out
}
