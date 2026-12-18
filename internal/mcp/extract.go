package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

type callToolRawResult struct {
	Content []contentItem `json:"content"`
	IsError bool          `json:"isError"`
}

type contentItem struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	Data     string        `json:"data,omitempty"`
	MIMEType string        `json:"mimeType,omitempty"`
	URI      string        `json:"uri,omitempty"`
	Name     string        `json:"name,omitempty"`
	Resource *resourceBody `json:"resource,omitempty"`
}

type resourceBody struct {
	URI      string `json:"uri,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

func extractCallResult(ctx context.Context, raw json.RawMessage, httpClient *http.Client, maxMediaBytes int64, secrets []string) (CallResult, error) {
	res := CallResult{Raw: raw}
	if maxMediaBytes <= 0 {
		maxMediaBytes = DefaultMaxMediaBytes
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return res, nil
	}
	var parsed callToolRawResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return res, fmt.Errorf("%w: invalid tools/call result: %s", ErrInvalidResponse, Redact(err.Error(), secrets...))
	}
	res.IsError = parsed.IsError

	var texts []string
	for _, item := range parsed.Content {
		switch strings.ToLower(item.Type) {
		case "text":
			if item.Text != "" {
				texts = append(texts, item.Text)
				items, err := extractMediaFromTextJSON(ctx, item.Text, httpClient, maxMediaBytes, secrets)
				if err != nil {
					if errors.Is(err, ErrMediaTooLarge) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						return res, err
					}
					// If the text happened to look like JSON but downloading a URL failed,
					// return the error so callers see SSRF/network blocks clearly.
					return res, err
				}
				res.Media = append(res.Media, items...)
			}
		case "image", "audio", "video":
			if item.Data != "" {
				mi, err := decodeBase64Media(item.Data, strings.ToLower(item.Type), item.MIMEType, item.Name, maxMediaBytes)
				if err != nil {
					return res, err
				}
				res.Media = append(res.Media, mi)
			} else if isHTTPURL(item.URI) {
				mi, err := downloadMedia(ctx, httpClient, item.URI, strings.ToLower(item.Type), item.MIMEType, item.Name, maxMediaBytes, secrets)
				if err != nil {
					return res, err
				}
				res.Media = append(res.Media, mi)
			}
		case "resource":
			if item.Resource == nil {
				continue
			}
			if item.Resource.Text != "" {
				texts = append(texts, item.Resource.Text)
			}
			if item.Resource.Blob != "" {
				mi, err := decodeBase64Media(item.Resource.Blob, "", item.Resource.MIMEType, filenameFromURI(item.Resource.URI), maxMediaBytes)
				if err != nil {
					return res, err
				}
				res.Media = append(res.Media, mi)
			} else if isHTTPURL(item.Resource.URI) {
				mi, err := downloadMedia(ctx, httpClient, item.Resource.URI, "", item.Resource.MIMEType, filenameFromURI(item.Resource.URI), maxMediaBytes, secrets)
				if err != nil {
					return res, err
				}
				res.Media = append(res.Media, mi)
			}
		case "resource_link":
			if isHTTPURL(item.URI) {
				fn := item.Name
				if fn == "" {
					fn = filenameFromURI(item.URI)
				}
				mi, err := downloadMedia(ctx, httpClient, item.URI, "", item.MIMEType, fn, maxMediaBytes, secrets)
				if err != nil {
					return res, err
				}
				res.Media = append(res.Media, mi)
			}
		}
	}
	res.Text = strings.Join(texts, "\n")
	return res, nil
}

func extractMediaFromTextJSON(ctx context.Context, text string, httpClient *http.Client, maxMediaBytes int64, secrets []string) ([]MediaItem, error) {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return nil, nil
	}
	var payload any
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return nil, nil
	}
	var candidates []extractedCandidate
	collectMediaCandidates(payload, "", &candidates)
	if len(candidates) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(candidates))
	var out []MediaItem
	for _, c := range candidates {
		if c.url != "" {
			if !isHTTPURL(c.url) || seen[c.url] {
				continue
			}
			seen[c.url] = true
			mi, err := downloadMedia(ctx, httpClient, c.url, c.kind, c.mimeType, filenameFromURI(c.url), maxMediaBytes, secrets)
			if err != nil {
				return nil, err
			}
			out = append(out, mi)
		} else if c.b64 != "" {
			mi, err := decodeBase64Media(c.b64, c.kind, c.mimeType, c.filename, maxMediaBytes)
			if err != nil {
				return nil, err
			}
			out = append(out, mi)
		}
	}
	return out, nil
}

type extractedCandidate struct {
	kind     string
	url      string
	b64      string
	mimeType string
	filename string
}

func collectMediaCandidates(v any, hintedKind string, out *[]extractedCandidate) {
	switch x := v.(type) {
	case map[string]any:
		// Check explicit direct media keys first.
		checkURLKey := func(key, kind string) {
			if s, ok := x[key].(string); ok && isHTTPURL(s) {
				*out = append(*out, extractedCandidate{
					kind:     firstNonEmpty(kind, hintedKind),
					url:      s,
					mimeType: stringField(x, "mime_type", "mimeType", "content_type"),
					filename: stringField(x, "filename", "name"),
				})
			}
		}
		checkURLKey("image_url", "image")
		checkURLKey("imageUrl", "image")
		checkURLKey("video_url", "video")
		checkURLKey("videoUrl", "video")
		checkURLKey("audio_url", "audio")
		checkURLKey("audioUrl", "audio")
		if s, ok := x["url"].(string); ok && isHTTPURL(s) {
			*out = append(*out, extractedCandidate{
				kind:     firstNonEmpty(stringField(x, "kind", "type"), hintedKind),
				url:      s,
				mimeType: stringField(x, "mime_type", "mimeType", "content_type"),
				filename: stringField(x, "filename", "name"),
			})
		}
		if b64 := stringField(x, "b64_json", "b64Json"); b64 != "" {
			*out = append(*out, extractedCandidate{
				kind:     firstNonEmpty(stringField(x, "kind", "type"), hintedKind),
				b64:      b64,
				mimeType: stringField(x, "mime_type", "mimeType", "content_type"),
				filename: stringField(x, "filename", "name"),
			})
		}
		for _, arrKey := range []struct {
			key  string
			kind string
		}{
			{"images", "image"},
			{"videos", "video"},
			{"audio", "audio"},
			{"data", hintedKind},
		} {
			if arr, ok := x[arrKey.key].([]any); ok {
				for _, elem := range arr {
					collectMediaCandidates(elem, firstNonEmpty(arrKey.kind, hintedKind), out)
				}
			}
		}
	case []any:
		for _, elem := range x {
			collectMediaCandidates(elem, hintedKind, out)
		}
	case string:
		if isHTTPURL(x) && (hintedKind != "" || looksLikeMediaURL(x)) {
			*out = append(*out, extractedCandidate{
				kind: hintedKind,
				url:  x,
			})
		}
	}
}

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func decodeBase64Media(encoded, expectedKind, declaredMIME, filename string, maxMediaBytes int64) (MediaItem, error) {
	// Support optional data URL prefix (e.g. data:image/png;base64,...).
	if strings.HasPrefix(encoded, "data:") {
		if idx := strings.Index(encoded, ";base64,"); idx > 0 {
			if declaredMIME == "" {
				declaredMIME = strings.TrimPrefix(encoded[:idx], "data:")
			}
			encoded = encoded[idx+len(";base64,"):]
		}
	}
	encoded = strings.TrimSpace(encoded)
	// Conservative pre-check to reject huge payloads before decoding.
	if int64(base64.StdEncoding.DecodedLen(len(encoded))) > maxMediaBytes+64 {
		return MediaItem{}, ErrMediaTooLarge
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(encoded)
		if err != nil {
			return MediaItem{}, fmt.Errorf("%w: invalid base64 media payload", ErrInvalidResponse)
		}
	}
	if int64(len(data)) > maxMediaBytes {
		return MediaItem{}, ErrMediaTooLarge
	}
	return buildVerifiedMediaItem(data, expectedKind, declaredMIME, filename, "")
}

func downloadMedia(ctx context.Context, httpClient *http.Client, rawURL, expectedKind, declaredMIME, filename string, maxMediaBytes int64, secrets []string) (MediaItem, error) {
	if httpClient == nil {
		return MediaItem{}, fmt.Errorf("%w: no HTTP client configured for media download", ErrInvalidResponse)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return MediaItem{}, fmt.Errorf("%w: invalid media URL: %s", ErrInvalidResponse, Redact(err.Error(), secrets...))
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return MediaItem{}, fmt.Errorf("mcp: media download failed: %s", Redact(err.Error(), secrets...))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return MediaItem{}, fmt.Errorf("%w: media download returned HTTP %d", ErrInvalidResponse, resp.StatusCode)
	}
	if resp.ContentLength > maxMediaBytes && maxMediaBytes > 0 {
		return MediaItem{}, ErrMediaTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMediaBytes+1))
	if err != nil {
		return MediaItem{}, fmt.Errorf("mcp: read media body: %s", Redact(err.Error(), secrets...))
	}
	if int64(len(data)) > maxMediaBytes {
		return MediaItem{}, ErrMediaTooLarge
	}
	if declaredMIME == "" {
		declaredMIME = resp.Header.Get("Content-Type")
	}
	if filename == "" {
		filename = filenameFromURI(rawURL)
	}
	return buildVerifiedMediaItem(data, expectedKind, declaredMIME, filename, cleanSourceURL(rawURL, secrets))
}

func buildVerifiedMediaItem(data []byte, expectedKind, declaredMIME, filename, sourceURL string) (MediaItem, error) {
	if len(data) == 0 {
		return MediaItem{}, fmt.Errorf("%w: empty media payload", ErrInvalidResponse)
	}
	detected := detectMIME(data)
	if detected == "" {
		return MediaItem{}, fmt.Errorf("%w: unrecognized media bytes (declared %q)", ErrInvalidResponse, declaredMIME)
	}
	detectedKind := kindForMIME(detected)
	if expectedKind != "" && (expectedKind == "image" || expectedKind == "video" || expectedKind == "audio") {
		if detectedKind != expectedKind {
			return MediaItem{}, fmt.Errorf("%w: media kind mismatch: expected %s, detected %s", ErrInvalidResponse, expectedKind, detected)
		}
	}
	// If the server declared a valid media MIME of a different kind, reject mismatch.
	if norm := normalizeMIME(declaredMIME); norm != "" {
		if decKind := kindForMIME(norm); decKind != "" && decKind != detectedKind {
			return MediaItem{}, fmt.Errorf("%w: declared MIME %s does not match detected %s", ErrInvalidResponse, norm, detected)
		}
	}
	if filename == "" {
		filename = "media" + extForMIME(detected)
	}
	return MediaItem{
		Kind:      detectedKind,
		MIMEType:  detected,
		Data:      data,
		Filename:  filename,
		SourceURL: sourceURL,
	}, nil
}

func normalizeMIME(m string) string {
	if m == "" {
		return ""
	}
	if idx := strings.IndexByte(m, ';'); idx >= 0 {
		m = m[:idx]
	}
	return strings.ToLower(strings.TrimSpace(m))
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func looksLikeMediaURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	ext := strings.ToLower(path.Ext(u.Path))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".mp4", ".webm", ".mp3", ".wav", ".ogg", ".m4a", ".aac":
		return true
	}
	return false
}

func filenameFromURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	base := path.Base(u.Path)
	if base == "" || base == "." || base == "/" {
		return ""
	}
	return base
}

func cleanSourceURL(raw string, secrets []string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return Redact(u.String(), secrets...)
}

// detectMIME inspects magic bytes to identify supported image, video, and audio
// formats without trusting server-supplied Content-Type or mimeType headers.
func detectMIME(data []byte) string {
	if len(data) < 4 {
		return ""
	}
	// Images
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp"
	}
	if len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))) {
		return "image/gif"
	}
	// Audio / Video containers
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WAVE")) {
		return "audio/wav"
	}
	if bytes.Equal(data[:4], []byte("OggS")) {
		return "audio/ogg"
	}
	if bytes.Equal(data[:3], []byte("ID3")) {
		return "audio/mpeg"
	}
	// ISO BMFF (ftyp box) — distinguish M4A/audio vs MP4/video.
	if len(data) >= 12 && bytes.Equal(data[4:8], []byte("ftyp")) {
		brand := string(data[8:12])
		switch brand {
		case "M4A ", "M4B ", "M4P ":
			return "audio/mp4"
		default:
			return "video/mp4"
		}
	}
	// EBML (WebM)
	if len(data) >= 4 && bytes.Equal(data[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		head := data
		if len(head) > 64 {
			head = head[:64]
		}
		if bytes.Contains(bytes.ToLower(head), []byte("webm")) {
			return "video/webm"
		}
		return "video/webm"
	}
	// ADTS AAC frame sync (0xFFFx with layer == 00)
	if len(data) >= 2 && data[0] == 0xff && (data[1]&0xf6) == 0xf0 {
		return "audio/aac"
	}
	// MP3 frame sync (0xFFEx/0xFFFx with valid non-zero layer)
	if len(data) >= 2 && data[0] == 0xff && (data[1]&0xe0) == 0xe0 && (data[1]&0x06) != 0 {
		return "audio/mpeg"
	}
	return ""
}

func kindForMIME(mime string) string {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return "image"
	case strings.HasPrefix(mime, "video/"):
		return "video"
	case strings.HasPrefix(mime, "audio/"):
		return "audio"
	default:
		return ""
	}
}

func extForMIME(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "audio/mpeg":
		return ".mp3"
	case "audio/wav":
		return ".wav"
	case "audio/ogg":
		return ".ogg"
	case "audio/mp4":
		return ".m4a"
	case "audio/aac":
		return ".aac"
	default:
		return ""
	}
}
