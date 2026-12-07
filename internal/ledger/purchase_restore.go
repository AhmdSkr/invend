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
	//go:embed queries/purchase_voided_returns.sql
	purchaseVoidedReturnsSQL string
	//go:embed queries/restore_purchase_return.sql
	restorePurchaseReturnSQL string
	//go:embed queries/restore_purchase_return_line.sql
	restorePurchaseReturnLineSQL string
)

// ReturnsVoidedWithPurchase lists the IDs of the returns the current void of
// the purchase id voided with it, oldest first, as that void's return.voided
// effects name them. It is empty while the purchase is live and for a void
// that voided no return. A return voided on its own is never among them.
func (s *Purchases) ReturnsVoidedWithPurchase(ctx context.Context, id int64) ([]int64, error) {
	returns, err := scanReturnRows(ctx, s.db, purchaseVoidedReturnsSQL, id)
	if err != nil {
		return []int64{}, err
	}
	ids := make([]int64, 0, len(returns))
	for _, r := range returns {
		ids = append(ids, r.id)
	}
	return ids, nil
}

// Restore restores the voided purchase id, putting back every line its void
// removed, and re-costs every later sale of each item those lines hold, all
// in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoPurchase; ErrStale when version is not
// the purchase's current version; ErrPurchaseNotVoided; then each line to
// restore of an archived item, with an *ArchivedError whose Line is -1; then
// every item whose stock the restore would take below zero or over a limit,
// with a *ShortfallError or a *TimelineLimitError. Refusals of one step are
// joined with errors.Join. The lines and the returns the void voided come
// back together, so each line comes back at its quantity less those returns,
// and stock is checked on that net.
//
// The header and every line the void removed get one new version, one above
// the current one, and the lines are restored with the cause restore; a line
// an edit removed stays removed, and every line keeps what of it is returned.
// Every return the purchase's void voided with it, as that void's
// return.voided effects name, is restored with it: its header and every line
// the void removed get one new version, one above its current one, and the
// lines are restored with the cause restore; its date stays. A return voided
// on its own stays voided, and the purchase gets no other version for them.
// It records one purchase.restore action and a return.restored effect for
// each return's new version.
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
// writes nothing: it is refused as Restore would be. It names the returns it
// would restore, oldest first.
func (s *Purchases) PreviewRestore(ctx context.Context, id int64, version int64) (Preview, error) {
	pv, err := s.preview(ctx, func(tx *sql.Tx) (editPlan, error) { return planRestore(ctx, tx, id, version) })
	if err != nil {
		return Preview{}, fmt.Errorf("preview purchase restore: %w", err)
	}
	return pv, nil
}

// planRestore checks the restore, writes the restored rows of the purchase
// and of the returns its void voided in tx and plans the cascade of every
// item its restored lines hold. It records nothing and leaves sales and stock
// alone.
func planRestore(ctx context.Context, tx *sql.Tx, id int64, version int64) (editPlan, error) {
	none := editPlan{plans: []cascadePlan{}, returns: []returnRows{}}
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
	returns, err := scanReturnRows(ctx, tx, purchaseVoidedReturnsSQL, id)
	if err != nil {
		return none, err
	}

	plan := editPlan{
		isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(),
		returns: returns, returnEffect: returnRestoredEffect,
	}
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
	for _, r := range returns {
		if err := restorePurchaseReturnRows(ctx, tx, r, plan.now); err != nil {
			return none, err
		}
	}

	// The timeline is read as tx now holds it, with the lines and the
	// returns back, so each line comes back at its net.
	plan.plans, err = planItems(ctx, tx, restored)
	if err != nil {
		return none, err
	}
	return plan, nil
}

// restorePurchaseReturnRows clears the void of the header of the return r
// names and restores each of its lines r names with the cause restore, all
// at r's version, at now, in tx. Its date stays and its purchase is left
// alone.
func restorePurchaseReturnRows(ctx context.Context, tx *sql.Tx, r returnRows, now int64) error {
	err := execGuarded(ctx, tx, fmt.Sprintf("restore return %d", r.id), restorePurchaseReturnSQL, now, r.version, r.id)
	if err != nil {
		return err
	}
	for _, lineNo := range r.lineNos {
		err := execGuarded(ctx, tx, fmt.Sprintf("restore line %d of return %d", lineNo, r.id), restorePurchaseReturnLineSQL,
			now, r.version, r.id, lineNo)
		if err != nil {
			return err
		}
	}
	return nil
}
