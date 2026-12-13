package youtube

import (
	"os"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestMain(m *testing.M) {
	publish.TestingAllowInternalAddresses.Store(true)
	os.Exit(m.Run())
}
