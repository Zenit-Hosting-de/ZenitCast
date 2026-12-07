package store

import (
	"context"
	"time"
)

// DeleteLLMJobsBeforeBatch is DeleteLLMJobsBefore with the given batch size.
func (s *Store) DeleteLLMJobsBeforeBatch(ctx context.Context, t time.Time, batch int64) (int64, error) {
	return s.deleteLLMJobsBefore(ctx, t, batch)
}
