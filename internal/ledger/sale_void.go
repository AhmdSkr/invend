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
	//go:embed queries/void_sale.sql
	voidSaleSQL string
	//go:embed queries/void_sale_line.sql
	voidSaleLineSQL string
)

// Void voids the sale id, removing every live line of it, and puts its goods
// back in stock at its date, re-costing every later sale of each item those
// lines hold, all in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoSale; ErrStale when version is not the
// sale's current version; ErrSaleVoided; then each live line of an archived
// item, with an *ArchivedError whose Line is -1; then every item whose stock
// the void would take over a limit, with a *TimelineLimitError (or a
// *ShortfallError). Refusals of one step are joined with errors.Join.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; they keep the cost they
// have. It records one sale.void action and re-costs the later sales; the
// voided sale's own lines are not re-costed.
func (s *Sales) Void(ctx context.Context, who audit.Actor, id int64, version int64) (Sale, error) {
	var sale Sale
	err := db.InTx(ctx, s.db, func(tx *sql.Tx) error {
		plan, err := planSaleVoid(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := plan.recordVoid(ctx, tx, who); err != nil {
			return err
		}
		sale, err = loadSale(ctx, tx, id)
		return err
	})
	if err != nil {
		return Sale{}, fmt.Errorf("void sale: %w", err)
	}
	return sale, nil
}

// PreviewVoid works out what Void would do with the same request and writes
// nothing: it is refused as Void would be. The voided sale is not among the
// sales it lists.
func (s *Sales) PreviewVoid(ctx context.Context, id int64, version int64) (Preview, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale void: %w", err)
	}
	defer tx.Rollback() // the preview's writes are never kept
	plan, err := planSaleVoid(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale void: %w", err)
	}
	pv, err := readPreview(ctx, tx, plan.plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview sale void: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview sale void: %w", err)
	}
	return pv, nil
}

// recordVoid records the sale.void action on the planned sale at its new
// version and writes the cascade of p in tx.
func (p saleEditPlan) recordVoid(ctx context.Context, tx *sql.Tx, who audit.Actor) error {
	rec, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "sale.void",
		Resource:   saleResource,
		ResourceID: p.id,
		Version:    &p.version,
	})
	if err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// planSaleVoid checks the void, works out the cascade of every item the
// sale's live lines hold and writes the sale's voided rows in tx. It records
// nothing and leaves stock alone.
func planSaleVoid(ctx context.Context, tx *sql.Tx, id int64, version int64) (saleEditPlan, error) {
	none := saleEditPlan{plans: []cascadePlan{}}
	current, err := loadSale(ctx, tx, id)
	if err != nil {
		return none, err
	}
	if version != current.Version {
		return none, ErrStale
	}
	if !current.VoidedAt.IsZero() {
		return none, ErrSaleVoided
	}
	// A void is an edit that leaves no line.
	_, _, removed := diffSaleLines(current.Lines, []saleLineToStore{})
	if err := refuseArchivedSale(ctx, tx, []saleLineEdit{}, []saleLineEdit{}, removed); err != nil {
		return none, err
	}

	plan := saleEditPlan{isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli()}
	// The cascade is planned before the lines are removed, as the timeline
	// holds only live lines and the patch takes this sale's out of it.
	plan.plans, _, err = planSaleItems(ctx, tx, current, 0, []saleLineEdit{}, []saleLineEdit{}, removed)
	if err != nil {
		return none, err
	}

	if err := execGuarded(ctx, tx, "void sale", voidSaleSQL, plan.now, plan.version, id); err != nil {
		return none, err
	}
	for _, e := range removed {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d", e.stored.LineNo), voidSaleLineSQL,
			plan.now, plan.version, id, e.stored.LineNo, e.stored.Version)
		if err != nil {
			return none, err
		}
	}
	return plan, nil
}
