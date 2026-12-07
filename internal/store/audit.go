package store

import (
	"context"
	"time"
)

// auditDeleteBatch is the number of audit entries DeleteAuditBefore
// deletes per statement, so each statement holds its locks only briefly.
const auditDeleteBatch = 5000

// DeleteAuditBefore removes audit entries created before t (retention) in
// batches and returns the number of deleted rows.
func (s *Store) DeleteAuditBefore(ctx context.Context, t time.Time) (int64, error) {
	return s.deleteAuditBefore(ctx, t, auditDeleteBatch)
}

func (s *Store) deleteAuditBefore(ctx context.Context, t time.Time, batch int64) (int64, error) {
	var total int64
	for {
		tag, err := s.db.Exec(ctx, `DELETE FROM audit_log WHERE id IN (SELECT id FROM audit_log
			WHERE created_at < $1 ORDER BY created_at LIMIT $2)`, t, batch)
		total += tag.RowsAffected()
		if err != nil || tag.RowsAffected() < batch {
			return total, err
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}
