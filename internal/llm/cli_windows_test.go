//go:build windows

package llm

import "testing"

func waitGone(t *testing.T, _ int) {
	t.Helper()
	t.Skip("Unix process group wait check not supported on Windows")
}
