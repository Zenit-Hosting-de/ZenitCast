//go:build windows

package llm

import (
	"os"
	"path/filepath"
	"strings"
)

var defaultPathExts = []string{".com", ".exe", ".bat", ".cmd"}

func pathExts() []string {
	raw := os.Getenv("PATHEXT")
	if raw == "" {
		return defaultPathExts
	}
	var exts []string
	for _, part := range strings.Split(raw, ";") {
		e := strings.ToLower(strings.TrimSpace(part))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		exts = append(exts, e)
	}
	if len(exts) == 0 {
		return defaultPathExts
	}
	return exts
}

func hasExecExt(p string, exts []string) bool {
	ext := strings.ToLower(filepath.Ext(p))
	if ext == "" {
		return false
	}
	for _, e := range exts {
		if ext == e {
			return true
		}
	}
	return false
}

func isPathLike(name string) bool {
	return strings.ContainsAny(name, `/\:`)
}

func lookPathDirect(name string) (string, bool) {
	exts := pathExts()
	if hasExecExt(name, exts) {
		if isRegularFile(name) {
			return name, true
		}
		return "", false
	}
	for _, ext := range exts {
		cand := name + ext
		if isRegularFile(cand) {
			return cand, true
		}
	}
	return "", false
}

func lookPathInDir(dir, name string) (string, bool) {
	return lookPathDirect(filepath.Join(dir, name))
}

func isRegularFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}
