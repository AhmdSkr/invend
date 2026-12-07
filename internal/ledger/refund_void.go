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
	//go:embed queries/void_refund.sql
	voidRefundSQL string
	//go:embed queries/void_refund_line.sql
	voidRefundLineSQL string
)

// Void voids the refund id, removing every live line of it, and takes its
// goods back out of stock at its date, re-costing every later sale of each
// item those lines hold, all in one transaction: a refusal writes nothing.
//
// It is refused in this order: ErrNoRefund; ErrStale when version is not the
// refund's current version; ErrRefundVoided; then each live line of an
// archived item, with an *ArchivedError whose Line is -1; then every item
// whose stock the void would take below zero, as when units it brought back
// were sold again, or over a limit, with a *ShortfallError or a
// *TimelineLimitError. Refusals of one step are joined with errors.Join.
//
// The header and every live line get one new version, one above the current
// one, and the lines are removed with the cause void; they keep their
// quantity and their sale line. The sale gets one new version, as Create
// describes, which its header and each line the refund held take. It records
// one refund.void action, a sale.refunded effect for the sale's new version,
// and re-costs the later sales.
func (r *Refunds) Void(ctx context.Context, who audit.Actor, id, version int64) (Refund, error) {
	var refund Refund
	err := db.InTx(ctx, r.db, func(tx *sql.Tx) error {
		current, err := loadCurrentRefund(ctx, tx, id, version)
		if err != nil {
			return err
		}
		e, err := planRefundVoid(ctx, tx, current)
		if err != nil {
			return err
		}
		plans, err := planRefundItems(ctx, tx, e.changes())
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		newVersion := current.Version + 1
		rec, err := audit.Record(ctx, tx, who, audit.Action{
			Name:       "refund.void",
			Resource:   refundResource,
			ResourceID: id,
			Version:    &newVersion,
		})
		if err != nil {
			return err
		}
		if err := recordRefundVoid(ctx, tx, rec, e, now); err != nil {
			return err
		}
		if err := applyCascade(ctx, tx, cascadeAction{Rec: rec, Now: now}, plans); err != nil {
			return err
		}
		refund, err = loadRefund(ctx, tx, id)
		return err
	})
	if err != nil {
		return Refund{}, fmt.Errorf("void refund: %w", err)
	}
	return refund, nil
}

// PreviewVoid works out what Void would do with the same request and writes
// nothing: it is refused as Void would be.
func (r *Refunds) PreviewVoid(ctx context.Context, id, version int64) (Preview, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund void: %w", err)
	}
	defer tx.Rollback() // a preview writes nothing
	current, err := loadCurrentRefund(ctx, tx, id, version)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund void: %w", err)
	}
	e, err := planRefundVoid(ctx, tx, current)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund void: %w", err)
	}
	plans, err := planRefundItems(ctx, tx, e.changes())
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund void: %w", err)
	}
	pv, err := readPreview(ctx, tx, plans)
	if err != nil {
		return Preview{}, fmt.Errorf("preview refund void: %w", err)
	}
	if err := tx.Rollback(); err != nil {
		return Preview{}, fmt.Errorf("preview refund void: %w", err)
	}
	return pv, nil
}

// planRefundVoid reads the sale of current, a live refund, and works out its
// void as an edit that removes every live line, refusing each line of an
// archived item with an *ArchivedError whose Line is -1, joined. It writes
// nothing and plans no cascade: the edit's changes are what the void does to
// the timelines of its items, so a caller planning one refund's void plans
// them alone, and one voiding more than the refund plans them together with
// its own. recordRefundVoid writes the void.
func planRefundVoid(ctx context.Context, tx *sql.Tx, current Refund) (refundEdit, error) {
	sale, err := loadSale(ctx, tx, current.SaleID)
	if err != nil {
		return refundEdit{}, err
	}
	// A void is an edit that leaves no line.
	e := refundEdit{isChanged: true, current: current, sale: sale, note: current.Note}
	e.changed, e.added, e.removed = diffRefundLines(current, sale, []refundLineToStore{})
	if err := refuseArchivedRefund(ctx, tx, sale.ID, e.removed); err != nil {
		return refundEdit{}, err
	}
	return e, nil
}

// refundRows names the rows of one refund that a void or a restore writes:
// the refund's ID, the version they take, one above its current one, and the
// numbers of its lines.
type refundRows struct {
	id      int64
	version int64
	lineNos []int64
}

// recordRefundVoid writes the void planned in e, at now, in tx: the refund's
// rows are voided as voidRefundRows describes, at one version above its
// current one, and its sale gets a new version with the refunded count of
// each of those lines worked out again, recorded as a sale.refunded effect of
// rec. It records no action and writes no cascade, so that the caller records
// the action the void is part of and writes the cascade it planned.
func recordRefundVoid(ctx context.Context, tx *sql.Tx, rec *audit.Recorded, e refundEdit, now int64) error {
	rows := refundRows{id: e.current.ID, version: e.current.Version + 1, lineNos: make([]int64, 0, len(e.removed))}
	for _, l := range e.removed {
		rows.lineNos = append(rows.lineNos, l.stored.LineNo)
	}
	if err := voidRefundRows(ctx, tx, rows, now); err != nil {
		return err
	}

	saleVersion, err := writeRefundedSale(ctx, tx, e.sale, e.removed, now)
	if err != nil {
		return err
	}
	if len(e.removed) == 0 {
		return nil
	}
	err = rec.VersionedEffect(ctx, tx, audit.VersionedEffect{
		Effect: refundedEffect, Resource: saleResource, ResourceID: e.sale.ID, Version: saleVersion,
	})
	if err != nil {
		return fmt.Errorf("record refund of sale %d: %w", e.sale.ID, err)
	}
	return nil
}

// voidRefundRows voids the header of the refund r names and removes each of
// its lines r names with the cause void, all at r's version, at now, in tx.
// It leaves the refund's sale alone.
func voidRefundRows(ctx context.Context, tx *sql.Tx, r refundRows, now int64) error {
	if err := execGuarded(ctx, tx, fmt.Sprintf("void refund %d", r.id), voidRefundSQL, now, r.version, r.id); err != nil {
		return err
	}
	for _, lineNo := range r.lineNos {
		err := execGuarded(ctx, tx, fmt.Sprintf("remove line %d of refund %d", lineNo, r.id), voidRefundLineSQL,
			now, r.version, r.id, lineNo)
		if err != nil {
			return err
		}
	}
	return nil
}
