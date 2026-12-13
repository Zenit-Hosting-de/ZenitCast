package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

type mediaAttachment struct {
	Kind     string `json:"kind,omitempty"`
	Type     string `json:"type,omitempty"`
	Path     string `json:"path,omitempty"`
	URL      string `json:"url,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// mediaMetadata decodes video & Shorts options from PostContent.Media.
type mediaMetadata struct {
	VideoPath       string     `json:"videoPath,omitempty"`
	VideoURL        string     `json:"videoUrl,omitempty"`
	OutputVideoPath string     `json:"outputVideoPath,omitempty"`
	MimeType        string     `json:"mimeType,omitempty"`
	Title           string     `json:"title,omitempty"`
	Description     string     `json:"description,omitempty"`
	Visibility      string     `json:"visibility,omitempty"`
	CategoryID      string     `json:"categoryId,omitempty"`
	MadeForKids     *bool      `json:"madeForKids,omitempty"`
	Tags            []string   `json:"tags,omitempty"`
	DurationSeconds float64    `json:"durationSeconds,omitempty"`
	AspectRatio     string     `json:"aspectRatio,omitempty"`
	Width           int        `json:"width,omitempty"`
	Height          int        `json:"height,omitempty"`
	ScheduledAt     *time.Time `json:"scheduledAt,omitempty"`
	Subtitles       *struct {
		BurnedIn        bool   `json:"burnedIn,omitempty"`
		OutputVideoPath string `json:"outputVideoPath,omitempty"`
	} `json:"subtitles,omitempty"`
	Attachments []mediaAttachment `json:"attachments,omitempty"`
}

type videoSourceKind int

const (
	videoSourceNone videoSourceKind = iota
	videoSourceLocal
	videoSourceURL
)

type videoSource struct {
	kind  videoSourceKind
	value string
}

func (v videoSource) empty() bool { return v.kind == videoSourceNone || v.value == "" }

func parseMediaMetadata(raw json.RawMessage) mediaMetadata {
	var m mediaMetadata
	if len(raw) == 0 || string(raw) == "null" {
		return m
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		var arr []mediaAttachment
		if json.Unmarshal(raw, &arr) == nil {
			m.Attachments = arr
		}
	}
	return m
}

func (m mediaMetadata) resolveVideoSource() videoSource {
	if m.Subtitles != nil && m.Subtitles.BurnedIn && strings.TrimSpace(m.Subtitles.OutputVideoPath) != "" {
		return videoSource{kind: videoSourceLocal, value: strings.TrimSpace(m.Subtitles.OutputVideoPath)}
	}
	if s := strings.TrimSpace(m.OutputVideoPath); s != "" {
		return videoSource{kind: videoSourceLocal, value: s}
	}
	if s := strings.TrimSpace(m.VideoPath); s != "" {
		return videoSource{kind: videoSourceLocal, value: s}
	}
	if s := strings.TrimSpace(m.VideoURL); s != "" {
		return videoSource{kind: videoSourceURL, value: s}
	}
	for _, a := range m.Attachments {
		kind := strings.ToLower(strings.TrimSpace(a.Kind))
		typ := strings.ToLower(strings.TrimSpace(a.Type))
		if kind == "video" || typ == "video" || strings.HasPrefix(strings.ToLower(a.MimeType), "video/") {
			if s := strings.TrimSpace(a.Path); s != "" {
				return videoSource{kind: videoSourceLocal, value: s}
			}
			if s := strings.TrimSpace(a.URL); s != "" {
				return videoSource{kind: videoSourceURL, value: s}
			}
		}
	}
	return videoSource{}
}

func (m mediaMetadata) resolveMimeType() string {
	if s := strings.TrimSpace(m.MimeType); s != "" {
		return s
	}
	for _, a := range m.Attachments {
		if strings.HasPrefix(strings.ToLower(a.MimeType), "video/") {
			return strings.TrimSpace(a.MimeType)
		}
	}
	return DefaultMimeType
}

func (m mediaMetadata) validShortsAspect() bool {
	if ar := strings.ToLower(strings.TrimSpace(m.AspectRatio)); ar != "" {
		switch ar {
		case "9:16", "vertical", "portrait", "shorts":
			return true
		default:
			return false
		}
	}
	if m.Width > 0 && m.Height > 0 && m.Width > m.Height {
		return false
	}
	return true
}

// uploadAttemptState is persisted via publish.Attempt.SaveState so retries
// resume an interrupted YouTube resumable upload instead of uploading twice.
type uploadAttemptState struct {
	UploadURL  string `json:"uploadUrl"`
	Offset     int64  `json:"offset"`
	TotalBytes int64  `json:"totalBytes"`
}

type videoSnippet struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags,omitempty"`
	CategoryID  string   `json:"categoryId"`
}

type videoStatus struct {
	PrivacyStatus           string `json:"privacyStatus"`
	PublishAt               string `json:"publishAt,omitempty"`
	SelfDeclaredMadeForKids bool   `json:"selfDeclaredMadeForKids"`
}

type videoInsertBody struct {
	Snippet videoSnippet `json:"snippet"`
	Status  videoStatus  `json:"status"`
}

type videoResource struct {
	ID string `json:"id"`
}

// Publish uploads a 9:16 YouTube Short using YouTube's resumable upload
// protocol (POST init -> Location -> chunked PUT with Content-Range).
// Interrupted uploads resume from the last acknowledged byte offset stored in
// publish.Attempt.State.
func (c *Connector) Publish(ctx context.Context, acc publish.Account, pc publish.PostContent, _ string) (publish.PublishResult, error) {
	rendered := pc.Render()
	if issues := publish.ValidateLength(rendered, c.Capabilities()); len(issues) > 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, issues[0].Message, nil)
	}
	if l := strings.TrimSpace(pc.LinkURL); l != "" && !validLink(l) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent, "Der Link ist keine gültige http(s)-Adresse.", nil)
	}
	meta := parseMediaMetadata(pc.MediaMeta)
	if desc := strings.TrimSpace(meta.Description); desc != "" {
		if n := utf8.RuneCountInString(desc); n > MaxDescriptionLength {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
				fmt.Sprintf("Die YouTube-Beschreibung ist %d Zeichen lang, YouTube Shorts erlaubt höchstens %d.", n, MaxDescriptionLength), nil)
		}
	}
	if v := strings.TrimSpace(meta.Visibility); v != "" && !validVisibility(v) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
			"Ungültige Sichtbarkeit für YouTube (erlaubt: public, unlisted, private).", nil)
	}
	src := meta.resolveVideoSource()
	if src.empty() {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
			"Für YouTube Shorts muss eine Videodatei oder Video-URL in den Mediendaten hinterlegt sein.", nil)
	}

	s, err := c.session(ctx, acc)
	if err != nil {
		return publish.PublishResult{}, err
	}

	videoReader, totalBytes, closeVideo, err := c.openVideo(ctx, src)
	if err != nil {
		return publish.PublishResult{}, err
	}
	defer closeVideo()

	if totalBytes <= 0 {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
			"Die Videodatei für YouTube Shorts ist leer.", nil)
	}

	mimeType := meta.resolveMimeType()
	payload := buildVideoPayload(pc, meta, s.settings, c.now())

	at, _ := publish.AttemptFrom(ctx)
	var uploadURL string
	var offset int64

	if at.Number >= 2 && len(at.State) > 0 {
		var st uploadAttemptState
		if json.Unmarshal(at.State, &st) == nil && st.UploadURL != "" && st.TotalBytes == totalBytes {
			if _, uerr := validateUploadURL(c.uploadBase, st.UploadURL); uerr == nil {
				res, nextOffset, done, rerr := c.probeUpload(ctx, s, st.UploadURL, totalBytes)
				if rerr != nil {
					return publish.PublishResult{}, rerr
				}
				if done {
					return res, nil
				}
				if nextOffset >= 0 && nextOffset < totalBytes {
					uploadURL = st.UploadURL
					offset = nextOffset
				}
			}
		}
	}

	if uploadURL == "" {
		uploadURL, err = c.initResumableUpload(ctx, s, payload, totalBytes, mimeType)
		if err != nil {
			return publish.PublishResult{}, err
		}
		offset = 0
		if err := saveUploadState(ctx, at, uploadAttemptState{
			UploadURL:  uploadURL,
			Offset:     offset,
			TotalBytes: totalBytes,
		}); err != nil {
			return publish.PublishResult{}, err
		}
	}

	return c.uploadChunks(ctx, s, at, uploadURL, videoReader, offset, totalBytes, mimeType)
}

func saveUploadState(ctx context.Context, at publish.Attempt, st uploadAttemptState) error {
	if at.SaveState == nil {
		return nil
	}
	b, err := json.Marshal(st)
	if err != nil {
		return publish.Transient(publish.CodeServer, "YouTube: Upload-Status konnte nicht serialisiert werden.", err)
	}
	if err := at.SaveState(ctx, b); err != nil {
		return publish.Transient(publish.CodeServer, "YouTube: Upload-Status konnte nicht gespeichert werden.", err)
	}
	return nil
}

func buildVideoPayload(pc publish.PostContent, meta mediaMetadata, st Settings, now time.Time) videoInsertBody {
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = firstLine(pc.Text)
	}
	if title == "" {
		title = "YouTube Short"
	}
	title = truncateRunes(title, MaxTitleLength)

	desc := strings.TrimSpace(meta.Description)
	if desc == "" {
		desc = pc.Render()
	}
	desc = ensureShortsTag(desc)

	visibility := normalizeVisibility(st.Visibility)
	if strings.TrimSpace(meta.Visibility) != "" {
		visibility = normalizeVisibility(meta.Visibility)
	}
	categoryID := strings.TrimSpace(meta.CategoryID)
	if categoryID == "" {
		categoryID = strings.TrimSpace(st.CategoryID)
	}
	if categoryID == "" {
		categoryID = DefaultCategoryID
	}
	madeForKids := false
	if st.MadeForKids != nil {
		madeForKids = *st.MadeForKids
	}
	if meta.MadeForKids != nil {
		madeForKids = *meta.MadeForKids
	}

	var schedAt *time.Time
	if pc.ScheduledAt != nil && pc.ScheduledAt.After(now) {
		schedAt = pc.ScheduledAt
	} else if meta.ScheduledAt != nil && meta.ScheduledAt.After(now) {
		schedAt = meta.ScheduledAt
	}
	var publishAt string
	if schedAt != nil {
		visibility = VisibilityPrivate
		publishAt = schedAt.UTC().Format(time.RFC3339)
	}

	tags := collectTags(meta.Tags, pc.Hashtags)

	return videoInsertBody{
		Snippet: videoSnippet{
			Title:       title,
			Description: desc,
			Tags:        tags,
			CategoryID:  categoryID,
		},
		Status: videoStatus{
			PrivacyStatus:           visibility,
			PublishAt:               publishAt,
			SelfDeclaredMadeForKids: madeForKids,
		},
	}
}

func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.ReplaceAll(line, publish.LinkPlaceholder, ""))
		if line != "" {
			return line
		}
	}
	return ""
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 || utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:maxLen]))
}

func ensureShortsTag(desc string) string {
	desc = strings.TrimSpace(desc)
	if shortsTagRe.MatchString(desc) {
		return truncateRunes(desc, MaxDescriptionLength)
	}
	const suffix = "\n\n#Shorts"
	if desc == "" {
		return "#Shorts"
	}
	maxBody := MaxDescriptionLength - utf8.RuneCountInString(suffix)
	if utf8.RuneCountInString(desc) > maxBody {
		desc = truncateRunes(desc, maxBody)
	}
	return desc + suffix
}

const maxTotalTagsRunes = 500

func collectTags(mediaTags, hashtags []string) []string {
	seen := map[string]bool{}
	out := []string{"Shorts"}
	seen["shorts"] = true
	total := utf8.RuneCountInString("Shorts")
	add := func(raw string) {
		t := strings.TrimLeft(strings.TrimSpace(raw), "#")
		t = strings.NewReplacer("<", "", ">", "", "\r", "", "\n", "").Replace(t)
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		key := strings.ToLower(t)
		if seen[key] {
			return
		}
		n := utf8.RuneCountInString(t)
		// YouTube Data API v3 rejects snippet.tags exceeding 500 characters total
		// (comma-delimited).
		if total+1+n > maxTotalTagsRunes {
			return
		}
		seen[key] = true
		out = append(out, t)
		total += 1 + n
	}
	for _, t := range mediaTags {
		add(t)
	}
	for _, t := range hashtags {
		add(t)
	}
	return out
}

func (c *Connector) openVideo(ctx context.Context, src videoSource) (io.ReadSeeker, int64, func(), error) {
	if src.kind == videoSourceURL {
		if !validLink(src.value) {
			return nil, 0, func() {}, publish.Permanent(publish.CodeInvalidContent, "Ungültige Video-URL.", nil)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.value, nil)
		if err != nil {
			return nil, 0, func() {}, publish.Permanent(publish.CodeInvalidContent, "Ungültige Video-URL.", nil)
		}
		req.Header.Set("Accept", "*/*")
		tmp, err := os.CreateTemp("", "zenitcast-yt-*")
		if err != nil {
			return nil, 0, func() {}, publish.Transient(publish.CodeServer,
				"Temporäre Datei für Video-Download konnte nicht erstellt werden.", err)
		}
		cleanup := func() {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
		n, _, err := c.http.Download(req, tmp, c.maxVideoBytes)
		if err != nil {
			cleanup()
			return nil, 0, func() {}, err
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			cleanup()
			return nil, 0, func() {}, publish.Transient(publish.CodeServer,
				"Heruntergeladene Videodatei konnte nicht gelesen werden.", err)
		}
		return tmp, n, cleanup, nil
	}
	resolved, err := c.resolveLocalVideoPath(src.value)
	if err != nil {
		return nil, 0, func() {}, err
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, 0, func() {}, publish.Permanent(publish.CodeInvalidContent,
			"Die Videodatei für YouTube Shorts konnte nicht geöffnet werden.", nil)
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, 0, func() {}, publish.Permanent(publish.CodeInvalidContent,
			"Der angegebene Videopfad ist keine gültige Datei.", nil)
	}
	if c.maxVideoBytes > 0 && info.Size() > c.maxVideoBytes {
		_ = f.Close()
		return nil, 0, func() {}, publish.Permanent(publish.CodeInvalidContent,
			"Die Videodatei für YouTube Shorts überschreitet die maximal erlaubte Größe.", nil)
	}
	return f, info.Size(), func() { _ = f.Close() }, nil
}

func (c *Connector) resolveLocalVideoPath(src string) (string, error) {
	if strings.ContainsRune(src, 0) || hasParentTraversal(src) {
		return "", publish.Permanent(publish.CodeInvalidContent,
			"Ungültiger Videopfad für YouTube Shorts.", nil)
	}
	target := src
	if c.allowedMediaDir != "" && !filepath.IsAbs(target) {
		target = filepath.Join(c.allowedMediaDir, target)
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", publish.Permanent(publish.CodeInvalidContent,
			"Ungültiger Videopfad für YouTube Shorts.", nil)
	}
	var absBase, realBase string
	if c.allowedMediaDir != "" {
		absBase, err = filepath.Abs(c.allowedMediaDir)
		if err != nil {
			return "", publish.Permanent(publish.CodeInvalidContent,
				"Der Videopfad liegt außerhalb des erlaubten Medienverzeichnisses.", nil)
		}
		realBase = absBase
		if rb, rerr := filepath.EvalSymlinks(absBase); rerr == nil {
			realBase = rb
		}
		// Enforce lexical confinement before probing the filesystem to avoid
		// leaking file existence outside AllowedMediaDir.
		if !isWithinDir(absBase, absTarget) && !isWithinDir(realBase, absTarget) {
			return "", publish.Permanent(publish.CodeInvalidContent,
				"Der Videopfad liegt außerhalb des erlaubten Medienverzeichnisses.", nil)
		}
	}
	realTarget, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return "", publish.Permanent(publish.CodeInvalidContent,
			"Die Videodatei für YouTube Shorts konnte nicht geöffnet werden.", nil)
	}
	if c.allowedMediaDir != "" && !isWithinDir(realBase, realTarget) {
		return "", publish.Permanent(publish.CodeInvalidContent,
			"Der Videopfad liegt außerhalb des erlaubten Medienverzeichnisses.", nil)
	}
	return realTarget, nil
}

func hasParentTraversal(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func (c *Connector) initResumableUpload(ctx context.Context, s *session, payload videoInsertBody, totalBytes int64, mimeType string) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", publish.Permanent(publish.CodeInvalidContent, "Video-Metadaten konnten nicht serialisiert werden.", err)
	}
	endpoint := c.uploadBase + "/upload/youtube/v3/videos?uploadType=resumable&part=snippet,status"
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return "", publish.Permanent(publish.CodeInvalidAccount, "Upload-Anfrage konnte nicht erstellt werden.", nil)
		}
		req.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
		req.Header.Set("Content-Type", "application/json; charset=UTF-8")
		req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(totalBytes, 10))
		req.Header.Set("X-Upload-Content-Type", mimeType)

		resp, err := c.http.Do(req, nil, s.creds.AccessToken, s.creds.RefreshToken)
		var pe *publish.Error
		if err != nil && !errors.As(err, &pe) {
			pe = nil
		}
		if pe != nil && attempt == 0 && !s.refreshed &&
			pe.Status == http.StatusUnauthorized && s.creds.RefreshToken != "" {
			if rerr := c.refreshSession(ctx, s); rerr != nil {
				return "", rerr
			}
			continue
		}
		if err != nil {
			return "", err
		}
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		if loc == "" {
			return "", publish.Permanent(publish.CodeInvalidResponse,
				"YouTube hat keine Upload-Session (Location-Header) zurückgegeben.", nil)
		}
		resolved, rerr := resolveLocation(c.uploadBase, loc)
		if rerr != nil {
			return "", publish.Permanent(publish.CodeInvalidResponse,
				"YouTube hat eine ungültige Upload-URL zurückgegeben.", nil)
		}
		return resolved, nil
	}
}

func resolveLocation(base, loc string) (string, error) {
	u, err := url.Parse(loc)
	if err != nil {
		return "", err
	}
	bu, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	resolved := u
	if !u.IsAbs() {
		resolved = bu.ResolveReference(u)
	}
	return validateUploadURL(base, resolved.String())
}

// validateUploadURL ensures a resumable upload session URL keeps the expected
// scheme and host of base (or a googleapis.com subdomain when base is on
// googleapis.com) so Bearer tokens are never forwarded to untrusted hosts.
func validateUploadURL(base, raw string) (string, error) {
	bu, err := url.Parse(base)
	if err != nil || bu.Host == "" {
		return "", errors.New("invalid upload base")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("invalid upload url")
	}
	if strings.EqualFold(bu.Scheme, "https") && !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("upload url must use https")
	}
	baseHost := strings.ToLower(bu.Hostname())
	targetHost := strings.ToLower(u.Hostname())
	sameHost := strings.EqualFold(bu.Host, u.Host)
	googleSubdomain := (baseHost == "googleapis.com" || strings.HasSuffix(baseHost, ".googleapis.com")) &&
		(targetHost == "googleapis.com" || strings.HasSuffix(targetHost, ".googleapis.com")) &&
		(u.Port() == "" || u.Port() == "443")
	if !sameHost && !googleSubdomain {
		return "", errors.New("upload url host mismatch")
	}
	return u.String(), nil
}

// probeUpload asks YouTube how many bytes of an interrupted resumable session
// were already received. Returns (result, -1, true, nil) if already finished,
// ("", offset, false, nil) if resumable, or ("", -1, false, nil) if the
// session expired and a new upload must be started.
func (c *Connector) probeUpload(ctx context.Context, s *session, uploadURL string, totalBytes int64) (publish.PublishResult, int64, bool, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, nil)
		if err != nil {
			return publish.PublishResult{}, -1, false, nil
		}
		req.ContentLength = 0
		req.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
		req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", totalBytes))

		resp, err := c.http.DoStatus(req, acceptUploadStatus, nil, s.creds.AccessToken, s.creds.RefreshToken)
		var pe *publish.Error
		if err != nil && !errors.As(err, &pe) {
			pe = nil
		}
		if pe != nil && attempt == 0 && !s.refreshed &&
			pe.Status == http.StatusUnauthorized && s.creds.RefreshToken != "" {
			if rerr := c.refreshSession(ctx, s); rerr != nil {
				return publish.PublishResult{}, -1, false, rerr
			}
			continue
		}
		if err != nil {
			if publish.ErrorCode(err) == publish.CodeNotFound {
				return publish.PublishResult{}, -1, false, nil
			}
			return publish.PublishResult{}, -1, false, err
		}
		if resp.Status == http.StatusPermanentRedirect {
			rangeHdr := strings.TrimSpace(resp.Header.Get("Range"))
			if rangeHdr == "" {
				return publish.PublishResult{}, 0, false, nil
			}
			nextOffset, ok := parseResumeRange(rangeHdr)
			if !ok {
				return publish.PublishResult{}, -1, false, nil
			}
			return publish.PublishResult{}, nextOffset, false, nil
		}
		res, perr := decodeVideoResult(resp.Body)
		return res, -1, perr == nil, perr
	}
}

func (c *Connector) uploadChunks(ctx context.Context, s *session, at publish.Attempt, uploadURL string, rd io.ReadSeeker, offset, totalBytes int64, mimeType string) (publish.PublishResult, error) {
	buf := make([]byte, min(int64(c.chunkSize), totalBytes))
	for offset < totalBytes {
		if _, err := rd.Seek(offset, io.SeekStart); err != nil {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
				"Videodatei konnte nicht gelesen werden.", err)
		}
		want := min(int64(len(buf)), totalBytes-offset)
		n, err := io.ReadFull(rd, buf[:want])
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
				"Videodatei konnte nicht gelesen werden.", err)
		}
		if n == 0 {
			return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidContent,
				"Videodatei konnte nicht vollständig gelesen werden.", io.ErrUnexpectedEOF)
		}
		chunk := buf[:n]
		end := offset + int64(n) - 1
		contentRange := fmt.Sprintf("bytes %d-%d/%d", offset, end, totalBytes)

		var resp *publish.Response
		for attempt := 0; ; attempt++ {
			req, rerr := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(chunk))
			if rerr != nil {
				return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidAccount, "Upload-Anfrage konnte nicht erstellt werden.", nil)
			}
			req.ContentLength = int64(len(chunk))
			req.Header.Set("Authorization", "Bearer "+s.creds.AccessToken)
			req.Header.Set("Content-Type", mimeType)
			req.Header.Set("Content-Range", contentRange)

			resp, err = c.http.DoStatus(req, acceptUploadStatus, nil, s.creds.AccessToken, s.creds.RefreshToken)
			var pe *publish.Error
			if err != nil && !errors.As(err, &pe) {
				pe = nil
			}
			if pe != nil && attempt == 0 && !s.refreshed &&
				pe.Status == http.StatusUnauthorized && s.creds.RefreshToken != "" {
				if rerr := c.refreshSession(ctx, s); rerr != nil {
					return publish.PublishResult{}, rerr
				}
				continue
			}
			break
		}
		if err != nil {
			return publish.PublishResult{}, err
		}
		if resp.Status == http.StatusPermanentRedirect {
			rangeHdr := strings.TrimSpace(resp.Header.Get("Range"))
			nextOffset := end + 1
			if rangeHdr != "" {
				parsed, ok := parseResumeRange(rangeHdr)
				if !ok || parsed <= offset || parsed >= totalBytes {
					return publish.PublishResult{}, publish.Transient(publish.CodeServer,
						"YouTube hat einen unplausiblen Upload-Fortschritt zurückgegeben.", nil)
				}
				nextOffset = parsed
			}
			offset = nextOffset
			if err := saveUploadState(ctx, at, uploadAttemptState{
				UploadURL:  uploadURL,
				Offset:     offset,
				TotalBytes: totalBytes,
			}); err != nil {
				return publish.PublishResult{}, err
			}
			continue
		}
		return decodeVideoResult(resp.Body)
	}
	return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse,
		"YouTube hat den Upload ohne Video-Antwort beendet.", nil)
}

func acceptUploadStatus(code int) bool {
	return (code >= 200 && code < 300) || code == http.StatusPermanentRedirect
}

// parseResumeRange parses Google's "Range: bytes=0-<lastByte>" header into the
// next byte offset (<lastByte>+1). Returns (0, false) when absent or malformed.
func parseResumeRange(hdr string) (int64, bool) {
	hdr = strings.TrimSpace(hdr)
	if len(hdr) < len("bytes=") || !strings.EqualFold(hdr[:len("bytes=")], "bytes=") {
		return 0, false
	}
	startStr, endStr, ok := strings.Cut(hdr[len("bytes="):], "-")
	if !ok {
		return 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(startStr), 10, 64)
	if err != nil || start != 0 {
		return 0, false
	}
	end, err := strconv.ParseInt(strings.TrimSpace(endStr), 10, 64)
	if err != nil || end < 0 {
		return 0, false
	}
	return end + 1, true
}

func decodeVideoResult(body []byte) (publish.PublishResult, error) {
	var res videoResource
	if err := json.Unmarshal(body, &res); err != nil {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse,
			"YouTube hat keine gültige Video-Antwort geliefert.", nil)
	}
	if !videoIDRe.MatchString(res.ID) {
		return publish.PublishResult{}, publish.Permanent(publish.CodeInvalidResponse,
			"YouTube hat keine Video-ID zurückgegeben.", nil)
	}
	return publish.PublishResult{
		ExternalID: res.ID,
		URL:        ShortsURL(res.ID),
	}, nil
}
