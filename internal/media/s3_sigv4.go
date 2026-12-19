package media

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	s3SigV4Algorithm   = "AWS4-HMAC-SHA256"
	s3SigV4Service     = "s3"
	s3SigV4Terminator  = "aws4_request"
	s3SigV4TimeFormat  = "20060102T150405Z"
	s3SigV4DateFormat  = "20060102"
	emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// S3Credentials holds static or temporary AWS Signature V4 credentials.
// Its String and GoString methods always redact all secret material.
type S3Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// String always returns a redacted placeholder to prevent credential leaks.
func (S3Credentials) String() string { return "[REDACTED]" }

// GoString always returns a redacted placeholder to prevent credential leaks.
func (S3Credentials) GoString() string { return "[REDACTED]" }

var (
	authHeaderValuePattern = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*)([^\r\n]+)`)
	amzTokenHeaderPattern  = regexp.MustCompile(`(?i)(x-amz-security-token\s*[:=]\s*)([^\r\n]+)`)
	sigV4HeaderPattern     = regexp.MustCompile(`(?i)AWS4-HMAC-SHA256\s+Credential=[^,\r\n"]+(?:,\s*SignedHeaders=[^,\r\n"]+)?(?:,\s*Signature=[0-9a-fA-F]+)?`)
	amzSignaturePattern    = regexp.MustCompile(`(?i)(x-amz-signature=)[^&\s"']+`)
	amzCredentialPattern   = regexp.MustCompile(`(?i)(x-amz-credential=)[^&\s"']+`)
	amzTokenPattern        = regexp.MustCompile(`(?i)(x-amz-security-token=)[^&\s"']+`)
	xmlAccessKeyPattern    = regexp.MustCompile(`(?i)(<(?:AWS)?AccessKeyId>)[^<]+(</(?:AWS)?AccessKeyId>)`)
	xmlSecretKeyPattern    = regexp.MustCompile(`(?i)(<SecretAccessKey>)[^<]+(</SecretAccessKey>)`)
	xmlSessionTokenPattern = regexp.MustCompile(`(?i)(<(?:Session|Security)Token>)[^<]+(</(?:Session|Security)Token>)`)
	xmlSignaturePattern    = regexp.MustCompile(`(?i)(<SignatureProvided>)[^<]+(</SignatureProvided>)`)
)

// sha256Hex computes the lowercase hex-encoded SHA-256 digest of data.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// hmacSHA256 computes HMAC-SHA256(key, data).
func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

// signS3Request signs req in-place using AWS Signature Version 4 (AWS4-HMAC-SHA256).
func signS3Request(req *http.Request, creds S3Credentials, region string, payloadHash string, now time.Time) {
	if payloadHash == "" {
		payloadHash = emptyPayloadSHA256
	}
	utc := now.UTC()
	amzDate := utc.Format(s3SigV4TimeFormat)
	dateStamp := utc.Format(s3SigV4DateFormat)

	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	if creds.SessionToken != "" {
		req.Header.Set("x-amz-security-token", creds.SessionToken)
	} else {
		req.Header.Del("x-amz-security-token")
	}

	host := req.Host
	if host == "" && req.URL != nil {
		host = req.URL.Host
	}

	headerMap := map[string]string{
		"host":                 strings.TrimSpace(host),
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := normalizeHeaderValue(req.Header.Get("Content-Type")); ct != "" {
		headerMap["content-type"] = ct
	}
	if creds.SessionToken != "" {
		headerMap["x-amz-security-token"] = normalizeHeaderValue(creds.SessionToken)
	}

	headerNames := make([]string, 0, len(headerMap))
	for k := range headerMap {
		headerNames = append(headerNames, k)
	}
	sort.Strings(headerNames)

	var canonicalHeaders strings.Builder
	for _, name := range headerNames {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(headerMap[name])
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(headerNames, ";")

	canonicalURI := canonicalS3URI(req.URL)
	canonicalQuery := canonicalS3Query(req.URL.Query())

	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := dateStamp + "/" + region + "/" + s3SigV4Service + "/" + s3SigV4Terminator
	stringToSign := strings.Join([]string{
		s3SigV4Algorithm,
		amzDate,
		scope,
		sha256Hex([]byte(canonicalRequest)),
	}, "\n")

	kDate := hmacSHA256([]byte("AWS4"+creds.SecretAccessKey), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(s3SigV4Service))
	kSigning := hmacSHA256(kService, []byte(s3SigV4Terminator))
	signature := hex.EncodeToString(hmacSHA256(kSigning, []byte(stringToSign)))

	auth := s3SigV4Algorithm +
		" Credential=" + creds.AccessKeyID + "/" + scope +
		", SignedHeaders=" + signedHeaders +
		", Signature=" + signature
	req.Header.Set("Authorization", auth)
}

func normalizeHeaderValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	return strings.Join(strings.Fields(v), " ")
}

func canonicalS3URI(u *url.URL) string {
	if u == nil || u.Path == "" {
		return "/"
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return awsURIEncode(p, true)
}

func canonicalS3Query(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	type kv struct {
		k string
		v string
	}
	pairs := make([]kv, 0, len(values))
	for k, vals := range values {
		ek := awsURIEncode(k, false)
		if len(vals) == 0 {
			pairs = append(pairs, kv{k: ek, v: ""})
			continue
		}
		for _, v := range vals {
			pairs = append(pairs, kv{k: ek, v: awsURIEncode(v, false)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k != pairs[j].k {
			return pairs[i].k < pairs[j].k
		}
		return pairs[i].v < pairs[j].v
	})
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.k)
		b.WriteByte('=')
		b.WriteString(p.v)
	}
	return b.String()
}

// awsURIEncode percent-encodes s according to AWS SigV4 rules (RFC 3986
// unreserved characters remain unencoded; spaces become %20). When
// preserveSlash is true, '/' is left unencoded for canonical URIs.
func awsURIEncode(s string, preserveSlash bool) string {
	const upperHex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' ||
			(preserveSlash && c == '/') {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(upperHex[c>>4])
		b.WriteByte(upperHex[c&0x0F])
	}
	return b.String()
}

// redactS3 removes credential material (raw and URL-encoded), Authorization
// headers, SigV4 query parameters, and sensitive S3 XML fields from s.
func redactS3(s string, creds S3Credentials) string {
	if s == "" {
		return ""
	}
	seen := make(map[string]struct{}, 9)
	secrets := make([]string, 0, 9)
	addSecret := func(v string) {
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		secrets = append(secrets, v)
	}
	for _, secret := range []string{creds.SecretAccessKey, creds.SessionToken, creds.AccessKeyID} {
		addSecret(secret)
		if secret != "" {
			addSecret(url.QueryEscape(secret))
			addSecret(url.PathEscape(secret))
			addSecret(awsURIEncode(secret, false))
		}
	}
	sort.Slice(secrets, func(i, j int) bool {
		return len(secrets[i]) > len(secrets[j])
	})
	for _, secret := range secrets {
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
	}
	s = sigV4HeaderPattern.ReplaceAllString(s, "[REDACTED]")
	s = authHeaderValuePattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = amzTokenHeaderPattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = amzSignaturePattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = amzCredentialPattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = amzTokenPattern.ReplaceAllString(s, "${1}[REDACTED]")
	s = xmlAccessKeyPattern.ReplaceAllString(s, "${1}[REDACTED]${2}")
	s = xmlSecretKeyPattern.ReplaceAllString(s, "${1}[REDACTED]${2}")
	s = xmlSessionTokenPattern.ReplaceAllString(s, "${1}[REDACTED]${2}")
	s = xmlSignaturePattern.ReplaceAllString(s, "${1}[REDACTED]${2}")
	return s
}
