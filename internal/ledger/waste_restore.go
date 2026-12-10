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

// ErrWasteNotVoided means a waste that is not voided cannot be restored.
var ErrWasteNotVoided = errors.New("only a voided waste can be restored")

var (
	//go:embed queries/restore_waste.sql
	restoreWasteSQL string
	//go:embed queries/restore_waste_line.sql
	restoreWasteLineSQL string
)

// Restore restores the voided waste id, putting back every line its void
// removed and taking its goods out of stock again at its date, and re-costs
// every later sale, waste and stocktake of each item those lines hold, all in
// one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoWaste; ErrStale when version is not the
// waste's current version; ErrWasteNotVoided; then each line to restore of an
// archived item, with an *ArchivedError whose Line is -1; then every item
// whose stock the restore would take below zero or over a limit, with a
// *ShortfallError or a *TimelineLimitError. Refusals of one step are joined
// with errors.Join.
//
// The header and every line the void removed get one new version, one above
// the current one, and the lines are restored with the cause restore; a line
// an edit removed stays removed. A restored line takes the cost the replay
// gives it at the waste's place in the ledger, never the cost it had. The
// waste's date stays. It records one waste.restore action and re-costs the
// later documents.
func (w *Wastes) Restore(ctx context.Context, who audit.Actor, id int64, version int64) (Waste, error) {
	var waste Waste
	err := db.InTx(ctx, w.db, func(tx *sql.Tx) error {
		plan, err := planWasteRestore(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.recordAs(ctx, tx, who, "waste.restore"); err != nil {
			return err
		}
		waste, err = loadWaste(ctx, tx, id)
		return err
	})
	if err != nil {
		return Waste{}, fmt.Errorf("restore waste: %w", err)
	}
	return waste, nil
}

// PreviewRestore works out what Restore would do with the same request and
// writes nothing: it is refused as Restore would be. The restored waste is not
// among the wastes it lists.
func (w *Wastes) PreviewRestore(ctx context.Context, id int64, version int64) (Preview, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste restore: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planWasteRestore(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste restore: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview waste restore: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview waste restore: %w", err)
	}
	return pv, nil
}

// planWasteRestore checks the restore, works out what each restored line
// costs on the timeline with the lines its void removed put back, and writes
// the restored rows of the waste in tx. It records nothing and leaves stock
// alone.
func planWasteRestore(ctx context.Context, tx *sql.Tx, id int64, version int64) (wasteEditPlan, error) {
	none := wasteEditPlan{plans: []cascadePlan{}}
	current, err := loadWaste(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if version != current.Version {
		return none, ErrStale
	}
	if current.VoidedAt.IsZero() {
		return none, ErrWasteNotVoided
	}
	restored := []saleLineEdit{}
	for _, l := range wasteLinesAsSale(current.Lines) {
		if !l.RemovedAt.IsZero() && l.Cause == "void" {
			restored = append(restored, saleLineEdit{stored: l, index: -1, line: saleLineToStore{itemID: l.ItemID}})
		}
	}
	if err := refuseArchivedSale(ctx, tx, []saleLineEdit{}, []saleLineEdit{}, restored); err != nil {
		return none, err
	}

	// The timeline holds only live lines, so each restored line is added at
	// the waste's date, under its own number.
	byItem := map[int64][]saleChange{}
	for _, e := range restored {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], saleChange{
			Kind: kindWaste, Op: addLine, DocumentID: id, LineNo: int(e.stored.LineNo),
			At: current.CreatedAt.UnixMilli(), Quantity: e.stored.Quantity,
		})
	}
	plans, costs, err := planWasteChanges(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}

	plan := wasteEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(), plans: plans}
	if err := execGuarded(ctx, tx, "restore waste", restoreWasteSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range restored {
		err := execGuarded(ctx, tx, fmt.Sprintf("restore line %d", e.stored.LineNo), restoreWasteLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version, costs[int(e.stored.LineNo)])
		if err != nil {
			return none, err
		}
	}
	return plan, nil
}
