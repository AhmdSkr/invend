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
)

var (
	//go:embed queries/update_waste_header.sql
	updateWasteHeaderSQL string
	//go:embed queries/update_waste_line.sql
	updateWasteLineSQL string
	//go:embed queries/remove_waste_line.sql
	removeWasteLineSQL string
	//go:embed queries/insert_edited_waste_line.sql
	insertEditedWasteLineSQL string
)

// WasteEdit is a waste as the caller wants it, whole, and the version of it
// they read.
type WasteEdit struct {
	Version int64
	Note    string
	Lines   []NewWasteLine
}

// wasteEditPlan is a waste's edit written in its transaction but not yet
// recorded: the waste's ID, its new version, when it was written, in Unix
// milliseconds, and the cascade of each item whose quantity it changes, by
// item ID, without the edited waste's own lines. isChanged is false for an
// edit that changes nothing, which writes nothing.
type wasteEditPlan struct {
	isChanged bool
	id        int64
	version   int64
	now       int64
	plans     []cascadePlan
}

// Edit replaces the waste id with in and re-costs every later sale, waste and
// stocktake of each item whose quantity it changes, all in one transaction: a
// refusal writes nothing.
//
// It is refused in this order: ErrNoWaste; ErrStale when in.Version is not
// the waste's current version; ErrWasteVoided for a voided waste; then the
// waste's values, as Create checks them, in a *ValidationError, which holds
// the note as well; then an added line that would need a line number past the
// last, as a removed line keeps its number, at "lines" in a *ValidationError.
// Lines are matched by item: a requested item the waste does not hold is
// added, a held item the request leaves out is removed, and a kept line
// changes only when its quantity does. Each line of an archived item that is
// changed, added or removed is refused with an *ArchivedError, a removed one
// with Line -1. Then every item whose quantity the edit changes, adds or
// removes, and whose stock it would take below zero or over a limit, is
// refused with a *ShortfallError or a *TimelineLimitError. Refusals of one
// step are joined with errors.Join.
//
// The waste's date never changes. An edit that changes nothing writes nothing
// and records no action. Any other gives every row it changes one new
// version, one above the current one, records one waste.edit action, and
// re-costs the other documents of each item whose quantity it changes. The
// edited waste's own lines take their new cost with the edit.
func (w *Wastes) Edit(ctx context.Context, who audit.Actor, id int64, in WasteEdit) (Waste, error) {
	var waste Waste
	err := db.InTx(ctx, w.db, func(tx *sql.Tx) error {
		plan, err := planWasteEdit(ctx, tx, id, in)
		if err != nil {
			return err
		}
		if plan.isChanged {
			if err := plan.record(ctx, tx, who); err != nil {
				return err
			}
		}
		waste, err = loadWaste(ctx, tx, id)
		return err
	})
	if err != nil {
		return Waste{}, fmt.Errorf("edit waste: %w", err)
	}
	return waste, nil
}

// PreviewEdit works out what Edit would do with the same request and writes
// nothing: it is refused as Edit would be, and an edit that changes nothing
// previews as empty. The edited waste is not among the wastes it lists.
func (w *Wastes) PreviewEdit(ctx context.Context, id int64, in WasteEdit) (Preview, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste edit: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planWasteEdit(ctx, tx, id, in)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste edit: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste edit: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview waste edit: %w", err)
	}
	return pv, nil
}

// record records the waste.edit action on the planned waste at its new
// version and writes the cascade of p in tx.
func (p wasteEditPlan) record(ctx context.Context, tx *sql.Tx, who audit.Actor) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "waste.edit",
		Resource:   wasteResource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// planWasteEdit checks the edit, works out what every changed line costs,
// writes the waste's changed rows in tx and returns the cascade of the other
// documents. It records nothing and leaves stock alone.
func planWasteEdit(ctx context.Context, tx *sql.Tx, id int64, in WasteEdit) (wasteEditPlan, error) {
	none := wasteEditPlan{plans: []cascadePlan{}}
	current, err := loadWaste(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if in.Version != current.Version {
		return none, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return none, ErrWasteVoided
	}
	lines, note, err := checkWaste(ctx, tx, NewWaste{Note: in.Note, Lines: in.Lines})
	if err != nil {
		return none, err
	}

	// A waste's line is matched, kept, added and removed as a sale's is, by
	// item, so diffSaleLines does it; neither has a unit price to differ.
	stored := wasteLinesAsSale(current.Lines)
	changed, added, removed := diffSaleLines(stored, lines)
	var lastLineNo int64
	for _, l := range current.Lines {
		lastLineNo = max(lastLineNo, l.LineNo)
	}
	// A removed line keeps its number, so a waste edited often can run out of
	// them.
	if lastLineNo+int64(len(added)) > maxLines {
		return none, &ValidationError{Subject: wasteValidationSubject, Fields: []FieldError{{
			Field:  "lines",
			Reason: "this waste has used all " + strconv.Itoa(maxLines) + " line numbers; enter the rest as a new waste",
		}}}
	}
	isNoteChanged := note != current.Note
	if !isNoteChanged && len(changed)+len(added)+len(removed) == 0 {
		return none, nil
	}
	if err := refuseArchivedSale(ctx, tx, changed, added, removed); err != nil {
		return none, err
	}

	plan := wasteEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli()}
	// Line numbers are at most maxLines here, so they fit an int.
	firstNew := int(lastLineNo) + 1
	plans, costs, err := planWasteItems(ctx, tx, current, firstNew, changed, added, removed)
	if err != nil {
		return none, err
	}
	plan.plans = plans

	if isNoteChanged {
		err := execGuarded(ctx, tx, "update waste", updateWasteHeaderSQL, note, plan.version, plan.now, id)
		if err != nil {
			return none, err
		}
	}
	for _, e := range changed {
		err := execGuarded(ctx, tx, fmt.Sprintf("update line %d", e.stored.LineNo), updateWasteLineSQL,
			e.line.quantity, costs[int(e.stored.LineNo)], plan.now, id, e.stored.LineNo, plan.version, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	for _, e := range removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), removeWasteLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	for i, e := range added {
		lineNo := firstNew + i
		_, err := tx.ExecContext(ctx, insertEditedWasteLineSQL,
			id, lineNo, e.line.itemID, e.line.quantity, costs[lineNo], plan.version, plan.now)
		if err != nil {
			return none, fmt.Errorf("insert line %d: %w", lineNo, err)
		}
	}
	return plan, nil
}

// wasteLinesAsSale is the waste's lines as the sale lines diffSaleLines and
// refuseArchivedSale match, with no refund and no unit price.
func wasteLinesAsSale(lines []WasteLine) []SaleLine {
	out := make([]SaleLine, 0, len(lines))
	for _, l := range lines {
		out = append(out, SaleLine{
			ID: l.ID, LineNo: l.LineNo, ItemID: l.ItemID, ItemSKU: l.ItemSKU, ItemName: l.ItemName,
			ItemUnit: l.ItemUnit, Quantity: l.Quantity, Cause: l.Cause, Version: l.Version, RemovedAt: l.RemovedAt,
			CreatedAt: l.CreatedAt, UpdatedAt: l.UpdatedAt,
		})
	}
	return out
}

// planWasteItems plans the cascade of each item whose quantity the lines
// change, add or remove, in item order, from its timeline as the waste would
// leave it, as planSaleItems does for a sale. It returns the plans without
// the waste's own lines, and what each of its changed or added lines would
// cost, by line number. Every item whose stock would go below zero or over a
// limit is refused, with a *ShortfallError or a *TimelineLimitError, joined.
func planWasteItems(
	ctx context.Context, tx *sql.Tx, waste Waste, firstNew int, changed, added, removed []saleLineEdit,
) ([]cascadePlan, map[int]int64, error) {
	byItem := map[int64][]saleChange{}
	for _, e := range changed {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], saleChange{
			Kind: kindWaste, Op: setQuantity, DocumentID: waste.ID, LineNo: int(e.stored.LineNo), Quantity: e.line.quantity,
		})
	}
	for _, e := range removed {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], saleChange{
			Kind: kindWaste, Op: removeLine, DocumentID: waste.ID, LineNo: int(e.stored.LineNo),
		})
	}
	for i, e := range added {
		byItem[e.line.itemID] = append(byItem[e.line.itemID], saleChange{
			Kind: kindWaste, Op: addLine, DocumentID: waste.ID, LineNo: firstNew + i,
			At: waste.CreatedAt.UnixMilli(), Quantity: e.line.quantity,
		})
	}
	return planWasteChanges(ctx, tx, waste.ID, byItem)
}

// planWasteChanges plans the cascade of each item in byItem, in item order,
// from its timeline with the changes made, as planSaleChanges does for a
// sale: the plans without the waste's own lines, and what each of those
// lines would cost.
func planWasteChanges(
	ctx context.Context, tx *sql.Tx, wasteID int64, byItem map[int64][]saleChange,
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

		// A changed or an added line has a cost to work out: the plan's when
		// it re-costs the line, else the one the patch left.
		for _, c := range byItem[itemID] {
			if c.Op != setQuantity && c.Op != addLine {
				continue
			}
			i := slices.IndexFunc(patched, func(r timelineRow) bool {
				return r.Kind == kindWaste && r.DocumentID == wasteID && r.LineNo == c.LineNo
			})
			if i < 0 {
				return none, map[int]int64{}, fmt.Errorf("line %d of waste %d: %w", c.LineNo, wasteID, errNoTimelineRow)
			}
			costs[c.LineNo] = patched[i].LineCost
		}
		others := []recost{}
		for _, r := range p.Recosts {
			if r.Kind == kindWaste && r.DocumentID == wasteID {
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
