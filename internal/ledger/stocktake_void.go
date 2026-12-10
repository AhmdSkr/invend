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

// ErrStocktakeVoided means a voided stocktake cannot be changed.
var ErrStocktakeVoided = errors.New("a voided stocktake cannot be changed")

var (
	//go:embed queries/void_stocktake.sql
	voidStocktakeSQL string
	//go:embed queries/void_stocktake_line.sql
	voidStocktakeLineSQL string
)

// Void voids the stocktake id, removing every live line of it, and takes the
// effect of its lines out of stock, re-costing every later sale, waste and
// stocktake of each item those lines hold, all in one transaction: a refusal
// writes nothing.
//
// It is refused in this order: ErrNoStocktake; ErrStale when version is not
// the stocktake's current version; ErrStocktakeVoided; then each live line of
// an archived item, with an *ArchivedError whose Line is -1; then every item
// whose stock the void would take over a limit or below zero at a later row,
// with a *TimelineLimitError or a *ShortfallError, joined, and an item whose
// later uncosted stocktake line would find units with no stock before them,
// with a *NoAverageError.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; they keep the cost they
// have. It records one stocktake.void action and re-costs the later
// documents; a typed stocktake line is never re-costed, and the voided
// stocktake's own lines are not re-costed.
func (s *Stocktakes) Void(ctx context.Context, who audit.Actor, id int64, version int64) (Stocktake, error) {
	var stocktake Stocktake
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planStocktakeVoid(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.recordAs(ctx, tx, who, "stocktake.void"); err != nil {
			return err
		}
		stocktake, err = loadStocktake(ctx, tx, id)
		return err
	})
	if err != nil {
		return Stocktake{}, fmt.Errorf("void stocktake: %w", err)
	}
	return stocktake, nil
}

// PreviewVoid works out what Void would do with the same request and writes
// nothing: it is refused as Void would be. The voided stocktake is not among
// the stocktakes it lists, and the stocktakes it lists carry no cost.
func (s *Stocktakes) PreviewVoid(ctx context.Context, id int64, version int64) (Preview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake void: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planStocktakeVoid(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake void: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview stocktake void: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview stocktake void: %w", err)
	}
	return pv, nil
}

// recordAs records the action name on the planned stocktake at its new version
// and writes the cascade of p in tx.
func (p stocktakeEditPlan) recordAs(ctx context.Context, tx *sql.Tx, who audit.Actor, name string) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       name,
		Resource:   stocktakeResource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// linesOf is the stocktake's lines for which keep is true, as line edits with
// no request index, in line order.
func linesOf(lines []StocktakeLine, keep func(StocktakeLine) bool) []stocktakeLineEdit {
	out := []stocktakeLineEdit{}
	for _, l := range lines {
		if keep(l) {
			out = append(out, stocktakeLineEdit{stored: l, index: -1, line: stocktakeLineToStore{itemID: l.ItemID}})
		}
	}
	return out
}

// planStocktakeVoid checks the void, works out the cascade of every item the
// stocktake's live lines hold and writes the voided rows of the stocktake in
// tx. It records nothing and leaves stock alone.
func planStocktakeVoid(ctx context.Context, tx *sql.Tx, id int64, version int64) (stocktakeEditPlan, error) {
	none := stocktakeEditPlan{plans: []cascadePlan{}}
	current, err := loadStocktake(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if version != current.Version {
		return none, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return none, ErrStocktakeVoided
	}
	removed := linesOf(current.Lines, func(l StocktakeLine) bool { return l.RemovedAt.IsZero() })
	err = refuseArchivedSale(ctx, tx, []saleLineEdit{}, []saleLineEdit{}, stocktakeEditsAsSale(removed))
	if err != nil {
		return none, err
	}

	// The cascade is planned before the rows are removed, as the timeline
	// holds only live lines. A line with no change has no row in it.
	byItem := map[int64][]saleChange{}
	for _, e := range removed {
		if e.stored.Change == 0 {
			continue
		}
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID],
			saleChange{Kind: kindStocktake, Op: removeLine, DocumentID: id, LineNo: int(e.stored.LineNo)})
	}
	plans, _, err := planStocktakeChanges(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}

	plan := stocktakeEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(), plans: plans}
	if err := execGuarded(ctx, tx, "void stocktake", voidStocktakeSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), voidStocktakeLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	return plan, nil
}
