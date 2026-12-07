package store

import (
	"context"
	"time"
)

// DeleteAuditBeforeBatch exposes deleteAuditBefore with a custom batch size.
func (s *Store) DeleteAuditBeforeBatch(ctx context.Context, t time.Time, batch int64) (int64, error) {
	return s.deleteAuditBefore(ctx, t, batch)
}
