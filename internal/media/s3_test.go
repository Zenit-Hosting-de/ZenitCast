package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

type fakeS3Object struct {
	data        []byte
	contentType string
	modTime     time.Time
	etag        string
}

type fakeS3Server struct {
	mu          sync.Mutex
	server      *httptest.Server
	bucket      string
	pathStyle   bool
	pageSize    int
	objects     map[string]fakeS3Object
	requests    []recordedS3Request
	putCount    int
	errorOnPut  string
	expectToken string
}

type recordedS3Request struct {
	Method        string
	Host          string
	RawURI        string
	Path          string
	Query         url.Values
	Authorization string
	AmzDate       string
	ContentSHA256 string
	SecurityToken string
	ContentType   string
}

var sigV4AuthRe = regexp.MustCompile(`^AWS4-HMAC-SHA256 Credential=[^/]+/\d{8}/[^/]+/s3/aws4_request, SignedHeaders=[a-z0-9;-]+, Signature=[0-9a-f]{64}$`)

func newFakeS3Server(t *testing.T, bucket string, pathStyle bool, expectToken string) *fakeS3Server {
	t.Helper()
	fs := &fakeS3Server{
		bucket:      bucket,
		pathStyle:   pathStyle,
		objects:     make(map[string]fakeS3Object),
		expectToken: expectToken,
	}
	fs.server = httptest.NewServer(http.HandlerFunc(fs.handle))
	t.Cleanup(fs.server.Close)
	return fs
}

func (f *fakeS3Server) handle(w http.ResponseWriter, r *http.Request) {
	rec := recordedS3Request{
		Method:        r.Method,
		Host:          r.Host,
		RawURI:        r.RequestURI,
		Path:          r.URL.Path,
		Query:         r.URL.Query(),
		Authorization: r.Header.Get("Authorization"),
		AmzDate:       r.Header.Get("x-amz-date"),
		ContentSHA256: r.Header.Get("x-amz-content-sha256"),
		SecurityToken: r.Header.Get("x-amz-security-token"),
		ContentType:   r.Header.Get("Content-Type"),
	}

	f.mu.Lock()
	f.requests = append(f.requests, rec)
	errorOnPut := f.errorOnPut
	expectToken := f.expectToken
	f.mu.Unlock()

	if !sigV4AuthRe.MatchString(rec.Authorization) {
		http.Error(w, fmt.Sprintf("invalid Authorization header: %q", rec.Authorization), http.StatusForbidden)
		return
	}
	if rec.AmzDate == "" || rec.ContentSHA256 == "" {
		http.Error(w, "missing x-amz headers", http.StatusForbidden)
		return
	}
	if expectToken != "" && rec.SecurityToken != expectToken {
		http.Error(w, "missing or mismatched security token", http.StatusForbidden)
		return
	}

	key, ok := f.extractKey(r)
	if !ok {
		http.Error(w, "bucket mismatch", http.StatusNotFound)
		return
	}

	// ListObjectsV2
	if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
		f.handleListV2(w, r)
		return
	}

	switch r.Method {
	case http.MethodPut:
		f.mu.Lock()
		f.putCount++
		f.mu.Unlock()
		if errorOnPut != "" {
			http.Error(w, errorOnPut, http.StatusInternalServerError)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if gotHash := sha256Hex(body); gotHash != rec.ContentSHA256 {
			http.Error(w, "payload hash mismatch", http.StatusBadRequest)
			return
		}
		etag := sha256Hex(body)[:16]
		f.mu.Lock()
		f.objects[key] = fakeS3Object{
			data:        body,
			contentType: r.Header.Get("Content-Type"),
			modTime:     time.Now().UTC().Truncate(time.Second),
			etag:        etag,
		}
		f.mu.Unlock()
		w.Header().Set("ETag", `"`+etag+`"`)
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		f.mu.Lock()
		obj, exists := f.objects[key]
		f.mu.Unlock()
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if obj.contentType != "" {
			w.Header().Set("Content-Type", obj.contentType)
		}
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		w.Header().Set("Last-Modified", obj.modTime.UTC().Format(http.TimeFormat))
		if rng := strings.TrimSpace(r.Header.Get("Range")); strings.HasPrefix(rng, "bytes=") {
			spec := strings.TrimPrefix(rng, "bytes=")
			parts := strings.SplitN(spec, "-", 2)
			if len(parts) == 2 {
				start, sErr := strconv.ParseInt(parts[0], 10, 64)
				total := int64(len(obj.data))
				end := total - 1
				var eErr error
				if parts[1] != "" {
					end, eErr = strconv.ParseInt(parts[1], 10, 64)
				}
				if sErr != nil || eErr != nil || start < 0 || start >= total || end < start {
					w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				}
				if end >= total {
					end = total - 1
				}
				slice := obj.data[start : end+1]
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(slice)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(slice)
				return
			}
		}
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(obj.data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(obj.data)

	case http.MethodHead:
		f.mu.Lock()
		obj, exists := f.objects[key]
		f.mu.Unlock()
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if obj.contentType != "" {
			w.Header().Set("Content-Type", obj.contentType)
		}
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		w.Header().Set("Last-Modified", obj.modTime.UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(obj.data)))
		w.WriteHeader(http.StatusOK)

	case http.MethodDelete:
		f.mu.Lock()
		_, exists := f.objects[key]
		delete(f.objects, key)
		f.mu.Unlock()
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeS3Server) extractKey(r *http.Request) (string, bool) {
	if f.pathStyle {
		prefix := "/" + f.bucket
		if r.URL.Path == prefix || r.URL.Path == prefix+"/" {
			return "", true
		}
		if !strings.HasPrefix(r.URL.Path, prefix+"/") {
			return "", false
		}
		return strings.TrimPrefix(r.URL.Path, prefix+"/"), true
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if !strings.HasPrefix(host, f.bucket+".") {
		return "", false
	}
	return strings.TrimPrefix(r.URL.Path, "/"), true
}

func (f *fakeS3Server) handleListV2(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	token := r.URL.Query().Get("continuation-token")

	f.mu.Lock()
	var keys []string
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)

	start := 0
	if token != "" {
		_, _ = fmt.Sscanf(token, "offset:%d", &start)
	}
	if start > len(keys) {
		start = len(keys)
	}

	pageSize := f.pageSize
	if pageSize <= 0 {
		pageSize = 1000
	}
	end := start + pageSize
	truncated := false
	nextToken := ""
	if end < len(keys) {
		truncated = true
		nextToken = fmt.Sprintf("offset:%d", end)
	} else {
		end = len(keys)
	}

	type xmlObj struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int64  `xml:"Size"`
	}
	type xmlResult struct {
		XMLName               xml.Name `xml:"ListBucketResult"`
		IsTruncated           bool     `xml:"IsTruncated"`
		NextContinuationToken string   `xml:"NextContinuationToken,omitempty"`
		Contents              []xmlObj `xml:"Contents"`
	}
	res := xmlResult{
		IsTruncated:           truncated,
		NextContinuationToken: nextToken,
	}
	for _, k := range keys[start:end] {
		obj := f.objects[k]
		res.Contents = append(res.Contents, xmlObj{
			Key:          k,
			LastModified: obj.modTime.UTC().Format(time.RFC3339),
			ETag:         `"` + obj.etag + `"`,
			Size:         int64(len(obj.data)),
		})
	}
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(res)
}

func (f *fakeS3Server) virtualHostClient() *http.Client {
	target := f.server.Listener.Addr().String()
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, target)
			},
		},
	}
}

func makeValidPNG(w, h uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	_ = binary.Write(&buf, binary.BigEndian, uint32(13))
	buf.WriteString("IHDR")
	_ = binary.Write(&buf, binary.BigEndian, w)
	_ = binary.Write(&buf, binary.BigEndian, h)
	buf.Write([]byte{8, 2, 0, 0, 0}) // bit depth, color type, comp, filter, interlace
	buf.Write([]byte{0, 0, 0, 0})    // dummy CRC (not checked by header inspector)
	buf.Write([]byte{0, 0, 0, 0})    // IEND length
	buf.WriteString("IEND")          // IEND type
	buf.Write([]byte{0xae, 0x42, 0x60, 0x82})
	return buf.Bytes()
}

func TestS3CredentialsAndRedaction(t *testing.T) {
	creds := S3Credentials{
		AccessKeyID:     "AKIAEXAMPLE12345",
		SecretAccessKey: "super-secret-value-xyz",
		SessionToken:    "temp-session-token-999",
	}

	if got := creds.String(); got != "[REDACTED]" {
		t.Fatalf("String() = %q, want [REDACTED]", got)
	}
	if got := creds.GoString(); got != "[REDACTED]" {
		t.Fatalf("GoString() = %q, want [REDACTED]", got)
	}
	if got := fmt.Sprintf("%#v", creds); got != "[REDACTED]" {
		t.Fatalf("%%#v = %q, want [REDACTED]", got)
	}

	raw := "fail: key=AKIAEXAMPLE12345 secret=super-secret-value-xyz token=temp-session-token-999 Authorization: AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE12345/20261218/eu-central-1/s3/aws4_request, SignedHeaders=host;x-amz-date, Signature=" + strings.Repeat("a", 64)
	redacted := redactS3(raw, creds)
	for _, needle := range []string{creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken, strings.Repeat("a", 64)} {
		if strings.Contains(redacted, needle) {
			t.Fatalf("redacted output leaked %q: %s", needle, redacted)
		}
	}

	// Ensure HTTP errors returned from S3Storage also redact secrets.
	fs := newFakeS3Server(t, "zenit", true, "")
	fs.errorOnPut = "echoed " + creds.SecretAccessKey + " " + creds.AccessKeyID + " Authorization: AWS4-HMAC-SHA256 Credential=X/20261218/eu-central-1/s3/aws4_request, SignedHeaders=host, Signature=" + strings.Repeat("b", 64)
	store, err := NewS3Storage(S3Config{
		Endpoint:    fs.server.URL,
		Region:      "eu-central-1",
		Bucket:      "zenit",
		PathStyle:   true,
		Credentials: creds,
		HTTPClient:  fs.server.Client(),
	})
	if err != nil {
		t.Fatalf("NewS3Storage: %v", err)
	}
	_, err = store.Put(context.Background(), "img/a.png", domain.MediaKindImage, makeValidPNG(10, 10))
	if err == nil {
		t.Fatal("expected Put error")
	}
	if strings.Contains(err.Error(), creds.SecretAccessKey) || strings.Contains(err.Error(), creds.AccessKeyID) || strings.Contains(err.Error(), strings.Repeat("b", 64)) {
		t.Fatalf("Put error leaked credentials: %v", err)
	}
}

func TestS3SigV4CanonicalEncodingAndSessionToken(t *testing.T) {
	u, err := url.Parse("https://bucket.s3.eu-central-1.amazonaws.com/dir/my file~1.png?z=2&a=hello world&a=1")
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPut, u.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "image/png")

	creds := S3Credentials{
		AccessKeyID:     "AKIAUNITTEST",
		SecretAccessKey: "SECRETUNITTEST",
		SessionToken:    "TOKENTEST",
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	payloadHash := sha256Hex([]byte("abc"))
	signS3Request(req, creds, "eu-central-1", payloadHash, now)

	if got := canonicalS3URI(u); got != "/dir/my%20file~1.png" {
		t.Fatalf("canonicalS3URI = %q, want /dir/my%%20file~1.png", got)
	}
	if got := canonicalS3Query(u.Query()); got != "a=1&a=hello%20world&z=2" {
		t.Fatalf("canonicalS3Query = %q, want a=1&a=hello%%20world&z=2", got)
	}
	if got := req.Header.Get("x-amz-security-token"); got != "TOKENTEST" {
		t.Fatalf("x-amz-security-token = %q, want TOKENTEST", got)
	}
	auth := req.Header.Get("Authorization")
	if !sigV4AuthRe.MatchString(auth) {
		t.Fatalf("Authorization format invalid: %q", auth)
	}
	if !strings.Contains(auth, "SignedHeaders=content-type;host;x-amz-content-sha256;x-amz-date;x-amz-security-token") {
		t.Fatalf("SignedHeaders mismatch in %q", auth)
	}
}

func TestS3StoragePathStyleCRUDAndPagination(t *testing.T) {
	ctx := context.Background()
	creds := S3Credentials{
		AccessKeyID:     "AKIA1",
		SecretAccessKey: "SECRET1",
		SessionToken:    "TOKEN1",
	}
	fs := newFakeS3Server(t, "zenit-bucket", true, creds.SessionToken)
	fs.pageSize = 2

	store, err := NewS3Storage(S3Config{
		Endpoint:    fs.server.URL,
		Region:      "eu-central-1",
		Bucket:      "zenit-bucket",
		Prefix:      "media/prod",
		PathStyle:   true,
		Credentials: creds,
		HTTPClient:  fs.server.Client(),
	})
	if err != nil {
		t.Fatalf("NewS3Storage: %v", err)
	}

	// Path always errors on pure S3Storage.
	if _, err := store.Path("img/a.png"); err == nil {
		t.Fatal("expected Path() error for S3Storage")
	}

	png := makeValidPNG(64, 32)
	for _, k := range []string{"img/a.png", "img/b.png", "img/c.png"} {
		sf, err := store.Put(ctx, k, domain.MediaKindImage, png)
		if err != nil {
			t.Fatalf("Put(%s): %v", k, err)
		}
		if sf.Width != 64 || sf.Height != 32 || sf.SHA256 != sha256Hex(png) || sf.MIMEType != "image/png" || sf.Ext != ".png" {
			t.Fatalf("unexpected StoredFile for %s: %+v", k, sf)
		}
	}

	// Verify PathStyle URL on first PUT.
	fs.mu.Lock()
	firstReq := fs.requests[0]
	fs.mu.Unlock()
	if firstReq.Path != "/zenit-bucket/media/prod/img/a.png" {
		t.Fatalf("path-style request path = %q, want /zenit-bucket/media/prod/img/a.png", firstReq.Path)
	}

	// Head
	info, err := store.Head(ctx, "img/a.png")
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	if info.Key != "img/a.png" || info.Size != int64(len(png)) || info.ETag == "" {
		t.Fatalf("unexpected Head info: %+v", info)
	}

	// Open + Seek + FileInfo
	rc, fi, err := store.Open(ctx, "img/a.png")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer rc.Close()
	if fi.Name() != "a.png" || fi.Size() != int64(len(png)) || fi.IsDir() {
		t.Fatalf("unexpected FileInfo: name=%q size=%d isDir=%v", fi.Name(), fi.Size(), fi.IsDir())
	}
	got, err := io.ReadAll(rc)
	if err != nil || !bytes.Equal(got, png) {
		t.Fatalf("Open read mismatch: err=%v len=%d", err, len(got))
	}
	if _, err := rc.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	head4 := make([]byte, 4)
	if _, err := io.ReadFull(rc, head4); err != nil || !bytes.Equal(head4, png[:4]) {
		t.Fatalf("post-seek read mismatch: err=%v got=%x", err, head4)
	}

	// Read with cap enforcement
	if _, err := store.Read(ctx, "img/a.png", 10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Read cap err = %v, want ErrTooLarge", err)
	}
	readBytes, err := store.Read(ctx, "img/a.png", int64(len(png)))
	if err != nil || !bytes.Equal(readBytes, png) {
		t.Fatalf("Read mismatch: err=%v len=%d", err, len(readBytes))
	}

	// ListObjects across 2 pages (3 items, pageSize=2)
	list, err := store.ListObjects(ctx, "", 0)
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("ListObjects len = %d, want 3", len(list))
	}
	if list[0].Key != "img/a.png" || list[1].Key != "img/b.png" || list[2].Key != "img/c.png" {
		t.Fatalf("unexpected listed keys: %+v", list)
	}
	// Verify continuation-token was actually sent.
	sawToken := false
	fs.mu.Lock()
	for _, r := range fs.requests {
		if r.Query.Get("continuation-token") != "" {
			sawToken = true
		}
	}
	fs.mu.Unlock()
	if !sawToken {
		t.Fatal("expected paginated ListObjectsV2 request with continuation-token")
	}

	// Delete + idempotent 404 + Open/Head 404 mapping
	if err := store.Delete(ctx, "img/b.png"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := store.Delete(ctx, "img/b.png"); err != nil {
		t.Fatalf("second Delete (404) should be nil, got %v", err)
	}
	if _, _, err := store.Open(ctx, "img/b.png"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Open missing err = %v, want os.ErrNotExist", err)
	}
	if _, err := store.Head(ctx, "img/b.png"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Head missing err = %v, want os.ErrNotExist", err)
	}
}

func TestS3StorageVirtualHostStyleURL(t *testing.T) {
	ctx := context.Background()
	fs := newFakeS3Server(t, "my-bucket", false, "")
	store, err := NewS3Storage(S3Config{
		Endpoint:  "http://s3.example.test:9000",
		Region:    "eu-central-1",
		Bucket:    "my-bucket",
		Prefix:    "cast",
		PathStyle: false,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIAVH",
			SecretAccessKey: "SECRETVH",
		},
		HTTPClient: fs.virtualHostClient(),
	})
	if err != nil {
		t.Fatalf("NewS3Storage: %v", err)
	}
	png := makeValidPNG(16, 16)
	if _, err := store.Put(ctx, "images/vh.png", domain.MediaKindImage, png); err != nil {
		t.Fatalf("Put: %v", err)
	}

	fs.mu.Lock()
	rec := fs.requests[0]
	fs.mu.Unlock()
	if rec.Host != "my-bucket.s3.example.test:9000" {
		t.Fatalf("virtual-host Host = %q, want my-bucket.s3.example.test:9000", rec.Host)
	}
	if rec.Path != "/cast/images/vh.png" {
		t.Fatalf("virtual-host Path = %q, want /cast/images/vh.png", rec.Path)
	}

	// Verify ListObjects works in virtual-host style too.
	objs, err := store.ListObjects(ctx, "", 0)
	if err != nil || len(objs) != 1 || objs[0].Key != "images/vh.png" {
		t.Fatalf("ListObjects virtual-host: objs=%+v err=%v", objs, err)
	}
}

func TestS3StorageProbeAndRetention(t *testing.T) {
	ctx := context.Background()
	fs := newFakeS3Server(t, "probe-bucket", true, "")
	store, err := NewS3Storage(S3Config{
		Endpoint:  fs.server.URL,
		Region:    "eu-central-1",
		Bucket:    "probe-bucket",
		Prefix:    "zc",
		PathStyle: true,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIAPROBE",
			SecretAccessKey: "SECRETPROBE",
		},
		HTTPClient: fs.server.Client(),
	})
	if err != nil {
		t.Fatalf("NewS3Storage: %v", err)
	}

	res, err := store.Probe(ctx)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !res.OK || res.Backend != "s3" || res.Message == "" {
		t.Fatalf("unexpected Probe result: %+v", res)
	}
	fs.mu.Lock()
	remaining := len(fs.objects)
	fs.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("probe left %d object(s) behind", remaining)
	}

	// Retention: one old (>60d), one recent (<60d).
	png := makeValidPNG(8, 8)
	if _, err := store.Put(ctx, "old/a.png", domain.MediaKindImage, png); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(ctx, "new/b.png", domain.MediaKindImage, png); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	oldObj := fs.objects["zc/old/a.png"]
	oldObj.modTime = time.Now().UTC().Add(-65 * 24 * time.Hour)
	fs.objects["zc/old/a.png"] = oldObj
	newObj := fs.objects["zc/new/b.png"]
	newObj.modTime = time.Now().UTC().Add(-10 * 24 * time.Hour)
	fs.objects["zc/new/b.png"] = newObj
	fs.mu.Unlock()

	deleted, err := store.DeleteOlderThan(ctx, time.Now().UTC().Add(-60*24*time.Hour))
	if err != nil {
		t.Fatalf("DeleteOlderThan: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	objs, err := store.ListObjects(ctx, "", 0)
	if err != nil || len(objs) != 1 || objs[0].Key != "new/b.png" {
		t.Fatalf("expected only new/b.png to remain, got %+v (err=%v)", objs, err)
	}
}

func TestS3StorageRejectsUnsafeMediaAndTraversalBeforeUpload(t *testing.T) {
	ctx := context.Background()
	fs := newFakeS3Server(t, "safe-bucket", true, "")
	store, err := NewS3Storage(S3Config{
		Endpoint:  fs.server.URL,
		Region:    "eu-central-1",
		Bucket:    "safe-bucket",
		PathStyle: true,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIASAFE",
			SecretAccessKey: "SECRETSAFE",
		},
		HTTPClient: fs.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, err := store.Put(ctx, "evil/x.svg", domain.MediaKindImage, svg); !errors.Is(err, ErrUnsafeMedia) {
		t.Fatalf("SVG Put err = %v, want ErrUnsafeMedia", err)
	}

	bombPNG := makeValidPNG(20000, 20000)
	if _, err := store.Put(ctx, "evil/bomb.png", domain.MediaKindImage, bombPNG); !errors.Is(err, ErrUnsafeMedia) {
		t.Fatalf("bomb PNG Put err = %v, want ErrUnsafeMedia", err)
	}

	if _, err := store.Put(ctx, "../escape.png", domain.MediaKindImage, makeValidPNG(4, 4)); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("traversal Put err = %v, want ErrPathTraversal", err)
	}

	fs.mu.Lock()
	puts := fs.putCount
	fs.mu.Unlock()
	if puts != 0 {
		t.Fatalf("expected 0 HTTP PUT requests for unsafe/invalid payloads, got %d", puts)
	}
}

func TestS3StorageNetguardBlocksLoopback(t *testing.T) {
	fs := newFakeS3Server(t, "guard-bucket", true, "")
	store, err := NewS3Storage(S3Config{
		Endpoint:     fs.server.URL, // 127.0.0.1:<port>
		Region:       "eu-central-1",
		Bucket:       "guard-bucket",
		PathStyle:    true,
		AllowPrivate: false,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIAGUARD",
			SecretAccessKey: "SECRETGUARD",
		},
		HTTPClient: nil, // force production netguard client
	})
	if err != nil {
		t.Fatalf("NewS3Storage: %v", err)
	}

	_, err = store.Put(context.Background(), "img/test.png", domain.MediaKindImage, makeValidPNG(4, 4))
	if err == nil {
		t.Fatal("expected netguard to block loopback endpoint")
	}
	if !strings.Contains(err.Error(), netguard.ErrBlocked.Error()) {
		t.Fatalf("expected error mentioning %q, got %v", netguard.ErrBlocked.Error(), err)
	}
}

func TestHybridStorageCacheRefetchPathAndRetention(t *testing.T) {
	ctx := context.Background()
	fs := newFakeS3Server(t, "hybrid-bucket", true, "")
	s3Store, err := NewS3Storage(S3Config{
		Endpoint:  fs.server.URL,
		Region:    "eu-central-1",
		Bucket:    "hybrid-bucket",
		Prefix:    "media",
		PathStyle: true,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIAHYB",
			SecretAccessKey: "SECRETHYB",
		},
		HTTPClient: fs.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	localDir := t.TempDir()
	localStore, err := NewLocalStorage(localDir)
	if err != nil {
		t.Fatal(err)
	}

	hybrid := NewHybridStorage(s3Store, localStore)
	png := makeValidPNG(32, 32)
	key := "drafts/cover.png"

	if _, err := hybrid.Put(ctx, key, domain.MediaKindImage, png); err != nil {
		t.Fatalf("Hybrid Put: %v", err)
	}

	// Verify both S3 and local mirror hold the file.
	localPath, err := localStore.Path(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("expected local mirror at %s: %v", localPath, err)
	}
	if _, err := s3Store.Head(ctx, key); err != nil {
		t.Fatalf("expected S3 primary object: %v", err)
	}

	// Delete local mirror and verify Open transparently refetches from S3 and repopulates cache.
	if err := os.Remove(localPath); err != nil {
		t.Fatal(err)
	}
	rc, fi, err := hybrid.Open(ctx, key)
	if err != nil {
		t.Fatalf("Hybrid Open after local eviction: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(got, png) || fi.Size() != int64(len(png)) {
		t.Fatalf("Hybrid Open mismatch: err=%v len=%d size=%d", err, len(got), fi.Size())
	}
	if _, err := os.Stat(localPath); err != nil {
		t.Fatalf("expected local mirror to be repopulated after Open: %v", err)
	}

	// Delete local mirror again and verify Path() fetches from S3 and returns local path.
	if err := os.Remove(localPath); err != nil {
		t.Fatal(err)
	}
	gotPath, err := hybrid.Path(key)
	if err != nil {
		t.Fatalf("Hybrid Path: %v", err)
	}
	if filepath.Clean(gotPath) != filepath.Clean(localPath) {
		t.Fatalf("Hybrid Path = %q, want %q", gotPath, localPath)
	}
	if _, err := os.Stat(gotPath); err != nil {
		t.Fatalf("expected file at returned Path: %v", err)
	}

	// Probe reports backend "hybrid".
	probe, err := hybrid.Probe(ctx)
	if err != nil || !probe.OK || probe.Backend != "hybrid" {
		t.Fatalf("Hybrid Probe: res=%+v err=%v", probe, err)
	}

	// DeleteOlderThan removes both S3 object and local mirror.
	fs.mu.Lock()
	obj := fs.objects["media/"+key]
	obj.modTime = time.Now().UTC().Add(-61 * 24 * time.Hour)
	fs.objects["media/"+key] = obj
	fs.mu.Unlock()

	deleted, err := hybrid.DeleteOlderThan(ctx, time.Now().UTC().Add(-60*24*time.Hour))
	if err != nil {
		t.Fatalf("Hybrid DeleteOlderThan: %v", err)
	}
	if deleted < 1 {
		t.Fatalf("expected deleted >= 1, got %d", deleted)
	}
	if _, err := s3Store.Head(ctx, key); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected S3 object removed, got %v", err)
	}
	if _, err := os.Stat(localPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected local mirror removed, got %v", err)
	}

	// Delete removes from both backends.
	key2 := "drafts/del.png"
	if _, err := hybrid.Put(ctx, key2, domain.MediaKindImage, png); err != nil {
		t.Fatal(err)
	}
	if err := hybrid.Delete(ctx, key2); err != nil {
		t.Fatalf("Hybrid Delete: %v", err)
	}
	if _, err := s3Store.Head(ctx, key2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected S3 object deleted, got %v", err)
	}
	if _, _, err := localStore.Open(ctx, key2); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected local mirror deleted, got %v", err)
	}
}

func TestHybridStorageDeleteOlderThanPreservesLiveMirrorsAndSkipsSweepOnS3Error(t *testing.T) {
	ctx := context.Background()
	fs := newFakeS3Server(t, "hybrid-live-bucket", true, "")
	s3Store, err := NewS3Storage(S3Config{
		Endpoint:  fs.server.URL,
		Region:    "eu-central-1",
		Bucket:    "hybrid-live-bucket",
		Prefix:    "media",
		PathStyle: true,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIAHYBLIVE",
			SecretAccessKey: "SECRETHYBLIVE",
		},
		HTTPClient: fs.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	localStore, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hybrid := NewHybridStorage(s3Store, localStore)
	png := makeValidPNG(16, 16)
	staleTime := time.Now().UTC().Add(-90 * 24 * time.Hour)
	cutoff := time.Now().UTC().Add(-60 * 24 * time.Hour)

	// 1. Live S3 object whose local mirror has a stale mtime must be preserved.
	liveKey := "drafts/live.png"
	if _, err := hybrid.Put(ctx, liveKey, domain.MediaKindImage, png); err != nil {
		t.Fatal(err)
	}
	liveLocalPath, err := localStore.Path(liveKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(liveLocalPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	// 2. Stale local-only orphan should be swept when S3 listing succeeds.
	orphanKey := "drafts/orphan.png"
	if _, err := localStore.Put(ctx, orphanKey, domain.MediaKindImage, png); err != nil {
		t.Fatal(err)
	}
	orphanLocalPath, err := localStore.Path(orphanKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(orphanLocalPath, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	// First run with failing S3 backend (canceled ctx) -> must NOT sweep orphan.
	failCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := hybrid.DeleteOlderThan(failCtx, cutoff); err == nil {
		t.Fatal("expected error when S3 deleteOlderThanKeys fails")
	}
	if _, err := os.Stat(orphanLocalPath); err != nil {
		t.Fatalf("expected local orphan preserved when S3 listing failed, got %v", err)
	}

	// Second run succeeds -> orphan removed, S3-live local mirror preserved.
	if _, err := hybrid.DeleteOlderThan(ctx, cutoff); err != nil {
		t.Fatalf("Hybrid DeleteOlderThan: %v", err)
	}
	if _, err := os.Stat(liveLocalPath); err != nil {
		t.Fatalf("expected S3-live local mirror preserved, got %v", err)
	}
	if _, err := os.Stat(orphanLocalPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected local-only orphan swept, got %v", err)
	}
}

func makeSyntheticLargeMP4(size int) []byte {
	// Minimal valid ftyp ISO BMFF header followed by mdat box payload.
	if size < 32 {
		size = 32
	}
	buf := make([]byte, size)
	// ftyp box (20 bytes)
	binary.BigEndian.PutUint32(buf[0:4], 20)
	copy(buf[4:8], "ftyp")
	copy(buf[8:12], "isom")
	binary.BigEndian.PutUint32(buf[12:16], 0x200)
	copy(buf[16:20], "mp41")
	// mdat box covering remainder
	binary.BigEndian.PutUint32(buf[20:24], uint32(size-20))
	copy(buf[24:28], "mdat")
	for i := 28; i < size; i += 1024 {
		buf[i] = byte(i % 251)
	}
	return buf
}

func TestHybridStorageCachesLargeVideoAbove4MiBAndCoalesces(t *testing.T) {
	ctx := context.Background()
	fs := newFakeS3Server(t, "hybrid-video-bucket", true, "")
	s3Store, err := NewS3Storage(S3Config{
		Endpoint:  fs.server.URL,
		Region:    "eu-central-1",
		Bucket:    "hybrid-video-bucket",
		Prefix:    "media",
		PathStyle: true,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIAVID",
			SecretAccessKey: "SECRETVID",
		},
		HTTPClient: fs.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	localStore, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hybrid := NewHybridStorage(s3Store, localStore)

	// 4.5 MiB synthetic MP4 (> s3MemoryOpenThreshold = 4 MiB).
	largeMP4 := makeSyntheticLargeMP4(s3MemoryOpenThreshold + (512 << 10))
	key := "drafts/large-reel.mp4"
	if _, err := s3Store.Put(ctx, key, domain.MediaKindVideo, largeMP4); err != nil {
		t.Fatalf("S3 Put large mp4: %v", err)
	}

	// Count S3 GET requests before first Open.
	countGETs := func() int {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		n := 0
		for _, r := range fs.requests {
			if r.Method == http.MethodGet {
				n++
			}
		}
		return n
	}

	// First Hybrid Open: cache miss -> streams from S3 and populates local cache.
	rc1, fi1, err := hybrid.Open(ctx, key)
	if err != nil {
		t.Fatalf("Hybrid Open #1: %v", err)
	}
	if fi1.Size() != int64(len(largeMP4)) {
		_ = rc1.Close()
		t.Fatalf("Open #1 size = %d, want %d", fi1.Size(), len(largeMP4))
	}
	head2 := make([]byte, 2)
	if _, err := io.ReadFull(rc1, head2); err != nil || !bytes.Equal(head2, largeMP4[:2]) {
		_ = rc1.Close()
		t.Fatalf("Open #1 head2 mismatch: err=%v got=%x", err, head2)
	}
	_ = rc1.Close()

	if gets := countGETs(); gets != 1 {
		t.Fatalf("expected 1 S3 GET after first Open, got %d", gets)
	}

	// Local mirror must now exist on disk.
	localPath, err := localStore.Path(key)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(localPath); err != nil || st.Size() != int64(len(largeMP4)) {
		t.Fatalf("expected cached local file of %d bytes, stat=%v err=%v", len(largeMP4), st, err)
	}

	// Second Hybrid Open (simulating subsequent Range request): served from local cache, 0 extra S3 GETs.
	rc2, fi2, err := hybrid.Open(ctx, key)
	if err != nil {
		t.Fatalf("Hybrid Open #2: %v", err)
	}
	if _, err := rc2.Seek(int64(len(largeMP4)-16), io.SeekStart); err != nil {
		_ = rc2.Close()
		t.Fatal(err)
	}
	tail16 := make([]byte, 16)
	if _, err := io.ReadFull(rc2, tail16); err != nil || !bytes.Equal(tail16, largeMP4[len(largeMP4)-16:]) {
		_ = rc2.Close()
		t.Fatalf("Open #2 tail mismatch: err=%v", err)
	}
	_ = rc2.Close()
	if fi2.Size() != int64(len(largeMP4)) {
		t.Fatalf("Open #2 size = %d, want %d", fi2.Size(), len(largeMP4))
	}
	if gets := countGETs(); gets != 1 {
		t.Fatalf("expected still 1 S3 GET after cached Open #2, got %d", gets)
	}
}

func TestS3StorageOpenRange(t *testing.T) {
	ctx := context.Background()
	fs := newFakeS3Server(t, "range-bucket", true, "")
	s3Store, err := NewS3Storage(S3Config{
		Endpoint:  fs.server.URL,
		Region:    "eu-central-1",
		Bucket:    "range-bucket",
		PathStyle: true,
		Credentials: S3Credentials{
			AccessKeyID:     "AKIARNG",
			SecretAccessKey: "SECRETRNG",
		},
		HTTPClient: fs.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	mp4 := makeSyntheticLargeMP4(128)
	if _, err := s3Store.Put(ctx, "vid/clip.mp4", domain.MediaKindVideo, mp4); err != nil {
		t.Fatalf("Put: %v", err)
	}

	rc, info, err := s3Store.OpenRange(ctx, "vid/clip.mp4", 4, 11)
	if err != nil {
		t.Fatalf("OpenRange: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "ftypisom" || info.Size != 8 {
		t.Fatalf("OpenRange got %q (size=%d), want %q (size=8)", string(got), info.Size, "ftypisom")
	}

	// Out-of-bounds range -> ErrInvalidMedia.
	if _, _, err := s3Store.OpenRange(ctx, "vid/clip.mp4", 500, 600); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("OpenRange out-of-bounds err = %v, want ErrInvalidMedia", err)
	}
	// Negative start -> ErrInvalidMedia.
	if _, _, err := s3Store.OpenRange(ctx, "vid/clip.mp4", -1, 10); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("OpenRange negative start err = %v, want ErrInvalidMedia", err)
	}
	// Missing key -> os.ErrNotExist.
	if _, _, err := s3Store.OpenRange(ctx, "vid/missing.mp4", 0, 1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenRange missing err = %v, want os.ErrNotExist", err)
	}
}

func TestMuxFFmpegArgsAndFaststart(t *testing.T) {
	args := muxFFmpegArgs("/tmp/v.mp4", "/tmp/a.wav", "/tmp/out.mp4")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-map 0:v:0",
		"-map 1:a:0",
		"-c:v copy",
		"-c:a aac",
		"-profile:a aac_low",
		"-b:a 128k",
		"-ar 48000",
		"-ac 2",
		"-movflags +faststart",
		"-shortest",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("muxFFmpegArgs missing %q in %q", want, joined)
		}
	}

	ffmpegBin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}

	tmp := t.TempDir()
	vidPath := filepath.Join(tmp, "video.mp4")
	audPath := filepath.Join(tmp, "audio.wav")
	outPath := filepath.Join(tmp, "muxed.mp4")

	// Generate a 1s synthetic H.264 MP4 (with an existing audio stream) and a separate 1s WAV.
	if out, err := exec.Command(ffmpegBin,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=160x160:d=1:r=15",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1:sample_rate=44100",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ar", "44100", "-ac", "1",
		vidPath,
	).CombinedOutput(); err != nil {
		t.Fatalf("create synthetic video: %v (%s)", err, out)
	}
	if out, err := exec.Command(ffmpegBin,
		"-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=1:sample_rate=48000",
		"-ac", "2",
		audPath,
	).CombinedOutput(); err != nil {
		t.Fatalf("create synthetic audio: %v (%s)", err, out)
	}

	muxer := NewMuxer()
	if err := muxer.Mux(context.Background(), vidPath, audPath, outPath); err != nil {
		t.Fatalf("Muxer.Mux: %v", err)
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read mux output: %v", err)
	}

	// Verify +faststart placed moov box before mdat box at MP4 top level.
	moovOff, mdatOff := -1, -1
	for off := 0; off+8 <= len(data); {
		sz := int(binary.BigEndian.Uint32(data[off : off+4]))
		boxType := string(data[off+4 : off+8])
		if sz == 1 && off+16 <= len(data) {
			sz = int(binary.BigEndian.Uint64(data[off+8 : off+16]))
		} else if sz == 0 {
			sz = len(data) - off
		}
		if sz < 8 || off+sz > len(data) {
			break
		}
		if boxType == "moov" && moovOff < 0 {
			moovOff = off
		}
		if boxType == "mdat" && mdatOff < 0 {
			mdatOff = off
		}
		off += sz
	}
	if moovOff < 0 || mdatOff < 0 || moovOff >= mdatOff {
		t.Fatalf("expected moov before mdat (+faststart), got moov=%d mdat=%d", moovOff, mdatOff)
	}

	if ffprobeBin, err := exec.LookPath("ffprobe"); err == nil {
		probeOut, err := exec.Command(ffprobeBin,
			"-v", "error",
			"-select_streams", "a:0",
			"-show_entries", "stream=codec_name,sample_rate,channels",
			"-of", "default=noprint_wrappers=1",
			outPath,
		).Output()
		if err != nil {
			t.Fatalf("ffprobe muxed audio: %v", err)
		}
		info := string(probeOut)
		for _, want := range []string{"codec_name=aac", "sample_rate=48000", "channels=2"} {
			if !strings.Contains(info, want) {
				t.Errorf("ffprobe muxed audio missing %q in:\n%s", want, info)
			}
		}
	}
}
