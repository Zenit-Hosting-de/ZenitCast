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
		stores := make([]*store.Store, 3)
		for i := range errs {
			s, err := store.Open(c, scoped)
			if err != nil {
				wg.Wait()
				for _, open := range stores[:i] {
					open.Close()
				}
				t.Fatal(err)
			}
			stores[i] = s
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = s.Migrate(c)
			}()
		}
		wg.Wait()
		for _, s := range stores {
			s.Close()
		}
		for _, err := range errs {
			must(t, err)
		}
	}
}
