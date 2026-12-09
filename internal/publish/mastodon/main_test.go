package mastodon

import (
	"os"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// TestMain lets the connectors reach httptest servers on loopback; tests of
// the address guard switch it back on.
func TestMain(m *testing.M) {
	publish.TestingAllowInternalAddresses.Store(true)
	os.Exit(m.Run())
}
