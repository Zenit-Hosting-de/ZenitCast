package store_test

import (
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// The list queries use catch-all predicates ("$1 IS NULL OR col = $1").
// pgx caches prepared statements per connection, and after five runs
// PostgreSQL may switch such a statement to a generic plan that cannot use
// the index for the given filter (review queue, calendar). Store
// connections must keep planning with the actual parameters.
func TestConnectionsForceCustomPlans(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	var mode string
	must(t, s.Pool().QueryRow(c, `SHOW plan_cache_mode`).Scan(&mode))
	if mode != "force_custom_plan" {
		t.Fatalf("plan_cache_mode = %q, want force_custom_plan", mode)
	}
}
