package store_test

import (
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

// Replicas starting together migrate the same database at the same time;
// both must succeed.
func TestMigrateConcurrently(t *testing.T) {
	t.Parallel()
	c := ctx(t)
	for range 3 {
		_, scoped := storetest.NewUnmigrated(t)
		var wg sync.WaitGroup
		errs := make([]error, 3)
		for i := range errs {
			s, err := store.Open(c, scoped)
			must(t, err)
			defer s.Close()
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.Migrate(c)
			}()
		}
		wg.Wait()
		for _, err := range errs {
			must(t, err)
		}
	}
}
