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
	//go:embed queries/sale_voided_refunds.sql
	saleVoidedRefundsSQL string
	//go:embed queries/restore_refund.sql
	restoreRefundSQL string
	//go:embed queries/restore_refund_line.sql
	restoreRefundLineSQL string
)

// rowQuerier is what reads rows: the database or a transaction.
type rowQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// RefundsVoidedWithSale lists the IDs of the refunds the current void of the
// sale id voided with it, oldest first, as that void's refund.voided effects
// name them. It is empty while the sale is live and for a void that voided no
// refund. A refund voided on its own is never among them.
func (s *Sales) RefundsVoidedWithSale(ctx context.Context, id int64) ([]int64, error) {
	refunds, err := loadVoidedRefunds(ctx, s.db, id, map[int64][]saleChange{})
	if err != nil {
		return []int64{}, err
	}
	ids := make([]int64, 0, len(refunds))
	for _, r := range refunds {
		ids = append(ids, r.id)
	}
	return ids, nil
}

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
// with errors.Join. The replay puts back the sale's lines and the rows of the
// refunds its void voided together, so stock is checked on the net of both.
//
// The header and every line the void removed get one new version, one above
// the current one, and the lines are restored with the cause restore; a line
// an edit removed stays removed. A restored line takes the cost the replay
// gives it at the sale's place in the ledger, never the cost it had. Every
// refund the sale's void voided with it, as that void's refund.voided effects
// name, is restored with it: its header and every line the void removed get
// one new version, one above its current one, and the lines are restored with
// the cause restore; its date stays. A refund voided on its own stays voided,
// and the sale gets no other version for them. It records one sale.restore
// action, a refund.restored effect for each refund's new version, and
// re-costs the later sales.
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
// among the sales it lists; the refunds it would restore are, oldest first.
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
	for _, r := range plan.refunds {
		pv.Refunds = append(pv.Refunds, r.id)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview sale restore: %w", err)
	}
	return pv, nil
}

// recordRestore records the sale.restore action on the planned sale at its
// new version, with a refund.restored effect for each refund restored with
// it, and writes the cascade of p in tx.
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
	if err := recordRefundEffects(ctx, tx, rec, refundRestoredEffect, p.refunds); err != nil {
		return err
	}
	return applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: p.now}, p.plans)
}

// planSaleRestore checks the restore, works out what each restored line
// costs on the timeline with the lines and the rows of the refunds its void
// voided put back, and writes the restored rows of the sale and of those
// refunds in tx. It records nothing and leaves stock alone.
func planSaleRestore(ctx context.Context, tx *sql.Tx, id int64, version int64) (saleEditPlan, error) {
	none := saleEditPlan{plans: []cascadePlan{}, refunds: []refundRows{}}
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
	// the sale's date, each under its own number, and then the refunds' rows,
	// each of which needs its sale row, at their dates.
	byItem := map[int64][]saleChange{}
	for _, e := range restored {
		byItem[e.stored.ItemID] = append(byItem[e.stored.ItemID], saleChange{
			Op: addLine, DocumentID: id, LineNo: int(e.stored.LineNo),
			At: current.CreatedAt.UnixMilli(), Quantity: e.stored.Quantity,
		})
	}
	refunds, err := loadVoidedRefunds(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}
	plans, costs, err := planSaleChanges(ctx, tx, id, byItem)
	if err != nil {
		return none, err
	}

	plan := saleEditPlan{
		isChanged: true, id: id, version: current.Version + 1, now: time.Now().UnixMilli(), plans: plans, refunds: refunds,
	}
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
	for _, r := range refunds {
		if err := restoreRefundRows(ctx, tx, r, plan.now); err != nil {
			return none, err
		}
	}
	return plan, nil
}

// loadVoidedRefunds reads every refund the latest void of the sale saleID
// voided with it, with the lines that void removed, in one statement, adds to
// byItem the change that puts back each such line's row at its refund's date,
// and returns the refunds, oldest first, each at one version above its
// current one.
func loadVoidedRefunds(ctx context.Context, q rowQuerier, saleID int64, byItem map[int64][]saleChange) ([]refundRows, error) {
	rows, err := q.QueryContext(ctx, saleVoidedRefundsSQL, saleID)
	if err != nil {
		return []refundRows{}, fmt.Errorf("read voided refunds of sale %d: %w", saleID, err)
	}
	defer rows.Close()
	refunds := []refundRows{}
	for rows.Next() {
		var id, version, at int64
		var lineNo, itemID, quantity, saleLineNo sql.NullInt64
		if err := rows.Scan(&id, &version, &at, &lineNo, &itemID, &quantity, &saleLineNo); err != nil {
			return []refundRows{}, fmt.Errorf("read voided refunds of sale %d: %w", saleID, err)
		}
		if n := len(refunds); n == 0 || refunds[n-1].id != id {
			refunds = append(refunds, refundRows{id: id, version: version + 1, lineNos: []int64{}})
		}
		if !lineNo.Valid {
			continue // a refund with no line its void removed
		}
		r := &refunds[len(refunds)-1]
		r.lineNos = append(r.lineNos, lineNo.Int64)
		// Line numbers are at most maxLines, so they fit an int.
		byItem[itemID.Int64] = append(byItem[itemID.Int64], saleChange{
			Op: addRefund, DocumentID: saleID, LineNo: int(saleLineNo.Int64), At: at, Quantity: quantity.Int64,
			RefundID: id, RefundLineNo: int(lineNo.Int64),
		})
	}
	if err := rows.Err(); err != nil {
		return []refundRows{}, fmt.Errorf("read voided refunds of sale %d: %w", saleID, err)
	}
	return refunds, nil
}

// restoreRefundRows clears the void of the header of the refund r names and
// restores each of its lines r names with the cause restore, all at r's
// version, at now, in tx. Its date stays and its sale is left alone.
func restoreRefundRows(ctx context.Context, tx *sql.Tx, r refundRows, now int64) error {
	if err := execGuarded(ctx, tx, fmt.Sprintf("restore refund %d", r.id), restoreRefundSQL, now, r.version, r.id); err != nil {
		return err
	}
	for _, lineNo := range r.lineNos {
		err := execGuarded(ctx, tx, fmt.Sprintf("restore line %d of refund %d", lineNo, r.id), restoreRefundLineSQL,
			now, r.version, r.id, lineNo)
		if err != nil {
			return err
		}
	}
	return nil
}
