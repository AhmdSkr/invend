package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/void_purchase.sql
	voidPurchaseSQL string
	//go:embed queries/void_purchase_line.sql
	voidPurchaseLineSQL string
)

// Void voids the purchase id, removing every live line of it, and re-costs
// every later sale of each item those lines hold, all in one transaction: a
// refusal writes nothing.
//
// It is refused in this order: ErrNoPurchase; ErrStale when version is not
// the purchase's current version; ErrVoided when it is voided already; then
// each live line of an archived item, with an *ArchivedError whose Line is
// -1; then every item whose stock the void would take below zero or over a
// limit, with a *ShortfallError or a *TimelineLimitError. Refusals of one
// step are joined with errors.Join.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; it records one
// purchase.void action.
func (s *Purchases) Void(ctx context.Context, who audit.Actor, id int64, version int64) (Purchase, error) {
	var p Purchase
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planVoid(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.record(ctx, tx, who, "purchase.void"); err != nil {
			return err
		}
		p, err = load(ctx, tx, id)
		return err
	})
	if err != nil {
		return Purchase{}, fmt.Errorf("void purchase: %w", err)
	}
	return p, nil
}

// PreviewVoid works out what Void would do with the same request and writes
// nothing: it is refused as Void would be.
func (s *Purchases) PreviewVoid(ctx context.Context, id int64, version int64) (Preview, error) {
	pv, err := s.preview(ctx, func(tx *sql.Tx) (editPlan, error) { return planVoid(ctx, tx, id, version) })
	if err != nil {
		return Preview{}, fmt.Errorf("preview purchase void: %w", err)
	}
	return pv, nil
}

// planVoid checks the void, writes the purchase's voided rows in tx and plans
// the cascade of every item its live lines hold. It records nothing and
// leaves sales and stock alone.
func planVoid(ctx context.Context, tx *sql.Tx, id int64, version int64) (editPlan, error) {
	none := editPlan{plans: []cascadePlan{}}
	current, err := loadCurrent(ctx, tx, id, version)
	if err != nil {
		return none, err
	}
	// A void is an edit that leaves no line.
	_, _, removed := diffLines(current.Lines, []lineToStore{})
	if err := refuseArchived(ctx, tx, []lineEdit{}, []lineEdit{}, removed); err != nil {
		return none, err
	}

	plan := editPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli()}
	if err := execOne(ctx, tx, "void purchase", voidPurchaseSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range removed {
		err := execOne(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), voidPurchaseLineSQL,
			plan.now, plan.version, id, e.stored.LineNo)
		if err != nil {
			return none, err
		}
	}

	plan.plans, err = planItems(ctx, tx, removed)
	if err != nil {
		return none, err
	}
	return plan, nil
}
