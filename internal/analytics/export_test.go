package analytics

import (
	"context"
	"time"
)

// RunAnalytics runs the analytics step of Run at now.
func (c *Collector) RunAnalytics(ctx context.Context, now time.Time) error {
	return c.runAnalytics(ctx, now)
}
