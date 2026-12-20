package media

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

const (
	defaultS3Timeout        = 30 * time.Second
	maxS3ListResponseBytes  = 16 << 20 // 16 MiB
	maxS3ErrorBodyBytes     = 4096
	s3MemoryOpenThreshold   = 4 << 20 // 4 MiB; larger downloads spill to temp files
	s3ProbePrefix           = ".zenitcast-probe"
	s3MaxListKeysPerRequest = 1000
	maxS3Retries            = 2
	maxS3RetryAfterWait     = 5 * time.Second
)

var s3RetryBaseBackoff = 250 * time.Millisecond

// Compile-time assertions that S3Storage and HybridStorage implement Storage.
var (
	_ Storage = (*S3Storage)(nil)
	_ Storage = (*HybridStorage)(nil)
)

// S3Config configures an S3-compatible object storage backend.
type S3Config struct {
	Endpoint     string
	Region       string
	Bucket       string
	Prefix       string
	PathStyle    bool
	AllowPrivate bool
	Timeout      time.Duration
	Credentials  S3Credentials
	Limits       SizeLimits
	// HTTPClient overrides the HTTP client (intended for tests only).
	// When nil, a production client guarded by netguard is constructed.
	HTTPClient *http.Client
}

// S3ObjectInfo describes metadata returned by HEAD or ListObjectsV2.
type S3ObjectInfo struct {
	Key          string
	Size         int64
	LastModified time.Time
	ETag         string
}

// StorageProbeResult reports the outcome of a storage connectivity probe.
type StorageProbeResult struct {
	OK        bool   `json:"ok"`
	Backend   string `json:"backend"`
	LatencyMS int64  `json:"latencyMs"`
	Message   string `json:"message"`
}

// S3Storage implements Storage against an S3-compatible HTTP endpoint using
// pure-Go AWS Signature V4 signing.
type S3Storage struct {
	endpoint  *url.URL
	region    string
	bucket    string
	prefix    string
	pathStyle bool
	timeout   time.Duration
	creds     S3Credentials
	limits    SizeLimits
	client    *http.Client
	now       func() time.Time
}

// NewS3Storage validates cfg and constructs an S3Storage instance.
func NewS3Storage(cfg S3Config) (*S3Storage, error) {
	rawEndpoint := strings.TrimSpace(cfg.Endpoint)
	if rawEndpoint == "" {
		return nil, errors.New("media: s3 endpoint is required")
	}
	u, err := url.Parse(rawEndpoint)
	if err != nil {
		return nil, fmt.Errorf("media: invalid s3 endpoint: %s", redactS3(err.Error(), cfg.Credentials))
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("media: s3 endpoint scheme must be http or https, got %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("media: s3 endpoint host is required")
	}
	if u.User != nil {
		return nil, errors.New("media: s3 endpoint must not contain embedded credentials")
	}
	u.Scheme = scheme
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""

	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, errors.New("media: s3 bucket is required")
	}
	if strings.ContainsAny(bucket, "/\\\x00 \t\r\n:@?#[]%") || bucket == "." || bucket == ".." {
		return nil, fmt.Errorf("%w: invalid s3 bucket name", ErrInvalidMedia)
	}

	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		return nil, errors.New("media: s3 region is required")
	}

	prefix := strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	if prefix != "" {
		if err := validateS3ObjectKey(prefix); err != nil {
			return nil, fmt.Errorf("media: invalid s3 prefix: %w", err)
		}
	}

	if (cfg.Credentials.AccessKeyID == "") != (cfg.Credentials.SecretAccessKey == "") {
		return nil, errors.New("media: s3 access key ID and secret access key must both be set")
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultS3Timeout
	}

	client := cfg.HTTPClient
	if client == nil {
		dialer := &net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		tr := &http.Transport{
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: timeout,
		}
		blockPrivate := !cfg.AllowPrivate
		netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
			return netguard.Check(ap, blockPrivate)
		})
		client = &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	return &S3Storage{
		endpoint:  u,
		region:    region,
		bucket:    bucket,
		prefix:    prefix,
		pathStyle: cfg.PathStyle,
		timeout:   timeout,
		creds:     cfg.Credentials,
		limits:    cfg.Limits,
		client:    client,
		now:       time.Now,
	}, nil
}

// Put validates key, kind, size limits, and media payload safety before
// uploading data to S3.
func (s *S3Storage) Put(ctx context.Context, key string, kind domain.MediaKind, data []byte) (StoredFile, error) {
	if err := ctx.Err(); err != nil {
		return StoredFile{}, err
	}
	if !kind.Valid() {
		return StoredFile{}, fmt.Errorf("%w: unknown media kind %q", ErrInvalidMedia, kind)
	}
	if err := validateS3ObjectKey(key); err != nil {
		return StoredFile{}, err
	}
	if len(data) == 0 {
		return StoredFile{}, fmt.Errorf("%w: empty media payload", ErrInvalidMedia)
	}
	maxBytes := s.limits.ForKind(kind)
	if int64(len(data)) > maxBytes {
		return StoredFile{}, fmt.Errorf("%w: %d bytes exceeds %s limit of %d bytes", ErrTooLarge, len(data), kind, maxBytes)
	}
	meta, err := InspectMedia(data)
	if err != nil {
		return StoredFile{}, err
	}
	if meta.Kind != kind {
		return StoredFile{}, fmt.Errorf("%w: detected %s (%s) does not match requested kind %s", ErrUnsupportedMIME, meta.MIMEType, meta.Kind, kind)
	}

	digest := sha256Hex(data)
	if err := s.putRaw(ctx, s.fullKey(key), meta.MIMEType, data, digest); err != nil {
		return StoredFile{}, err
	}

	return StoredFile{
		Key:        key,
		Kind:       kind,
		MIMEType:   meta.MIMEType,
		Ext:        ExtensionForMIME(meta.MIMEType),
		SizeBytes:  int64(len(data)),
		SHA256:     digest,
		Width:      meta.Width,
		Height:     meta.Height,
		DurationMS: meta.DurationMS,
	}, nil
}

// Open downloads key (capped by configured limits) and returns a seekable
// reader alongside FileInfo. Objects larger than 4 MiB spill to a temp file
// that is removed on Close.
func (s *S3Storage) Open(ctx context.Context, key string) (io.ReadSeekCloser, os.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := validateS3ObjectKey(key); err != nil {
		return nil, nil, err
	}

	req, err := s.newRequest(ctx, http.MethodGet, s.fullKey(key), nil, nil, "", emptyPayloadSHA256)
	if err != nil {
		return nil, nil, err
	}
	resp, err := s.do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil, fmt.Errorf("media: s3 object %q: %w", key, os.ErrNotExist)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, s.statusError("get", resp)
	}

	maxBytes := s.maxOpenBytes()
	if resp.ContentLength > maxBytes {
		return nil, nil, fmt.Errorf("%w: %d bytes exceeds read limit of %d bytes", ErrTooLarge, resp.ContentLength, maxBytes)
	}

	modTime, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	name := path.Base(key)

	if resp.ContentLength > s3MemoryOpenThreshold {
		return s.spillToTempFile(resp.Body, name, modTime, maxBytes)
	}

	// Read up to threshold+1 first to decide between memory and temp file.
	limited := io.LimitReader(resp.Body, s3MemoryOpenThreshold+1)
	buf, err := io.ReadAll(limited)
	if err != nil {
		return nil, nil, fmt.Errorf("media: s3 read body: %s", redactS3(err.Error(), s.creds))
	}
	if int64(len(buf)) > maxBytes {
		return nil, nil, fmt.Errorf("%w: exceeds read limit of %d bytes", ErrTooLarge, maxBytes)
	}
	if int64(len(buf)) <= s3MemoryOpenThreshold {
		info := s3FileInfo{
			name:    name,
			size:    int64(len(buf)),
			modTime: modTime,
		}
		return &s3BytesReadSeekCloser{Reader: bytes.NewReader(buf)}, info, nil
	}

	// Body exceeded memory threshold: spill prefix + remainder to temp file.
	return s.spillToTempFile(io.MultiReader(bytes.NewReader(buf), resp.Body), name, modTime, maxBytes)
}

func (s *S3Storage) spillToTempFile(r io.Reader, name string, modTime time.Time, maxBytes int64) (io.ReadSeekCloser, os.FileInfo, error) {
	tmp, err := os.CreateTemp("", "zenitcast-s3-*")
	if err != nil {
		return nil, nil, errors.New("media: s3 create temp file failed")
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	written, err := io.Copy(tmp, io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, nil, fmt.Errorf("media: s3 buffer temp file: %s", redactS3(strings.ReplaceAll(err.Error(), tmpPath, "<tmp>"), s.creds))
	}
	if written > maxBytes {
		return nil, nil, fmt.Errorf("%w: exceeds read limit of %d bytes", ErrTooLarge, maxBytes)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return nil, nil, errors.New("media: s3 seek temp file failed")
	}
	cleanup = false
	info := s3FileInfo{
		name:    name,
		size:    written,
		modTime: modTime,
	}
	return &s3TempFileCloser{File: tmp, path: tmpPath}, info, nil
}

// Read downloads key into memory, enforcing maxBytes (or configured limits when
// maxBytes <= 0).
func (s *S3Storage) Read(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateS3ObjectKey(key); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = s.maxOpenBytes()
	}
	return s.getRaw(ctx, s.fullKey(key), maxBytes, key)
}

// Delete removes key from S3. HTTP 404 is treated as an idempotent success.
func (s *S3Storage) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateS3ObjectKey(key); err != nil {
		return err
	}
	return s.deleteRaw(ctx, s.fullKey(key))
}

// Path always returns an error because S3 objects have no local filesystem path.
func (s *S3Storage) Path(string) (string, error) {
	return "", errors.New("media: s3 object has no local filesystem path")
}

// Head retrieves object metadata for key without downloading its body.
func (s *S3Storage) Head(ctx context.Context, key string) (S3ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return S3ObjectInfo{}, err
	}
	if err := validateS3ObjectKey(key); err != nil {
		return S3ObjectInfo{}, err
	}

	req, err := s.newRequest(ctx, http.MethodHead, s.fullKey(key), nil, nil, "", emptyPayloadSHA256)
	if err != nil {
		return S3ObjectInfo{}, err
	}
	resp, err := s.do(req)
	if err != nil {
		return S3ObjectInfo{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return S3ObjectInfo{}, fmt.Errorf("media: s3 object %q: %w", key, os.ErrNotExist)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return S3ObjectInfo{}, s.statusError("head", resp)
	}

	modTime, _ := http.ParseTime(resp.Header.Get("Last-Modified"))
	size := resp.ContentLength
	if size < 0 {
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			if parsed, parseErr := strconv.ParseInt(cl, 10, 64); parseErr == nil {
				size = parsed
			}
		}
		if size < 0 {
			size = 0
		}
	}

	return S3ObjectInfo{
		Key:          key,
		Size:         size,
		LastModified: modTime,
		ETag:         strings.Trim(strings.TrimSpace(resp.Header.Get("ETag")), "\""),
	}, nil
}

type listBucketResultXML struct {
	IsTruncated           bool                  `xml:"IsTruncated"`
	NextContinuationToken string                `xml:"NextContinuationToken"`
	Contents              []listBucketObjectXML `xml:"Contents"`
}

type listBucketObjectXML struct {
	Key          string `xml:"Key"`
	Size         int64  `xml:"Size"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
}

// ListObjects lists objects under prefix (relative to the configured storage
// prefix) using S3 ListObjectsV2 pagination. When maxKeys <= 0, all matching
// objects are returned.
func (s *S3Storage) ListObjects(ctx context.Context, prefix string, maxKeys int) ([]S3ObjectInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	relPrefix := strings.TrimPrefix(prefix, "/")
	if relPrefix != "" {
		clean := strings.TrimRight(relPrefix, "/")
		if clean != "" {
			if err := validateS3ObjectKey(clean); err != nil {
				return nil, err
			}
		}
	}
	effectivePrefix := s.fullKey(relPrefix)

	var results []S3ObjectInfo
	continuationToken := ""
	seenTokens := make(map[string]struct{})

	for {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		q := url.Values{}
		q.Set("list-type", "2")
		if effectivePrefix != "" {
			q.Set("prefix", effectivePrefix)
		}
		if continuationToken != "" {
			q.Set("continuation-token", continuationToken)
		}
		if maxKeys > 0 {
			remaining := maxKeys - len(results)
			if remaining <= 0 {
				break
			}
			batch := remaining
			if batch > s3MaxListKeysPerRequest {
				batch = s3MaxListKeysPerRequest
			}
			q.Set("max-keys", strconv.Itoa(batch))
		}

		req, err := s.newRequest(ctx, http.MethodGet, "", q, nil, "", emptyPayloadSHA256)
		if err != nil {
			return results, err
		}
		resp, err := s.do(req)
		if err != nil {
			return results, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxS3ListResponseBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return results, fmt.Errorf("media: s3 list read: %s", redactS3(readErr.Error(), s.creds))
		}
		if int64(len(body)) > maxS3ListResponseBytes {
			return results, fmt.Errorf("%w: s3 list response exceeded %d bytes", ErrTooLarge, maxS3ListResponseBytes)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return results, fmt.Errorf("media: s3 list failed with HTTP %d: %s", resp.StatusCode, redactS3(strings.TrimSpace(string(truncateBytes(body, maxS3ErrorBodyBytes))), s.creds))
		}

		var parsed listBucketResultXML
		if err := xml.Unmarshal(body, &parsed); err != nil {
			return results, fmt.Errorf("media: s3 list decode xml: %s", redactS3(err.Error(), s.creds))
		}

		for _, item := range parsed.Contents {
			var modTime time.Time
			if item.LastModified != "" {
				if t, parseErr := time.Parse(time.RFC3339Nano, item.LastModified); parseErr == nil {
					modTime = t
				}
			}
			results = append(results, S3ObjectInfo{
				Key:          s.stripPrefix(item.Key),
				Size:         item.Size,
				LastModified: modTime,
				ETag:         strings.Trim(strings.TrimSpace(item.ETag), "\""),
			})
			if maxKeys > 0 && len(results) >= maxKeys {
				return results, nil
			}
		}

		if !parsed.IsTruncated {
			break
		}
		next := strings.TrimSpace(parsed.NextContinuationToken)
		if next == "" {
			return results, errors.New("media: s3 list truncated without continuation token")
		}
		if _, dup := seenTokens[next]; dup {
			return results, errors.New("media: s3 list returned duplicate continuation token")
		}
		seenTokens[next] = struct{}{}
		continuationToken = next
	}

	return results, nil
}

// Probe performs a lightweight write -> read -> verify -> delete round-trip
// under <prefix>/.zenitcast-probe/<uuid> and returns latency and status.
func (s *S3Storage) Probe(ctx context.Context) (StorageProbeResult, error) {
	start := time.Now()
	probeID := uuid.NewString()
	relKey := s3ProbePrefix + "/" + probeID
	fullKey := s.fullKey(relKey)
	payload := []byte("zenitcast-s3-probe:" + probeID)
	digest := sha256Hex(payload)

	res := StorageProbeResult{
		Backend: "s3",
	}

	if err := s.putRaw(ctx, fullKey, "text/plain", payload, digest); err != nil {
		res.LatencyMS = time.Since(start).Milliseconds()
		res.Message = fmt.Sprintf("S3-Schreibtest fehlgeschlagen: %s", redactS3(err.Error(), s.creds))
		return res, err
	}

	// Best-effort cleanup of the probe object even if read/verify fails.
	cleanup := true
	defer func() {
		if cleanup {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = s.deleteRaw(cleanupCtx, fullKey)
		}
	}()

	got, err := s.getRaw(ctx, fullKey, int64(len(payload))+64, relKey)
	if err != nil {
		res.LatencyMS = time.Since(start).Milliseconds()
		res.Message = fmt.Sprintf("S3-Lesetest fehlgeschlagen: %s", redactS3(err.Error(), s.creds))
		return res, err
	}
	if !bytes.Equal(got, payload) {
		err = errors.New("media: s3 probe payload mismatch")
		res.LatencyMS = time.Since(start).Milliseconds()
		res.Message = "S3-Prüfobjekt stimmt nicht mit dem geschriebenen Inhalt überein."
		return res, err
	}

	if err := s.deleteRaw(ctx, fullKey); err != nil {
		cleanup = false
		res.LatencyMS = time.Since(start).Milliseconds()
		res.Message = fmt.Sprintf("S3-Löschtest fehlgeschlagen: %s", redactS3(err.Error(), s.creds))
		return res, err
	}
	cleanup = false

	res.OK = true
	res.LatencyMS = time.Since(start).Milliseconds()
	res.Message = fmt.Sprintf("S3-Speicher erreichbar (%d ms)", res.LatencyMS)
	return res, nil
}

// DeleteOlderThan lists objects under the configured prefix and deletes every
// object whose LastModified timestamp is strictly before cutoff.
func (s *S3Storage) DeleteOlderThan(ctx context.Context, cutoff time.Time) (int, error) {
	keys, _, err := s.deleteOlderThanKeys(ctx, cutoff)
	return len(keys), err
}

func (s *S3Storage) deleteOlderThanKeys(ctx context.Context, cutoff time.Time) ([]string, map[string]struct{}, error) {
	objects, err := s.ListObjects(ctx, "", 0)
	if err != nil {
		return nil, nil, err
	}
	var deleted []string
	live := make(map[string]struct{}, len(objects))
	for _, obj := range objects {
		if err := ctx.Err(); err != nil {
			return deleted, live, err
		}
		if obj.LastModified.IsZero() || !obj.LastModified.Before(cutoff) {
			live[obj.Key] = struct{}{}
			continue
		}
		if err := s.Delete(ctx, obj.Key); err != nil {
			return deleted, live, err
		}
		deleted = append(deleted, obj.Key)
	}
	return deleted, live, nil
}

func (s *S3Storage) putRaw(ctx context.Context, fullKey, contentType string, data []byte, payloadHash string) error {
	req, err := s.newRequest(ctx, http.MethodPut, fullKey, nil, data, contentType, payloadHash)
	if err != nil {
		return err
	}
	resp, err := s.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s.statusError("put", resp)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

func (s *S3Storage) getRaw(ctx context.Context, fullKey string, maxBytes int64, displayKey string) ([]byte, error) {
	req, err := s.newRequest(ctx, http.MethodGet, fullKey, nil, nil, "", emptyPayloadSHA256)
	if err != nil {
		return nil, err
	}
	resp, err := s.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("media: s3 object %q: %w", displayKey, os.ErrNotExist)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, s.statusError("get", resp)
	}
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds read limit of %d bytes", ErrTooLarge, resp.ContentLength, maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("media: s3 read body: %s", redactS3(err.Error(), s.creds))
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: exceeds read limit of %d bytes", ErrTooLarge, maxBytes)
	}
	return data, nil
}

func (s *S3Storage) deleteRaw(ctx context.Context, fullKey string) error {
	req, err := s.newRequest(ctx, http.MethodDelete, fullKey, nil, nil, "", emptyPayloadSHA256)
	if err != nil {
		return err
	}
	resp, err := s.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	return s.statusError("delete", resp)
}

func (s *S3Storage) newRequest(ctx context.Context, method, fullKey string, query url.Values, body []byte, contentType, payloadHash string) (*http.Request, error) {
	u := s.objectURL(fullKey, query)
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return nil, fmt.Errorf("media: build s3 request: %s", redactS3(err.Error(), s.creds))
	}
	// Preserve canonical URI path and canonical query string on the wire.
	req.URL.Path = u.Path
	req.URL.RawPath = u.RawPath
	req.URL.RawQuery = u.RawQuery
	req.Host = u.Host
	if len(body) > 0 {
		req.ContentLength = int64(len(body))
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	signS3Request(req, s.creds, s.region, payloadHash, s.now())
	return req, nil
}

func (s *S3Storage) objectURL(fullKey string, query url.Values) *url.URL {
	u := *s.endpoint
	basePath := strings.TrimRight(s.endpoint.Path, "/")
	if s.pathStyle {
		u.Path = basePath + "/" + s.bucket
		if fullKey != "" {
			u.Path += "/" + strings.TrimPrefix(fullKey, "/")
		} else if len(query) > 0 {
			u.Path += "/"
		}
	} else {
		host := s.bucket + "." + s.endpoint.Hostname()
		if port := s.endpoint.Port(); port != "" {
			u.Host = net.JoinHostPort(host, port)
		} else {
			u.Host = host
		}
		if fullKey != "" {
			u.Path = basePath + "/" + strings.TrimPrefix(fullKey, "/")
		} else {
			u.Path = basePath + "/"
		}
	}
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
	}
	u.RawPath = awsURIEncode(u.Path, true)
	u.RawQuery = canonicalS3Query(query)
	return &u
}

func isRetryableS3Status(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func parseS3RetryAfter(h string) (time.Duration, bool) {
	s := strings.TrimSpace(h)
	if s == "" {
		return 0, false
	}
	secs, err := strconv.ParseInt(s, 10, 64)
	if err != nil || secs < 0 {
		return 0, false
	}
	maxSecs := int64(maxS3RetryAfterWait / time.Second)
	if secs > maxSecs {
		return maxS3RetryAfterWait, true
	}
	return time.Duration(secs) * time.Second, true
}

func s3RetryDelay(attempt int, retryAfter string) time.Duration {
	if d, ok := parseS3RetryAfter(retryAfter); ok {
		return d
	}
	d := s3RetryBaseBackoff << attempt
	if d <= 0 || d > maxS3RetryAfterWait {
		return maxS3RetryAfterWait
	}
	return d
}

// do executes req with bounded retries on transient HTTP 429/502/503/504
// responses when the request body is absent or rewindable via GetBody.
// Transport errors are redacted while preserving errors.Is matching via
// redactedError.
func (s *S3Storage) do(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	canReplay := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
	getBody := req.GetBody
	payloadHash := req.Header.Get("x-amz-content-sha256")
	cur := req
	for attempt := 0; ; attempt++ {
		resp, err := s.client.Do(cur)
		if err != nil {
			return nil, &redactedError{
				msg: fmt.Sprintf("media: s3 %s request failed: %s", strings.ToLower(req.Method), redactS3(err.Error(), s.creds)),
				raw: err,
			}
		}
		if !canReplay || !isRetryableS3Status(resp.StatusCode) || attempt >= maxS3Retries {
			return resp, nil
		}
		wait := s3RetryDelay(attempt, resp.Header.Get("Retry-After"))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxS3ErrorBodyBytes))
		_ = resp.Body.Close()

		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		} else if err := ctx.Err(); err != nil {
			return nil, err
		}

		next := req.Clone(ctx)
		if getBody != nil {
			body, gErr := getBody()
			if gErr != nil {
				return nil, &redactedError{
					msg: fmt.Sprintf("media: s3 %s replay body failed: %s", strings.ToLower(req.Method), redactS3(gErr.Error(), s.creds)),
					raw: gErr,
				}
			}
			next.Body = body
			next.GetBody = getBody
		}
		signS3Request(next, s.creds, s.region, payloadHash, s.now())
		cur = next
	}
}

func (s *S3Storage) statusError(op string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxS3ErrorBodyBytes))
	msg := redactS3(strings.TrimSpace(string(body)), s.creds)
	if msg == "" {
		return fmt.Errorf("media: s3 %s failed with HTTP %d", op, resp.StatusCode)
	}
	return fmt.Errorf("media: s3 %s failed with HTTP %d: %s", op, resp.StatusCode, msg)
}

func (s *S3Storage) fullKey(relKey string) string {
	rel := strings.TrimPrefix(relKey, "/")
	if s.prefix == "" {
		return rel
	}
	if rel == "" {
		return s.prefix + "/"
	}
	return s.prefix + "/" + rel
}

func (s *S3Storage) stripPrefix(fullKey string) string {
	if s.prefix == "" {
		return fullKey
	}
	return strings.TrimPrefix(fullKey, s.prefix+"/")
}

func (s *S3Storage) maxOpenBytes() int64 {
	maxBytes := s.limits.ForKind(domain.MediaKindImage)
	if v := s.limits.ForKind(domain.MediaKindVideo); v > maxBytes {
		maxBytes = v
	}
	if a := s.limits.ForKind(domain.MediaKindAudio); a > maxBytes {
		maxBytes = a
	}
	return maxBytes
}

func validateS3ObjectKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("%w: empty key", ErrPathTraversal)
	}
	if strings.ContainsRune(key, '\x00') {
		return fmt.Errorf("%w: null byte in key", ErrPathTraversal)
	}
	if strings.ContainsRune(key, '\\') {
		return fmt.Errorf("%w: backslash in key", ErrPathTraversal)
	}
	if strings.HasPrefix(key, "/") {
		return fmt.Errorf("%w: absolute path not allowed", ErrPathTraversal)
	}
	if len(key) >= 2 && isASCIIAlpha(key[0]) && key[1] == ':' {
		return fmt.Errorf("%w: drive prefix not allowed", ErrPathTraversal)
	}
	for _, p := range strings.Split(key, "/") {
		if p == "" || p == "." || p == ".." {
			return fmt.Errorf("%w: invalid path segment %q", ErrPathTraversal, p)
		}
	}
	return nil
}

func truncateBytes(b []byte, max int) []byte {
	if len(b) <= max {
		return b
	}
	return b[:max]
}

type s3BytesReadSeekCloser struct {
	*bytes.Reader
}

func (*s3BytesReadSeekCloser) Close() error { return nil }

type s3TempFileCloser struct {
	*os.File
	path string
}

func (f *s3TempFileCloser) Close() error {
	closeErr := f.File.Close()
	rmErr := os.Remove(f.path)
	if closeErr != nil {
		return closeErr
	}
	if rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return rmErr
	}
	return nil
}

type s3FileInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (i s3FileInfo) Name() string       { return i.name }
func (i s3FileInfo) Size() int64        { return i.size }
func (i s3FileInfo) Mode() os.FileMode  { return 0o640 }
func (i s3FileInfo) ModTime() time.Time { return i.modTime }
func (i s3FileInfo) IsDir() bool        { return false }
func (i s3FileInfo) Sys() any           { return nil }

// HybridStorage uses S3Storage as the durable primary backend and LocalStorage
// as a transparent read/write cache (and local path source for ffmpeg).
type HybridStorage struct {
	s3    *S3Storage
	local *LocalStorage
}

// NewHybridStorage creates a HybridStorage backed by s3 and local.
func NewHybridStorage(s3 *S3Storage, local *LocalStorage) *HybridStorage {
	return &HybridStorage{
		s3:    s3,
		local: local,
	}
}

// Put writes to S3Storage first (authoritative primary) and mirrors to
// LocalStorage on a best-effort basis.
func (h *HybridStorage) Put(ctx context.Context, key string, kind domain.MediaKind, data []byte) (StoredFile, error) {
	if h.s3 == nil {
		return StoredFile{}, errors.New("media: hybrid storage s3 backend is nil")
	}
	stored, err := h.s3.Put(ctx, key, kind, data)
	if err != nil {
		return StoredFile{}, err
	}
	if h.local != nil {
		if _, localErr := h.local.Put(ctx, key, kind, data); localErr != nil {
			_ = h.local.Delete(context.WithoutCancel(ctx), key)
		}
	}
	return stored, nil
}

// Open serves key from LocalStorage when cached; on a cache miss it fetches
// from S3Storage, repopulates the local mirror best-effort, and returns the
// opened reader.
func (h *HybridStorage) Open(ctx context.Context, key string) (io.ReadSeekCloser, os.FileInfo, error) {
	if h.local != nil {
		rc, info, err := h.local.Open(ctx, key)
		if err == nil {
			return rc, info, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
	}
	if h.s3 == nil {
		return nil, nil, fmt.Errorf("media: hybrid object %q: %w", key, os.ErrNotExist)
	}

	rc, info, err := h.s3.Open(ctx, key)
	if err != nil {
		return nil, nil, err
	}
	if h.local != nil && info != nil && info.Size() <= s3MemoryOpenThreshold {
		data, readErr := io.ReadAll(io.LimitReader(rc, s3MemoryOpenThreshold+1))
		_ = rc.Close()
		if readErr != nil {
			return nil, nil, readErr
		}
		h.mirrorLocal(ctx, key, data)
		if localRC, localInfo, openErr := h.local.Open(ctx, key); openErr == nil {
			return localRC, localInfo, nil
		}
		return &s3BytesReadSeekCloser{Reader: bytes.NewReader(data)}, info, nil
	}
	return rc, info, nil
}

// Read serves key from LocalStorage when cached; on a cache miss it fetches
// from S3Storage and repopulates LocalStorage best-effort.
func (h *HybridStorage) Read(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if h.local != nil {
		data, err := h.local.Read(ctx, key, maxBytes)
		if err == nil {
			return data, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if h.s3 == nil {
		return nil, fmt.Errorf("media: hybrid object %q: %w", key, os.ErrNotExist)
	}

	data, err := h.s3.Read(ctx, key, maxBytes)
	if err != nil {
		return nil, err
	}
	h.mirrorLocal(ctx, key, data)
	return data, nil
}

// Path ensures key exists on the local filesystem cache (fetching from S3 if
// absent) and returns its safe local path for tools such as ffmpeg.
func (h *HybridStorage) Path(key string) (string, error) {
	if h.local == nil {
		return "", errors.New("media: hybrid storage has no local cache configured")
	}
	p, err := h.local.Path(key)
	if err != nil {
		return "", err
	}
	if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
		return p, nil
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return "", statErr
	}
	if h.s3 == nil {
		return "", fmt.Errorf("media: hybrid object %q: %w", key, os.ErrNotExist)
	}

	ctx, cancel := context.WithTimeout(context.Background(), h.s3.timeout)
	defer cancel()
	data, err := h.s3.Read(ctx, key, h.s3.maxOpenBytes())
	if err != nil {
		return "", err
	}
	meta, err := InspectMedia(data)
	if err != nil {
		return "", err
	}
	if _, err := h.local.Put(ctx, key, meta.Kind, data); err != nil {
		return "", err
	}
	return p, nil
}

// Delete removes key from both S3Storage and LocalStorage.
func (h *HybridStorage) Delete(ctx context.Context, key string) error {
	var s3Err, localErr error
	if h.s3 != nil {
		s3Err = h.s3.Delete(ctx, key)
	}
	if h.local != nil {
		localErr = h.local.Delete(ctx, key)
		if errors.Is(localErr, os.ErrNotExist) {
			localErr = nil
		}
	}
	return errors.Join(s3Err, localErr)
}

// Probe delegates connectivity verification to S3Storage and marks the
// backend as "hybrid".
func (h *HybridStorage) Probe(ctx context.Context) (StorageProbeResult, error) {
	if h.s3 == nil {
		return StorageProbeResult{
			OK:      false,
			Backend: "hybrid",
			Message: "S3-Backend ist nicht konfiguriert.",
		}, errors.New("media: hybrid storage s3 backend is nil")
	}
	res, err := h.s3.Probe(ctx)
	res.Backend = "hybrid"
	return res, err
}

// DeleteOlderThan removes objects older than cutoff from S3Storage, deletes
// their local mirrors, and sweeps any remaining local mirror files older than
// cutoff.
func (h *HybridStorage) DeleteOlderThan(ctx context.Context, cutoff time.Time) (int, error) {
	if h.s3 == nil {
		return 0, errors.New("media: hybrid storage s3 backend is nil")
	}
	deletedKeys, liveKeys, s3Err := h.s3.deleteOlderThanKeys(ctx, cutoff)
	err := s3Err
	count := len(deletedKeys)
	if h.local != nil {
		for _, k := range deletedKeys {
			if delErr := h.local.Delete(ctx, k); delErr != nil && !errors.Is(delErr, os.ErrNotExist) && err == nil {
				err = delErr
			}
		}
		if s3Err == nil {
			if age := time.Since(cutoff); age > 0 {
				swept, sweepErr := h.local.SweepOrphans(ctx, liveKeys, age)
				count += swept
				if sweepErr != nil && err == nil {
					err = sweepErr
				}
			}
		}
	}
	return count, err
}

func (h *HybridStorage) mirrorLocal(ctx context.Context, key string, data []byte) {
	if h.local == nil || len(data) == 0 {
		return
	}
	meta, err := InspectMedia(data)
	if err != nil {
		return
	}
	_, _ = h.local.Put(ctx, key, meta.Kind, data)
}
