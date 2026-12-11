package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
	"github.com/AhmdSkr/invend/internal/idempotency"
)

var (
	//go:embed queries/refund_sale_items.sql
	refundSaleItemsSQL string
	//go:embed queries/insert_refund.sql
	insertRefundSQL string
	//go:embed queries/insert_refund_line.sql
	insertRefundLineSQL string
	//go:embed queries/refund_sale.sql
	refundSaleSQL string
	//go:embed queries/refund_sale_line.sql
	refundSaleLineSQL string
)

const (
	refundValidationSubject = "refund"
	// refundResource is what a refund's audit actions and idempotency keys
	// name.
	refundResource = "refunds"
	// refundHashTag names this kind of request in its idempotency hash.
	refundHashTag = "refund.create.v1"
	// refundedEffect is the effect a refund records on the sale it refunds,
	// with the version of the sale it made.
	refundedEffect = "sale.refunded"
)

// NewRefund is what creating a refund takes: the sale it refunds, a note,
// checked and trimmed as Create describes, and its lines. A note left empty
// is stored as absent.
type NewRefund struct {
	SaleID int64
	Note   string
	Lines  []NewRefundLine
}

// NewRefundLine is one line of a new refund: Quantity units brought back of
// the sale's line numbered SaleLineNo.
type NewRefundLine struct {
	SaleLineNo int64
	Quantity   int64
}

// Refunds stores refunds and their lines.
type Refunds struct{ db *db.DB }

func NewRefunds(d *db.DB) *Refunds { return &Refunds{db: d} }

// refundLineToStore is a refund's line that passed its checks: the sale line
// it names and the quantity it brings back.
type refundLineToStore struct {
	saleLine SaleLine
	quantity int64
}

// refundToStore is a refund that passed its checks: its sale as read, its
// note, checked and trimmed, and its lines in request order.
type refundToStore struct {
	sale  Sale
	note  string
	lines []refundLineToStore
}

// Create stores a new refund at version 1, dated after every other document,
// and brings its goods back into stock at their share of what the sale's lines
// cost, all in one transaction with one action: a refusal writes nothing.
//
// key is the request's idempotency key, or "" for none. A key used before for
// the same request returns that refund with replayed true and writes nothing;
// the same key for another request is idempotency.ErrKeyReused, and a key of
// the wrong shape is idempotency.ErrBadKey. A refused request keeps no key.
//
// A new request is refused in this order: ErrNoSale; then bad values, all
// reported together in a *ValidationError: a note up to 500 characters,
// trimmed, with no control character but line breaks and tabs; 1 to 200
// lines; each line names a line of the sale by its number, once, and brings
// back 1 up to what of that line is not yet refunded. Then ErrSaleVoided; then each line of an archived
// item, with an *ArchivedError, joined; then every item whose stock the
// refund would take over a limit, with a *TimelineLimitError, joined. A
// refund adds stock, so it never runs an item short.
//
// The sale gets one new version, one above its current one, which its header
// and each refunded line take; a line's refunded count becomes the sum of
// its live refund lines, with the cause refund, and its quantity, price and
// cost stay. It records one refund.create action and a sale.refunded effect
// for the sale's new version.
func (r *Refunds) Create(ctx context.Context, who audit.Actor, key string, in NewRefund) (Refund, bool, error) {
	hash := refundRequestHash(in)
	var refund Refund
	var replayed bool
	err := db.InTx(ctx, r.db, func(tx *sql.Tx) error {
		id, isReplay, err := idempotency.Do(ctx, tx, who.UserID, key, refundResource, hash, func() (int64, error) {
			return createRefund(ctx, tx, who, in)
		})
		if err != nil {
			return err
		}
		if refund, err = loadRefund(ctx, tx, id); err != nil {
			return err
		}
		replayed = isReplay
		return nil
	})
	if err != nil {
		return Refund{}, false, fmt.Errorf("create refund: %w", err)
	}
	return refund, replayed, nil
}

// PreviewCreate works out what Create would do with the same request and
// writes nothing: it is refused as Create would be, and lists the sales the
// refund would re-cost. A limit it would pass is named at the refund's row as
// document pendingRefundID, as the refund has no ID yet.
//
// A key already kept for this same request by who is a replay, which Create
// answers whatever the sale is now, so the preview is empty and is not
// refused; the key is ErrKeyReused if it was kept for another request.
func (r *Refunds) PreviewCreate(ctx context.Context, who audit.Actor, key string, in NewRefund) (Preview, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund: %w", err)
	}
	defer tx.Rollback() // a preview writes nothing
	_, isReplay, err := idempotency.Seen(ctx, tx, who.UserID, key, refundResource, refundRequestHash(in))
	switch {
	case err != nil:
		return Preview{}, fmt.Errorf("preview refund: %w", err)
	case isReplay:
		return Preview{}, nil
	}
	c, err := checkRefund(ctx, tx, in)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund: %w", err)
	}
	at, err := newDocumentTime(ctx, tx)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund: %w", err)
	}
	plans, err := planRefundItems(ctx, tx, refundChanges(c, at))
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund: %w", err)
	}
	pv, err := readPreview(ctx, tx, plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview refund: %w", err)
	}
	return pv, nil
}

// refundRequestHash is the hash of the request's fields as read, in a fixed
// order, so a form and the API agree.
func refundRequestHash(in NewRefund) []byte {
	h := idempotency.NewHash(refundHashTag).Int64(in.SaleID).String(hashedNote(in.Note)).Count(len(in.Lines))
	for _, l := range in.Lines {
		h.Int64(l.SaleLineNo).Int64(l.Quantity)
	}
	return h.Sum()
}

// createRefund checks the refund and stores it as the newest document, and
// returns its ID.
func createRefund(ctx context.Context, tx *sql.Tx, who audit.Actor, in NewRefund) (int64, error) {
	c, err := checkRefund(ctx, tx, in)
	if err != nil {
		return 0, err
	}
	now, err := newDocumentTime(ctx, tx)
	if err != nil {
		return 0, err
	}
	return storeRefund(ctx, tx, who, c, now)
}

// storeRefund stores the checked refund dated now, writes its sale's new
// version, records the action and re-costs the later sales, and returns its ID.
func storeRefund(ctx context.Context, tx *sql.Tx, who audit.Actor, c refundToStore, now int64) (int64, error) {
	var id int64
	if err := tx.QueryRowContext(ctx, insertRefundSQL, c.sale.ID, nullText(c.note), now).Scan(&id); err != nil {
		return 0, fmt.Errorf("insert refund: %w", err)
	}
	for i, l := range c.lines {
		_, err := tx.ExecContext(ctx, insertRefundLineSQL, id, i+1, l.saleLine.ID, l.saleLine.ItemID, l.quantity, now)
		if err != nil {
			return 0, fmt.Errorf("insert line %d: %w", i+1, err)
		}
	}

	saleVersion := c.sale.Version + 1
	if err := execGuarded(ctx, tx, "refund sale", refundSaleSQL, saleVersion, now, c.sale.ID); err != nil {
		return 0, err
	}
	for _, l := range c.lines {
		err := execGuarded(ctx, tx, fmt.Sprintf("refund line %d", l.saleLine.LineNo), refundSaleLineSQL,
			saleVersion, now, c.sale.ID, l.saleLine.LineNo, l.saleLine.Version)
		if err != nil {
			return 0, err
		}
	}

	version := int64(1)
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "refund.create",
		Resource:   refundResource,
		ResourceID: id,
		Version:    &version,
	})
	if err != nil {
		return 0, err
	}
	err = rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
		Effect: refundedEffect, Resource: saleResource, ResourceID: c.sale.ID, Version: saleVersion,
	})
	if err != nil {
		return 0, fmt.Errorf("record refund of sale %d: %w", c.sale.ID, err)
	}

	// The refund's rows are stored now, so each item's timeline holds them
	// as it is read.
	stored := map[int64][]saleChange{}
	for itemID := range refundChanges(c, now) {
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

// refundChanges are the changes that add the refund's lines, dated at, to
// the timelines of their items, by item ID.
func refundChanges(c refundToStore, at int64) map[int64][]saleChange {
	byItem := map[int64][]saleChange{}
	for _, l := range c.lines {
		byItem[l.saleLine.ItemID] = append(byItem[l.saleLine.ItemID], saleChange{
			Op: addRefund, DocumentID: c.sale.ID, LineNo: int(l.saleLine.LineNo), At: at, Quantity: l.quantity,
		})
	}
	return byItem
}

// planRefundItems plans the cascade of each item in byItem, in item order,
// from its timeline with that item's changes made. Every item whose stock
// would go below zero or over a limit is refused with a *ShortfallError or a
// *TimelineLimitError, joined. A new refund only adds stock, so only an edit
// that lowers or removes refund lines can run an item short; a return, which
// takes stock out, plans its items here too.
func planRefundItems(ctx context.Context, tx *sql.Tx, byItem map[int64][]saleChange) ([]cascadePlan, error) {
	refusals := []error{}
	plans := []cascadePlan{}
	for _, itemID := range slices.Sorted(maps.Keys(byItem)) {
		rows, err := loadTimeline(ctx, tx, itemID)
		if err != nil {
			return []cascadePlan{}, err
		}
		patched, err := patchTimeline(rows, byItem[itemID]...)
		if err != nil {
			return []cascadePlan{}, fmt.Errorf("patch timeline of item %d: %w", itemID, err)
		}
		p, err := planCascade(itemID, patched)
		_, isShort := errors.AsType[*ShortfallError](err)
		_, isLimit := errors.AsType[*TimelineLimitError](err)
		switch {
		case isShort || isLimit:
			refusals = append(refusals, err)
			continue
		case err != nil:
			return []cascadePlan{}, err
		}
		plans = append(plans, p)
	}
	if len(refusals) > 0 {
		return []cascadePlan{}, errors.Join(refusals...)
	}
	return plans, nil
}

// checkRefund reads the refund's sale and checks the request against it, in
// the order Create gives, and returns the refund ready to store.
func checkRefund(ctx context.Context, tx *sql.Tx, in NewRefund) (refundToStore, error) {
	sale, err := loadSale(ctx, tx, in.SaleID)
	if err != nil {
		return refundToStore{}, err
	}
	c, err := checkRefundValues(sale, in, map[int64]int64{}, "a refund has 1 to "+strconv.Itoa(maxLines)+" lines")
	if err != nil {
		return refundToStore{}, err
	}
	if !sale.VoidedAt.IsZero() {
		return refundToStore{}, ErrSaleVoided
	}
	lines := make([]refundLineEdit, 0, len(c.lines))
	for i, l := range c.lines {
		lines = append(lines, refundLineEdit{index: i, line: l})
	}
	if err := refuseArchivedRefund(ctx, tx, sale.ID, lines); err != nil {
		return refundToStore{}, err
	}
	return c, nil
}

// checkRefundValues checks the values of in against the sale, as Create
// describes, all reported together in a *ValidationError, and returns the
// refund ready to store. own holds, by sale line number, the units a refund
// being edited brings back of that line now, which it may bring back again;
// countReason is why a request with no line, or too many, is refused.
func checkRefundValues(sale Sale, in NewRefund, own map[int64]int64, countReason string) (refundToStore, error) {
	fe := fieldcheck.Collector{Subject: refundValidationSubject}
	c := refundToStore{
		sale:  sale,
		note:  fe.Check("note", in.Note, func(s string) (string, error) { return fieldcheck.Text(s, noteRule) }),
		lines: []refundLineToStore{},
	}
	if len(in.Lines) < 1 || len(in.Lines) > maxLines {
		fe.Add("lines", errors.New(countReason))
	}

	// The lines a refund can name are the sale's live ones. A voided sale's
	// are those its void removed, so that a refund of it is refused as
	// voided rather than as naming no line.
	isVoided := !sale.VoidedAt.IsZero()
	held := map[int64]SaleLine{}
	for _, l := range sale.Lines {
		isHeld := l.RemovedAt.IsZero() || (isVoided && l.Cause == "void")
		if isHeld {
			// What the refund being edited brings back counts as not yet
			// refunded.
			l.Refunded -= own[l.LineNo]
			held[l.LineNo] = l
		}
	}
	if len(in.Lines) <= maxLines {
		seen := make(map[int64]bool, len(in.Lines))
		for i, l := range in.Lines {
			if line, ok := checkRefundLine(&fe, i, l, held, seen); ok {
				c.lines = append(c.lines, line)
			}
		}
	}
	if err := fe.Err(); err != nil {
		return refundToStore{}, err
	}
	return c, nil
}

// checkRefundLine checks line i against the sale lines held, by line number,
// recording what is refused under its field, and returns it with ok true if
// nothing is. seen holds the sale lines of the lines before it.
func checkRefundLine(fe *fieldcheck.Collector, i int, l NewRefundLine, held map[int64]SaleLine, seen map[int64]bool) (refundLineToStore, bool) {
	saleLine, isHeld := held[l.SaleLineNo]
	isRepeated := seen[l.SaleLineNo]
	seen[l.SaleLineNo] = true
	switch {
	case !isHeld:
		fe.Add(linePath(i, "sale_line_no"), errors.New("the sale has no such line"))
	case isRepeated:
		fe.Add(linePath(i, "sale_line_no"), errors.New("a sale line appears once in a refund"))
	}
	if !isHeld {
		if l.Quantity < 1 {
			fe.Add(linePath(i, "quantity"), errors.New("a quantity is at least 1"))
		}
		return refundLineToStore{}, false
	}

	left := saleLine.Quantity - saleLine.Refunded
	switch {
	case left < 1:
		fe.Add(linePath(i, "quantity"), errors.New("all of this line is refunded already"))
		return refundLineToStore{}, false
	case l.Quantity < 1 || l.Quantity > left:
		fe.Add(linePath(i, "quantity"), errors.New("a quantity is 1 to "+strconv.FormatInt(left, 10)))
		return refundLineToStore{}, false
	}
	return refundLineToStore{saleLine: saleLine, quantity: l.Quantity}, !isRepeated
}

// refundLineEdit is how a refund's create or edit treats one stored or
// requested line of a refund. stored is the refund's line as stored, empty
// for a line it does not hold yet, and line names the sale line it brings
// back units of, and how many.
type refundLineEdit struct {
	stored RefundLine
	// index is the line's index in the request, or -1 for a removed line.
	index int
	line  refundLineToStore
}

// refuseArchivedRefund returns an *ArchivedError for each of the lines of
// the sale saleID whose item is archived, in the order given, joined, or nil.
// The items of all the sale's lines are read in one statement.
func refuseArchivedRefund(ctx context.Context, tx *sql.Tx, saleID int64, lines []refundLineEdit) error {
	type saleItem struct {
		sku        string
		isArchived bool
	}
	items := map[int64]saleItem{}
	rows, err := tx.QueryContext(ctx, refundSaleItemsSQL, saleID)
	if err != nil {
		return fmt.Errorf("read items of sale %d: %w", saleID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var lineNo int64
		var it saleItem
		if err := rows.Scan(&lineNo, &it.sku, &it.isArchived); err != nil {
			return fmt.Errorf("read items of sale %d: %w", saleID, err)
		}
		items[lineNo] = it
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read items of sale %d: %w", saleID, err)
	}

	refusals := []error{}
	for _, e := range lines {
		if it := items[e.line.saleLine.LineNo]; it.isArchived {
			refusals = append(refusals, &ArchivedError{Line: e.index, ItemID: e.line.saleLine.ItemID, SKU: it.sku})
		}
	}
	return errors.Join(refusals...)
}
