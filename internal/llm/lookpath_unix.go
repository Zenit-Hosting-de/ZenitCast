//go:build !windows

package llm

import (
	"os"
	"path/filepath"
	"strings"
)

func isPathLike(name string) bool {
	return strings.Contains(name, "/")
}

func lookPathDirect(name string) (string, bool) {
	if isExecutable(name) {
		return name, true
	}
	return "", false
}

func lookPathInDir(dir, name string) (string, bool) {
	p := filepath.Join(dir, name)
	if isExecutable(p) {
		return p, true
	}
	return "", false
}

func isExecutable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0
}
