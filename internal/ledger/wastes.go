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
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

var (
	//go:embed queries/insert_waste.sql
	insertWasteSQL string
	//go:embed queries/insert_waste_line.sql
	insertWasteLineSQL string
)

const (
	wasteValidationSubject = "waste"
	// wasteHashTag names this kind of request in its idempotency hash.
	wasteHashTag = "waste.create.v1"
)

// wasteNoteRule is the note's rule, which a waste requires.
var wasteNoteRule = fieldcheck.Rule{Label: "a note", MaxLen: 500, AllowsLines: true, Required: true}

// errWasteNeedsCurrency is the reason a waste is refused while no currency is
// set; the error Create returns then also matches ErrNoCurrency.
var errWasteNeedsCurrency = errors.New("no waste can be entered until root sets the currency")

// NewWaste is what creating a waste takes. The note is checked and trimmed as
// Create describes.
type NewWaste struct {
	Note  string
	Lines []NewWasteLine
}

// NewWasteLine is one line of a new waste.
type NewWasteLine struct {
	ItemID   int64
	Quantity int64
}

// Wastes stores wastes and their lines.
type Wastes struct{ db *db.DB }

func NewWastes(d *db.DB) *Wastes { return &Wastes{db: d} }

// Create stores a new waste at version 1, takes each line's goods out of stock
// at their average cost, and records one action, all in one transaction: a
// refusal writes nothing.
//
// key is the request's idempotency key, or "" for none. A key used before for
// the same request returns that waste with replayed true and writes nothing;
// the same key for another request is idempotency.ErrKeyReused, and a key of
// the wrong shape is idempotency.ErrBadKey. A refused request keeps no key.
//
// A new request is refused in this order. Bad values come first, all
// reported together in a *ValidationError: a note of 1 to 500 characters,
// trimmed, with no control character but line breaks and tabs; 1 to 200
// lines; each line's item must exist and appear once; and a quantity of 1 to
// costing.MaxQuantity. With no currency set the error also matches
// ErrNoCurrency. Then every line is checked and the waste is refused naming
// each one that refuses it, in line order, joined with errors.Join: an
// *ArchivedError for an archived item and a *StockError for a quantity over
// what the item holds. When a field is bad too, the error also holds those
// refusals for every line whose item was read and whose quantity is valid.
func (s *Wastes) Create(ctx context.Context, who audit.Actor, key string, in NewWaste) (Waste, bool, error) {
	hash := wasteRequestHash(in)
	var waste Waste
	var replayed bool
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		id, isReplay, err := idempotency.Do(ctx, tx, who.UserID, key, wasteResource, hash, func() (int64, error) {
			return createWaste(ctx, tx, who, in)
		})
		if err != nil {
			return err
		}
		if waste, err = loadWaste(ctx, tx, id); err != nil {
			return err
		}
		replayed = isReplay
		return nil
	})
	if err != nil {
		return Waste{}, false, fmt.Errorf("create waste: %w", err)
	}
	return waste, replayed, nil
}

// wasteRequestHash is the hash of the request's fields as read, in a fixed
// order, so a form and the API agree.
func wasteRequestHash(in NewWaste) []byte {
	h := idempotency.NewHash(wasteHashTag).String(hashedNote(in.Note)).Count(len(in.Lines))
	for _, l := range in.Lines {
		h.Int64(l.ItemID).Int64(l.Quantity)
	}
	return h.Sum()
}

// createWaste checks the waste, takes its goods out of stock, stores it and
// records the action, and returns its ID.
func createWaste(ctx context.Context, tx *sql.Tx, who audit.Actor, in NewWaste) (int64, error) {
	lines, note, err := checkWaste(ctx, tx, in)
	if err != nil {
		// A bad field does not hide the lines that can still be checked: the
		// refusal also names each archived item and each line over its stock.
		// With no currency set the waste cannot be entered at all, so that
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

	// Every line is checked before the waste is refused, so the refusal names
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
	if err := tx.QueryRowContext(ctx, insertWasteSQL, note, now).Scan(&id); err != nil {
		return 0, fmt.Errorf("insert waste: %w", err)
	}
	for i, l := range lines {
		_, err := tx.ExecContext(ctx, insertWasteLineSQL, id, i+1, l.itemID, l.quantity, costs[i], now)
		if err != nil {
			return 0, fmt.Errorf("insert line %d: %w", i+1, err)
		}
	}

	version := int64(1)
	_, err = audit.Record(ctx, tx, who, audit.Action{
		Name:       "waste.create",
		Resource:   wasteResource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return 0, err
	}
	return id, nil
}

// checkWaste checks every field of in and reads its lines' items. It returns
// a *ValidationError listing every refused field, or the lines ready to store
// and the note, trimmed. With a refused field the lines are still returned,
// each saying whether it can be checked against its stock. The lines are a
// sale's, as a waste takes goods out of stock the same way and refuseLines
// checks them for both.
func checkWaste(ctx context.Context, tx *sql.Tx, in NewWaste) ([]saleLineToStore, string, error) {
	fe := fieldcheck.Collector{Subject: wasteValidationSubject}
	note := fe.Check("note", in.Note, func(s string) (string, error) { return fieldcheck.Text(s, wasteNoteRule) })

	_, hasCurrency, err := readCurrency(ctx, tx)
	if err != nil {
		return nil, note, err
	}
	hasLines := len(in.Lines) >= 1 && len(in.Lines) <= maxLines
	if !hasLines {
		fe.Add("lines", errors.New("a waste has 1 to "+strconv.Itoa(maxLines)+" lines"))
	}
	lines := []saleLineToStore{}
	if len(in.Lines) <= maxLines {
		seen := make(map[int64]bool, len(in.Lines))
		for i, l := range in.Lines {
			lines = append(lines, checkWasteLine(ctx, tx, &fe, i, l, seen))
		}
	}
	// With no currency no cost can be stored.
	isMissingCurrency := !hasCurrency && hasLines
	if isMissingCurrency {
		fe.Add("lines", errWasteNeedsCurrency)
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

// checkWasteLine checks line i, recording what is refused under its field,
// and returns what was read of it. seen holds the items of the lines before
// it.
func checkWasteLine(
	ctx context.Context, tx *sql.Tx, fe *fieldcheck.Collector, i int, l NewWasteLine, seen map[int64]bool,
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
		fe.Add(linePath(i, "item_id"), errors.New("an item appears once in a waste"))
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
	return out
}
