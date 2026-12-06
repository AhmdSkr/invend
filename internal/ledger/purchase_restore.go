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

// ErrPurchaseNotVoided means a purchase that is not voided cannot be
// restored.
var ErrPurchaseNotVoided = errors.New("only a voided purchase can be restored")

var (
	//go:embed queries/restore_purchase.sql
	restorePurchaseSQL string
	//go:embed queries/restore_purchase_line.sql
	restorePurchaseLineSQL string
)

// Restore restores the voided purchase id, putting back every line its void
// removed, and re-costs every later sale of each item those lines hold, all
// in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoPurchase; ErrStale when version is not
// the purchase's current version; ErrPurchaseNotVoided; then each line to
// restore of an archived item, with an *ArchivedError whose Line is -1; then
// every item whose stock the restore would take below zero or over a limit,
// with a *ShortfallError or a *TimelineLimitError. Refusals of one step are
// joined with errors.Join.
//
// The header and every line the void removed get one new version, one above
// the current one, and the lines are restored with the cause restore; a line
// an edit removed stays removed. It records one purchase.restore action.
func (s *Purchases) Restore(ctx context.Context, who audit.Actor, id int64, version int64) (Purchase, error) {
	var p Purchase
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planRestore(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.record(ctx, tx, who, "purchase.restore"); err != nil {
			return err
		}
		p, err = load(ctx, tx, id)
		return err
	})
	if err != nil {
		return Purchase{}, fmt.Errorf("restore purchase: %w", err)
	}
	return p, nil
}

// PreviewRestore works out what Restore would do with the same request and
// writes nothing: it is refused as Restore would be.
func (s *Purchases) PreviewRestore(ctx context.Context, id int64, version int64) (Preview, error) {
	pv, err := s.preview(ctx, func(tx *sql.Tx) (editPlan, error) { return planRestore(ctx, tx, id, version) })
	if err != nil {
		return Preview{}, fmt.Errorf("preview purchase restore: %w", err)
	}
	return pv, nil
}

// planRestore checks the restore, writes the purchase's restored rows in tx
// and plans the cascade of every item its restored lines hold. It records
// nothing and leaves sales and stock alone.
func planRestore(ctx context.Context, tx *sql.Tx, id int64, version int64) (editPlan, error) {
	none := editPlan{plans: []cascadePlan{}}
	current, err := load(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if version != current.Version {
		return none, ErrStale
	}
	if current.VoidedAt.IsZero() {
		return none, ErrPurchaseNotVoided
	}
	restored := []lineEdit{}
	for _, l := range current.Lines {
		if !l.RemovedAt.IsZero() && l.Cause == "void" {
			restored = append(restored, lineEdit{stored: l, index: -1, line: lineToStore{itemID: l.ItemID}})
		}
	}
	if err := refuseArchived(ctx, tx, []lineEdit{}, []lineEdit{}, restored); err != nil {
		return none, err
	}

	plan := editPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli()}
	if err := execOne(ctx, tx, "restore purchase", restorePurchaseSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range restored {
		err := execOne(ctx, tx, fmt.Sprintf("restore line %d", e.stored.LineNo), restorePurchaseLineSQL,
			plan.now, plan.version, id, e.stored.LineNo)
		if err != nil {
			return none, err
		}
	}

	plan.plans, err = planItems(ctx, tx, restored)
	if err != nil {
		return none, err
	}
	return plan, nil
}
