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

// ErrStocktakeNotVoided means a stocktake that is not voided cannot be
// restored.
var ErrStocktakeNotVoided = errors.New("only a voided stocktake can be restored")

var (
	//go:embed queries/restore_stocktake.sql
	restoreStocktakeSQL string
	//go:embed queries/restore_stocktake_line.sql
	restoreStocktakeLineSQL string
)

// Restore restores the voided stocktake id, putting back every line its void
// removed and its effect on stock at its date, and re-costs every later sale,
// waste and stocktake of each item those lines hold, all in one transaction: a
// refusal writes nothing.
//
// It is refused in this order: ErrNoStocktake; ErrStale when version is not
// the stocktake's current version; ErrStocktakeNotVoided; then each line to
// restore of an archived item, with an *ArchivedError whose Line is -1; then
// every item whose stock the restore would take below zero or over a limit,
// with a *ShortfallError or a *TimelineLimitError, joined, and an item whose
// restored uncosted line would find units with no stock before them, with a
// *NoAverageError.
//
// The header and every line the void removed get one new version, one above
// the current one, and the lines are restored with the cause restore; a line
// an edit removed stays removed. A restored line comes back as the void held
// it, with the same counted number, expected number and typed unit cost, and
// takes the cost the replay gives it at the stocktake's place in the ledger,
// never the cost it had; a line with a typed unit cost costs its units at it.
// The expected number is stored and never checked again: what a line changed,
// counted less expected, stays what it was. The stocktake's date stays. It
// records one stocktake.restore action and re-costs the later documents.
func (s *Stocktakes) Restore(ctx context.Context, who audit.Actor, id int64, version int64) (Stocktake, error) {
	var stocktake Stocktake
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planStocktakeRestore(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.recordAs(ctx, tx, who, "stocktake.restore"); err != nil {
			return err
		}
		stocktake, err = loadStocktake(ctx, tx, id)
		return err
	})
	if err != nil {
		return Stocktake{}, fmt.Errorf("restore stocktake: %w", err)
	}
	return stocktake, nil
}

// PreviewRestore works out what Restore would do with the same request and
// writes nothing: it is refused as Restore would be. The restored stocktake is
// not among the stocktakes it lists, and the stocktakes it lists carry no cost.
func (s *Stocktakes) PreviewRestore(ctx context.Context, id int64, version int64) (Preview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake restore: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planStocktakeRestore(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake restore: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake restore: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview stocktake restore: %w", err)
	}
	return pv, nil
}

// planStocktakeRestore checks the restore, works out what each restored line
// costs on the timeline with the lines its void removed put back, and writes
// the restored rows of the stocktake in tx. It records nothing and leaves stock
// alone.
func planStocktakeRestore(ctx context.Context, tx *sql.Tx, id int64, version int64) (stocktakeEditPlan, error) {
	none := stocktakeEditPlan{plans: []cascadePlan{}}
	current, err := loadStocktake(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if version != current.Version {
		return none, ErrStale
	}
	if current.VoidedAt.IsZero() {
		return none, ErrStocktakeNotVoided
	}
	restored := linesOf(current.Lines, func(l StocktakeLine) bool { return !l.RemovedAt.IsZero() && l.Cause == "void" })
	err = refuseArchivedSale(ctx, tx, []saleLineEdit{}, []saleLineEdit{}, stocktakeEditsAsSale(restored))
	if err != nil {
		return none, err
	}
	cur, _, err := readCurrency(ctx, tx)
	if err != nil {
		return none, err
	}

	// The timeline holds only live lines, so each restored line with a change
	// is added at the stocktake's date, under its own number.
	at := current.CreatedAt.UnixMilli()
	byItem := map[int64][]saleChange{}
	for _, e := range restored {
		change := e.stored.Change
		if change == 0 {
			continue
		}
		c := saleChange{
			Kind: kindStocktake, Op: addLine, DocumentID: id, LineNo: int(e.stored.LineNo), At: at,
			Quantity: magnitude(change), Up: change > 0,
		}
		if e.stored.UnitCost != "" {
			unitCost, err := cur.Parse(e.stored.UnitCost)
			if err != nil {
				return none, fmt.Errorf("read unit cost of line %d: %w", e.stored.LineNo, err)
			}
			c.UnitCost, c.Typed = unitCost, true
		}
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], c)
	}
	plans, costs, err := planStocktakeChanges(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}

	plan := stocktakeEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(), plans: plans}
	if err := execGuarded(ctx, tx, "restore stocktake", restoreStocktakeSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range restored {
		err := execGuarded(ctx, tx, fmt.Sprintf("restore line %d", e.stored.LineNo), restoreStocktakeLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version, costs[int(e.stored.LineNo)])
		if err != nil {
			return none, err
		}
	}
	return plan, nil
}
