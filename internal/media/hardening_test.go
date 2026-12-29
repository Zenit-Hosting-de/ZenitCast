package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func TestConcurrentUploadAndGenerateAutoSelectExactlyOne(t *testing.T) {
	ctx := context.Background()
	rawPNG := testPNGBytes(t)

	t.Run("concurrent-uploads", func(t *testing.T) {
		draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformDiscord, Text: "Concurrent uploads"}
		ms := newFakeMediaStore(draft)
		storage, err := NewLocalStorage(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		svc := NewService(ServiceOptions{
			Storage: storage,
			Config: func() Config {
				return Config{Defaults: DefaultsConfig{MaxAssetsPerDraft: 20}}
			},
		}).withStore(ms)
		t.Cleanup(func() { _ = svc.Close() })

		const n = 12
		var wg sync.WaitGroup
		errs := make(chan error, n)
		selectedCount := atomic.Int32{}
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				a, err := svc.Upload(ctx, draft.ID, rawPNG, domain.MediaKindImage, "alt", "tester")
				if err != nil {
					errs <- err
					return
				}
				if a.Selected {
					selectedCount.Add(1)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent Upload error: %v", err)
		}
		if got := selectedCount.Load(); got != 1 {
			t.Fatalf("returned Selected count = %d, want 1", got)
		}
		assets, err := svc.ListByDraft(ctx, draft.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(assets) != n {
			t.Fatalf("total assets = %d, want %d", len(assets), n)
		}
		pub, err := svc.LoadPublishMedia(ctx, draft.ID)
		if err != nil {
			t.Fatalf("LoadPublishMedia: %v", err)
		}
		if len(pub) != 1 {
			t.Fatalf("LoadPublishMedia len = %d, want 1", len(pub))
		}
	})

	t.Run("concurrent-generates", func(t *testing.T) {
		draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformBluesky, Text: "Concurrent generates"}
		ms := newFakeMediaStore(draft)
		storage, err := NewLocalStorage(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		svc := NewService(ServiceOptions{
			Storage:        storage,
			UseStub:        true,
			MaxConcurrency: 4,
			Config: func() Config {
				return Config{Defaults: DefaultsConfig{MaxAssetsPerDraft: 20}}
			},
		}).withStore(ms)
		t.Cleanup(func() { _ = svc.Close() })

		const n = 8
		ids := make([]uuid.UUID, n)
		for i := 0; i < n; i++ {
			job, err := svc.Generate(ctx, draft.ID, GenerateInput{
				Kind:   domain.MediaKindImage,
				Prompt: "Concurrent lighthouse",
			}, "alice")
			if err != nil {
				t.Fatalf("Generate %d: %v", i, err)
			}
			ids[i] = job.Asset.ID
		}
		selectedCount := 0
		for _, id := range ids {
			a := waitForAsset(t, svc, id)
			if a.Status != domain.MediaStatusReady {
				t.Fatalf("asset %s status = %s, err = %q", id, a.Status, a.Error)
			}
		}
		// service.go persists MediaStatusReady before acquiring autoSelectMu to mark
		// the first ready asset Selected; poll briefly until the winning goroutine completes.
		deadline := time.Now().Add(2 * time.Second)
		for {
			assets, err := svc.ListByDraft(ctx, draft.ID)
			if err != nil {
				t.Fatalf("ListByDraft: %v", err)
			}
			selectedCount = 0
			for _, a := range assets {
				if a.Selected {
					selectedCount++
				}
			}
			if selectedCount >= 1 || !time.Now().Before(deadline) {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if selectedCount != 1 {
			t.Fatalf("selected generated assets = %d, want 1", selectedCount)
		}
		pub, err := svc.LoadPublishMedia(ctx, draft.ID)
		if err != nil {
			t.Fatalf("LoadPublishMedia: %v", err)
		}
		if len(pub) != 1 {
			t.Fatalf("LoadPublishMedia len = %d, want 1", len(pub))
		}
	})

	t.Run("mixed-concurrent-upload-and-generate", func(t *testing.T) {
		draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Mixed concurrent"}
		ms := newFakeMediaStore(draft)
		storage, err := NewLocalStorage(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		svc := NewService(ServiceOptions{
			Storage:        storage,
			UseStub:        true,
			MaxConcurrency: 4,
			Config: func() Config {
				return Config{Defaults: DefaultsConfig{MaxAssetsPerDraft: 20}}
			},
		}).withStore(ms)
		t.Cleanup(func() { _ = svc.Close() })

		const perKind = 6
		var wg sync.WaitGroup
		genIDs := make(chan uuid.UUID, perKind)
		errs := make(chan error, perKind*2)
		for i := 0; i < perKind; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				if _, err := svc.Upload(ctx, draft.ID, rawPNG, domain.MediaKindImage, "up", "bob"); err != nil {
					errs <- err
				}
			}()
			go func() {
				defer wg.Done()
				job, err := svc.Generate(ctx, draft.ID, GenerateInput{
					Kind:   domain.MediaKindImage,
					Prompt: "gen",
				}, "alice")
				if err != nil {
					errs <- err
					return
				}
				genIDs <- job.Asset.ID
			}()
		}
		wg.Wait()
		close(errs)
		close(genIDs)
		for err := range errs {
			t.Fatalf("mixed concurrent error: %v", err)
		}
		for id := range genIDs {
			a := waitForAsset(t, svc, id)
			if a.Status != domain.MediaStatusReady {
				t.Fatalf("asset %s status = %s, err = %q", id, a.Status, a.Error)
			}
		}
		assets, err := svc.ListByDraft(ctx, draft.ID)
		if err != nil {
			t.Fatal(err)
		}
		selectedCount := 0
		for _, a := range assets {
			if a.Selected {
				selectedCount++
			}
		}
		if selectedCount != 1 {
			t.Fatalf("selected mixed assets = %d, want 1", selectedCount)
		}
	})
}

type failingListMediaStore struct {
	*fakeMediaStore
	listErr error
}

func (f *failingListMediaStore) ListMediaAssetsByDraft(ctx context.Context, draftID uuid.UUID) ([]domain.MediaAsset, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.fakeMediaStore.ListMediaAssetsByDraft(ctx, draftID)
}

func TestAutoSelectFailsClosedOnListError(t *testing.T) {
	ctx := context.Background()
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformDiscord, Text: "List error"}
	base := newFakeMediaStore(draft)
	ms := &failingListMediaStore{
		fakeMediaStore: base,
		listErr:        errors.New("transient db error"),
	}
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		UseStub: true,
		Config:  func() Config { return Config{} },
	}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	// Pre-seed a selected ready asset in base store; ListMediaAssetsByDraft fails.
	existing := &domain.MediaAsset{
		ID:       uuid.New(),
		DraftID:  draft.ID,
		Kind:     domain.MediaKindImage,
		Status:   domain.MediaStatusReady,
		Source:   domain.MediaSourceUpload,
		Selected: true,
	}
	if err := base.CreateMediaAsset(ctx, existing); err != nil {
		t.Fatal(err)
	}

	up, err := svc.Upload(ctx, draft.ID, testPNGBytes(t), domain.MediaKindImage, "alt", "bob")
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if up.Selected {
		t.Fatal("expected Upload to skip auto-select when ListMediaAssetsByDraft fails")
	}

	job, err := svc.Generate(ctx, draft.ID, GenerateInput{
		Kind:   domain.MediaKindImage,
		Prompt: "generate while list fails",
	}, "alice")
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	gen := waitForAsset(t, svc, job.Asset.ID)
	if gen.Status != domain.MediaStatusReady {
		t.Fatalf("gen status = %s, want ready", gen.Status)
	}
	if gen.Selected {
		t.Fatal("expected Generate to skip auto-select when ListMediaAssetsByDraft fails")
	}
}

func TestCleanupExpiredSafeOnMissingAndInvalidFiles(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	draft1 := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Draft 1"}
	draft2 := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformBluesky, Text: "Draft 2"}
	ms := newFakeMediaStore(draft1, draft2)
	storage, err := NewLocalStorage(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: storage,
		Config: func() Config {
			return Config{Defaults: DefaultsConfig{RetentionDays: 30}}
		},
	}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	// LocalStorage.Delete on missing key wraps os.ErrNotExist without leaking tmpDir.
	delErr := storage.Delete(ctx, "drafts/missing/nope.png")
	if !errors.Is(delErr, os.ErrNotExist) {
		t.Fatalf("LocalStorage.Delete missing err = %v, want os.ErrNotExist", delErr)
	}
	if strings.Contains(delErr.Error(), tmpDir) {
		t.Fatalf("LocalStorage.Delete missing err leaked path: %q", delErr.Error())
	}

	now := time.Now().UTC()
	oldTime := now.Add(-45 * 24 * time.Hour)
	rawPNG := testPNGBytes(t)

	// 1. Expired asset with existing file.
	existingFile, err := storage.Put(ctx, buildStorageKey(draft1.ID, uuid.New(), ".png"), domain.MediaKindImage, rawPNG)
	if err != nil {
		t.Fatal(err)
	}
	expExisting := &domain.MediaAsset{
		ID: uuid.New(), DraftID: draft1.ID, Kind: domain.MediaKindImage,
		Status: domain.MediaStatusReady, Source: domain.MediaSourceUpload,
		StorageKey: existingFile.Key, Selected: true,
		CreatedAt: oldTime, UpdatedAt: oldTime,
	}
	// 2. Expired asset whose backing file is already missing on disk.
	expMissing := &domain.MediaAsset{
		ID: uuid.New(), DraftID: draft1.ID, Kind: domain.MediaKindImage,
		Status: domain.MediaStatusReady, Source: domain.MediaSourceUpload,
		StorageKey: buildStorageKey(draft1.ID, uuid.New(), ".png"), Selected: true,
		CreatedAt: oldTime, UpdatedAt: oldTime,
	}
	// 3. Expired asset with empty StorageKey (e.g. failed generation).
	expEmptyKey := &domain.MediaAsset{
		ID: uuid.New(), DraftID: draft2.ID, Kind: domain.MediaKindImage,
		Status: domain.MediaStatusFailed, Source: domain.MediaSourceAI,
		CreatedAt: oldTime, UpdatedAt: oldTime,
	}
	// 4. Expired asset with corrupted traversal StorageKey.
	outsideFile := filepathJoinClean(t.TempDir(), "keep.png")
	if err := os.WriteFile(outsideFile, rawPNG, 0o600); err != nil {
		t.Fatal(err)
	}
	expTraversal := &domain.MediaAsset{
		ID: uuid.New(), DraftID: draft2.ID, Kind: domain.MediaKindImage,
		Status: domain.MediaStatusReady, Source: domain.MediaSourceUpload,
		StorageKey: "../escape.png",
		CreatedAt:  oldTime, UpdatedAt: oldTime,
	}
	// 5. Fresh asset that must remain untouched.
	freshFile, err := storage.Put(ctx, buildStorageKey(draft1.ID, uuid.New(), ".png"), domain.MediaKindImage, rawPNG)
	if err != nil {
		t.Fatal(err)
	}
	freshAsset := &domain.MediaAsset{
		ID: uuid.New(), DraftID: draft1.ID, Kind: domain.MediaKindImage,
		Status: domain.MediaStatusReady, Source: domain.MediaSourceUpload,
		StorageKey: freshFile.Key, Selected: true,
		CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-2 * time.Hour),
	}

	for _, a := range []*domain.MediaAsset{expExisting, expMissing, expEmptyKey, expTraversal, freshAsset} {
		if err := ms.CreateMediaAsset(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	deleted, err := svc.CleanupExpired(ctx, now)
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if deleted != 3 {
		t.Fatalf("CleanupExpired deleted = %d, want 3", deleted)
	}
	for _, id := range []uuid.UUID{expExisting.ID, expMissing.ID, expEmptyKey.ID} {
		if _, err := svc.GetAsset(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("expected expired asset %s deleted, got %v", id, err)
		}
	}
	if _, err := svc.GetAsset(ctx, expTraversal.ID); err != nil {
		t.Fatalf("expected asset with failed storage delete to remain in DB, got %v", err)
	}
	if _, err := storage.Read(ctx, existingFile.Key, 1<<20); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected expired file deleted, got %v", err)
	}
	if _, err := svc.GetAsset(ctx, freshAsset.ID); err != nil {
		t.Fatalf("expected fresh asset retained, got %v", err)
	}
	if _, err := storage.Read(ctx, freshFile.Key, 1<<20); err != nil {
		t.Fatalf("expected fresh file retained, got %v", err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("expected outside file untouched, got %v", err)
	}
	if ms.syncCount() != 2 {
		t.Fatalf("expected SyncDraftMedia called for both affected drafts (2), got %d", ms.syncCount())
	}

	// Canceled context aborts cleanly.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := svc.CleanupExpired(canceledCtx, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("CleanupExpired(canceled) err = %v, want context.Canceled", err)
	}
}

func filepathJoinClean(dir, name string) string {
	return dir + string(os.PathSeparator) + name
}

func TestMIMESizeBoundaryChecks(t *testing.T) {
	ctx := context.Background()
	pngPayload := makeValidPNG(8, 8)
	pngLen := int64(len(pngPayload))

	// LocalStorage: 0-byte, exact cap, +1 byte (Put and Read).
	local, err := NewLocalStorage(t.TempDir(), SizeLimits{
		MaxImageBytes: pngLen,
		MaxVideoBytes: int64(len(sampleMP4)),
		MaxAudioBytes: int64(len(sampleWAV)),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, empty := range [][]byte{nil, {}} {
		if _, err := local.Put(ctx, "zero.png", domain.MediaKindImage, empty); !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("LocalStorage.Put(0-byte) = %v, want ErrInvalidMedia", err)
		}
	}
	if _, err := local.Put(ctx, "exact.png", domain.MediaKindImage, pngPayload); err != nil {
		t.Fatalf("LocalStorage.Put(exact cap): %v", err)
	}
	if _, err := local.Put(ctx, "exact.mp4", domain.MediaKindVideo, sampleMP4); err != nil {
		t.Fatalf("LocalStorage.Put(exact video cap): %v", err)
	}
	if _, err := local.Put(ctx, "exact.wav", domain.MediaKindAudio, sampleWAV); err != nil {
		t.Fatalf("LocalStorage.Put(exact audio cap): %v", err)
	}
	if _, err := local.Put(ctx, "plus1.png", domain.MediaKindImage, append(bytes.Clone(pngPayload), 0)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("LocalStorage.Put(cap+1) = %v, want ErrTooLarge", err)
	}
	if _, err := local.Read(ctx, "exact.png", pngLen); err != nil {
		t.Fatalf("LocalStorage.Read(exact cap): %v", err)
	}
	if _, err := local.Read(ctx, "exact.png", pngLen-1); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("LocalStorage.Read(cap-1) = %v, want ErrTooLarge", err)
	}

	// S3Storage: 0-byte, exact cap, +1 byte (Put, Read, and Open with chunked body).
	fs := newFakeS3Server(t, "cap-bucket", true, "")
	s3Store, err := NewS3Storage(S3Config{
		Endpoint:  fs.server.URL,
		Region:    "eu-central-1",
		Bucket:    "cap-bucket",
		PathStyle: true,
		Limits: SizeLimits{
			MaxImageBytes: pngLen,
			MaxVideoBytes: pngLen,
			MaxAudioBytes: pngLen,
		},
		Credentials: S3Credentials{
			AccessKeyID:     "AKIACAP",
			SecretAccessKey: "SECRETCAP",
		},
		HTTPClient: fs.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, empty := range [][]byte{nil, {}} {
		if _, err := s3Store.Put(ctx, "zero.png", domain.MediaKindImage, empty); !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("S3Storage.Put(0-byte) = %v, want ErrInvalidMedia", err)
		}
	}
	if _, err := s3Store.Put(ctx, "plus1.png", domain.MediaKindImage, append(bytes.Clone(pngPayload), 0)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("S3Storage.Put(cap+1) = %v, want ErrTooLarge", err)
	}
	fs.mu.Lock()
	putsBefore := fs.putCount
	fs.mu.Unlock()
	if putsBefore != 0 {
		t.Fatalf("expected 0 PUT requests for 0-byte/oversized S3 uploads, got %d", putsBefore)
	}
	if _, err := s3Store.Put(ctx, "exact.png", domain.MediaKindImage, pngPayload); err != nil {
		t.Fatalf("S3Storage.Put(exact cap): %v", err)
	}
	if rc, fi, err := s3Store.Open(ctx, "exact.png"); err != nil {
		t.Fatalf("S3Storage.Open(exact cap): %v", err)
	} else {
		_ = rc.Close()
		if fi.Size() != pngLen {
			t.Fatalf("S3Storage.Open(exact cap) size = %d, want %d", fi.Size(), pngLen)
		}
	}
	// Chunked response exceeding limit by 1 byte must fail Open with ErrTooLarge.
	chunkedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		w.WriteHeader(http.StatusOK)
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = w.Write(pngPayload)
		_, _ = w.Write([]byte{0})
	}))
	defer chunkedSrv.Close()
	chunkedS3, err := NewS3Storage(S3Config{
		Endpoint:    chunkedSrv.URL,
		Region:      "eu-central-1",
		Bucket:      "cap-bucket",
		PathStyle:   true,
		Limits:      SizeLimits{MaxImageBytes: pngLen, MaxVideoBytes: pngLen, MaxAudioBytes: pngLen},
		Credentials: S3Credentials{AccessKeyID: "A", SecretAccessKey: "S"},
		HTTPClient:  chunkedSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := chunkedS3.Open(ctx, "over.png"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("S3Storage.Open(chunked cap+1) = %v, want ErrTooLarge", err)
	}

	// Service.Upload: 0-byte, exact cap (1 MiB), +1 byte (both explicit and auto-detected kind),
	// SVG/HTML/bomb rejection with ErrUnsafeMedia, and kind mismatch with ErrUnsupportedMIME.
	const oneMiB = 1 << 20
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Boundaries"}
	ms := newFakeMediaStore(draft)
	svcStorage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{
		Storage: svcStorage,
		Config: func() Config {
			return Config{Defaults: DefaultsConfig{MaxImageMB: 1, MaxAssetsPerDraft: 20}}
		},
	}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	for _, empty := range [][]byte{nil, {}} {
		if _, err := svc.Upload(ctx, draft.ID, empty, domain.MediaKindImage, "", "alice"); !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("Service.Upload(0-byte) = %v, want ErrInvalidMedia", err)
		}
	}

	exactMiB := make([]byte, oneMiB)
	copy(exactMiB, pngPayload)
	overMiB := make([]byte, oneMiB+1)
	copy(overMiB, pngPayload)

	if _, err := svc.Upload(ctx, draft.ID, exactMiB, domain.MediaKindImage, "exact", "alice"); err != nil {
		t.Fatalf("Service.Upload(exact 1MiB explicit kind): %v", err)
	}
	if _, err := svc.Upload(ctx, draft.ID, exactMiB, "", "exact auto", "alice"); err != nil {
		t.Fatalf("Service.Upload(exact 1MiB auto kind): %v", err)
	}
	if _, err := svc.Upload(ctx, draft.ID, overMiB, domain.MediaKindImage, "over", "alice"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Service.Upload(1MiB+1 explicit kind) = %v, want ErrTooLarge", err)
	}
	if _, err := svc.Upload(ctx, draft.ID, overMiB, "", "over auto", "alice"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Service.Upload(1MiB+1 auto kind) = %v, want ErrTooLarge", err)
	}

	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, err := svc.Upload(ctx, draft.ID, svg, "", "svg auto", "alice"); !errors.Is(err, ErrUnsafeMedia) {
		t.Fatalf("Service.Upload(svg, auto kind) = %v, want ErrUnsafeMedia", err)
	}
	if _, err := svc.Upload(ctx, draft.ID, svg, domain.MediaKindImage, "svg explicit", "alice"); !errors.Is(err, ErrUnsafeMedia) {
		t.Fatalf("Service.Upload(svg, image) = %v, want ErrUnsafeMedia", err)
	}
	if _, err := svc.Upload(ctx, draft.ID, makeValidPNG(20000, 20000), "", "bomb", "alice"); !errors.Is(err, ErrUnsafeMedia) {
		t.Fatalf("Service.Upload(bomb, auto kind) = %v, want ErrUnsafeMedia", err)
	}
	if _, err := svc.Upload(ctx, draft.ID, pngPayload, domain.MediaKindVideo, "mismatch", "alice"); !errors.Is(err, ErrUnsupportedMIME) {
		t.Fatalf("Service.Upload(png as video) = %v, want ErrUnsupportedMIME", err)
	}
	if _, err := svc.Upload(ctx, draft.ID, []byte{0x89, 'P'}, domain.MediaKindImage, "trunc", "alice"); !errors.Is(err, ErrInvalidMedia) {
		t.Fatalf("Service.Upload(2-byte truncated) = %v, want ErrInvalidMedia", err)
	}
}

func TestS3RetryAndEnhancedRedaction(t *testing.T) {
	origBackoff := s3RetryBaseBackoff
	s3RetryBaseBackoff = time.Millisecond
	t.Cleanup(func() { s3RetryBaseBackoff = origBackoff })

	creds := S3Credentials{
		AccessKeyID:     "AKIAPLUSTEST123",
		SecretAccessKey: "sec/ret+val=ue/xyz",
		SessionToken:    "tok+en/abc=999",
	}

	// Enhanced redaction covers raw, URL-encoded, header, mixed-case SigV4, and XML fields.
	raw := strings.Join([]string{
		"raw=" + creds.SecretAccessKey,
		"qenc=" + url.QueryEscape(creds.SecretAccessKey),
		"penc=" + url.PathEscape(creds.SessionToken),
		"x-amz-security-token: " + creds.SessionToken,
		"authorization: aws4-hmac-sha256 Credential=AKIAOTHER/20261219/eu-central-1/s3/aws4_request, SignedHeaders=host, Signature=" + strings.Repeat("c", 64),
		"<AWSAccessKeyId>AKIAUNKNOWN999</AWSAccessKeyId>",
		"<AccessKeyId>AKIAUNKNOWN888</AccessKeyId>",
		"<SignatureProvided>" + strings.Repeat("d", 64) + "</SignatureProvided>",
		"https://bucket.example/obj?X-Amz-Signature=" + strings.Repeat("e", 64) + "&X-Amz-Credential=foo&X-Amz-Security-Token=bar",
	}, "\n")
	redacted := redactS3(raw, creds)
	for _, needle := range []string{
		creds.AccessKeyID,
		creds.SecretAccessKey,
		creds.SessionToken,
		url.QueryEscape(creds.SecretAccessKey),
		url.PathEscape(creds.SessionToken),
		strings.Repeat("c", 64),
		"AKIAUNKNOWN999",
		"AKIAUNKNOWN888",
		strings.Repeat("d", 64),
		strings.Repeat("e", 64),
		"Credential=AKIAOTHER",
	} {
		if strings.Contains(redacted, needle) {
			t.Fatalf("redactS3 leaked %q in:\n%s", needle, redacted)
		}
	}

	// Retry succeeds on 503 then 429 on PUT while replaying body & SHA-256 intact.
	pngPayload := makeValidPNG(12, 12)
	wantHash := sha256Hex(pngPayload)
	var attempts atomic.Int32
	var receivedBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read err", http.StatusInternalServerError)
			return
		}
		if sha256Hex(body) != wantHash {
			http.Error(w, "replayed payload hash mismatch", http.StatusBadRequest)
			return
		}
		if !sigV4AuthRe.MatchString(r.Header.Get("Authorization")) {
			http.Error(w, "missing signature on attempt", http.StatusForbidden)
			return
		}
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0")
			http.Error(w, "slow down", http.StatusServiceUnavailable)
		case 2:
			w.Header().Set("Retry-After", "0")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		default:
			receivedBody.Store(bytes.Clone(body))
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	s3Store, err := NewS3Storage(S3Config{
		Endpoint:    srv.URL,
		Region:      "eu-central-1",
		Bucket:      "retry-bucket",
		PathStyle:   true,
		Credentials: creds,
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s3Store.Put(context.Background(), "img/retry.png", domain.MediaKindImage, pngPayload); err != nil {
		t.Fatalf("Put with transient retries failed: %v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	gotBody, _ := receivedBody.Load().([]byte)
	if !bytes.Equal(gotBody, pngPayload) {
		t.Fatal("replayed body did not match original payload")
	}

	// Exhausted retries return redacted HTTP error without leaking credentials.
	var exhaustedAttempts atomic.Int32
	exhaustedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exhaustedAttempts.Add(1)
		http.Error(w, "<Error><AWSAccessKeyId>"+creds.AccessKeyID+"</AWSAccessKeyId><Message>"+url.QueryEscape(creds.SecretAccessKey)+"</Message></Error>", http.StatusBadGateway)
	}))
	defer exhaustedSrv.Close()
	exhaustedS3, err := NewS3Storage(S3Config{
		Endpoint:    exhaustedSrv.URL,
		Region:      "eu-central-1",
		Bucket:      "exhaust-bucket",
		PathStyle:   true,
		Credentials: creds,
		HTTPClient:  exhaustedSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = exhaustedS3.Head(context.Background(), "img/fail.png")
	if err == nil {
		t.Fatal("expected error after exhausted retries")
	}
	if got := exhaustedAttempts.Load(); got != int32(maxS3Retries+1) {
		t.Fatalf("exhausted attempts = %d, want %d", got, maxS3Retries+1)
	}
	for _, needle := range []string{creds.AccessKeyID, creds.SecretAccessKey, url.QueryEscape(creds.SecretAccessKey)} {
		if strings.Contains(err.Error(), needle) {
			t.Fatalf("exhausted error leaked %q: %v", needle, err)
		}
	}

	// Non-retryable 403 must NOT retry.
	var forbiddenAttempts atomic.Int32
	forbiddenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forbiddenAttempts.Add(1)
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer forbiddenSrv.Close()
	forbiddenS3, err := NewS3Storage(S3Config{
		Endpoint:    forbiddenSrv.URL,
		Region:      "eu-central-1",
		Bucket:      "forbid-bucket",
		PathStyle:   true,
		Credentials: creds,
		HTTPClient:  forbiddenSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := forbiddenS3.Head(context.Background(), "img/denied.png"); err == nil {
		t.Fatal("expected 403 error")
	}
	if got := forbiddenAttempts.Load(); got != 1 {
		t.Fatalf("403 attempts = %d, want 1", got)
	}

	// Context cancellation during Retry-After backoff returns context.Canceled promptly.
	cancelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		http.Error(w, "wait", http.StatusServiceUnavailable)
	}))
	defer cancelSrv.Close()
	cancelS3, err := NewS3Storage(S3Config{
		Endpoint:    cancelSrv.URL,
		Region:      "eu-central-1",
		Bucket:      "cancel-bucket",
		PathStyle:   true,
		Credentials: creds,
		HTTPClient:  cancelSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := cancelS3.Head(ctx, "img/slow.png"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel during backoff err = %v, want context.DeadlineExceeded", err)
	}

	// Transport error redacts credentials while preserving errors.Is matching.
	sentinel := errors.New("network boom " + creds.SecretAccessKey)
	errS3, err := NewS3Storage(S3Config{
		Endpoint:    "http://s3.example.test",
		Region:      "eu-central-1",
		Bucket:      "err-bucket",
		PathStyle:   true,
		Credentials: creds,
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, sentinel
			}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = errS3.Head(context.Background(), "img/err.png")
	if err == nil {
		t.Fatal("expected transport error")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected errors.Is(err, sentinel) to be true, got %v", err)
	}
	if strings.Contains(err.Error(), creds.SecretAccessKey) {
		t.Fatalf("transport error leaked secret: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestLocalStorageErrorNonLeakOfRoot(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	local, err := NewLocalStorage(tmpDir)
	if err != nil {
		t.Fatal(err)
	}

	// Force a real OS error in Put by creating a directory where the target file goes.
	conflictKey := "drafts/conflict/file.png"
	conflictPath := filepath.Join(local.root, "drafts", "conflict", "file.png")
	if err := os.MkdirAll(conflictPath, 0o750); err != nil {
		t.Fatal(err)
	}
	_, putErr := local.Put(ctx, conflictKey, domain.MediaKindImage, testPNGBytes(t))
	if putErr == nil {
		t.Fatal("expected Put error when target is a directory")
	}
	if strings.Contains(putErr.Error(), local.root) || strings.Contains(putErr.Error(), tmpDir) {
		t.Fatalf("LocalStorage.Put error leaked storage root: %q", putErr.Error())
	}

	// sanitizeErr preserves errors.Is matching without exposing root.
	raw := &os.PathError{Op: "open", Path: filepath.Join(local.root, "secret.png"), Err: os.ErrPermission}
	sanitized := local.sanitizeErr("open local object", raw)
	if !errors.Is(sanitized, os.ErrPermission) {
		t.Fatalf("expected errors.Is(sanitized, os.ErrPermission), got %v", sanitized)
	}
	if strings.Contains(sanitized.Error(), local.root) || strings.Contains(sanitized.Error(), tmpDir) {
		t.Fatalf("sanitizeErr leaked storage root: %q", sanitized.Error())
	}
	if errors.Unwrap(sanitized) != nil {
		t.Fatalf("expected redactedError not to expose raw error via Unwrap")
	}

	// Service.TestStorage local probe does not leak ls.root if the dir is removed.
	probeDir := t.TempDir()
	probeStore, err := NewLocalStorage(probeDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(probeStore.root); err != nil {
		t.Fatal(err)
	}
	svc := NewService(ServiceOptions{Storage: probeStore})
	t.Cleanup(func() { _ = svc.Close() })
	res, probeErr := svc.TestStorage(ctx)
	if probeErr == nil || res.OK {
		t.Fatalf("expected TestStorage failure on missing root, got res=%+v err=%v", res, probeErr)
	}
	if strings.Contains(probeErr.Error(), probeStore.root) || strings.Contains(res.Message, probeStore.root) {
		t.Fatalf("TestStorage leaked storage root: err=%q msg=%q", probeErr.Error(), res.Message)
	}
}

func TestInspectMediaBombBypassGuards(t *testing.T) {
	// PNG with non-standard IHDR length > 13 must still be rejected for huge dims.
	badPNG := makeValidPNG(20000, 20000)
	binary.BigEndian.PutUint32(badPNG[8:12], 14)
	if _, err := InspectMedia(badPNG); !errors.Is(err, ErrUnsafeMedia) {
		t.Fatalf("expected ErrUnsafeMedia for PNG with IHDR len=14 and 20000x20000 dims, got %v", err)
	}

	// WebP with benign 1x1 VP8X followed by oversized VP8L chunk must be rejected.
	var webp bytes.Buffer
	vp8xPayload := make([]byte, 10)
	vp8lPayload := make([]byte, 5)
	vp8lPayload[0] = 0x2f
	// 16384x16384 = 268,435,456 pixels (> MaxImagePixels 100,000,000).
	bits := uint32(16384-1) | (uint32(16384-1) << 14)
	binary.LittleEndian.PutUint32(vp8lPayload[1:5], bits)

	webp.WriteString("RIFF")
	_ = binary.Write(&webp, binary.LittleEndian, uint32(4+8+len(vp8xPayload)+8+len(vp8lPayload)))
	webp.WriteString("WEBP")
	webp.WriteString("VP8X")
	_ = binary.Write(&webp, binary.LittleEndian, uint32(len(vp8xPayload)))
	webp.Write(vp8xPayload)
	webp.WriteString("VP8L")
	_ = binary.Write(&webp, binary.LittleEndian, uint32(len(vp8lPayload)))
	webp.Write(vp8lPayload)

	if _, err := InspectMedia(webp.Bytes()); !errors.Is(err, ErrUnsafeMedia) {
		t.Fatalf("expected ErrUnsafeMedia for WebP VP8X(1x1)+VP8L(16384x16384), got %v", err)
	}
}

func TestS3BucketValidationAndEnhancedRedaction(t *testing.T) {
	creds := S3Credentials{
		AccessKeyID:     "TESTKEYEXAMPLE01",
		SecretAccessKey: "sec value+with/chars=1!",
		SessionToken:    "sess token+abc=9",
	}

	for _, badBucket := range []string{"evil:80", "evil@host", "bucket?q=1", "bucket#frag", "bad%2fbucket", "[::1]"} {
		_, err := NewS3Storage(S3Config{
			Endpoint:    "https://s3.example.test",
			Region:      "eu-central-1",
			Bucket:      badBucket,
			Credentials: creds,
		})
		if !errors.Is(err, ErrInvalidMedia) {
			t.Fatalf("expected ErrInvalidMedia for bucket %q, got %v", badBucket, err)
		}
	}

	raw := strings.Join([]string{
		"sigv4enc=" + awsURIEncode(creds.SecretAccessKey, false),
		"x-amz-security-token=" + creds.SessionToken,
		"<SecretAccessKey>RAWSECRETPLACEHOLDER</SecretAccessKey>",
		"<SessionToken>RAWSESSIONPLACEHOLDER</SessionToken>",
		"<SecurityToken>RAWSECURITYPLACEHOLDER</SecurityToken>",
	}, "\n")
	out := redactS3(raw, creds)
	for _, needle := range []string{
		awsURIEncode(creds.SecretAccessKey, false),
		creds.SessionToken,
		"RAWSECRETPLACEHOLDER",
		"RAWSESSIONPLACEHOLDER",
		"RAWSECURITYPLACEHOLDER",
	} {
		if strings.Contains(out, needle) {
			t.Fatalf("redactS3 leaked %q in:\n%s", needle, out)
		}
	}
}

func TestCleanupExpiredNonLocalStorageErrorDoesNotFallback(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	storage, err := NewLocalStorage(tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Draft"}
	ms := newFakeMediaStore(draft)
	svc := NewService(ServiceOptions{
		Storage: storage,
		Config: func() Config {
			return Config{
				Storage: StorageConfig{Backend: "s3"},
			}
		},
	}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	if _, err := svc.CleanupExpired(ctx, time.Now().UTC()); err == nil {
		t.Fatal("expected CleanupExpired to fail immediately when non-local backend cannot resolve")
	}
}

func TestUploadCopiesInspectedDimensions(t *testing.T) {
	ctx := context.Background()
	storage, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Draft"}
	ms := newFakeMediaStore(draft)
	svc := NewService(ServiceOptions{Storage: storage}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	rawPNG := makeValidPNG(24, 16)
	asset, err := svc.Upload(ctx, draft.ID, rawPNG, domain.MediaKindImage, "dim", "tester")
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if asset.Width != 24 || asset.Height != 16 {
		t.Fatalf("Upload dimensions = %dx%d, want 24x16", asset.Width, asset.Height)
	}
}

type failingCollectorRegisterer struct {
	prometheus.Registerer
	failAt int
	count  int
}

func (f *failingCollectorRegisterer) Register(c prometheus.Collector) error {
	f.count++
	if f.count == f.failAt {
		return errors.New("boom")
	}
	return f.Registerer.Register(c)
}

func TestRegisterMetricsRollsBackOnError(t *testing.T) {
	baseReg := prometheus.NewRegistry()
	failing := &failingCollectorRegisterer{Registerer: baseReg, failAt: 3}
	svc := NewService(ServiceOptions{})
	t.Cleanup(func() { _ = svc.Close() })

	if err := svc.RegisterMetrics(failing); err == nil {
		t.Fatal("expected RegisterMetrics error")
	}
	mfs, err := baseReg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	if len(mfs) != 0 {
		t.Fatalf("expected all previously registered collectors rolled back, got %d families", len(mfs))
	}
	// Retrying on clean registry must now succeed without duplicate collector errors.
	if err := svc.RegisterMetrics(baseReg); err != nil {
		t.Fatalf("retry RegisterMetrics failed: %v", err)
	}
}

type failingDeleteStorage struct {
	Storage
	failKeys map[string]error
	attempts map[string]int
	mu       sync.Mutex
}

func (s *failingDeleteStorage) Delete(ctx context.Context, key string) error {
	s.mu.Lock()
	if s.attempts == nil {
		s.attempts = make(map[string]int)
	}
	s.attempts[key]++
	err := s.failKeys[key]
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.Storage.Delete(ctx, key)
}

type syncCapturingMediaStore struct {
	*fakeMediaStore
	failDeleteID uuid.UUID
	failDelErr   error
	mu           sync.Mutex
	syncedDrafts []uuid.UUID
	syncCtxErrs  []error
}

func (s *syncCapturingMediaStore) DeleteMediaAsset(ctx context.Context, id uuid.UUID) error {
	if s.failDeleteID != uuid.Nil && id == s.failDeleteID {
		return s.failDelErr
	}
	return s.fakeMediaStore.DeleteMediaAsset(ctx, id)
}

func (s *syncCapturingMediaStore) SyncDraftMedia(ctx context.Context, draftID uuid.UUID) error {
	s.mu.Lock()
	s.syncedDrafts = append(s.syncedDrafts, draftID)
	s.syncCtxErrs = append(s.syncCtxErrs, ctx.Err())
	s.mu.Unlock()
	return s.fakeMediaStore.SyncDraftMedia(ctx, draftID)
}

func TestCleanupExpiredBreaksOnNoProgressAndNoRetry(t *testing.T) {
	ctx := context.Background()
	local, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	failKeys := make(map[string]error, DefaultCleanupBatchSize)
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Draft"}
	ms := newFakeMediaStore(draft)
	now := time.Now().UTC()
	oldTime := now.Add(-90 * 24 * time.Hour)

	for i := 0; i < DefaultCleanupBatchSize; i++ {
		key := filepath.ToSlash(filepath.Join("2025", "expired", uuid.NewString()+".png"))
		failKeys[key] = errors.New("disk permission denied")
		a := &domain.MediaAsset{
			ID:         uuid.New(),
			DraftID:    draft.ID,
			Kind:       domain.MediaKindImage,
			Status:     domain.MediaStatusReady,
			StorageKey: key,
			CreatedAt:  oldTime.Add(time.Duration(i) * time.Second),
		}
		if err := ms.CreateMediaAsset(ctx, a); err != nil {
			t.Fatal(err)
		}
	}

	st := &failingDeleteStorage{Storage: local, failKeys: failKeys}
	svc := NewService(ServiceOptions{Storage: st}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	deleted, err := svc.CleanupExpired(ctx, now)
	if err != nil {
		t.Fatalf("CleanupExpired returned unexpected error: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("deleted = %d, want 0", deleted)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, n := range st.attempts {
		if n != 1 {
			t.Fatalf("key %s delete attempted %d times, want 1", k, n)
		}
	}
}

func TestCleanupExpiredSyncsPartialDeletionsOnError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	local, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	draft := &domain.PlatformDraft{ID: uuid.New(), Platform: domain.PlatformMastodon, Text: "Draft"}
	base := newFakeMediaStore(draft)
	now := time.Now().UTC()
	oldTime := now.Add(-90 * 24 * time.Hour)

	first := &domain.MediaAsset{
		ID:        uuid.New(),
		DraftID:   draft.ID,
		Kind:      domain.MediaKindImage,
		Status:    domain.MediaStatusReady,
		CreatedAt: oldTime,
	}
	second := &domain.MediaAsset{
		ID:        uuid.New(),
		DraftID:   draft.ID,
		Kind:      domain.MediaKindImage,
		Status:    domain.MediaStatusReady,
		CreatedAt: oldTime.Add(time.Second),
	}
	if err := base.CreateMediaAsset(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := base.CreateMediaAsset(ctx, second); err != nil {
		t.Fatal(err)
	}

	ms := &syncCapturingMediaStore{
		fakeMediaStore: base,
		failDeleteID:   second.ID,
		failDelErr:     errors.New("db disconnect"),
	}
	svc := NewService(ServiceOptions{Storage: local}).withStore(ms)
	t.Cleanup(func() { _ = svc.Close() })

	// Deferred sync runs with a non-canceled bounded context even after partial error.
	deleted, err := svc.CleanupExpired(ctx, now)
	if err == nil {
		t.Fatal("expected CleanupExpired to propagate delete error")
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	ms.mu.Lock()
	defer ms.mu.Unlock()
	if len(ms.syncedDrafts) != 1 || ms.syncedDrafts[0] != draft.ID {
		t.Fatalf("expected SyncDraftMedia called once for %s on partial error, got %v", draft.ID, ms.syncedDrafts)
	}
	if ms.syncCtxErrs[0] != nil {
		t.Fatalf("expected deferred SyncDraftMedia context not canceled, got %v", ms.syncCtxErrs[0])
	}
}
