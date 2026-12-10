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
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
)

var (
	//go:embed queries/update_sale_header.sql
	updateSaleHeaderSQL string
	//go:embed queries/update_sale_line.sql
	updateSaleLineSQL string
	//go:embed queries/remove_sale_line.sql
	removeSaleLineSQL string
	//go:embed queries/insert_edited_sale_line.sql
	insertEditedSaleLineSQL string
)

// SaleEdit is a sale as the caller wants it, whole, and the version of it
// they read.
type SaleEdit struct {
	Version int64
	Sale    NewSale
}

// saleEditPlan is a sale's edit written in its transaction but not yet
// recorded: the sale's ID, its new version, when it was written, in Unix
// milliseconds, and the cascade of each item whose quantity it changes, by
// item ID, without the edited sale's own lines. refunds are the refunds of
// the sale a void voids or a restore restores with it, oldest first, at the
// versions written; an edit has none. isChanged is false for an edit that
// changes nothing, which writes nothing.
type saleEditPlan struct {
	isChanged bool
	id        int64
	version   int64
	now       int64
	plans     []cascadePlan
	refunds   []refundRows
}

// saleLineEdit is how an edit treats one stored or requested line of a sale.
type saleLineEdit struct {
	stored SaleLine
	// index is the line's index in the request, or -1 for a removed line.
	index int
	line  saleLineToStore
}

// Edit replaces the sale id with in.Sale and re-costs every later sale of
// each item whose quantity it changes, all in one transaction: a refusal
// writes nothing.
//
// It is refused in this order: ErrNoSale; ErrStale when in.Version is not
// the sale's current version; ErrSaleVoided; then the sale's values, as
// Create checks them, in a *ValidationError; then, in a *ValidationError,
// each kept line whose quantity would be below what of it is refunded, at its
// quantity, and each removed line of which units are refunded, at "lines".
// Lines are matched by item: a
// requested item the sale does not hold is added, a held item the request
// leaves out is removed, and a kept line changes only when its quantity or
// unit price does. An added line that would need a line number past the last,
// as a removed line keeps its number, is refused at "lines" in a
// *ValidationError. Each line of an archived item that is changed, added or
// removed is refused with an *ArchivedError, a removed one with Line -1. Then
// every item whose quantity the edit changes, adds or removes, and whose
// stock it would take below zero or over a limit, is refused with a
// *ShortfallError or a *TimelineLimitError. Refusals of one step are joined
// with errors.Join.
//
// The sale's date never changes. An edit that changes nothing writes nothing
// and records no action. Any other gives every row it changes one new
// version, one above the current one, records one sale.edit action, and
// re-costs the other sales of each item whose quantity it changes. The
// edited sale's own lines take their new cost with the edit.
func (s *Sales) Edit(ctx context.Context, who audit.Actor, id int64, in SaleEdit) (Sale, error) {
	var sale Sale
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planSaleEdit(ctx, tx, id, in)
		if err != nil {
			return err
		}
		if plan.isChanged {
			if err := plan.record(ctx, tx, who); err != nil {
				return err
			}
		}
		sale, err = loadSale(ctx, tx, id)
		return err
	})
	if err != nil {
		return Sale{}, fmt.Errorf("edit sale: %w", err)
	}
	return sale, nil
}

// PreviewEdit works out what Edit would do with the same request and writes
// nothing: it is refused as Edit would be, and an edit that changes nothing
// previews as empty. The edited sale is not among the sales it lists.
func (s *Sales) PreviewEdit(ctx context.Context, id int64, in SaleEdit) (Preview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale edit: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planSaleEdit(ctx, tx, id, in)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale edit: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale edit: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview sale edit: %w", err)
	}
	return pv, nil
}

// record records the sale.edit action on the planned sale at its new version
// and writes the cascade of p in tx.
func (p saleEditPlan) record(ctx context.Context, tx *sql.Tx, who audit.Actor) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "sale.edit",
		Resource:   saleResource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// planSaleEdit checks the edit, works out what every changed line costs,
// writes the sale's changed rows in tx and returns the cascade of the other
// sales. It records nothing and leaves stock alone.
func planSaleEdit(ctx context.Context, tx *sql.Tx, id int64, in SaleEdit) (saleEditPlan, error) {
	none := saleEditPlan{plans: []cascadePlan{}}
	current, err := loadSale(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if in.Version != current.Version {
		return none, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return none, ErrSaleVoided
	}
	lines, h, err := checkSale(ctx, tx, in.Sale)
	if err != nil {
		return none, err
	}

	changed, added, removed := diffSaleLines(current.Lines, lines)
	if err := refuseBelowRefunded(changed, removed); err != nil {
		return none, err
	}
	var lastLineNo int64
	for _, l := range current.Lines {
		lastLineNo = max(lastLineNo, l.LineNo)
	}
	// A removed line keeps its number, so a sale edited often can run out of
	// them.
	if lastLineNo+int64(len(added)) > maxLines {
		return none, &ValidationError{Subject: saleValidationSubject, Fields: []FieldError{{
			Field:  "lines",
			Reason: "this sale has used all " + strconv.Itoa(maxLines) + " line numbers; enter the rest as a new sale",
		}}}
	}
	isHeaderChanged := h != saleHeader{client: current.Client, reference: current.Reference, note: current.Note}
	if !isHeaderChanged && len(changed)+len(added)+len(removed) == 0 {
		return none, nil
	}
	if err := refuseArchivedSale(ctx, tx, changed, added, removed); err != nil {
		return none, err
	}

	plan := saleEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli()}
	// Line numbers are at most maxLines here, so they fit an int.
	firstNew := int(lastLineNo) + 1
	plans, costs, err := planSaleItems(ctx, tx, current, firstNew, changed, added, removed)
	if err != nil {
		return none, err
	}
	plan.plans = plans

	if isHeaderChanged {
		err := execGuarded(ctx, tx, "update sale", updateSaleHeaderSQL,
			nullText(h.client), nullText(h.reference), nullText(h.note), plan.version, plan.now, id)
		if err != nil {
			return none, err
		}
	}
	for _, e := range changed {
		// A line whose quantity stays keeps its cost.
		var cost *int64
		if c, ok := costs[int(e.stored.LineNo)]; ok {
			cost = &c
		}
		err := execGuarded(ctx, tx, fmt.Sprintf("update line %d", e.stored.LineNo), updateSaleLineSQL,
			e.line.quantity, e.line.unitPrice, cost, plan.version, plan.now, id, e.stored.LineNo, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	for _, e := range removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), removeSaleLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	for i, e := range added {
		lineNo := firstNew + i
		_, err := tx.ExecContext(ctx, insertEditedSaleLineSQL,
			id, lineNo, e.line.itemID, e.line.quantity, e.line.unitPrice, costs[lineNo], plan.version, plan.now)
		if err != nil {
			return none, fmt.Errorf("insert line %d: %w", lineNo, err)
		}
	}
	return plan, nil
}

// planSaleItems plans the cascade of each item whose quantity the lines
// change, add or remove, in item order, from its timeline as the sale would
// leave it. It returns the plans without the sale's own lines, and what each
// of those lines would cost, by line number. A line whose quantity stays has
// no cost here. Every item whose stock would go below zero or over a limit is
// refused, with a *ShortfallError or a *TimelineLimitError, joined.
func planSaleItems(ctx context.Context, tx *sql.Tx, sale Sale, firstNew int, changed, added, removed []saleLineEdit) ([]cascadePlan, map[int]int64, error) {
	byItem := map[int64][]saleChange{}
	for _, e := range changed {
		if e.line.quantity == e.stored.Quantity {
			continue
		}
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID],
			saleChange{Op: setQuantity, DocumentID: sale.ID, LineNo: int(e.stored.LineNo), Quantity: e.line.quantity})
	}
	for _, e := range removed {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID],
			saleChange{Op: removeLine, DocumentID: sale.ID, LineNo: int(e.stored.LineNo)})
	}
	for i, e := range added {
		byItem[e.line.itemID] = append(byItem[e.line.itemID],
			saleChange{Op: addLine, DocumentID: sale.ID, LineNo: firstNew + i, At: sale.CreatedAt.UnixMilli(), Quantity: e.line.quantity})
	}

	return planSaleChanges(ctx, tx, sale.ID, byItem)
}

// planSaleChanges plans the cascade of each item in byItem, in item order,
// from its timeline with the changes made, as planSaleItems describes: the
// plans without the sale's own lines, and what each of those lines would cost.
func planSaleChanges(ctx context.Context, tx *sql.Tx, saleID int64, byItem map[int64][]saleChange) ([]cascadePlan, map[int]int64, error) {
	none := []cascadePlan{}
	refusals := []error{}
	plans := []cascadePlan{}
	costs := map[int]int64{}
	for _, itemID := range slices.Sorted(maps.Keys(byItem)) {
		rows, err := loadTimeline(ctx, tx, itemID)
		if err != nil {
			return none, map[int]int64{}, err
		}
		patched, err := patchTimeline(rows, byItem[itemID]...)
		if err != nil {
			return none, map[int]int64{}, fmt.Errorf("patch timeline of item %d: %w", itemID, err)
		}
		p, err := planCascade(itemID, patched)
		_, isShort := errors.AsType[*ShortfallError](err)
		_, isLimit := errors.AsType[*TimelineLimitError](err)
		switch {
		case isShort || isLimit:
			refusals = append(refusals, err)
			continue
		case err != nil:
			return none, map[int]int64{}, err
		}

		// A line the patch left with its stored cost keeps it unless the plan
		// re-costs it; an added line starts at 0. Only a changed or an added
		// line of the sale has a cost to work out.
		for _, c := range byItem[itemID] {
			if c.Op != setQuantity && c.Op != addLine {
				continue
			}
			i := slices.IndexFunc(patched, func(r timelineRow) bool {
				return r.Kind == kindSale && r.DocumentID == saleID && r.LineNo == c.LineNo
			})
			if i < 0 {
				return none, map[int]int64{}, fmt.Errorf("line %d of sale %d: %w", c.LineNo, saleID, errNoTimelineRow)
			}
			costs[c.LineNo] = patched[i].LineCost
		}
		others := []recost{}
		for _, r := range p.Recosts {
			if r.Kind == kindSale && r.DocumentID == saleID {
				costs[r.LineNo] = r.New
				continue
			}
			others = append(others, r)
		}
		p.Recosts = others
		plans = append(plans, p)
	}
	if len(refusals) > 0 {
		return none, map[int]int64{}, errors.Join(refusals...)
	}
	return plans, costs, nil
}

// diffSaleLines matches the request's lines to the stored live ones by item
// and returns the kept lines whose quantity or unit price differs, the
// requested lines of items the sale does not hold, both in request order, and
// the stored lines whose item the request leaves out, in line order.
func diffSaleLines(stored []SaleLine, requested []saleLineToStore) (changed, added, removed []saleLineEdit) {
	changed, added, removed = []saleLineEdit{}, []saleLineEdit{}, []saleLineEdit{}
	live := map[int64]SaleLine{}
	for _, l := range stored {
		if l.RemovedAt.IsZero() {
			live[l.ItemID] = l
		}
	}
	kept := map[int64]bool{}
	for i, r := range requested {
		l, isHeld := live[r.itemID]
		if !isHeld {
			added = append(added, saleLineEdit{index: i, line: r})
			continue
		}
		kept[r.itemID] = true
		if l.Quantity != r.quantity || l.UnitPrice != r.unitPrice {
			changed = append(changed, saleLineEdit{stored: l, index: i, line: r})
		}
	}
	for _, l := range stored {
		if l.RemovedAt.IsZero() && !kept[l.ItemID] {
			removed = append(removed, saleLineEdit{stored: l, index: -1, line: saleLineToStore{itemID: l.ItemID}})
		}
	}
	return changed, added, removed
}

// refuseBelowRefunded refuses each changed line whose quantity would be
// below what of it is refunded, at its quantity, and each removed line of
// which units are refunded, at "lines", as the request does not hold it, all
// together in a *ValidationError, or returns nil. What is refunded of a line
// is what its live refund lines bring back, so a line whose refunds are all
// voided is never refused here.
func refuseBelowRefunded(changed, removed []saleLineEdit) error {
	fe := fieldcheck.Collector{Subject: saleValidationSubject}
	for _, e := range changed {
		if e.line.quantity < e.stored.Refunded {
			refunded := strconv.FormatInt(e.stored.Refunded, 10)
			fe.Add(linePath(e.index, "quantity"), errors.New(
				"this line has "+refunded+" refunded; a quantity is at least "+refunded))
		}
	}
	for _, e := range removed {
		if e.stored.Refunded > 0 {
			fe.Add("lines", errors.New("item "+e.stored.ItemSKU+" has "+strconv.FormatInt(e.stored.Refunded, 10)+
				" refunded; void its refunds before removing it"))
		}
	}
	return fe.Err()
}

// refuseArchivedSale returns an *ArchivedError for each changed, added or
// removed line of an archived item, joined, or nil. A removed line's item is
// read here, as the request did not name it.
func refuseArchivedSale(ctx context.Context, tx *sql.Tx, changed, added, removed []saleLineEdit) error {
	refusals := []error{}
	for _, e := range slices.Concat(changed, added) {
		if e.line.isArchived {
			refusals = append(refusals, &ArchivedError{Line: e.index, ItemID: e.line.itemID, SKU: e.line.sku})
		}
	}
	for _, e := range removed {
		var sku, unit string
		var isArchived bool
		if err := tx.QueryRowContext(ctx, saleItemSQL, e.line.itemID).Scan(&sku, &unit, &isArchived); err != nil {
			return fmt.Errorf("read item %d: %w", e.line.itemID, err)
		}
		if isArchived {
			refusals = append(refusals, &ArchivedError{Line: -1, ItemID: e.line.itemID, SKU: sku})
		}
	}
	return errors.Join(refusals...)
}

// execGuarded runs a write to a row at the version the edit read; what names
// it in an error. A row that is no longer at that version is ErrStale.
func execGuarded(ctx context.Context, tx *sql.Tx, what, query string, args ...any) error {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	switch n {
	case 1:
		return nil
	case 0:
		return fmt.Errorf("%s: %w", what, ErrStale)
	default:
		return fmt.Errorf("%s: %d rows changed, want 1", what, n)
	}
}
