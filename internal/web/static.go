package web

import (
	"bytes"
	"embed"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// distFS holds the Angular build (web/ → internal/web/dist). Only .gitkeep
// is committed; the frontend build fills the directory before go build.
//
//go:embed all:dist
var distFS embed.FS

// Dist returns the embedded frontend build rooted at its directory.
func Dist() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}

const placeholderPage = `<!doctype html>
<html lang="de">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>ZenitCast</title></head>
<body style="font-family: system-ui, sans-serif; max-width: 40rem; margin: 4rem auto; padding: 0 1rem; line-height: 1.5">
<h1>ZenitCast</h1>
<p>Der Server läuft, aber die Weboberfläche ist in diesem Build nicht enthalten.</p>
<p>Baue das Frontend (<code>make web</code>) und danach das Binary neu. Die API steht unter <code>/api</code> bereit.</p>
</body>
</html>
`

// frontend serves the embedded single-page application. Existing files are
// served directly (hashed assets cached for a year); unknown paths without
// a file extension get index.html so that client-side routes work. Without
// a build, a plain placeholder page is served.
func (s *Server) frontend() http.Handler { return spaHandler(s.frontendFS()) }

// frontendFS is the file system of the frontend build.
func (s *Server) frontendFS() fs.FS {
	if s.opts.Frontend != nil {
		return httpFS{s.opts.Frontend}
	}
	return Dist()
}

type httpFS struct{ fs http.FileSystem }

func (h httpFS) Open(name string) (fs.File, error) {
	f, err := h.fs.Open("/" + name)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func spaHandler(fsys fs.FS) http.Handler {
	index, indexErr := fs.ReadFile(fsys, "index.html")
	modTime := time.Now()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if hasHiddenSegment(name) {
			http.NotFound(w, r)
			return
		}
		if name != "" && name != "index.html" {
			if f, err := fsys.Open(name); err == nil {
				st, serr := f.Stat()
				if serr == nil && !st.IsDir() {
					if rs, ok := f.(io.ReadSeeker); ok {
						if isHashedAsset(name) {
							w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
						} else {
							w.Header().Set("Cache-Control", "no-cache")
						}
						http.ServeContent(w, r, name, st.ModTime(), rs)
						_ = f.Close()
						return
					}
				}
				_ = f.Close()
			}
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if indexErr != nil || len(bytes.TrimSpace(index)) == 0 {
			if !errors.Is(indexErr, fs.ErrNotExist) && indexErr != nil {
				http.Error(w, "frontend unavailable", http.StatusInternalServerError)
				return
			}
			http.ServeContent(w, r, "index.html", modTime, strings.NewReader(placeholderPage))
			return
		}
		http.ServeContent(w, r, "index.html", modTime, bytes.NewReader(index))
	})
}

func hasHiddenSegment(name string) bool {
	if name == "" {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// isHashedAsset reports whether name looks like a content-hashed build
// output such as main-V625FUXU.js or chunk-B0ot1NIG.js.
func isHashedAsset(name string) bool {
	base := path.Base(name)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	i := strings.LastIndexByte(stem, '-')
	if i < 0 {
		return false
	}
	hash := stem[i+1:]
	if len(hash) < 8 {
		return false
	}
	switch ext {
	case ".js", ".css", ".woff", ".woff2", ".ttf", ".png", ".svg", ".jpg", ".webp":
	default:
		return false
	}
	return looksLikeHash(hash)
}

func looksLikeHash(s string) bool {
	allHex := true
	allUpperAlnum := true
	allAlnum := true
	hasDigit := false
	hasUpper := false
	for i := range len(s) {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isUpper := c >= 'A' && c <= 'Z'
		isLower := c >= 'a' && c <= 'z'
		if !isDigit && !isUpper && !isLower {
			allAlnum = false
			break
		}
		if isDigit {
			hasDigit = true
		}
		if isUpper {
			hasUpper = true
		}
		if !isDigit && !(c >= 'a' && c <= 'f') && !(c >= 'A' && c <= 'F') {
			allHex = false
		}
		if !isDigit && !isUpper {
			allUpperAlnum = false
		}
	}
	if !allAlnum {
		return false
	}
	if allHex && hasDigit {
		return true
	}
	if allUpperAlnum && hasDigit {
		return true
	}
	return hasDigit && hasUpper
}
