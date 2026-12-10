package ledger

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
)

var (
	//go:embed queries/update_purchase_header.sql
	updatePurchaseHeaderSQL string
	//go:embed queries/update_purchase_line.sql
	updatePurchaseLineSQL string
	//go:embed queries/remove_purchase_line.sql
	removePurchaseLineSQL string
	//go:embed queries/insert_edited_purchase_line.sql
	insertEditedPurchaseLineSQL string
	//go:embed queries/sale_costs.sql
	saleCostsSQL string
	//go:embed queries/waste_costs.sql
	wasteCostsSQL string
	//go:embed queries/stocktake_dates.sql
	stocktakeDatesSQL string
	//go:embed queries/stock_items.sql
	stockItemsSQL string
)

// PurchaseEdit is a purchase as the caller wants it, whole, and the version
// of it they read.
type PurchaseEdit struct {
	Version  int64
	Purchase NewPurchase
}

// Preview is what an edit would change: the sales and the wastes it
// re-costs, each by date and then ID, the stocktakes it re-costs, by date and
// then ID, the stock of each item it touches, by SKU, the IDs of the refunds
// a sale's void or restore would void or restore with it, and the IDs of the
// returns a purchase's void or restore would void or restore with it, both
// oldest first, which are none for any other change.
type Preview struct {
	Sales      []PreviewSale
	Wastes     []PreviewWaste
	Stocktakes []PreviewStocktake
	Items      []PreviewItem
	Refunds    []int64
	Returns    []int64
}

// PreviewWaste is a waste an edit re-costs, dated At, with what its goods cost
// before the edit, Old, and after it, New, in minor units.
type PreviewWaste struct {
	WasteID int64
	At      time.Time
	Old     int64
	New     int64
}

// PreviewStocktake is a stocktake an edit re-costs, dated At. A stocktake
// never shows a cost, so it has none here.
type PreviewStocktake struct {
	StocktakeID int64
	At          time.Time
}

// PreviewSale is a sale an edit re-costs, dated At, with what its goods cost
// before the edit, Old, and after it, New, in minor units.
type PreviewSale struct {
	SaleID int64
	At     time.Time
	Old    int64
	New    int64
}

// PreviewItem is an item with a line the edit changes, adds or removes, with
// the stock it holds now and the stock it would hold after the edit.
type PreviewItem struct {
	ItemID int64
	SKU    string
	Name   string
	Unit   string
	Now    costing.Stock
	After  costing.Stock
}

// editPlan is an edit or a void written in its transaction but not yet
// recorded: the purchase's ID, its new version, when it was written, in Unix
// milliseconds, and the cascade of each item it touches, by item ID. returns
// are the returns of the purchase a void voids or a restore restores with
// it, oldest first, at the versions written, and returnEffect the effect
// recorded on each; an edit has none. isChanged is false for an edit that
// changes nothing, which writes nothing.
type editPlan struct {
	isChanged    bool
	id           int64
	version      int64
	now          int64
	plans        []cascadePlan
	returns      []returnRows
	returnEffect string
}

// lineEdit is how an edit treats one stored or requested line.
type lineEdit struct {
	stored Line
	// index is the line's index in the request, or -1 for a removed line.
	index int
	line  lineToStore
}

// Edit replaces the purchase id with in.Purchase and re-costs every later
// sale of each item whose lines it changes, all in one transaction: a refusal
// writes nothing.
//
// It is refused in this order: ErrNoPurchase; ErrStale when in.Version is not
// the purchase's current version; ErrVoided; then the purchase's values, as
// Create checks them, in a *ValidationError; then, in a *ValidationError,
// each kept line whose quantity would be below what of it is returned, at its
// quantity, and each removed line of which units are returned, at "lines".
// Lines are matched by item: a requested item the purchase does not hold is
// added, a held item the request leaves out is removed, and a kept line
// changes only when its quantity or unit cost does. An added line that would need a line number past the last,
// as a removed line keeps its number, is refused at "lines" in a
// *ValidationError. Each line of an archived item that is changed, added or
// removed is refused with an *ArchivedError, a removed one with Line -1. Then
// every item whose stock the edit would take below zero or over a limit is
// refused, with a *ShortfallError or a *TimelineLimitError. Refusals of one
// step are joined with errors.Join.
//
// An edit that changes nothing writes nothing and records no action. Any
// other gives every row it changes one new version, one above the current
// one, records one purchase.edit action, and re-costs the sales.
func (s *Purchases) Edit(ctx context.Context, who audit.Actor, id int64, in PurchaseEdit) (Purchase, error) {
	var p Purchase
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planEdit(ctx, tx, id, in)
		if err != nil {
			return err
		}
		if plan.isChanged {
			if err := plan.record(ctx, tx, who, "purchase.edit"); err != nil {
				return err
			}
		}
		p, err = load(ctx, tx, id)
		return err
	})
	if err != nil {
		return Purchase{}, fmt.Errorf("edit purchase: %w", err)
	}
	return p, nil
}

// PreviewEdit works out what Edit would do with the same request and writes
// nothing: it is refused as Edit would be, and an edit that changes nothing
// previews as empty.
func (s *Purchases) PreviewEdit(ctx context.Context, id int64, in PurchaseEdit) (Preview, error) {
	pv, err := s.preview(ctx, func(tx *sql.Tx) (editPlan, error) { return planEdit(ctx, tx, id, in) })
	if err != nil {
		return Preview{}, fmt.Errorf("preview purchase edit: %w", err)
	}
	return pv, nil
}

// preview plans a change with plan in a transaction it always rolls back,
// and reads what the change would do.
func (s *Purchases) preview(ctx context.Context, plan func(*sql.Tx) (editPlan, error)) (Preview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, err
	}
	defer tx.Rollback() // the preview's writes are never kept
	p, err := plan(tx)
	if err != nil {
		return Preview{}, err
	}
	pv, err := readPreview(ctx, tx, p.plans)
	if err != nil {
		return Preview{}, err
	}
	for _, r := range p.returns {
		pv.Returns = append(pv.Returns, r.id)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, err
	}
	return pv, nil
}

// record records the action name on the planned purchase at its new version,
// with p's returnEffect for each return voided or restored with it, and
// writes the cascade of p in tx.
func (p editPlan) record(ctx context.Context, tx *sql.Tx, who audit.Actor, name string) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       name,
		Resource:   resource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	for _, r := range p.returns {
		err := rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
			Effect: p.returnEffect, Resource: returnResource, ResourceID: r.id, Version: r.version,
		})
		if err != nil {
			return fmt.Errorf("record %s of return %d: %w", p.returnEffect, r.id, err)
		}
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// loadCurrent reads the purchase id to change, refusing it with
// ErrNoPurchase, then ErrStale when version is not its current version, then
// ErrVoided.
func loadCurrent(ctx context.Context, tx *sql.Tx, id, version int64) (Purchase, error) {
	current, err := load(ctx, tx, id)
	if err != nil {
		return Purchase{}, err
	}
	if version != current.Version {
		return Purchase{}, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return Purchase{}, ErrVoided
	}
	return current, nil
}

// planEdit checks the edit, writes the purchase's changed rows in tx and
// plans the cascade of every item they touch. It records nothing and leaves
// sales and stock alone.
func planEdit(ctx context.Context, tx *sql.Tx, id int64, in PurchaseEdit) (editPlan, error) {
	none := editPlan{plans: []cascadePlan{}}
	current, err := loadCurrent(ctx, tx, id, in.Version)
	if err != nil {
		return none, err
	}
	lines, h, err := checkPurchase(ctx, tx, in.Purchase)
	if err != nil {
		return none, err
	}

	changed, added, removed := diffLines(current.Lines, lines)
	if err := refuseBelowReturned(changed, removed); err != nil {
		return none, err
	}
	var lastLineNo int64
	for _, l := range current.Lines {
		lastLineNo = max(lastLineNo, l.LineNo)
	}
	// A removed line keeps its number, so a purchase edited often can run
	// out of them.
	if lastLineNo+int64(len(added)) > maxLines {
		return none, &ValidationError{Subject: validationSubject, Fields: []FieldError{{
			Field:  "lines",
			Reason: "this purchase has used all " + strconv.Itoa(maxLines) + " line numbers; enter the rest as a new purchase",
		}}}
	}
	isHeaderChanged := h != header{supplier: current.Supplier, reference: current.Reference, note: current.Note}
	if !isHeaderChanged && len(changed)+len(added)+len(removed) == 0 {
		return none, nil
	}
	if err := refuseArchived(ctx, tx, changed, added, removed); err != nil {
		return none, err
	}

	plan := editPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli()}
	if isHeaderChanged {
		err := execOne(ctx, tx, "update purchase", updatePurchaseHeaderSQL,
			nullText(h.supplier), nullText(h.reference), nullText(h.note), plan.version, plan.now, id)
		if err != nil {
			return none, err
		}
	}
	for _, e := range changed {
		err := execOne(ctx, tx, fmt.Sprintf("update line %d", e.stored.LineNo), updatePurchaseLineSQL,
			e.line.quantity, e.line.unitCost, plan.version, plan.now, id, e.stored.LineNo)
		if err != nil {
			return none, err
		}
	}
	for _, e := range removed {
		err := execOne(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), removePurchaseLineSQL,
			plan.now, plan.version, id, e.stored.LineNo)
		if err != nil {
			return none, err
		}
	}
	for i, e := range added {
		lineNo := lastLineNo + int64(i) + 1
		_, err := tx.ExecContext(ctx, insertEditedPurchaseLineSQL,
			id, lineNo, e.line.itemID, e.line.quantity, e.line.unitCost, plan.version, plan.now)
		if err != nil {
			return none, fmt.Errorf("insert line %d: %w", lineNo, err)
		}
	}

	plan.plans, err = planItems(ctx, tx, slices.Concat(changed, added, removed))
	if err != nil {
		return none, err
	}
	return plan, nil
}

// planItems plans the cascade of each item the lines name, in item order,
// from its timeline as tx now holds it. Every item whose stock would go below
// zero or over a limit is refused, with a *ShortfallError or a
// *TimelineLimitError, joined.
func planItems(ctx context.Context, tx *sql.Tx, lines []lineEdit) ([]cascadePlan, error) {
	items := map[int64]bool{}
	for _, e := range lines {
		items[e.line.itemID] = true
	}
	refusals := []error{}
	plans := []cascadePlan{}
	for _, itemID := range slices.Sorted(maps.Keys(items)) {
		rows, err := loadTimeline(ctx, tx, itemID)
		if err != nil {
			return []cascadePlan{}, err
		}
		p, err := planCascade(itemID, rows)
		_, isShort := errors.AsType[*ShortfallError](err)
		_, isLimit := errors.AsType[*TimelineLimitError](err)
		switch {
		case isShort || isLimit:
			refusals = append(refusals, err)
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

// diffLines matches the request's lines to the stored live ones by item and
// returns the kept lines whose quantity or unit cost differs, the requested
// lines of items the purchase does not hold, both in request order, and the
// stored lines whose item the request leaves out, in line order. Every
// lineEdit's line names its item.
func diffLines(stored []Line, requested []lineToStore) (changed, added, removed []lineEdit) {
	changed, added, removed = []lineEdit{}, []lineEdit{}, []lineEdit{}
	live := map[int64]Line{}
	for _, l := range stored {
		if l.RemovedAt.IsZero() {
			live[l.ItemID] = l
		}
	}
	kept := map[int64]bool{}
	for i, r := range requested {
		l, isHeld := live[r.itemID]
		if !isHeld {
			added = append(added, lineEdit{index: i, line: r})
			continue
		}
		kept[r.itemID] = true
		if l.Quantity != r.quantity || l.UnitCost != r.unitCost {
			changed = append(changed, lineEdit{stored: l, index: i, line: r})
		}
	}
	for _, l := range stored {
		if l.RemovedAt.IsZero() && !kept[l.ItemID] {
			removed = append(removed, lineEdit{stored: l, index: -1, line: lineToStore{itemID: l.ItemID}})
		}
	}
	return changed, added, removed
}

// refuseBelowReturned refuses each changed line whose quantity would be
// below what of it is returned, at its quantity, and each removed line of
// which units are returned, at "lines", as the request does not hold it, all
// together in a *ValidationError, or returns nil. What is returned of a line
// is what its live return lines send back, so a line whose returns are all
// voided is never refused here.
func refuseBelowReturned(changed, removed []lineEdit) error {
	fe := fieldcheck.Collector{Subject: validationSubject}
	for _, e := range changed {
		if e.line.quantity < e.stored.Returned {
			returned := strconv.FormatInt(e.stored.Returned, 10)
			fe.Add(linePath(e.index, "quantity"), errors.New(
				"this line has "+returned+" returned; a quantity is at least "+returned))
		}
	}
	for _, e := range removed {
		if e.stored.Returned > 0 {
			fe.Add("lines", errors.New("item "+e.stored.ItemSKU+" has "+strconv.FormatInt(e.stored.Returned, 10)+
				" returned; void its returns before removing it"))
		}
	}
	return fe.Err()
}

// refuseArchived returns an *ArchivedError for each changed, added or removed
// line of an archived item, joined, or nil. A removed line's item is read
// here, as the request did not name it.
func refuseArchived(ctx context.Context, tx *sql.Tx, changed, added, removed []lineEdit) error {
	refusals := []error{}
	for _, e := range slices.Concat(changed, added) {
		if e.line.isArchived {
			refusals = append(refusals, &ArchivedError{Line: e.index, ItemID: e.line.itemID, SKU: e.line.sku})
		}
	}
	for _, e := range removed {
		var sku string
		var isArchived bool
		if err := tx.QueryRowContext(ctx, purchaseItemSQL, e.line.itemID).Scan(&sku, &isArchived); err != nil {
			return fmt.Errorf("read item %d: %w", e.line.itemID, err)
		}
		if isArchived {
			refusals = append(refusals, &ArchivedError{Line: -1, ItemID: e.line.itemID, SKU: sku})
		}
	}
	return errors.Join(refusals...)
}

// execOne runs a write that must change exactly one row; what names it in an
// error.
func execOne(ctx context.Context, tx *sql.Tx, what, query string, args ...any) error {
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n != 1 {
		return fmt.Errorf("%s: %d rows changed, want 1", what, n)
	}
	return nil
}

// readPreview reads what plans would change: each re-costed sale's cost now
// and when it was made, and each planned item's stock now, SKU, name and
// unit, in one statement each.
func readPreview(ctx context.Context, q db.Querier, plans []cascadePlan) (Preview, error) {
	pv := Preview{
		Sales: []PreviewSale{}, Wastes: []PreviewWaste{}, Stocktakes: []PreviewStocktake{}, Items: []PreviewItem{},
	}
	if len(plans) == 0 {
		return pv, nil
	}
	deltas := map[int64]int64{}
	wasteDeltas := map[int64]int64{}
	stocktakeIDs := map[int64]bool{}
	after := map[int64]costing.Stock{}
	for _, p := range plans {
		for _, r := range p.Recosts {
			switch r.Kind {
			case kindSale:
				deltas[r.DocumentID] += r.New - r.Old
			case kindWaste:
				wasteDeltas[r.DocumentID] += r.New - r.Old
			case kindStocktake:
				stocktakeIDs[r.DocumentID] = true
			}
		}
		after[p.ItemID] = p.After
	}

	if len(wasteDeltas) > 0 {
		ids, err := json.Marshal(slices.Sorted(maps.Keys(wasteDeltas)))
		if err != nil {
			return Preview{}, fmt.Errorf("read waste costs: %w", err)
		}
		err = scanRows(ctx, q, wasteCostsSQL, string(ids), func(rows *sql.Rows) error {
			var pw PreviewWaste
			var at int64
			if err := rows.Scan(&pw.WasteID, &at, &pw.Old); err != nil {
				return err
			}
			pw.At, pw.New = time.UnixMilli(at), pw.Old+wasteDeltas[pw.WasteID]
			pv.Wastes = append(pv.Wastes, pw)
			return nil
		})
		if err != nil {
			return Preview{}, fmt.Errorf("read waste costs: %w", err)
		}
	}
	slices.SortFunc(pv.Wastes, func(a, b PreviewWaste) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.WasteID, b.WasteID))
	})

	if len(stocktakeIDs) > 0 {
		ids, err := json.Marshal(slices.Sorted(maps.Keys(stocktakeIDs)))
		if err != nil {
			return Preview{}, fmt.Errorf("read stocktake dates: %w", err)
		}
		err = scanRows(ctx, q, stocktakeDatesSQL, string(ids), func(rows *sql.Rows) error {
			var ps PreviewStocktake
			var at int64
			if err := rows.Scan(&ps.StocktakeID, &at); err != nil {
				return err
			}
			ps.At = time.UnixMilli(at)
			pv.Stocktakes = append(pv.Stocktakes, ps)
			return nil
		})
		if err != nil {
			return Preview{}, fmt.Errorf("read stocktake dates: %w", err)
		}
	}
	slices.SortFunc(pv.Stocktakes, func(a, b PreviewStocktake) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.StocktakeID, b.StocktakeID))
	})

	if len(deltas) > 0 {
		ids, err := json.Marshal(slices.Sorted(maps.Keys(deltas)))
		if err != nil {
			return Preview{}, fmt.Errorf("read sale costs: %w", err)
		}
		err = scanRows(ctx, q, saleCostsSQL, string(ids), func(rows *sql.Rows) error {
			var ps PreviewSale
			var at int64
			if err := rows.Scan(&ps.SaleID, &at, &ps.Old); err != nil {
				return err
			}
			ps.At, ps.New = time.UnixMilli(at), ps.Old+deltas[ps.SaleID]
			pv.Sales = append(pv.Sales, ps)
			return nil
		})
		if err != nil {
			return Preview{}, fmt.Errorf("read sale costs: %w", err)
		}
	}
	slices.SortFunc(pv.Sales, func(a, b PreviewSale) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.SaleID, b.SaleID))
	})

	ids, err := json.Marshal(slices.Sorted(maps.Keys(after)))
	if err != nil {
		return Preview{}, fmt.Errorf("read item stock: %w", err)
	}
	err = scanRows(ctx, q, stockItemsSQL, string(ids), func(rows *sql.Rows) error {
		var it PreviewItem
		if err := rows.Scan(&it.ItemID, &it.SKU, &it.Name, &it.Unit, &it.Now.Quantity, &it.Now.Value); err != nil {
			return err
		}
		it.After = after[it.ItemID]
		pv.Items = append(pv.Items, it)
		return nil
	})
	if err != nil {
		return Preview{}, fmt.Errorf("read item stock: %w", err)
	}
	slices.SortFunc(pv.Items, func(a, b PreviewItem) int {
		return cmp.Or(cmp.Compare(a.SKU, b.SKU), cmp.Compare(a.ItemID, b.ItemID))
	})
	return pv, nil
}

// scanRows runs query with arg and calls scan on each row.
func scanRows(ctx context.Context, q db.Querier, query string, arg any, scan func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
