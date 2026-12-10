package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

// ErrWasteVoided means a voided waste cannot be changed.
var ErrWasteVoided = errors.New("a voided waste cannot be changed")

var (
	//go:embed queries/void_waste.sql
	voidWasteSQL string
	//go:embed queries/void_waste_line.sql
	voidWasteLineSQL string
)

// Void voids the waste id, removing every live line of it, and puts its goods
// back in stock, re-costing every later sale, waste and stocktake of each item
// those lines hold, all in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoWaste; ErrStale when version is not the
// waste's current version; ErrWasteVoided; then each live line of an archived
// item, with an *ArchivedError whose Line is -1; then every item whose stock
// the void would take over a limit or below zero at a later row, with a
// *TimelineLimitError or a *ShortfallError. Refusals of one step are joined
// with errors.Join.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; they keep the cost they
// have. It records one waste.void action and re-costs the later documents; the
// voided waste's own lines are not re-costed.
func (w *Wastes) Void(ctx context.Context, who audit.Actor, id int64, version int64) (Waste, error) {
	var waste Waste
	err := db.InTx(ctx, w.db, func(tx *sql.Tx) error {
		plan, err := planWasteVoid(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.recordAs(ctx, tx, who, "waste.void"); err != nil {
			return err
		}
		waste, err = loadWaste(ctx, tx, id)
		return err
	})
	if err != nil {
		return Waste{}, fmt.Errorf("void waste: %w", err)
	}
	return waste, nil
}

// PreviewVoid works out what Void would do with the same request and writes
// nothing: it is refused as Void would be. The voided waste is not among the
// wastes it lists.
func (w *Wastes) PreviewVoid(ctx context.Context, id int64, version int64) (Preview, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste void: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planWasteVoid(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste void: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste void: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview waste void: %w", err)
	}
	return pv, nil
}

// recordAs records the action name on the planned waste at its new version and
// writes the cascade of p in tx.
func (p wasteEditPlan) recordAs(ctx context.Context, tx *sql.Tx, who audit.Actor, name string) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       name,
		Resource:   wasteResource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// planWasteVoid checks the void, works out the cascade of every item the
// waste's live lines hold and writes the voided rows of the waste in tx. It
// records nothing and leaves stock alone.
func planWasteVoid(ctx context.Context, tx *sql.Tx, id int64, version int64) (wasteEditPlan, error) {
	none := wasteEditPlan{plans: []cascadePlan{}}
	current, err := loadWaste(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if version != current.Version {
		return none, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return none, ErrWasteVoided
	}
	// A void is an edit that leaves no line.
	_, _, removed := diffSaleLines(wasteLinesAsSale(current.Lines), []saleLineToStore{})
	if err := refuseArchivedSale(ctx, tx, []saleLineEdit{}, []saleLineEdit{}, removed); err != nil {
		return none, err
	}

	// The cascade is planned before the rows are removed, as the timeline
	// holds only live lines.
	byItem := map[int64][]saleChange{}
	for _, e := range removed {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID],
			saleChange{Kind: kindWaste, Op: removeLine, DocumentID: id, LineNo: int(e.stored.LineNo)})
	}
	plans, _, err := planWasteChanges(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}

	plan := wasteEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(), plans: plans}
	if err := execGuarded(ctx, tx, "void waste", voidWasteSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), voidWasteLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	return plan, nil
}
