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
	//go:embed queries/sale_live_refunds.sql
	saleLiveRefundsSQL string
)

// The effects a sale's void or restore records on each refund it voids or
// restores with it, with the version of the refund it made.
const (
	refundVoidedEffect   = "refund.voided"
	refundRestoredEffect = "refund.restored"
)

// Void voids the sale id, removing every live line of it, and puts its goods
// back in stock at its date, re-costing every later sale of each item those
// lines hold, all in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoSale; ErrStale when version is not the
// sale's current version; ErrSaleVoided; then each live line of an archived
// item, with an *ArchivedError whose Line is -1; then every item whose stock
// the void would take over a limit, with a *TimelineLimitError (or a
// *ShortfallError). Refusals of one step are joined with errors.Join. The
// replay takes out the sale's lines and the rows of its live refunds
// together, so stock is checked on the net of both.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; they keep the cost they
// have and what of them is refunded. Every live refund of the sale is voided
// with it: its header and every live line get one new version, one above its
// current one, and the lines are removed with the cause void; the sale gets no
// other version for them. It records one sale.void action, a refund.voided
// effect for each refund's new version, and re-costs the later sales; the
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
// sales it lists; the refunds it would void are, oldest first.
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
	for _, r := range plan.refunds {
		pv.Refunds = append(pv.Refunds, r.id)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview sale void: %w", err)
	}
	return pv, nil
}

// recordVoid records the sale.void action on the planned sale at its new
// version, with a refund.voided effect for each refund voided with it, and
// writes the cascade of p in tx.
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
	if err := recordRefundEffects(ctx, tx, rec, refundVoidedEffect, p.refunds); err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// recordRefundEffects records effect on rec for each of refunds, at the
// version it was written at, in order.
func recordRefundEffects(ctx context.Context, tx *sql.Tx, rec *audit.Recorded, effect string, refunds []refundRows) error {
	for _, r := range refunds {
		err := rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
			Effect: effect, Resource: refundResource, ResourceID: r.id, Version: r.version,
		})
		if err != nil {
			return fmt.Errorf("record %s of refund %d: %w", effect, r.id, err)
		}
	}
	return nil
}

// planSaleVoid checks the void, works out the cascade of every item the
// sale's live lines hold, with the rows of its live refunds taken out too,
// and writes the voided rows of the sale and of those refunds in tx. It
// records nothing and leaves stock alone.
func planSaleVoid(ctx context.Context, tx *sql.Tx, id int64, version int64) (saleEditPlan, error) {
	none := saleEditPlan{plans: []cascadePlan{}, refunds: []refundRows{}}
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

	// The cascade is planned before the rows are removed, as the timeline
	// holds only live lines. The patch takes the sale's rows and its refunds'
	// out of it together, so that no refund row is left without its sale row.
	byItem := map[int64][]saleChange{}
	for _, e := range removed {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID],
			saleChange{Op: removeLine, DocumentID: id, LineNo: int(e.stored.LineNo)})
	}
	refunds, err := loadLiveRefunds(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}
	plans, _, err := planSaleChanges(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}

	plan := saleEditPlan{
		isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(), plans: plans, refunds: refunds,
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
	for _, r := range refunds {
		if err := voidRefundRows(ctx, tx, r, plan.now); err != nil {
			return none, err
		}
	}
	return plan, nil
}

// loadLiveRefunds reads every live refund of the sale saleID with its live
// lines, in one statement, adds to byItem the change that removes each such
// line's row, and returns the refunds, oldest first, each at one version
// above its current one.
func loadLiveRefunds(ctx context.Context, tx *sql.Tx, saleID int64, byItem map[int64][]saleChange) ([]refundRows, error) {
	rows, err := tx.QueryContext(ctx, saleLiveRefundsSQL, saleID)
	if err != nil {
		return []refundRows{}, fmt.Errorf("read refunds of sale %d: %w", saleID, err)
	}
	defer rows.Close()
	refunds := []refundRows{}
	for rows.Next() {
		var id, version int64
		var lineNo, itemID sql.NullInt64
		if err := rows.Scan(&id, &version, &lineNo, &itemID); err != nil {
			return []refundRows{}, fmt.Errorf("read refunds of sale %d: %w", saleID, err)
		}
		if n := len(refunds); n == 0 || refunds[n-1].id != id {
			refunds = append(refunds, refundRows{id: id, version: version + 1, lineNos: []int64{}})
		}
		if !lineNo.Valid {
			continue // a live refund with no live line
		}
		r := &refunds[len(refunds)-1]
		r.lineNos = append(r.lineNos, lineNo.Int64)
		// Line numbers are at most maxLines, so they fit an int.
		byItem[itemID.Int64] = append(byItem[itemID.Int64],
			saleChange{Op: removeRefund, DocumentID: id, LineNo: int(lineNo.Int64)})
	}
	if err := rows.Err(); err != nil {
		return []refundRows{}, fmt.Errorf("read refunds of sale %d: %w", saleID, err)
	}
	return refunds, nil
}
