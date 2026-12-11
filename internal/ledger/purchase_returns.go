package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strconv"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

var (
	//go:embed queries/return_purchase_items.sql
	returnPurchaseItemsSQL string
	//go:embed queries/insert_purchase_return.sql
	insertPurchaseReturnSQL string
	//go:embed queries/insert_purchase_return_line.sql
	insertPurchaseReturnLineSQL string
	//go:embed queries/return_purchase.sql
	returnPurchaseSQL string
	//go:embed queries/return_purchase_line.sql
	returnPurchaseLineSQL string
)

const (
	returnValidationSubject = "return"
	// returnResource is what a return's audit actions and idempotency keys
	// name.
	returnResource = "returns"
	// returnHashTag names this kind of request in its idempotency hash.
	returnHashTag = "return.create.v1"
	// returnedEffect is the effect a return records on the purchase it sends
	// goods back from, with the version of the purchase it made.
	returnedEffect = "purchase.returned"
)

// NewPurchaseReturn is what creating a return takes: the purchase whose goods
// it sends back, a note, checked and trimmed as Create describes, and its
// lines. A note left empty is stored as absent.
type NewPurchaseReturn struct {
	PurchaseID int64
	Note       string
	Lines      []NewPurchaseReturnLine
}

// NewPurchaseReturnLine is one line of a new return: Quantity units sent back
// of the purchase's line numbered PurchaseLineNo.
type NewPurchaseReturnLine struct {
	PurchaseLineNo int64
	Quantity       int64
}

// PurchaseReturns stores returns of purchases and their lines.
type PurchaseReturns struct{ db *db.DB }

func NewPurchaseReturns(d *db.DB) *PurchaseReturns { return &PurchaseReturns{db: d} }

// returnLineToStore is a return's line that passed its checks: the purchase
// line it names and the quantity it sends back.
type returnLineToStore struct {
	purchaseLine Line
	quantity     int64
}

// returnToStore is a return that passed its checks: its purchase as read, its
// note, checked and trimmed, and its lines in request order.
type returnToStore struct {
	purchase Purchase
	note     string
	lines    []returnLineToStore
}

// Create stores a new return at version 1, dated after every other document,
// takes its goods out of stock as if its purchase had been that much smaller,
// and re-costs every later sale of each item it holds, all in one transaction
// with one action: a refusal writes nothing.
//
// key is the request's idempotency key, or "" for none. A key used before for
// the same request returns that return with replayed true and writes nothing;
// the same key for another request is idempotency.ErrKeyReused, and a key of
// the wrong shape is idempotency.ErrBadKey. A refused request keeps no key.
//
// A new request is refused in this order: ErrNoPurchase; then bad values, all
// reported together in a *ValidationError: a note up to 500 characters,
// trimmed, with no control character but line breaks and tabs; 1 to 200
// lines; each line names a line of the purchase by its number, once, and
// sends back 1 up to what of that line is not yet returned. Then ErrVoided; then each line of an archived
// item, with an *ArchivedError, joined; then every item whose stock would go
// below zero or over a limit anywhere on its timeline, with a
// *ShortfallError or a *TimelineLimitError, joined. A return is not a row of
// the timeline: the purchase line it names counts as that much smaller from
// the purchase's own date, so it can run short at a sale long before it.
//
// The purchase gets one new version, one above its current one, which its
// header and each returned line take; a line's returned count becomes the
// sum of its live return lines, with the cause return, and its quantity and
// unit cost stay. It records one return.create action, a purchase.returned
// effect for the purchase's new version, and re-costs the later sales.
func (r *PurchaseReturns) Create(ctx context.Context, who audit.Actor, key string, in NewPurchaseReturn) (PurchaseReturn, bool, error) {
	hash := returnRequestHash(in)
	var ret PurchaseReturn
	var replayed bool
	err := db.InTx(ctx, r.db, func(tx *sql.Tx) error {
		id, isReplay, err := idempotency.Do(ctx, tx, who.UserID, key, returnResource, hash, func() (int64, error) {
			return createPurchaseReturn(ctx, tx, who, in)
		})
		if err != nil {
			return err
		}
		if ret, err = loadPurchaseReturn(ctx, tx, id); err != nil {
			return err
		}
		replayed = isReplay
		return nil
	})
	if err != nil {
		return PurchaseReturn{}, false, fmt.Errorf("create return: %w", err)
	}
	return ret, replayed, nil
}

// PreviewCreate works out what Create would do with the same request and
// writes nothing: it is refused as Create would be, and lists the sales the
// return would re-cost.
//
// A key already kept for this same request by who is a replay, which Create
// answers whatever the purchase is now, so the preview is empty and is not
// refused; the key is ErrKeyReused if it was kept for another request.
func (r *PurchaseReturns) PreviewCreate(ctx context.Context, who audit.Actor, key string, in NewPurchaseReturn) (Preview, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return: %w", err)
	}
	defer tx.Rollback() // a preview writes nothing
	_, isReplay, err := idempotency.Seen(ctx, tx, who.UserID, key, returnResource, returnRequestHash(in))
	switch {
	case err != nil:
		return Preview{}, fmt.Errorf("preview return: %w", err)
	case isReplay:
		return Preview{}, nil
	}
	c, err := checkPurchaseReturn(ctx, tx, in)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return: %w", err)
	}
	plans, err := planRefundItems(ctx, tx, returnChanges(c))
	if err != nil {
		return Preview{}, fmt.Errorf("preview return: %w", err)
	}
	pv, err := readPreview(ctx, tx, plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview return: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview return: %w", err)
	}
	return pv, nil
}

// returnRequestHash is the hash of the request's fields as read, in a fixed
// order, so a form and the API agree.
func returnRequestHash(in NewPurchaseReturn) []byte {
	h := idempotency.NewHash(returnHashTag).Int64(in.PurchaseID).String(hashedNote(in.Note)).Count(len(in.Lines))
	for _, l := range in.Lines {
		h.Int64(l.PurchaseLineNo).Int64(l.Quantity)
	}
	return h.Sum()
}

// createPurchaseReturn checks the return, stores it, writes its purchase's
// new version, records the action and re-costs the later sales, and returns
// its ID.
func createPurchaseReturn(ctx context.Context, tx *sql.Tx, who audit.Actor, in NewPurchaseReturn) (int64, error) {
	c, err := checkPurchaseReturn(ctx, tx, in)
	if err != nil {
		return 0, err
	}

	now, err := newDocumentTime(ctx, tx)
	if err != nil {
		return 0, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, insertPurchaseReturnSQL, c.purchase.ID, nullText(c.note), now).Scan(&id); err != nil {
		return 0, fmt.Errorf("insert return: %w", err)
	}
	for i, l := range c.lines {
		_, err := tx.ExecContext(ctx, insertPurchaseReturnLineSQL, id, i+1, l.purchaseLine.ID, l.purchaseLine.ItemID, l.quantity, now)
		if err != nil {
			return 0, fmt.Errorf("insert line %d: %w", i+1, err)
		}
	}

	// Each line of a new return sends back at least one unit of a purchase
	// line no other of its lines names, so every line it names changes.
	purchaseVersion := c.purchase.Version + 1
	if err := execGuarded(ctx, tx, "return purchase", returnPurchaseSQL, purchaseVersion, now, c.purchase.ID); err != nil {
		return 0, err
	}
	for _, l := range c.lines {
		err := execGuarded(ctx, tx, fmt.Sprintf("return line %d", l.purchaseLine.LineNo), returnPurchaseLineSQL,
			purchaseVersion, now, c.purchase.ID, l.purchaseLine.LineNo, l.purchaseLine.Version)
		if err != nil {
			return 0, err
		}
	}

	version := int64(1)
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "return.create",
		Resource:   returnResource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return 0, err
	}
	err = rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
		Effect: returnedEffect, Resource: resource, ResourceID: c.purchase.ID, Version: purchaseVersion,
	})
	if err != nil {
		return 0, fmt.Errorf("record return of purchase %d: %w", c.purchase.ID, err)
	}

	// The return's lines are stored now, so each item's timeline counts them
	// against their purchase lines as it is read.
	stored := map[int64][]saleChange{}
	for itemID := range returnChanges(c) {
		stored[itemID] = []saleChange{}
	}
	plans, err := planRefundItems(ctx, tx, stored)
	if err != nil {
		return 0, err
	}
	if err := applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: now}, plans); err != nil {
		return 0, err
	}
	return id, nil
}

// returnChanges are the changes that take the return's lines off their
// purchase lines in the timelines of their items, by item ID.
func returnChanges(c returnToStore) map[int64][]saleChange {
	byItem := map[int64][]saleChange{}
	for _, l := range c.lines {
		byItem[l.purchaseLine.ItemID] = append(byItem[l.purchaseLine.ItemID], saleChange{
			Op: addReturn, DocumentID: c.purchase.ID, LineNo: int(l.purchaseLine.LineNo), Quantity: l.quantity,
		})
	}
	return byItem
}

// checkPurchaseReturn reads the return's purchase and checks the request
// against it, in the order Create gives, and returns the return ready to
// store.
func checkPurchaseReturn(ctx context.Context, tx *sql.Tx, in NewPurchaseReturn) (returnToStore, error) {
	p, err := load(ctx, tx, in.PurchaseID)
	if err != nil {
		return returnToStore{}, err
	}
	c, err := checkPurchaseReturnValues(p, in, map[int64]int64{}, "a return has 1 to "+strconv.Itoa(maxLines)+" lines")
	if err != nil {
		return returnToStore{}, err
	}
	if !p.VoidedAt.IsZero() {
		return returnToStore{}, ErrVoided
	}
	lines := make([]returnLineEdit, 0, len(c.lines))
	for i, l := range c.lines {
		lines = append(lines, returnLineEdit{index: i, line: l})
	}
	if err := refuseArchivedReturn(ctx, tx, p.ID, lines); err != nil {
		return returnToStore{}, err
	}
	return c, nil
}

// checkPurchaseReturnValues checks the values of in against the purchase, as
// Create describes, all reported together in a *ValidationError, and returns
// the return ready to store. own holds, by purchase line number, the units a
// return being edited sends back of that line now, which it may send back
// again; countReason is why a request with no line, or too many, is refused.
func checkPurchaseReturnValues(p Purchase, in NewPurchaseReturn, own map[int64]int64, countReason string) (returnToStore, error) {
	fe := fieldcheck.Collector{Subject: returnValidationSubject}
	c := returnToStore{
		purchase: p,
		note:     fe.Check("note", in.Note, func(s string) (string, error) { return fieldcheck.Text(s, noteRule) }),
		lines:    []returnLineToStore{},
	}
	if len(in.Lines) < 1 || len(in.Lines) > maxLines {
		fe.Add("lines", errors.New(countReason))
	}

	// The lines a return can name are the purchase's live ones. A voided
	// purchase's are those its void removed, so that a return of it is
	// refused as voided rather than as naming no line.
	isVoided := !p.VoidedAt.IsZero()
	held := map[int64]Line{}
	for _, l := range p.Lines {
		isHeld := l.RemovedAt.IsZero() || (isVoided && l.Cause == "void")
		if isHeld {
			// What the return being edited sends back counts as not yet
			// returned.
			l.Returned -= own[l.LineNo]
			held[l.LineNo] = l
		}
	}
	if len(in.Lines) <= maxLines {
		seen := make(map[int64]bool, len(in.Lines))
		for i, l := range in.Lines {
			if line, ok := checkPurchaseReturnLine(&fe, i, l, held, seen); ok {
				c.lines = append(c.lines, line)
			}
		}
	}
	if err := fe.Err(); err != nil {
		return returnToStore{}, err
	}
	return c, nil
}

// checkPurchaseReturnLine checks line i against the purchase lines held, by
// line number, recording what is refused under its field, and returns it with
// ok true if nothing is. seen holds the purchase lines of the lines before
// it.
func checkPurchaseReturnLine(fe *fieldcheck.Collector, i int, l NewPurchaseReturnLine, held map[int64]Line, seen map[int64]bool) (returnLineToStore, bool) {
	purchaseLine, isHeld := held[l.PurchaseLineNo]
	isRepeated := seen[l.PurchaseLineNo]
	seen[l.PurchaseLineNo] = true
	switch {
	case !isHeld:
		fe.Add(linePath(i, "purchase_line_no"), errors.New("the purchase has no such line"))
	case isRepeated:
		fe.Add(linePath(i, "purchase_line_no"), errors.New("a purchase line appears once in a return"))
	}
	if !isHeld {
		if l.Quantity < 1 {
			fe.Add(linePath(i, "quantity"), errors.New("a quantity is at least 1"))
		}
		return returnLineToStore{}, false
	}

	left := purchaseLine.Quantity - purchaseLine.Returned
	switch {
	case left < 1:
		fe.Add(linePath(i, "quantity"), errors.New("all of this line is returned already"))
		return returnLineToStore{}, false
	case l.Quantity < 1 || l.Quantity > left:
		fe.Add(linePath(i, "quantity"), errors.New("a quantity is 1 to "+strconv.FormatInt(left, 10)))
		return returnLineToStore{}, false
	}
	return returnLineToStore{purchaseLine: purchaseLine, quantity: l.Quantity}, !isRepeated
}

// returnLineEdit is how a return's create or edit treats one stored or
// requested line of a return. stored is the return's line as stored, empty
// for a line it does not hold yet, and line names the purchase line it sends
// back units of, and how many.
type returnLineEdit struct {
	stored PurchaseReturnLine
	// index is the line's index in the request, or -1 for a removed line.
	index int
	line  returnLineToStore
}

// refuseArchivedReturn returns an *ArchivedError for each of the lines of the
// purchase purchaseID whose item is archived, in the order given, joined, or
// nil. The items of all the purchase's lines are read in one statement.
func refuseArchivedReturn(ctx context.Context, tx *sql.Tx, purchaseID int64, lines []returnLineEdit) error {
	type purchaseItem struct {
		sku        string
		isArchived bool
	}
	items := map[int64]purchaseItem{}
	rows, err := tx.QueryContext(ctx, returnPurchaseItemsSQL, purchaseID)
	if err != nil {
		return fmt.Errorf("read items of purchase %d: %w", purchaseID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var lineNo int64
		var it purchaseItem
		if err := rows.Scan(&lineNo, &it.sku, &it.isArchived); err != nil {
			return fmt.Errorf("read items of purchase %d: %w", purchaseID, err)
		}
		items[lineNo] = it
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read items of purchase %d: %w", purchaseID, err)
	}

	refusals := []error{}
	for _, e := range lines {
		if it := items[e.line.purchaseLine.LineNo]; it.isArchived {
			refusals = append(refusals, &ArchivedError{Line: e.index, ItemID: e.line.purchaseLine.ItemID, SKU: it.sku})
		}
	}
	return errors.Join(refusals...)
}
