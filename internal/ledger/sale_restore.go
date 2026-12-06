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

// ErrSaleNotVoided means a sale that is not voided cannot be restored.
var ErrSaleNotVoided = errors.New("only a voided sale can be restored")

var (
	//go:embed queries/restore_sale.sql
	restoreSaleSQL string
	//go:embed queries/restore_sale_line.sql
	restoreSaleLineSQL string
)

// Restore restores the voided sale id, putting back every line its void
// removed and taking its goods out of stock again at its date, and re-costs
// every later sale of each item those lines hold, all in one transaction: a
// refusal writes nothing.
//
// It is refused in this order: ErrNoSale; ErrStale when version is not the
// sale's current version; ErrSaleNotVoided; then each line to restore of an
// archived item, with an *ArchivedError whose Line is -1; then every item
// whose stock the restore would take below zero or over a limit, with a
// *ShortfallError or a *TimelineLimitError. Refusals of one step are joined
// with errors.Join.
//
// The header and every line the void removed get one new version, one above
// the current one, and the lines are restored with the cause restore; a line
// an edit removed stays removed. A restored line takes the cost the replay
// gives it at the sale's place in the ledger, never the cost it had. It
// records one sale.restore action and re-costs the later sales.
func (s *Sales) Restore(ctx context.Context, who audit.Actor, id int64, version int64) (Sale, error) {
	var sale Sale
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planSaleRestore(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.recordRestore(ctx, tx, who); err != nil {
			return err
		}
		sale, err = loadSale(ctx, tx, id)
		return err
	})
	if err != nil {
		return Sale{}, fmt.Errorf("restore sale: %w", err)
	}
	return sale, nil
}

// PreviewRestore works out what Restore would do with the same request and
// writes nothing: it is refused as Restore would be. The restored sale is not
// among the sales it lists.
func (s *Sales) PreviewRestore(ctx context.Context, id int64, version int64) (Preview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale restore: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planSaleRestore(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale restore: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale restore: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview sale restore: %w", err)
	}
	return pv, nil
}

// recordRestore records the sale.restore action on the planned sale at its
// new version and writes the cascade of p in tx.
func (p saleEditPlan) recordRestore(ctx context.Context, tx *sql.Tx, who audit.Actor) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "sale.restore",
		Resource:   saleResource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// planSaleRestore checks the restore, works out what each restored line
// costs on the timeline with the lines put back, and writes the sale's
// restored rows in tx. It records nothing and leaves stock alone.
func planSaleRestore(ctx context.Context, tx *sql.Tx, id int64, version int64) (saleEditPlan, error) {
	none := saleEditPlan{plans: []cascadePlan{}}
	current, err := loadSale(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if version != current.Version {
		return none, ErrStale
	}
	if current.VoidedAt.IsZero() {
		return none, ErrSaleNotVoided
	}
	restored := []saleLineEdit{}
	for _, l := range current.Lines {
		if !l.RemovedAt.IsZero() && l.Cause == "void" {
			restored = append(restored, saleLineEdit{stored: l, index: -1, line: saleLineToStore{itemID: l.ItemID}})
		}
	}
	if err := refuseArchivedSale(ctx, tx, []saleLineEdit{}, []saleLineEdit{}, restored); err != nil {
		return none, err
	}

	// The timeline holds only live lines, so the restored lines are added at
	// the sale's date, each under its own number.
	byItem := map[int64][]saleChange{}
	for _, e := range restored {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], saleChange{
			Op: addLine, DocumentID: id, LineNo: int(e.stored.LineNo),
			At: current.CreatedAt.UnixMilli(), Quantity: e.stored.Quantity,
		})
	}
	plans, costs, err := planSaleChanges(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}

	plan := saleEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(), plans: plans}
	if err := execGuarded(ctx, tx, "restore sale", restoreSaleSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range restored {
		err := execGuarded(ctx, tx, fmt.Sprintf("restore line %d", e.stored.LineNo), restoreSaleLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version, costs[int(e.stored.LineNo)])
		if err != nil {
			return none, err
		}
	}
	return plan, nil
}
