package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

var (
	//go:embed queries/currency.sql
	currencySQL string
	//go:embed queries/purchase_item.sql
	purchaseItemSQL string
	//go:embed queries/insert_purchase.sql
	insertPurchaseSQL string
	//go:embed queries/insert_purchase_line.sql
	insertPurchaseLineSQL string
)

// ValidationError lists every refused field of a purchase or a sale. Fields
// are named as the API spells them, without the leading slash: "supplier",
// "lines/0/unit_cost".
type ValidationError = fieldcheck.Error

// FieldError is one refused field of a ValidationError.
type FieldError = fieldcheck.FieldError

const (
	validationSubject = "purchase"
	// resource is what a purchase's audit actions and idempotency keys name.
	resource = "purchases"
	// hashTag names this kind of request in its idempotency hash.
	hashTag = "purchase.create.v1"

	maxLines = 200
)

var (
	supplierRule  = fieldcheck.Rule{Label: "a supplier", MaxLen: 200}
	referenceRule = fieldcheck.Rule{Label: "a reference", MaxLen: 100}
	noteRule      = fieldcheck.Rule{Label: "a note", MaxLen: 500, AllowsLines: true}
)

// NewPurchase is what creating a purchase takes. Text is checked and trimmed
// as Create describes; text left empty is stored as absent.
type NewPurchase struct {
	Supplier  string
	Reference string
	Note      string
	Lines     []NewLine
}

// NewLine is one line of a new purchase. UnitCost is the cost of one unit as
// typed, read in the stored currency as a price is.
type NewLine struct {
	ItemID   int64
	Quantity int64
	UnitCost string
}

// needsCurrencyError is a ValidationError for the cost entered while no
// currency is set, which errors.Is also finds as ErrNoCurrency.
type needsCurrencyError struct{ *ValidationError }

func (e *needsCurrencyError) Unwrap() []error { return []error{e.ValidationError, ErrNoCurrency} }

// Purchases stores purchases and their lines.
type Purchases struct{ db *db.DB }

func NewPurchases(d *db.DB) *Purchases { return &Purchases{db: d} }

// Create stores a new purchase at version 1, brings each line's goods into
// stock, and records one action, all in one transaction: a refusal writes
// nothing.
//
// key is the request's idempotency key, or "" for none. A key used before for
// the same request returns that purchase with replayed true and writes
// nothing; the same key for another request is idempotency.ErrKeyReused, and
// a key of the wrong shape is idempotency.ErrBadKey. A refused request keeps
// no key.
//
// A new request is refused in this order. Bad values come first, all
// reported together in a *ValidationError: supplier up to 200, reference up
// to 100 and note up to 500 characters, trimmed, with no control character
// (a note may hold line breaks and tabs); 1 to 200 lines; each line's item
// must exist and appear once; a quantity of
// 1 to costing.MaxQuantity; and a unit cost read in the stored currency and
// within the limits of a unit cost and of a line. With no currency set the
// error also matches ErrNoCurrency. Then every line is checked and the
// purchase is refused naming each one that refuses it, in line order, joined
// with errors.Join: an *ArchivedError for an archived item and a *LimitError
// for an item whose stock would pass a limit.
func (s *Purchases) Create(ctx context.Context, who audit.Actor, key string, in NewPurchase) (Purchase, bool, error) {
	hash := requestHash(in)
	var p Purchase
	var replayed bool
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		id, isReplay, err := idempotency.Do(ctx, tx, who.UserID, key, resource, hash, func() (int64, error) {
			return createPurchase(ctx, tx, who, in)
		})
		if err != nil {
			return err
		}
		if p, err = load(ctx, tx, id); err != nil {
			return err
		}
		replayed = isReplay
		return nil
	})
	if err != nil {
		return Purchase{}, false, fmt.Errorf("create purchase: %w", err)
	}
	return p, replayed, nil
}

// hashedNote is a note with its line breaks as the store keeps them, so a
// request sent with CRLF and the same request sent with LF hash alike.
func hashedNote(note string) string {
	return strings.ReplaceAll(strings.ReplaceAll(note, "\r\n", "\n"), "\r", "\n")
}

// requestHash is the hash of the request's fields as read, in a fixed order,
// so a form and the API agree.
func requestHash(in NewPurchase) []byte {
	h := idempotency.NewHash(hashTag).String(in.Supplier).String(in.Reference).String(hashedNote(in.Note)).Count(len(in.Lines))
	for _, l := range in.Lines {
		h.Int64(l.ItemID).Int64(l.Quantity).String(l.UnitCost)
	}
	return h.Sum()
}

// lineToStore is a line that passed its checks.
type lineToStore struct {
	itemID, quantity, unitCost int64
	sku                        string
	isArchived                 bool
}

// header is the purchase's text, checked and trimmed.
type header struct{ supplier, reference, note string }

// createPurchase checks the purchase, brings its goods into stock, stores it
// and records the action, and returns its ID.
func createPurchase(ctx context.Context, tx *sql.Tx, who audit.Actor, in NewPurchase) (int64, error) {
	lines, h, err := checkPurchase(ctx, tx, in)
	if err != nil {
		return 0, err
	}
	// Every line is checked before the purchase is refused, so the refusal
	// names each archived item and each line past a limit, in line order. A
	// line whose item is archived is still costed, so it can carry both.
	refusals := []error{}
	stocks := make([]costing.Stock, len(lines))
	for i, l := range lines {
		if l.isArchived {
			refusals = append(refusals, &ArchivedError{Line: i, ItemID: l.itemID, SKU: l.sku})
		}
		stock, err := costing.Load(ctx, tx, l.itemID)
		if err != nil {
			return 0, err
		}
		next, err := costing.AddIncoming(stock, l.quantity, l.unitCost)
		switch {
		case errors.Is(err, costing.ErrQuantityLimit):
			refusals = append(refusals, &LimitError{Line: i, ItemID: l.itemID, SKU: l.sku, Limit: LimitQuantity, cause: err})
		case errors.Is(err, costing.ErrValueLimit):
			refusals = append(refusals, &LimitError{Line: i, ItemID: l.itemID, SKU: l.sku, Limit: LimitValue, cause: err})
		case err != nil:
			return 0, fmt.Errorf("cost line of item %d: %w", l.itemID, err)
		}
		stocks[i] = next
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
	err = tx.QueryRowContext(ctx, insertPurchaseSQL,
		nullText(h.supplier), nullText(h.reference), nullText(h.note), now).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert purchase: %w", err)
	}
	for i, l := range lines {
		_, err := tx.ExecContext(ctx, insertPurchaseLineSQL, id, i+1, l.itemID, l.quantity, l.unitCost, now)
		if err != nil {
			return 0, fmt.Errorf("insert line %d: %w", i+1, err)
		}
	}

	version := int64(1)
	_, err = audit.Record(ctx, tx, who, audit.Action{
		Name:       "purchase.create",
		Resource:   resource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// checkPurchase checks every field of in and reads its lines' items. It
// returns a *ValidationError listing every refused field, or the lines ready
// to store.
func checkPurchase(ctx context.Context, tx *sql.Tx, in NewPurchase) ([]lineToStore, header, error) {
	fe := fieldcheck.Collector{Subject: validationSubject}
	h := header{
		supplier:  fe.Check("supplier", in.Supplier, func(s string) (string, error) { return fieldcheck.Text(s, supplierRule) }),
		reference: fe.Check("reference", in.Reference, func(s string) (string, error) { return fieldcheck.Text(s, referenceRule) }),
		note:      fe.Check("note", in.Note, func(s string) (string, error) { return fieldcheck.Text(s, noteRule) }),
	}

	cur, hasCurrency, err := readCurrency(ctx, tx)
	if err != nil {
		return nil, h, err
	}
	hasLines := len(in.Lines) >= 1 && len(in.Lines) <= maxLines
	if !hasLines {
		fe.Add("lines", errors.New("a purchase has 1 to "+strconv.Itoa(maxLines)+" lines"))
	}
	var lines []lineToStore
	if len(in.Lines) <= maxLines {
		seen := make(map[int64]bool, len(in.Lines))
		for i, l := range in.Lines {
			lines = append(lines, checkLine(ctx, tx, &fe, i, l, seen, cur, hasCurrency))
		}
	}
	// With no currency no cost can be read, and the first line's is the one
	// reported.
	isMissingCurrency := !hasCurrency && hasLines
	if isMissingCurrency {
		fe.Add(linePath(0, "unit_cost"), ErrNoCurrency)
	}
	err = fe.Err()
	if ve, ok := errors.AsType[*ValidationError](err); ok && isMissingCurrency {
		return nil, h, &needsCurrencyError{ve}
	}
	if err != nil {
		return nil, h, err
	}
	return lines, h, nil
}

// readCurrency reads the stored currency; hasCurrency is false while none is
// set.
func readCurrency(ctx context.Context, tx *sql.Tx) (cur currency.Currency, hasCurrency bool, err error) {
	err = tx.QueryRowContext(ctx, currencySQL).Scan(&cur.Code, &cur.Exponent)
	if errors.Is(err, sql.ErrNoRows) {
		return currency.Currency{}, false, nil
	}
	if err != nil {
		return currency.Currency{}, false, fmt.Errorf("read currency: %w", err)
	}
	return cur, true, nil
}

// checkLine checks line i, recording what is refused under its field, and
// returns what was read of it. seen holds the items of the lines before it.
func checkLine(
	ctx context.Context, tx *sql.Tx, fe *fieldcheck.Collector, i int, l NewLine,
	seen map[int64]bool, cur currency.Currency, hasCurrency bool,
) lineToStore {
	out := lineToStore{itemID: l.ItemID, quantity: l.Quantity}

	err := tx.QueryRowContext(ctx, purchaseItemSQL, l.ItemID).Scan(&out.sku, &out.isArchived)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fe.Add(linePath(i, "item_id"), errors.New("there is no such item"))
	case err != nil:
		fe.Add(linePath(i, "item_id"), fmt.Errorf("read item: %w", err))
	case seen[l.ItemID]:
		fe.Add(linePath(i, "item_id"), errors.New("an item appears once in a purchase"))
	}
	seen[l.ItemID] = true

	// A quantity over its limit is a bad value, not a stock limit, so it is
	// refused here, before any costing.
	isQuantityOK := 1 <= l.Quantity && l.Quantity <= costing.MaxQuantity
	if !isQuantityOK {
		fe.Add(linePath(i, "quantity"), errors.New("a quantity is 1 to "+strconv.FormatInt(costing.MaxQuantity, 10)))
	}

	if !hasCurrency {
		return out
	}
	unitCost, err := cur.Parse(l.UnitCost)
	if err != nil {
		fe.Add(linePath(i, "unit_cost"), err)
		return out
	}
	out.unitCost = unitCost
	quantity := l.Quantity
	if !isQuantityOK {
		quantity = 1 // only the unit cost is left to check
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

// linePath names a field of line i as the API spells it; with no field, the
// line itself.
func linePath(i int, field string) string {
	p := "lines/" + strconv.Itoa(i)
	if field == "" {
		return p
	}
	return p + "/" + field
}

// nullText stores absent text as NULL.
func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}
