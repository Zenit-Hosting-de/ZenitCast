package store

import "context"

// SetupCounts are the counts the overview's first-steps panel needs.
type SetupCounts struct {
	// AccountsConnected counts platform accounts with status "connected".
	AccountsConnected int
	// Sources counts all sources, enabled or not.
	Sources int
}

// DashboardSetupCounts counts connected platform accounts and sources.
func (s *Store) DashboardSetupCounts(ctx context.Context) (SetupCounts, error) {
	var c SetupCounts
	err := s.db.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM platform_account WHERE status = 'connected'),
		(SELECT count(*) FROM source)`).Scan(&c.AccountsConnected, &c.Sources)
	return c, err
}
