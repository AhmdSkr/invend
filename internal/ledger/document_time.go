package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"
)

//go:embed queries/newest_document_time.sql
var newestDocumentTimeSQL string

// newDocumentTime is when a document made in tx is dated, in Unix
// milliseconds: the clock's time, or 1 ms after the newest document when the
// clock is not later than that. A new document is costed as the newest, but
// two of one millisecond are ordered by their kind, which could put it before
// one already stored. Writers are serialised, so no other document can take
// the time before tx stores it.
func newDocumentTime(ctx context.Context, tx *sql.Tx) (int64, error) {
	var newest sql.NullInt64
	if err := tx.QueryRowContext(ctx, newestDocumentTimeSQL).Scan(&newest); err != nil {
		return 0, fmt.Errorf("read time of newest document: %w", err)
	}
	now := time.Now().UnixMilli()
	if !newest.Valid || now > newest.Int64 {
		return now, nil
	}
	return newest.Int64 + 1, nil
}
