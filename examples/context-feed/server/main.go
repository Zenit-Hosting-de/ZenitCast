// Command server is a minimal example of a context feed endpoint for
// ZenitCast (see docs/CONTEXT_FEED.md). It serves a feed document from a
// JSON file at GET /zenitcast/context.json and, when ZC_FEED_KEY is set,
// only answers requests with "Authorization: Bearer <ZC_FEED_KEY>".
//
// It uses only the standard library, so the code can be copied into any Go
// backend. A real backend would build the document from its own data
// instead of reading a file.
//
//	ZC_FEED_KEY=$(openssl rand -hex 32) go run ./examples/context-feed/server \
//	    -file examples/context-feed/example.json \
//	    -tls-cert cert.pem -tls-key key.pem
//
// ZenitCast sends an access key only over HTTPS: either pass -tls-cert and
// -tls-key, or run the server behind a TLS-terminating reverse proxy.
package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// maxDocBytes matches the response size limit of ZenitCast (10 MiB).
const maxDocBytes = 10 << 20

func main() {
	addr := flag.String("addr", "127.0.0.1:8090", "listen address")
	file := flag.String("file", "examples/context-feed/example.json", "feed document to serve")
	certFile := flag.String("tls-cert", "", "TLS certificate (PEM); with -tls-key serves HTTPS")
	keyFile := flag.String("tls-key", "", "TLS private key (PEM)")
	flag.Parse()

	key := strings.TrimSpace(os.Getenv("ZC_FEED_KEY"))
	if key == "" {
		log.Print("warning: ZC_FEED_KEY is not set, the feed is served without access key")
	}

	mux := http.NewServeMux()
	mux.Handle("GET /zenitcast/context.json", feedHandler(*file, key))
	srv := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("serving %s at %s/zenitcast/context.json", *file, *addr)
	var err error
	if *certFile != "" || *keyFile != "" {
		err = srv.ListenAndServeTLS(*certFile, *keyFile)
	} else {
		err = srv.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

// feedHandler serves the document in path. The file is read on every
// request, so changes apply without restart; an invalid document is
// answered with 500 instead of being passed on.
func feedHandler(path, key string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key != "" && !authorized(r, key) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="zenitcast-context"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		f, err := os.Open(path)
		if err != nil {
			log.Printf("feed document %s: open failed: %v", path, err)
			http.Error(w, "feed unavailable", http.StatusInternalServerError)
			return
		}
		doc, err := io.ReadAll(io.LimitReader(f, maxDocBytes+1))
		_ = f.Close()
		if err != nil {
			log.Printf("feed document %s: read failed: %v", path, err)
			http.Error(w, "feed unavailable", http.StatusInternalServerError)
			return
		}
		if len(doc) > maxDocBytes {
			log.Printf("feed document %s: exceeds maximum size of %d bytes", path, maxDocBytes)
			http.Error(w, "feed unavailable", http.StatusInternalServerError)
			return
		}
		if !json.Valid(doc) {
			log.Printf("feed document %s: invalid JSON", path)
			http.Error(w, "feed unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(doc)
	})
}

// authorized compares the Bearer token with key in constant time. Both
// values are hashed first, so the comparison does not reveal the length of
// the key either.
func authorized(r *http.Request, key string) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	got := sha256.Sum256([]byte(strings.TrimSpace(token)))
	want := sha256.Sum256([]byte(key))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}
