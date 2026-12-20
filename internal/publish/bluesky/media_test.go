package bluesky

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestPublishImagesAndVideo(t *testing.T) {
	pds := newFakePDS(t)
	srv := httptest.NewServer(pds)
	t.Cleanup(srv.Close)
	settings, _ := json.Marshal(Settings{ServiceURL: srv.URL, DID: testDID, Handle: testHandle})
	creds, _ := json.Marshal(Credentials{AccessJwt: pds.access, RefreshJwt: pds.refresh, DID: testDID, Handle: testHandle})
	acc := publish.Account{Platform: "bluesky", Settings: settings, Credentials: creds}
	conn := New(Options{AllowInsecureHTTP: true})

	// Image upload embed.
	pc := publish.PostContent{
		Text: "Mit Bild",
		Media: []publish.MediaAttachment{{
			Kind: "image", MIMEType: "image/png", AltText: "Diagramm",
			Data: []byte("fake-png"), Width: 800, Height: 600,
		}},
	}
	res, err := conn.Publish(context.Background(), acc, pc, "img-1")
	if err != nil {
		t.Fatalf("publish image: %v", err)
	}
	if res.ExternalID == "" {
		t.Fatal("missing external ID")
	}
	emb := pds.createdBody.Record.Embed
	if emb == nil || emb.Type != "app.bsky.embed.images" || len(emb.Images) != 1 || emb.Images[0].Alt != "Diagramm" {
		t.Fatalf("unexpected image embed: %+v", emb)
	}
	if emb.Images[0].AspectRatio == nil || emb.Images[0].AspectRatio.Width != 800 || emb.Images[0].AspectRatio.Height != 600 {
		t.Fatalf("unexpected aspect ratio: %+v", emb.Images[0].AspectRatio)
	}

	// Audio rejected locally.
	_, err = conn.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Audio",
		Media: []publish.MediaAttachment{{Kind: "audio", MIMEType: "audio/mpeg", Data: []byte("mp3")}},
	}, "aud-1")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("expected invalid content for audio, got %v", err)
	}

	// Video embed.
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "video/mp4" {
			t.Errorf("video blob content type %q", r.Header.Get("Content-Type"))
		}
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkvid"}, "mimeType": "video/mp4", "size": 3}})
	}
	pds.mu.Unlock()
	vc := publish.PostContent{
		Text:  "Mit Video",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", AltText: "Clip", Data: []byte("mp4")}},
	}
	if _, err := conn.Publish(context.Background(), acc, vc, "vid-1"); err != nil {
		t.Fatalf("publish video: %v", err)
	}
	if emb := pds.createdBody.Record.Embed; emb == nil || emb.Type != "app.bsky.embed.video" || emb.Alt != "Clip" {
		t.Fatalf("unexpected video embed: %+v", emb)
	}
}

func TestImageSizeLimitAndOptionalAspectRatio(t *testing.T) {
	conn := New(Options{AllowInsecureHTTP: true})

	// Exact 1 MB image passes Validate; 1 MB + 1 byte fails.
	okImg := publish.PostContent{
		Text:  "Exact limit",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: make([]byte, MaxImageBytes)}},
	}
	if issues := conn.Validate(okImg); len(issues) != 0 {
		t.Fatalf("exact MaxImageBytes should pass Validate, got %+v", issues)
	}
	bigImg := publish.PostContent{
		Text:  "Too big",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: make([]byte, MaxImageBytes+1)}},
	}
	issues := conn.Validate(bigImg)
	if len(issues) != 1 || issues[0].Code != publish.IssueMediaInvalid || !strings.Contains(issues[0].Message, "maximale Dateigröße") {
		t.Fatalf("oversized image Validate issues = %+v", issues)
	}

	// More than 4 images and mixed image+video are rejected.
	five := make([]publish.MediaAttachment, MaxImages+1)
	for i := range five {
		five[i] = publish.MediaAttachment{Kind: "image", MIMEType: "image/png", Data: []byte("x")}
	}
	if issues := conn.Validate(publish.PostContent{Text: "5", Media: five}); len(issues) != 1 || issues[0].Code != publish.IssueTooManyMedia {
		t.Fatalf("expected too many media, got %+v", issues)
	}
	mixed := publish.PostContent{
		Text: "mixed",
		Media: []publish.MediaAttachment{
			{Kind: "image", MIMEType: "image/png", Data: []byte("i")},
			{Kind: "video", MIMEType: "video/mp4", Data: []byte("v")},
		},
	}
	if issues := conn.Validate(mixed); len(issues) != 1 || issues[0].Code != publish.IssueMediaInvalid {
		t.Fatalf("expected invalid mixed media, got %+v", issues)
	}

	pds := newFakePDS(t)
	srv := httptest.NewServer(pds)
	t.Cleanup(srv.Close)
	var uploaded atomic.Int32
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, r *http.Request) {
		uploaded.Add(1)
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkimg"}, "mimeType": "image/png", "size": 3}})
	}
	pds.mu.Unlock()
	settings, _ := json.Marshal(Settings{ServiceURL: srv.URL, DID: testDID, Handle: testHandle})
	creds, _ := json.Marshal(Credentials{AccessJwt: pds.access, RefreshJwt: pds.refresh, DID: testDID, Handle: testHandle})
	acc := publish.Account{Platform: "bluesky", Settings: settings, Credentials: creds}

	// Inline oversized image fails without uploading.
	if _, err := conn.Publish(context.Background(), acc, bigImg, "big-inline"); publish.ErrorCode(err) != publish.CodeInvalidContent || uploaded.Load() != 0 {
		t.Fatalf("inline oversized: err=%v uploaded=%d", err, uploaded.Load())
	}

	// Path-backed oversized image also fails without uploading.
	bigFile := filepath.Join(t.TempDir(), "big.png")
	if err := os.WriteFile(bigFile, make([]byte, MaxImageBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	bigPath := publish.PostContent{
		Text:  "Too big file",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Path: bigFile}},
	}
	_, err := conn.Publish(context.Background(), acc, bigPath, "big-path")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || !strings.Contains(err.Error(), "1 MB") || uploaded.Load() != 0 {
		t.Fatalf("path oversized: err=%v uploaded=%d", err, uploaded.Load())
	}

	// Missing height omits aspectRatio in embed.
	noRatio := publish.PostContent{
		Text:  "No ratio",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("img"), Width: 800, Height: 0}},
	}
	if _, err := conn.Publish(context.Background(), acc, noRatio, "no-ratio"); err != nil {
		t.Fatalf("publish without full aspect ratio: %v", err)
	}
	raw, _ := json.Marshal(pds.createdBody.Record.Embed.Images[0])
	if strings.Contains(string(raw), "aspectRatio") {
		t.Fatalf("expected aspectRatio omitted when height==0, got %s", raw)
	}
}

func TestUploadBlobRejectsNullAndEmptyObject(t *testing.T) {
	for _, body := range []string{`{}`, `{"blob":null}`, `{"blob":{}}`} {
		t.Run(body, func(t *testing.T) {
			pds := newFakePDS(t)
			srv := httptest.NewServer(pds)
			t.Cleanup(srv.Close)
			pds.mu.Lock()
			pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}
			pds.mu.Unlock()
			settings, _ := json.Marshal(Settings{ServiceURL: srv.URL, DID: testDID, Handle: testHandle})
			creds, _ := json.Marshal(Credentials{AccessJwt: pds.access, RefreshJwt: pds.refresh, DID: testDID, Handle: testHandle})
			acc := publish.Account{Platform: "bluesky", Settings: settings, Credentials: creds}
			conn := New(Options{AllowInsecureHTTP: true})

			_, err := conn.Publish(context.Background(), acc, publish.PostContent{
				Text:  "img",
				Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", Data: []byte("png")}},
			}, "null-blob")
			if publish.ErrorCode(err) != publish.CodeInvalidResponse || publish.IsTransient(err) {
				t.Fatalf("body %s: err = %v, want permanent CodeInvalidResponse", body, err)
			}
		})
	}
}

func TestLinkCardThumbMIMENormalizationAndAltTextTrimming(t *testing.T) {
	var gotThumbCT atomic.Value
	gotThumbCT.Store("")
	prev := fakePreviewer{LinkCard{
		Title:       "  Titel  ",
		Description: "  Beschreibung  ",
		Thumb:       []byte("\x89PNG"),
		ThumbMIME:   "  IMAGE/JPEG; charset=binary ",
	}}
	c, acc, pds, _ := setup(t, setupOpts{opts: Options{Previewer: prev}})
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, r *http.Request) {
		ct := r.Header.Get("Content-Type")
		gotThumbCT.Store(ct)
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkthumb"}, "mimeType": ct, "size": 4}})
	}
	pds.mu.Unlock()

	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Link", LinkURL: "https://ex.com/post"}, "thumb-mime"); err != nil {
		t.Fatal(err)
	}
	if gotThumbCT.Load() != "image/jpeg" {
		t.Fatalf("thumb Content-Type = %q, want %q", gotThumbCT.Load(), "image/jpeg")
	}
	ext := pds.createdBody.Record.Embed.External
	if ext.Title != "Titel" || ext.Description != "Beschreibung" || len(ext.Thumb) == 0 {
		t.Fatalf("external = %+v", ext)
	}

	// Invalid ThumbMIME ("image/") skips upload cleanly.
	c.previewer = fakePreviewer{LinkCard{Title: "NoThumb", Thumb: []byte("x"), ThumbMIME: "image/"}}
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "No thumb", LinkURL: "https://ex.com/2"}, "no-thumb"); err != nil {
		t.Fatal(err)
	}
	if len(pds.createdBody.Record.Embed.External.Thumb) != 0 {
		t.Fatalf("expected empty thumb, got %s", pds.createdBody.Record.Embed.External.Thumb)
	}

	// Whitespace-only alt text: required empty string on images, omitted on video.
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Img alt",
		Media: []publish.MediaAttachment{{Kind: "image", MIMEType: "image/png", AltText: "   ", Data: []byte("png")}},
	}, "img-alt"); err != nil {
		t.Fatal(err)
	}
	rawImg, _ := json.Marshal(pds.createdBody.Record.Embed.Images[0])
	if !strings.Contains(string(rawImg), `"alt":""`) {
		t.Fatalf("image embed must include empty alt, got %s", rawImg)
	}
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{
		Text:  "Vid alt",
		Media: []publish.MediaAttachment{{Kind: "video", MIMEType: "video/mp4", AltText: "  \t ", Data: []byte("mp4")}},
	}, "vid-alt"); err != nil {
		t.Fatal(err)
	}
	rawVid, _ := json.Marshal(pds.createdBody.Record.Embed)
	if strings.Contains(string(rawVid), `"alt"`) {
		t.Fatalf("video embed should omit empty alt, got %s", rawVid)
	}
}

func TestBlobCacheReusesUploadedBlobsOnTokenRefresh(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	expired := false
	var uploads atomic.Int32
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, r *http.Request) {
		n := uploads.Add(1)
		if n == 2 && !expired {
			expired = true
			xrpcError(w, http.StatusBadRequest, errExpired)
			return
		}
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkimg"}, "mimeType": "image/png", "size": 3}})
	}
	pds.mu.Unlock()

	pc := publish.PostContent{
		Text: "Two images",
		Media: []publish.MediaAttachment{
			{Kind: "image", MIMEType: "image/png", AltText: " eins ", Data: []byte("img1")},
			{Kind: "image", MIMEType: "image/png", AltText: " zwei ", Data: []byte("img2")},
		},
	}
	if _, err := c.Publish(context.Background(), acc, pc, "cache-media"); err != nil {
		t.Fatalf("publish with refresh: %v", err)
	}
	// Image 1 uploaded once, image 2 failed once with ExpiredToken then succeeded once = 3 total (not 4).
	pds.mu.Lock()
	refreshes := pds.refreshes
	imgs := pds.createdBody.Record.Embed.Images
	pds.mu.Unlock()
	if uploads.Load() != 3 || refreshes != 1 {
		t.Fatalf("uploads=%d refreshes=%d, want uploads=3 refreshes=1", uploads.Load(), refreshes)
	}
	if len(imgs) != 2 || imgs[0].Alt != "eins" || imgs[1].Alt != "zwei" {
		t.Fatalf("images = %+v", imgs)
	}

	// Link card thumb is also reused when createRecord hits ExpiredToken.
	c.previewer = fakePreviewer{LinkCard{Title: "Card", Thumb: []byte("\x89PNG"), ThumbMIME: "image/png"}}
	var thumbUploads atomic.Int32
	createExpired := false
	pds.mu.Lock()
	pds.override["com.atproto.repo.uploadBlob"] = func(w http.ResponseWriter, r *http.Request) {
		thumbUploads.Add(1)
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkthumb"}, "mimeType": "image/png", "size": 4}})
	}
	pds.override["com.atproto.repo.createRecord"] = func(w http.ResponseWriter, r *http.Request) {
		if !createExpired {
			createExpired = true
			xrpcError(w, http.StatusUnauthorized, errExpired)
			return
		}
		writeJSON(w, map[string]string{"uri": postURI, "cid": "bafy"})
	}
	pds.mu.Unlock()
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Card", LinkURL: "https://ex.com/card"}, "cache-thumb"); err != nil {
		t.Fatalf("publish thumb with refresh: %v", err)
	}
	pds.mu.Lock()
	refreshes = pds.refreshes
	pds.mu.Unlock()
	if thumbUploads.Load() != 1 || refreshes != 2 {
		t.Fatalf("thumbUploads=%d refreshes=%d, want thumbUploads=1 refreshes=2", thumbUploads.Load(), refreshes)
	}
}

func TestReadMediaBytesFileHardening(t *testing.T) {
	dir := t.TempDir()
	// Directory (non-regular file) is rejected without leaking path.
	_, err := readMediaBytes(publish.MediaAttachment{Path: dir}, 100, "too big")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || strings.Contains(err.Error(), dir) {
		t.Fatalf("dir read: %v", err)
	}

	// File exceeding maxBytes is rejected with tooLargeMsg.
	big := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(big, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = readMediaBytes(publish.MediaAttachment{Path: big}, 16, "zu groß")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || err.Error() != "zu groß" {
		t.Fatalf("big file read: %v", err)
	}

	// Regular file within limit succeeds.
	okFile := filepath.Join(dir, "ok.bin")
	if err := os.WriteFile(okFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readMediaBytes(publish.MediaAttachment{Path: okFile}, 16, "zu groß")
	if err != nil || string(got) != "hello" {
		t.Fatalf("ok file read: got=%q err=%v", got, err)
	}

	// Missing path or empty attachment fails cleanly.
	_, err = readMediaBytes(publish.MediaAttachment{}, 16, "zu groß")
	if publish.ErrorCode(err) != publish.CodeInvalidContent {
		t.Fatalf("empty attachment: %v", err)
	}
	_, err = readMediaBytes(publish.MediaAttachment{Data: make([]byte, 20)}, 16, "zu groß")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || err.Error() != "zu groß" {
		t.Fatalf("big in-memory data: %v", err)
	}
}
