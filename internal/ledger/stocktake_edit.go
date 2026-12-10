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
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
)

var (
	//go:embed queries/update_stocktake_header.sql
	updateStocktakeHeaderSQL string
	//go:embed queries/update_stocktake_line.sql
	updateStocktakeLineSQL string
	//go:embed queries/remove_stocktake_line.sql
	removeStocktakeLineSQL string
	//go:embed queries/insert_edited_stocktake_line.sql
	insertEditedStocktakeLineSQL string
)

// errSavedExpectedChanged is the reason a saved line's expected count is
// refused when it differs from the stored one.
var errSavedExpectedChanged = errors.New("the expected count of a saved line cannot change")

// StocktakeEdit is a stocktake as the caller wants it, whole, and the version
// of it they read. A line of an item the stocktake holds carries the expected
// count it holds; a line of an item it does not hold carries what the books
// hold just before the stocktake, as ExpectedBefore gives it.
type StocktakeEdit struct {
	Version int64
	Note    string
	Lines   []NewStocktakeLine
}

// stocktakeEditPlan is a stocktake's edit written in its transaction but not
// yet recorded: the stocktake's ID, its new version, when it was written, in
// Unix milliseconds, and the cascade of each item whose change it alters, by
// item ID, without the edited stocktake's own lines. isChanged is false for an
// edit that changes nothing, which writes nothing.
type stocktakeEditPlan struct {
	isChanged bool
	id        int64
	version   int64
	now       int64
	plans     []cascadePlan
}

// stocktakeLineEdit is how an edit treats one stored or requested line of a
// stocktake.
type stocktakeLineEdit struct {
	stored StocktakeLine
	// index is the line's index in the request, or -1 for a removed line.
	index int
	line  stocktakeLineToStore
}

// Edit replaces the stocktake id with in and re-costs every later sale, waste
// and stocktake of each item whose change it alters, all in one transaction: a
// refusal writes nothing.
//
// It is refused in this order: ErrNoStocktake; ErrStale when in.Version is not
// the stocktake's current version; ErrStocktakeVoided for a voided stocktake;
// then the stocktake's values, as Create checks them, in a *ValidationError,
// which holds the note as well; then each line of an item the stocktake holds
// whose expected number is not the stored one, at its expected, in a
// *ValidationError; then an added line that would need a line number past the
// last, as a removed line keeps its number, at "lines" in a *ValidationError.
// Lines are matched by item: a requested item the stocktake does not hold is
// added, a held item the request leaves out is removed, and a kept line
// changes only when its counted number or its unit cost does. Each line of an
// archived item that is changed, added or removed is refused with an
// *ArchivedError, a removed one with Line -1, joined; then one
// *StaleCountError naming every added line whose expected number is not what
// the item holds just before the stocktake's place in its timeline, by the
// line's place in the request. Then the costs are refused in a
// *ValidationError naming every changed or added line that breaks a rule: a
// unit cost on a line whose change is zero or less, and none on a line that
// found units of an item holding none before the stocktake. Then every item
// whose change the edit alters, adds or removes, and whose stock it would take
// below zero or over a limit, is refused with a *ShortfallError or a
// *TimelineLimitError, and one it leaves with units found and no unit cost and
// no stock before them with a *NoAverageError.
//
// The stocktake's date never changes. An edit that changes nothing writes
// nothing and records no action. Any other gives every row it changes one new
// version, one above the current one, records one stocktake.edit action, and
// re-costs the other documents of each item whose change it alters. The edited
// stocktake's own lines take their new cost with the edit.
func (s *Stocktakes) Edit(ctx context.Context, who audit.Actor, id int64, in StocktakeEdit) (Stocktake, error) {
	var stocktake Stocktake
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planStocktakeEdit(ctx, tx, id, in)
		if err != nil {
			return err
		}
		if plan.isChanged {
			if err := plan.record(ctx, tx, who); err != nil {
				return err
			}
		}
		stocktake, err = loadStocktake(ctx, tx, id)
		return err
	})
	if err != nil {
		return Stocktake{}, fmt.Errorf("edit stocktake: %w", err)
	}
	return stocktake, nil
}

// PreviewEdit works out what Edit would do with the same request and writes
// nothing: it is refused as Edit would be, and an edit that changes nothing
// previews as empty. The edited stocktake is not among the stocktakes it
// lists, and the stocktakes it lists carry no cost.
func (s *Stocktakes) PreviewEdit(ctx context.Context, id int64, in StocktakeEdit) (Preview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake edit: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planStocktakeEdit(ctx, tx, id, in)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake edit: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake edit: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview stocktake edit: %w", err)
	}
	return pv, nil
}

// record records the stocktake.edit action on the planned stocktake at its new
// version and writes the cascade of p in tx.
func (p stocktakeEditPlan) record(ctx context.Context, tx *sql.Tx, who audit.Actor) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "stocktake.edit",
		Resource:   stocktakeResource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// planStocktakeEdit checks the edit, works out what every changed line costs,
// writes the stocktake's changed rows in tx and returns the cascade of the
// other documents. It records nothing and leaves stock alone.
func planStocktakeEdit(ctx context.Context, tx *sql.Tx, id int64, in StocktakeEdit) (stocktakeEditPlan, error) {
	none := stocktakeEditPlan{plans: []cascadePlan{}}
	current, err := loadStocktake(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if in.Version != current.Version {
		return none, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return none, ErrStocktakeVoided
	}
	lines, note, err := checkStocktake(ctx, tx, NewStocktake{Note: in.Note, Lines: in.Lines})
	if err != nil {
		return none, err
	}
	cur, _, err := readCurrency(ctx, tx)
	if err != nil {
		return none, err
	}

	kept, added, removed := matchStocktakeLines(current.Lines, lines)
	if err := refuseSavedExpected(kept); err != nil {
		return none, err
	}
	changed := changedStocktakeLines(cur, kept)
	// A removed line keeps its number, so a stocktake edited often can run
	// out of them.
	place, err := newLinePlace(current)
	if err != nil {
		return none, err
	}
	firstNew := place.LineNo
	if firstNew-1+len(added) > maxLines {
		return none, &ValidationError{Subject: stocktakeValidationSubject, Fields: []FieldError{{
			Field:  "lines",
			Reason: "this stocktake has used all " + strconv.Itoa(maxLines) + " line numbers; enter the rest as a new stocktake",
		}}}
	}
	isNoteChanged := note != current.Note
	if !isNoteChanged && len(changed)+len(added)+len(removed) == 0 {
		return none, nil
	}
	err = refuseArchivedSale(ctx, tx, stocktakeEditsAsSale(changed), stocktakeEditsAsSale(added), stocktakeEditsAsSale(removed))
	if err != nil {
		return none, err
	}
	if err := refuseEditedCosts(ctx, tx, current, place, lines, changed, added); err != nil {
		return none, err
	}

	plan := stocktakeEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli()}
	plans, costs, err := planStocktakeItems(ctx, tx, current, firstNew, changed, added, removed)
	if err != nil {
		return none, err
	}
	plan.plans = plans

	if isNoteChanged {
		err := execGuarded(ctx, tx, "update stocktake", updateStocktakeHeaderSQL, note, plan.version, plan.now, id)
		if err != nil {
			return none, err
		}
	}
	for _, e := range changed {
		err := execGuarded(ctx, tx, fmt.Sprintf("update line %d", e.stored.LineNo), updateStocktakeLineSQL,
			e.line.counted, unitCostArg(e.line), costs[int(e.stored.LineNo)], plan.now, id, e.stored.LineNo,
			plan.version, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	for _, e := range removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), removeStocktakeLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	for i, e := range added {
		lineNo := firstNew + i
		_, err := tx.ExecContext(ctx, insertEditedStocktakeLineSQL,
			id, lineNo, e.line.itemID, e.line.expected, e.line.counted, unitCostArg(e.line), costs[lineNo],
			plan.version, plan.now)
		if err != nil {
			return none, fmt.Errorf("insert line %d: %w", lineNo, err)
		}
	}
	return plan, nil
}

// unitCostArg is the line's unit cost as a query argument: NULL for none.
func unitCostArg(l stocktakeLineToStore) any {
	if !l.hasUnitCost {
		return nil
	}
	return l.unitCost
}

// matchStocktakeLines matches the request's lines to the stored live ones by
// item and returns the kept lines, the requested lines of items the stocktake
// does not hold, both in request order, and the stored lines whose item the
// request leaves out, in line order.
func matchStocktakeLines(
	stored []StocktakeLine, requested []stocktakeLineToStore,
) (kept, added, removed []stocktakeLineEdit) {
	kept, added, removed = []stocktakeLineEdit{}, []stocktakeLineEdit{}, []stocktakeLineEdit{}
	live := map[int64]StocktakeLine{}
	for _, l := range stored {
		if l.RemovedAt.IsZero() {
			live[l.ItemID] = l
		}
	}
	isKept := map[int64]bool{}
	for i, r := range requested {
		l, isHeld := live[r.itemID]
		if !isHeld {
			added = append(added, stocktakeLineEdit{index: i, line: r})
			continue
		}
		isKept[r.itemID] = true
		kept = append(kept, stocktakeLineEdit{stored: l, index: i, line: r})
	}
	for _, l := range stored {
		if l.RemovedAt.IsZero() && !isKept[l.ItemID] {
			removed = append(removed, stocktakeLineEdit{stored: l, index: -1, line: stocktakeLineToStore{itemID: l.ItemID}})
		}
	}
	return kept, added, removed
}

// refuseSavedExpected refuses, in one *ValidationError, each kept line whose
// expected number is not the stored one, or returns nil.
func refuseSavedExpected(kept []stocktakeLineEdit) error {
	fe := fieldcheck.Collector{Subject: stocktakeValidationSubject}
	for _, e := range kept {
		if e.line.expected != e.stored.Expected {
			fe.Add(linePath(e.index, "expected"), errSavedExpectedChanged)
		}
	}
	return fe.Err()
}

// changedStocktakeLines is the kept lines whose counted number or unit cost
// differs from the stored one, in request order. A cost is compared as it is
// written in the stored currency, so no cost and a cost of 0 differ.
func changedStocktakeLines(cur currency.Currency, kept []stocktakeLineEdit) []stocktakeLineEdit {
	changed := []stocktakeLineEdit{}
	for _, e := range kept {
		var unitCost string
		if e.line.hasUnitCost {
			unitCost = cur.Format(e.line.unitCost)
		}
		if e.line.counted != e.stored.Counted || unitCost != e.stored.UnitCost {
			changed = append(changed, e)
		}
	}
	return changed
}

// stocktakeEditsAsSale is the edits as the sale line edits refuseArchivedSale
// reads: each one's index and its item, whether it is archived and its SKU.
func stocktakeEditsAsSale(edits []stocktakeLineEdit) []saleLineEdit {
	out := make([]saleLineEdit, 0, len(edits))
	for _, e := range edits {
		out = append(out, saleLineEdit{
			index: e.index,
			line:  saleLineToStore{itemID: e.line.itemID, sku: e.line.sku, isArchived: e.line.isArchived},
		})
	}
	return out
}

// refuseEditedCosts refuses the added lines whose expected number is not what
// the item holds just before the stocktake's place, in one *StaleCountError,
// then every changed or added line that breaks a rule of costs, in a
// *ValidationError. lines are the whole request; a line that is neither
// changed nor added is left as it is.
func refuseEditedCosts(
	ctx context.Context, tx *sql.Tx, current Stocktake, place timelineRow,
	lines []stocktakeLineToStore, changed, added []stocktakeLineEdit,
) error {
	// stocks holds the stock before each line's place, by request index.
	stocks := make([]costing.Stock, len(lines))
	// checked holds the lines the rules of costs apply to; a line left as it
	// is moves nothing here, so it breaks no rule.
	checked := make([]stocktakeLineToStore, len(lines))
	for i, l := range lines {
		l.counted, l.hasUnitCost = l.expected, false
		checked[i] = l
	}

	stale := []StaleCountLine{}
	for i, e := range added {
		lineNo := place
		lineNo.LineNo += i
		before, err := stockBefore(ctx, tx, e.line.itemID, lineNo)
		if err != nil {
			return err
		}
		stocks[e.index] = costing.Stock{Quantity: before}
		checked[e.index] = e.line
		if before != e.line.expected {
			stale = append(stale, StaleCountLine{
				LineNo: e.index + 1, ItemID: e.line.itemID, Expected: e.line.expected, Stock: before,
			})
		}
	}
	for _, e := range changed {
		checked[e.index] = e.line
		isCostNeeded := !e.line.hasUnitCost && e.line.change() > 0
		if !isCostNeeded {
			continue
		}
		at := timelineRow{
			Kind: kindStocktake, DocumentID: current.ID, LineNo: int(e.stored.LineNo), At: current.CreatedAt.UnixMilli(),
		}
		before, err := stockBefore(ctx, tx, e.line.itemID, at)
		if err != nil {
			return err
		}
		stocks[e.index] = costing.Stock{Quantity: before}
	}
	if len(stale) > 0 {
		return &StaleCountError{Lines: stale}
	}
	return checkStocktakeCosts(checked, stocks)
}

// planStocktakeItems plans the cascade of each item whose change the lines
// alter, add or remove, in item order, from its timeline as the stocktake
// would leave it. It returns the plans without the stocktake's own lines, and
// what each of its changed or added lines would cost, by line number. A line
// with no change has no row in a timeline, so one that gains a change is added
// to it and one that loses its change is removed from it. Every item whose
// stock would go below zero or over a limit is refused, with a *ShortfallError
// or a *TimelineLimitError, joined.
func planStocktakeItems(
	ctx context.Context, tx *sql.Tx, stocktake Stocktake, firstNew int, changed, added, removed []stocktakeLineEdit,
) ([]cascadePlan, map[int]int64, error) {
	at := stocktake.CreatedAt.UnixMilli()
	byItem := map[int64][]saleChange{}
	for _, e := range changed {
		oldChange, newChange := e.stored.Change, e.line.change()
		c := saleChange{
			Kind: kindStocktake, DocumentID: stocktake.ID, LineNo: int(e.stored.LineNo), At: at,
			Quantity: magnitude(newChange), UnitCost: e.line.unitCost, Up: newChange > 0, Typed: e.line.hasUnitCost,
		}
		switch {
		case oldChange != 0 && newChange != 0:
			c.Op = setQuantity
		case oldChange != 0:
			c.Op = removeLine
		case newChange != 0:
			c.Op = addLine
		default:
			continue
		}
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], c)
	}
	for _, e := range removed {
		if e.stored.Change == 0 {
			continue
		}
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], saleChange{
			Kind: kindStocktake, Op: removeLine, DocumentID: stocktake.ID, LineNo: int(e.stored.LineNo),
		})
	}
	for i, e := range added {
		change := e.line.change()
		if change == 0 {
			continue
		}
		byItem[e.line.itemID] = append(byItem[e.line.itemID], saleChange{
			Kind: kindStocktake, Op: addLine, DocumentID: stocktake.ID, LineNo: firstNew + i, At: at,
			Quantity: magnitude(change), UnitCost: e.line.unitCost, Up: change > 0, Typed: e.line.hasUnitCost,
		})
	}
	return planStocktakeChanges(ctx, tx, stocktake.ID, byItem)
}

// magnitude is the size of n, which is within costing.MaxQuantity of zero.
func magnitude(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}

// planStocktakeChanges plans the cascade of each item in byItem, in item
// order, from its timeline with the changes made, as planWasteChanges does for
// a waste: the plans without the stocktake's own lines, and what each of those
// lines would cost. A line with a typed unit cost costs its units at it and is
// never re-costed; any other is costed by the replay.
func planStocktakeChanges(
	ctx context.Context, tx *sql.Tx, stocktakeID int64, byItem map[int64][]saleChange,
) ([]cascadePlan, map[int]int64, error) {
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

		// A changed or an added line that has a row has a cost to work out:
		// its units at its unit cost when typed, else the plan's when it
		// re-costs the line, else the one the patch left.
		for _, c := range byItem[itemID] {
			if c.Op != setQuantity && c.Op != addLine {
				continue
			}
			i := slices.IndexFunc(patched, func(r timelineRow) bool {
				return r.Kind == kindStocktake && r.DocumentID == stocktakeID && r.LineNo == c.LineNo
			})
			if i < 0 {
				return none, map[int]int64{}, fmt.Errorf(
					"line %d of stocktake %d: %w", c.LineNo, stocktakeID, errNoTimelineRow)
			}
			costs[c.LineNo] = patched[i].LineCost
			if patched[i].Up && patched[i].Typed {
				costs[c.LineNo], err = costing.LineCost(patched[i].Quantity, patched[i].UnitCost)
				if err != nil {
					return none, map[int]int64{}, fmt.Errorf("cost line %d of stocktake %d: %w", c.LineNo, stocktakeID, err)
				}
			}
		}
		others := []recost{}
		for _, r := range p.Recosts {
			if r.Kind == kindStocktake && r.DocumentID == stocktakeID {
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
