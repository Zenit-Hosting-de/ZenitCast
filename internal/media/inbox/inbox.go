package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// DefaultMaxFileBytes is the default maximum size of one media inbox file (100 MiB).
const DefaultMaxFileBytes int64 = 100 << 20

// ActorMediaInbox is recorded as actor for automatic inbox workflow actions.
const ActorMediaInbox = "system:media-inbox"

// Repository is the persistence subset needed by Service (*store.Store implements it).
type Repository interface {
	CreateMediaInboxItem(ctx context.Context, x *domain.MediaInboxItem) error
	GetMediaInboxItem(ctx context.Context, id uuid.UUID) (*domain.MediaInboxItem, error)
	GetMediaInboxItemBySHA256(ctx context.Context, hash string) (*domain.MediaInboxItem, error)
	ListMediaInboxItems(ctx context.Context, f store.MediaInboxFilter) ([]domain.MediaInboxItem, error)
	UpdateMediaInboxItem(ctx context.Context, x *domain.MediaInboxItem) error
	DeleteMediaInboxItem(ctx context.Context, id uuid.UUID) error
	CountMediaInboxByStatus(ctx context.Context) (map[domain.MediaInboxStatus]int, error)

	GetDraft(ctx context.Context, id uuid.UUID) (*domain.PlatformDraft, error)
	ListDrafts(ctx context.Context, f store.DraftFilter) ([]store.DraftWithContext, error)
	CreateDraft(ctx context.Context, x *domain.PlatformDraft) error
	GetPost(ctx context.Context, id uuid.UUID) (*domain.Post, error)
	CreatePost(ctx context.Context, x *domain.Post) error
	CreateIdea(ctx context.Context, x *domain.Idea) error
	GetCampaign(ctx context.Context, id uuid.UUID) (*domain.Campaign, error)
	GetCampaignBySlug(ctx context.Context, slug string) (*domain.Campaign, error)
	ListCampaigns(ctx context.Context, activeOnly bool) ([]domain.Campaign, error)
	GetFlowPrompt(ctx context.Context, id uuid.UUID) (*domain.FlowPrompt, error)
}

// DraftEditor updates draft content and submits drafts to review (*review.Service implements it).
type DraftEditor interface {
	Edit(ctx context.Context, id uuid.UUID, in review.EditInput, actor string) (*domain.PlatformDraft, error)
	Submit(ctx context.Context, id uuid.UUID, actor string) (*domain.PlatformDraft, error)
}

// CaptionRegenerator optionally triggers an async LLM caption/hashtag rewrite
// (*pipeline.Service satisfies this via Regenerate).
type CaptionRegenerator interface {
	Regenerate(ctx context.Context, draftID uuid.UUID, hint, actor string) (*domain.LLMJob, error)
}

// DraftMedia is the structured JSON stored in platform_draft.media.
type DraftMedia struct {
	Attachments []MediaAttachment `json:"attachments,omitempty"`
	Voiceover   *MediaVoiceover   `json:"voiceover,omitempty"`
}

// MediaAttachment links one validated inbox media file to a platform draft.
type MediaAttachment struct {
	ID          uuid.UUID        `json:"id"`
	Kind        domain.MediaKind `json:"kind"`
	MimeType    string           `json:"mimeType"`
	URL         string           `json:"url"`
	Filename    string           `json:"filename"`
	SizeBytes   int64            `json:"sizeBytes"`
	Width       int              `json:"width,omitempty"`
	Height      int              `json:"height,omitempty"`
	DurationSec float64          `json:"durationSec,omitempty"`
	AspectRatio string           `json:"aspectRatio,omitempty"`
	Source      string           `json:"source,omitempty"`
}

// MediaVoiceover links a synthesized ElevenLabs track inside platform_draft.media.
type MediaVoiceover struct {
	URL      string `json:"url"`
	MimeType string `json:"mimeType"`
	Status   string `json:"status"`
}

// Options configure a media inbox Service.
type Options struct {
	Store        Repository
	Review       DraftEditor
	Captions     CaptionRegenerator
	Voiceover    VoiceoverSynthesizer
	Brand        func() brand.Config
	Platforms    func() settings.Platforms
	Registry     *publish.Registry
	StorageDir   string
	WatchDir     string
	MaxBytes     int64
	PollInterval time.Duration
	SettleDelay  time.Duration
	// Default options applied to files arriving via the watch folder.
	WatchDefaults domain.MediaInboxOptions
	Logger        *slog.Logger
	Now           func() time.Time
}

// Service manages media inbox ingestion, watch-folder scanning, draft linking
// and automation triggers.
type Service struct {
	st           Repository
	review       DraftEditor
	captions     CaptionRegenerator
	voiceover    VoiceoverSynthesizer
	brand        func() brand.Config
	platforms    func() settings.Platforms
	registry     *publish.Registry
	storageDir   string
	watchDir     string
	maxBytes     int64
	pollInterval time.Duration
	settleDelay  time.Duration
	watchDefs    domain.MediaInboxOptions
	log          *slog.Logger
	now          func() time.Time
	scanMu       sync.Mutex
	itemMu       sync.Mutex
	itemLocks    map[uuid.UUID]*itemLock
}

type itemLock struct {
	mu   sync.Mutex
	refs int
}

func (s *Service) lockItem(id uuid.UUID) func() {
	s.itemMu.Lock()
	if s.itemLocks == nil {
		s.itemLocks = map[uuid.UUID]*itemLock{}
	}
	l := s.itemLocks[id]
	if l == nil {
		l = &itemLock{}
		s.itemLocks[id] = l
	}
	l.refs++
	s.itemMu.Unlock()

	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		s.itemMu.Lock()
		l.refs--
		if l.refs == 0 && s.itemLocks[id] == l {
			delete(s.itemLocks, id)
		}
		s.itemMu.Unlock()
	}
}

// New validates opts and builds a media inbox Service.
func New(opts Options) (*Service, error) {
	if opts.Store == nil {
		return nil, errors.New("inbox: Store is required")
	}
	if opts.StorageDir == "" {
		return nil, errors.New("inbox: StorageDir is required")
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxFileBytes
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 5 * time.Second
	}
	if opts.SettleDelay < 0 {
		opts.SettleDelay = 0
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Brand == nil {
		opts.Brand = func() brand.Config {
			return brand.Config{Name: "Zenit Hosting", DefaultHashtags: []string{"ZenitHosting"}}
		}
	}
	if !opts.WatchDefaults.AutoMatch && !opts.WatchDefaults.AutoQueue && !opts.WatchDefaults.AutoCaptions && !opts.WatchDefaults.AutoVoiceover {
		opts.WatchDefaults = domain.MediaInboxOptions{AutoMatch: true}
	}
	storageDir := filepath.Clean(opts.StorageDir)
	watchDir := strings.TrimSpace(opts.WatchDir)
	if watchDir != "" {
		watchDir = filepath.Clean(watchDir)
		absStorage, sErr := filepath.Abs(storageDir)
		absWatch, wErr := filepath.Abs(watchDir)
		if sErr == nil && wErr == nil && absStorage == absWatch {
			return nil, errors.New("inbox: WatchDir must differ from StorageDir")
		}
	}
	return &Service{
		st:           opts.Store,
		review:       opts.Review,
		captions:     opts.Captions,
		voiceover:    opts.Voiceover,
		brand:        opts.Brand,
		platforms:    opts.Platforms,
		registry:     opts.Registry,
		storageDir:   storageDir,
		watchDir:     watchDir,
		maxBytes:     opts.MaxBytes,
		pollInterval: opts.PollInterval,
		settleDelay:  opts.SettleDelay,
		watchDefs:    opts.WatchDefaults,
		log:          opts.Logger.With("component", "media-inbox"),
		now:          opts.Now,
		itemLocks:    map[uuid.UUID]*itemLock{},
	}, nil
}

// MaxBytes returns the configured maximum file size.
func (s *Service) MaxBytes() int64 { return s.maxBytes }

// WatchDir returns the configured watch folder path (empty when disabled).
func (s *Service) WatchDir() string { return s.watchDir }

// IngestRequest describes one media file entering the inbox.
type IngestRequest struct {
	Reader       io.Reader
	OriginalName string
	Source       domain.MediaInboxSource
	DraftID      *uuid.UUID
	CampaignID   *uuid.UUID
	FlowPromptID *uuid.UUID
	Options      domain.MediaInboxOptions
	Actor        string
}

// Ingest validates, hashes, stores, analyzes and optionally routes one media file.
func (s *Service) Ingest(ctx context.Context, req IngestRequest) (*domain.MediaInboxItem, error) {
	if req.Reader == nil {
		return nil, ErrEmptyFile
	}
	if err := s.validateOptions(&req.Options); err != nil {
		return nil, err
	}
	if req.Source == "" {
		req.Source = domain.MediaSourceUpload
	}
	actor := strings.TrimSpace(req.Actor)
	if actor == "" {
		actor = ActorMediaInbox
	}

	staged, err := stageAndValidate(req.Reader, s.storageDir, s.maxBytes)
	if err != nil {
		return nil, err
	}
	removeStaged := true
	defer func() {
		if removeStaged {
			_ = os.Remove(staged.tempPath)
		}
	}()

	// Duplicate hash check before moving into permanent storage.
	if existing, err := s.st.GetMediaInboxItemBySHA256(ctx, staged.sha256Hex); err == nil && existing != nil {
		return nil, &DuplicateError{ExistingID: existing.ID, SHA256Hash: staged.sha256Hex}
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	// Validate explicit foreign references before finalizing.
	var linkedPrompt *domain.FlowPrompt
	if req.FlowPromptID != nil {
		fp, err := s.st.GetFlowPrompt(ctx, *req.FlowPromptID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: flowPromptId existiert nicht", ErrInvalidInput)
		}
		if err != nil {
			return nil, err
		}
		linkedPrompt = fp
		if req.CampaignID == nil && fp.CampaignID != nil {
			req.CampaignID = fp.CampaignID
		}
		if req.Options.TargetPlatform == "" && fp.TargetPlatform != "" {
			req.Options.TargetPlatform = fp.TargetPlatform
		}
	}
	if req.CampaignID != nil {
		if _, err := s.st.GetCampaign(ctx, *req.CampaignID); errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: campaignId existiert nicht", ErrInvalidInput)
		} else if err != nil {
			return nil, err
		}
	}
	if req.DraftID != nil {
		d, err := s.st.GetDraft(ctx, *req.DraftID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: draftId existiert nicht", ErrInvalidInput)
		}
		if err != nil {
			return nil, err
		}
		if d.Status == domain.DraftPublishing || d.Status == domain.DraftPublished {
			return nil, fmt.Errorf("%w: Entwurf im Status %s kann nicht mehr bearbeitet werden", ErrInvalidInput, d.Status)
		}
		if req.CampaignID == nil {
			if post, err := s.st.GetPost(ctx, d.PostID); err == nil && post.CampaignID != nil {
				req.CampaignID = post.CampaignID
			}
		}
	}

	itemID := uuid.New()
	finalPath := filepath.Join(s.storageDir, itemID.String()+staged.ext)
	if err := os.Rename(staged.tempPath, finalPath); err != nil {
		return nil, fmt.Errorf("inbox: store file: %w", err)
	}
	removeStaged = false

	meta := ExtractMetadata(finalPath, staged.mimeType)
	cleanName := sanitizeFilename(req.OriginalName, staged.ext)
	now := s.now().UTC()
	item := &domain.MediaInboxItem{
		ID:            itemID,
		Filename:      cleanName,
		OriginalName:  strings.TrimSpace(req.OriginalName),
		MimeType:      staged.mimeType,
		MediaKind:     staged.kind,
		SizeBytes:     staged.sizeBytes,
		SHA256Hash:    staged.sha256Hex,
		StoragePath:   finalPath,
		Width:         meta.Width,
		Height:        meta.Height,
		DurationSec:   meta.DurationSec,
		AspectRatio:   meta.AspectRatio,
		Source:        req.Source,
		Status:        domain.MediaInboxProcessing,
		StatusMessage: "Datei validiert, Verarbeitung läuft.",
		DraftID:       req.DraftID,
		CampaignID:    req.CampaignID,
		FlowPromptID:  req.FlowPromptID,
		Options:       req.Options,
		CreatedBy:     actor,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if err := s.st.CreateMediaInboxItem(ctx, item); err != nil {
		_ = os.Remove(finalPath)
		if errors.Is(err, store.ErrConflict) {
			if existing, gerr := s.st.GetMediaInboxItemBySHA256(ctx, staged.sha256Hex); gerr == nil && existing != nil {
				return nil, &DuplicateError{ExistingID: existing.ID, SHA256Hash: staged.sha256Hex}
			}
			return nil, &DuplicateError{SHA256Hash: staged.sha256Hex}
		}
		return nil, err
	}

	// Automatic matching (campaign slug / draft UUID / flow prompt UUID in filename, or open draft).
	if item.DraftID == nil && item.Options.AutoMatch {
		s.autoMatch(ctx, item)
	}

	// Run attachment + optional automation triggers.
	s.runPipeline(ctx, item, linkedPrompt, actor, false)
	if err := s.st.UpdateMediaInboxItem(ctx, item); err != nil {
		return nil, err
	}
	decorateURLs(item)
	return item, nil
}

// AssignRequest links an existing inbox item to a draft, campaign or flow prompt
// and optionally runs automation triggers.
type AssignRequest struct {
	DraftID        *uuid.UUID `json:"draftId,omitempty"`
	CampaignID     *uuid.UUID `json:"campaignId,omitempty"`
	FlowPromptID   *uuid.UUID `json:"flowPromptId,omitempty"`
	TargetPlatform string     `json:"targetPlatform,omitempty"`
	AutoVoiceover  bool       `json:"autoVoiceover,omitempty"`
	AutoCaptions   bool       `json:"autoCaptions,omitempty"`
	AutoQueue      bool       `json:"autoQueue,omitempty"`
	VoiceID        string     `json:"voiceId,omitempty"`
	Title          string     `json:"title,omitempty"`
}

// Assign links item id to a draft/campaign and applies requested triggers.
func (s *Service) Assign(ctx context.Context, id uuid.UUID, req AssignRequest, actor string) (*domain.MediaInboxItem, error) {
	reqOpts := domain.MediaInboxOptions{
		TargetPlatform: req.TargetPlatform,
		VoiceID:        req.VoiceID,
		Title:          req.Title,
	}
	if err := s.validateOptions(&reqOpts); err != nil {
		return nil, err
	}
	unlock := s.lockItem(id)
	defer unlock()

	item, err := s.st.GetMediaInboxItem(ctx, id)
	if err != nil {
		return nil, err
	}
	var linkedPrompt *domain.FlowPrompt
	if req.FlowPromptID != nil {
		fp, err := s.st.GetFlowPrompt(ctx, *req.FlowPromptID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: flowPromptId existiert nicht", ErrInvalidInput)
		}
		if err != nil {
			return nil, err
		}
		item.FlowPromptID = req.FlowPromptID
		linkedPrompt = fp
		if req.CampaignID == nil && item.CampaignID == nil && fp.CampaignID != nil {
			item.CampaignID = fp.CampaignID
		}
		if reqOpts.TargetPlatform == "" && item.Options.TargetPlatform == "" && fp.TargetPlatform != "" {
			item.Options.TargetPlatform = strings.ToLower(strings.TrimSpace(fp.TargetPlatform))
		}
	} else if item.FlowPromptID != nil {
		linkedPrompt, _ = s.st.GetFlowPrompt(ctx, *item.FlowPromptID)
	}
	if req.CampaignID != nil {
		if _, err := s.st.GetCampaign(ctx, *req.CampaignID); errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: campaignId existiert nicht", ErrInvalidInput)
		} else if err != nil {
			return nil, err
		}
		item.CampaignID = req.CampaignID
	}
	if req.DraftID != nil {
		d, err := s.st.GetDraft(ctx, *req.DraftID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("%w: draftId existiert nicht", ErrInvalidInput)
		}
		if err != nil {
			return nil, err
		}
		if d.Status == domain.DraftPublishing || d.Status == domain.DraftPublished {
			return nil, fmt.Errorf("%w: Entwurf im Status %s kann nicht mehr bearbeitet werden", ErrInvalidInput, d.Status)
		}
		item.DraftID = req.DraftID
		if item.CampaignID == nil {
			if post, err := s.st.GetPost(ctx, d.PostID); err == nil && post.CampaignID != nil {
				item.CampaignID = post.CampaignID
			}
		}
	} else if item.DraftID != nil {
		d, err := s.st.GetDraft(ctx, *item.DraftID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if d != nil && (d.Status == domain.DraftPublishing || d.Status == domain.DraftPublished) {
			return nil, fmt.Errorf("%w: verknüpfter Entwurf im Status %s kann nicht mehr bearbeitet werden", ErrInvalidInput, d.Status)
		}
	}
	if reqOpts.TargetPlatform != "" {
		item.Options.TargetPlatform = reqOpts.TargetPlatform
	}
	forceVoiceover := false
	if reqOpts.VoiceID != "" {
		if reqOpts.VoiceID != item.Options.VoiceID {
			forceVoiceover = true
		}
		item.Options.VoiceID = reqOpts.VoiceID
	}
	if reqOpts.Title != "" {
		item.Options.Title = reqOpts.Title
	}
	if req.AutoVoiceover {
		item.Options.AutoVoiceover = true
	}
	if req.AutoCaptions {
		item.Options.AutoCaptions = true
	}
	if req.AutoQueue {
		item.Options.AutoQueue = true
	}

	if actor == "" {
		actor = ActorMediaInbox
	}
	s.runPipeline(ctx, item, linkedPrompt, actor, forceVoiceover)
	if err := s.st.UpdateMediaInboxItem(ctx, item); err != nil {
		return nil, err
	}
	decorateURLs(item)
	return item, nil
}

// ProcessRequest triggers explicit handoff into the review/publishing workflow.
type ProcessRequest struct {
	TargetPlatform string     `json:"targetPlatform,omitempty"`
	CampaignID     *uuid.UUID `json:"campaignId,omitempty"`
	DraftID        *uuid.UUID `json:"draftId,omitempty"`
	FlowPromptID   *uuid.UUID `json:"flowPromptId,omitempty"`
	Title          string     `json:"title,omitempty"`
	AutoVoiceover  bool       `json:"autoVoiceover,omitempty"`
	AutoCaptions   bool       `json:"autoCaptions,omitempty"`
	AutoQueue      *bool      `json:"autoQueue,omitempty"`
	VoiceID        string     `json:"voiceId,omitempty"`
}

// Process runs triggers and hands the media item directly into the review queue
// (default autoQueue=true).
func (s *Service) Process(ctx context.Context, id uuid.UUID, req ProcessRequest, actor string) (*domain.MediaInboxItem, error) {
	queue := true
	if req.AutoQueue != nil {
		queue = *req.AutoQueue
	}
	return s.Assign(ctx, id, AssignRequest{
		DraftID:        req.DraftID,
		CampaignID:     req.CampaignID,
		FlowPromptID:   req.FlowPromptID,
		TargetPlatform: req.TargetPlatform,
		Title:          req.Title,
		AutoVoiceover:  req.AutoVoiceover,
		AutoCaptions:   req.AutoCaptions,
		AutoQueue:      queue,
		VoiceID:        req.VoiceID,
	}, actor)
}

// Get returns a single inbox item with populated media URLs.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (*domain.MediaInboxItem, error) {
	item, err := s.st.GetMediaInboxItem(ctx, id)
	if err != nil {
		return nil, err
	}
	decorateURLs(item)
	return item, nil
}

// List returns inbox items matching f with populated media URLs.
func (s *Service) List(ctx context.Context, f store.MediaInboxFilter) ([]domain.MediaInboxItem, error) {
	items, err := s.st.ListMediaInboxItems(ctx, f)
	if err != nil {
		return nil, err
	}
	for i := range items {
		decorateURLs(&items[i])
	}
	return items, nil
}

// Delete removes the database entry and the stored files from disk.
func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	unlock := s.lockItem(id)
	defer unlock()

	item, err := s.st.GetMediaInboxItem(ctx, id)
	if err != nil {
		return err
	}
	if err := s.st.DeleteMediaInboxItem(ctx, id); err != nil {
		return err
	}
	if safe, err := s.resolveStoredPath(item.StoragePath); err == nil {
		_ = os.Remove(safe)
	}
	if safe, err := s.resolveStoredPath(item.VoiceoverPath); err == nil {
		_ = os.Remove(safe)
	}
	return nil
}

// InboxStatus reports runtime configuration and item counts for the UI.
type InboxStatus struct {
	WatchFolderEnabled   bool                            `json:"watchFolderEnabled"`
	WatchFolderDir       string                          `json:"watchFolderDir,omitempty"`
	MaxFileBytes         int64                           `json:"maxFileBytes"`
	SupportedMimeTypes   []string                        `json:"supportedMimeTypes"`
	ElevenLabsConfigured bool                            `json:"elevenLabsConfigured"`
	Counts               map[domain.MediaInboxStatus]int `json:"counts"`
	Total                int                             `json:"total"`
}

// Status summarizes the media inbox state.
func (s *Service) Status(ctx context.Context) (*InboxStatus, error) {
	counts, err := s.st.CountMediaInboxByStatus(ctx)
	if err != nil {
		return nil, err
	}
	total := 0
	for _, n := range counts {
		total += n
	}
	return &InboxStatus{
		WatchFolderEnabled:   s.watchDir != "",
		WatchFolderDir:       s.watchDir,
		MaxFileBytes:         s.maxBytes,
		SupportedMimeTypes:   append([]string{}, SupportedMimeTypes...),
		ElevenLabsConfigured: s.voiceover != nil && s.voiceover.Configured(),
		Counts:               counts,
		Total:                total,
	}, nil
}

// resolveStoredPath verifies that storedPath is a regular file strictly inside
// s.storageDir after resolving symlinks on both base and target (defense-in-depth
// against path traversal and intermediate directory symlink escapes).
func (s *Service) resolveStoredPath(storedPath string) (string, error) {
	if strings.TrimSpace(storedPath) == "" {
		return "", store.ErrNotFound
	}
	base, err := filepath.Abs(s.storageDir)
	if err != nil {
		return "", err
	}
	target, err := filepath.Abs(storedPath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", store.ErrNotFound
	}
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", store.ErrNotFound
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", store.ErrNotFound
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", store.ErrNotFound
		}
		return "", err
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", store.ErrNotFound
		}
		return "", err
	}
	realRel, err := filepath.Rel(realBase, realTarget)
	if err != nil || realRel == "." || realRel == ".." || strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) || filepath.IsAbs(realRel) {
		return "", store.ErrNotFound
	}
	return realTarget, nil
}

// OpenFile opens the stored primary media asset for HTTP streaming.
func (s *Service) OpenFile(ctx context.Context, id uuid.UUID) (*os.File, *domain.MediaInboxItem, error) {
	item, err := s.st.GetMediaInboxItem(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	safePath, err := s.resolveStoredPath(item.StoragePath)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(safePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, store.ErrNotFound
		}
		return nil, nil, err
	}
	decorateURLs(item)
	return f, item, nil
}

// OpenVoiceover opens the synthesized ElevenLabs MP3 track for HTTP streaming.
func (s *Service) OpenVoiceover(ctx context.Context, id uuid.UUID) (*os.File, *domain.MediaInboxItem, error) {
	item, err := s.st.GetMediaInboxItem(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	safePath, err := s.resolveStoredPath(item.VoiceoverPath)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(safePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, store.ErrNotFound
		}
		return nil, nil, err
	}
	decorateURLs(item)
	return f, item, nil
}

// --- matching & automation triggers -----------------------------------------

var uuidRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

func (s *Service) autoMatch(ctx context.Context, item *domain.MediaInboxItem) {
	// 1) Explicit draft or flow-prompt UUID embedded in filename.
	for _, raw := range uuidRe.FindAllString(item.OriginalName, -1) {
		id, err := uuid.Parse(raw)
		if err != nil {
			continue
		}
		if d, err := s.st.GetDraft(ctx, id); err == nil && d.Status != domain.DraftPublishing && d.Status != domain.DraftPublished {
			did := d.ID
			item.DraftID = &did
			if item.CampaignID == nil {
				if post, err := s.st.GetPost(ctx, d.PostID); err == nil && post.CampaignID != nil {
					item.CampaignID = post.CampaignID
				}
			}
			return
		}
		if item.FlowPromptID == nil {
			if fp, err := s.st.GetFlowPrompt(ctx, id); err == nil {
				fpid := fp.ID
				item.FlowPromptID = &fpid
				if item.CampaignID == nil && fp.CampaignID != nil {
					item.CampaignID = fp.CampaignID
				}
				if item.Options.TargetPlatform == "" && fp.TargetPlatform != "" {
					item.Options.TargetPlatform = fp.TargetPlatform
				}
			}
		}
	}

	// 2) Match campaign slug from filename (longest slug first to avoid prefix collisions).
	if item.CampaignID == nil {
		lowerName := strings.ToLower(item.OriginalName)
		if camps, err := s.st.ListCampaigns(ctx, true); err == nil {
			sort.SliceStable(camps, func(i, j int) bool {
				return len(camps[i].Slug) > len(camps[j].Slug)
			})
			for _, c := range camps {
				slug := strings.ToLower(strings.TrimSpace(c.Slug))
				if slug != "" && strings.Contains(lowerName, slug) {
					cid := c.ID
					item.CampaignID = &cid
					break
				}
			}
		}
	}

	// 3) Find an open draft (DRAFT or IN_REVIEW) without media matching campaign/platform.
	f := store.DraftFilter{
		Statuses:   []domain.DraftStatus{domain.DraftDraft, domain.DraftInReview},
		CampaignID: item.CampaignID,
		Limit:      25,
	}
	if item.Options.TargetPlatform != "" {
		if p := s.resolvePublishPlatform(item.Options.TargetPlatform, item.AspectRatio); p != "" {
			f.Platform = p
		}
	} else if item.CampaignID == nil && item.AspectRatio != "" {
		// Narrow unmatched media by orientation platform so 9:16 clips do not attach to 16:9 drafts.
		if p := s.resolvePublishPlatform("", item.AspectRatio); p != "" {
			f.Platform = p
		}
	}
	candidates, err := s.st.ListDrafts(ctx, f)
	if err != nil {
		return
	}
	for _, c := range candidates {
		if len(c.Media) == 0 || string(c.Media) == "null" || string(c.Media) == "{}" {
			did := c.ID
			item.DraftID = &did
			if item.CampaignID == nil && c.Post.CampaignID != nil {
				item.CampaignID = c.Post.CampaignID
			}
			return
		}
	}
}

func (s *Service) runPipeline(ctx context.Context, item *domain.MediaInboxItem, prompt *domain.FlowPrompt, actor string, forceVoiceover bool) {
	now := s.now().UTC()
	if prompt == nil && item.FlowPromptID != nil {
		prompt, _ = s.st.GetFlowPrompt(ctx, *item.FlowPromptID)
	}

	// Step A: Optional ElevenLabs Voiceover (idempotent unless voiceId changed).
	if item.Options.AutoVoiceover {
		alreadyReady := !forceVoiceover &&
			item.Triggers.Voiceover != nil &&
			item.Triggers.Voiceover.Status == "COMPLETED" &&
			item.VoiceoverPath != ""
		if alreadyReady {
			if _, err := s.resolveStoredPath(item.VoiceoverPath); err != nil {
				alreadyReady = false
			}
		}
		if !alreadyReady {
			if s.voiceover == nil || !s.voiceover.Configured() {
				item.Triggers.Voiceover = &domain.MediaTriggerState{
					Status:    "SKIPPED",
					Message:   "ElevenLabs ist nicht konfiguriert (ZENITCAST_ELEVENLABS_API_KEY fehlt).",
					UpdatedAt: &now,
				}
			} else {
				script := s.voiceoverText(item, prompt)
				res, err := s.voiceover.Synthesize(ctx, VoiceoverRequest{
					ItemID:   item.ID,
					DraftID:  item.DraftID,
					Text:     script,
					VoiceID:  item.Options.VoiceID,
					Language: "de",
				})
				if err != nil {
					s.log.Warn("voiceover synthesis failed", "item", item.ID, "err", err)
					item.Triggers.Voiceover = &domain.MediaTriggerState{
						Status:    "FAILED",
						Message:   nonEmpty(res.Message, "Voiceover-Generierung fehlgeschlagen."),
						UpdatedAt: &now,
					}
				} else {
					if res.AudioPath != "" {
						item.VoiceoverPath = res.AudioPath
					}
					audioURL := ""
					if item.VoiceoverPath != "" {
						audioURL = fmt.Sprintf("/api/media/inbox/%s/voiceover", item.ID)
					}
					item.Triggers.Voiceover = &domain.MediaTriggerState{
						Status:    res.Status,
						Message:   res.Message,
						AudioURL:  audioURL,
						UpdatedAt: &now,
					}
				}
			}
		}
	}

	// Step B: If AutoQueue is requested and no draft is assigned yet, create Idea + Post + Draft.
	var createdPostID, createdIdeaID *uuid.UUID
	createdDraft := false
	if item.Options.AutoQueue && item.DraftID == nil {
		draftID, postID, ideaID, err := s.createDraftForItem(ctx, item, prompt, actor)
		if err != nil {
			s.log.Warn("create draft for media inbox item failed", "item", item.ID, "err", err)
			item.Status = domain.MediaInboxFailed
			item.StatusMessage = "Entwurf konnte nicht automatisch erstellt werden."
			item.Triggers.ReviewQueue = &domain.MediaTriggerState{
				Status:    "FAILED",
				Message:   "Automatische Übergabe in die Review-Queue fehlgeschlagen.",
				UpdatedAt: &now,
			}
			return
		}
		item.DraftID = &draftID
		createdPostID = &postID
		createdIdeaID = &ideaID
		createdDraft = true
	}

	// Prepare deterministic fallback captions/tags before attaching so empty
	// linked drafts receive content even when no LLM worker is configured.
	var generatedCaption string
	var generatedTags []string
	captionsAlreadyTriggered := item.Triggers.Captions != nil &&
		item.Triggers.Captions.Status == "TRIGGERED" &&
		item.Triggers.Captions.JobID != nil &&
		item.Triggers.Captions.DraftID != nil &&
		item.DraftID != nil &&
		*item.Triggers.Captions.DraftID == *item.DraftID
	if item.Options.AutoCaptions && !captionsAlreadyTriggered {
		generatedCaption, generatedTags = s.buildCaptionAndHashtags(item, prompt)
	}

	// Step C: Attach media (and voiceover / fallback captions) to an existing
	// linked draft BEFORE starting any async LLM rewrite job.
	if item.DraftID != nil && !createdDraft {
		if err := s.attachMediaToDraft(ctx, item, generatedCaption, generatedTags, actor); err != nil {
			s.log.Warn("attach media to draft failed", "item", item.ID, "draft", *item.DraftID, "err", err)
			item.Status = domain.MediaInboxFailed
			item.StatusMessage = "Medium konnte nicht an den Entwurf angehängt werden."
			if item.Options.AutoQueue {
				item.Triggers.ReviewQueue = &domain.MediaTriggerState{
					Status:    "FAILED",
					Message:   "Übergabe in die Review-Queue fehlgeschlagen, da das Medium nicht angehängt werden konnte.",
					DraftID:   item.DraftID,
					UpdatedAt: &now,
				}
			}
			return
		}
	}

	// Step D: Optional Captions & Hashtags trigger (avoid duplicate LLM jobs for the same draft).
	if item.Options.AutoCaptions && !captionsAlreadyTriggered {
		state := &domain.MediaTriggerState{
			Status:    "GENERATED",
			Message:   "Captions & Hashtags generiert.",
			Caption:   generatedCaption,
			Hashtags:  generatedTags,
			DraftID:   item.DraftID,
			UpdatedAt: &now,
		}
		if item.DraftID != nil && s.captions != nil {
			hint := fmt.Sprintf("Erstelle prägnante Social-Media-Captions und passende Hashtags für das hochgeladene %s-Medium (%s, Seitenverhältnis %s).",
				item.MediaKind, item.Filename, nonEmpty(item.AspectRatio, "auto"))
			if job, err := s.captions.Regenerate(ctx, *item.DraftID, hint, actor); err == nil && job != nil {
				jid := job.ID
				state.Status = "TRIGGERED"
				state.JobID = &jid
				state.Message = "LLM-Job für Captions & Hashtags gestartet."
			}
		}
		item.Triggers.Captions = state
	}

	// Step E: Review / Publishing Queue handoff.
	if item.Options.AutoQueue && item.DraftID != nil {
		d, err := s.st.GetDraft(ctx, *item.DraftID)
		if err != nil {
			s.log.Warn("load draft for review queue failed", "item", item.ID, "draft", *item.DraftID, "err", err)
			item.Status = domain.MediaInboxFailed
			item.StatusMessage = "Entwurf für die Review-Queue konnte nicht geladen werden."
			item.Triggers.ReviewQueue = &domain.MediaTriggerState{
				Status:    "FAILED",
				Message:   "Entwurf konnte nicht geladen werden.",
				DraftID:   item.DraftID,
				UpdatedAt: &now,
			}
			return
		}
		if d.Status == domain.DraftPublishing || d.Status == domain.DraftPublished {
			item.Status = domain.MediaInboxFailed
			item.StatusMessage = fmt.Sprintf("Entwurf im Status %s kann nicht mehr in die Review-Queue übergeben werden.", d.Status)
			item.Triggers.ReviewQueue = &domain.MediaTriggerState{
				Status:    "FAILED",
				Message:   fmt.Sprintf("Entwurf befindet sich bereits im Status %s.", d.Status),
				DraftID:   item.DraftID,
				UpdatedAt: &now,
			}
			return
		}
		if d.Status == domain.DraftDraft && s.review != nil {
			sub, serr := s.review.Submit(ctx, d.ID, actor)
			if serr != nil {
				s.log.Warn("submit draft to review failed", "item", item.ID, "draft", d.ID, "err", serr)
				item.Status = domain.MediaInboxAssigned
				item.StatusMessage = "Medium zugeordnet, aber Übergabe in die Review-Queue fehlgeschlagen."
				did := d.ID
				pid := d.PostID
				if createdPostID != nil {
					pid = *createdPostID
				}
				item.Triggers.ReviewQueue = &domain.MediaTriggerState{
					Status:    "FAILED",
					Message:   "Übergabe in die Review-Queue fehlgeschlagen.",
					DraftID:   &did,
					PostID:    &pid,
					IdeaID:    createdIdeaID,
					UpdatedAt: &now,
				}
				return
			}
			d = sub
		}
		did := d.ID
		pid := d.PostID
		if createdPostID != nil {
			pid = *createdPostID
		}
		item.Status = domain.MediaInboxQueued
		item.StatusMessage = fmt.Sprintf("An Entwurf angehängt und in die Review-Queue übergeben (%s).", d.Status)
		item.Triggers.ReviewQueue = &domain.MediaTriggerState{
			Status:    "QUEUED",
			Message:   fmt.Sprintf("Entwurf befindet sich im Status %s.", d.Status),
			DraftID:   &did,
			PostID:    &pid,
			IdeaID:    createdIdeaID,
			UpdatedAt: &now,
		}
		return
	}

	if item.DraftID != nil {
		item.Status = domain.MediaInboxAssigned
		item.StatusMessage = "Medium validiert und einem Entwurf zugeordnet."
	} else {
		item.Status = domain.MediaInboxReady
		item.StatusMessage = "Medium validiert und bereit zur Zuordnung oder Direkt-Übergabe."
	}
}

func (s *Service) attachMediaToDraft(ctx context.Context, item *domain.MediaInboxItem, caption string, tags []string, actor string) error {
	if item.DraftID == nil || s.review == nil {
		return nil
	}
	cur, err := s.st.GetDraft(ctx, *item.DraftID)
	if err != nil {
		return err
	}
	if cur.Status == domain.DraftPublishing || cur.Status == domain.DraftPublished {
		return fmt.Errorf("%w: Entwurf im Status %s kann nicht mehr bearbeitet werden", ErrInvalidInput, cur.Status)
	}
	merged, err := mergeDraftMedia(cur.Media, item)
	if err != nil {
		return err
	}
	edit := review.EditInput{
		Version: cur.Version,
		Media:   &merged,
		Comment: "Media-Inbox Asset angehängt: " + item.Filename,
	}
	if caption != "" && strings.TrimSpace(cur.Text) == "" {
		edit.Text = &caption
	}
	if len(tags) > 0 && len(cur.Hashtags) == 0 {
		normalized := s.normalizeDraftHashtags(cur.Platform, tags)
		if len(normalized) > 0 {
			edit.Hashtags = &normalized
		}
	}
	_, err = s.review.Edit(ctx, cur.ID, edit, actor)
	return err
}

func (s *Service) createDraftForItem(ctx context.Context, item *domain.MediaInboxItem, prompt *domain.FlowPrompt, actor string) (draftID, postID, ideaID uuid.UUID, err error) {
	title := strings.TrimSpace(item.Options.Title)
	if title == "" && prompt != nil {
		title = strings.TrimSpace(prompt.Title)
	}
	if title == "" {
		title = strings.TrimSuffix(item.Filename, filepath.Ext(item.Filename))
		title = strings.ReplaceAll(title, "_", " ")
		title = strings.ReplaceAll(title, "-", " ")
		title = strings.TrimSpace(title)
	}
	if title == "" {
		title = "Google Flow Media Asset"
	}

	platform := s.resolvePublishPlatform(item.Options.TargetPlatform, item.AspectRatio)
	caption, tags := s.buildCaptionAndHashtags(item, prompt)
	draftTags := s.normalizeDraftHashtags(platform, tags)
	mediaRaw, err := mergeDraftMedia(nil, item)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}

	idea := &domain.Idea{
		CampaignID: item.CampaignID,
		Title:      title,
		Angle:      fmt.Sprintf("Google Flow %s (%s)", item.MediaKind, nonEmpty(item.AspectRatio, "auto")),
		Notes:      "Automatisch aus der Media-Inbox erstellt (" + item.Filename + ").",
		Status:     domain.IdeaAccepted,
		Origin:     domain.OriginManual,
		CreatedBy:  actor,
	}
	if err := s.st.CreateIdea(ctx, idea); err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	post := &domain.Post{
		IdeaID:     idea.ID,
		CampaignID: item.CampaignID,
	}
	if err := s.st.CreatePost(ctx, post); err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	draft := &domain.PlatformDraft{
		PostID:    post.ID,
		Platform:  platform,
		VariantNo: 1,
		Adapter:   "media-inbox",
		Text:      caption,
		Hashtags:  draftTags,
		Media:     mediaRaw,
		Status:    domain.DraftDraft,
		Selected:  true,
		UpdatedBy: actor,
	}
	if err := s.st.CreateDraft(ctx, draft); err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	return draft.ID, post.ID, idea.ID, nil
}

func (s *Service) resolvePublishPlatform(requested, aspectRatio string) string {
	req := strings.ToLower(strings.TrimSpace(requested))
	switch req {
	case "tiktok", "instagram", "reels", "instagram_reels", "youtube_shorts", "shorts":
		req = domain.PlatformMeta
	case "youtube", "yt":
		req = domain.PlatformLinkedIn
	}
	if req != "" && s.isKnownPlatform(req) {
		return req
	}
	if aspectRatio == "9:16" && s.isKnownPlatform(domain.PlatformMeta) {
		return domain.PlatformMeta
	}
	if aspectRatio == "16:9" && s.isKnownPlatform(domain.PlatformLinkedIn) {
		return domain.PlatformLinkedIn
	}
	if s.platforms != nil {
		if enabled := s.platforms().Enabled(); len(enabled) > 0 {
			return enabled[0]
		}
	}
	return domain.PlatformDiscord
}

func (s *Service) validateOptions(opts *domain.MediaInboxOptions) error {
	if opts == nil {
		return nil
	}
	opts.Title = strings.TrimSpace(opts.Title)
	if len([]rune(opts.Title)) > 200 {
		return fmt.Errorf("%w: title darf höchstens 200 Zeichen lang sein", ErrInvalidInput)
	}
	opts.TargetPlatform = strings.ToLower(strings.TrimSpace(opts.TargetPlatform))
	if opts.TargetPlatform != "" && !s.isValidTargetPlatform(opts.TargetPlatform) {
		return fmt.Errorf("%w: unbekannte Zielplattform %q", ErrInvalidInput, opts.TargetPlatform)
	}
	opts.VoiceID = strings.TrimSpace(opts.VoiceID)
	if opts.VoiceID != "" && !isValidVoiceID(opts.VoiceID) {
		return fmt.Errorf("%w: ungültige voiceId", ErrInvalidInput)
	}
	return nil
}

func (s *Service) isValidTargetPlatform(p string) bool {
	switch p {
	case "tiktok", "instagram", "reels", "instagram_reels", "youtube_shorts", "shorts", "youtube", "yt":
		return true
	}
	return s.isKnownPlatform(p)
}

func (s *Service) normalizeDraftHashtags(platform string, tags []string) []string {
	limit := 30
	if s.platforms != nil {
		if rules, ok := s.platforms().Rules(platform); ok {
			if !rules.Hashtags.Allowed() {
				return []string{}
			}
			limit = rules.Hashtags.Max
		}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, t := range tags {
		t = publish.NormalizeHashtag(t)
		key := strings.ToLower(t)
		if t == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Service) isKnownPlatform(p string) bool {
	if s.platforms != nil {
		if _, ok := s.platforms().Rules(p); ok {
			return true
		}
	}
	if s.registry != nil {
		if _, ok := s.registry.Get(p); ok {
			return true
		}
	}
	switch p {
	case domain.PlatformDiscord, domain.PlatformMastodon, domain.PlatformBluesky, domain.PlatformMeta, domain.PlatformLinkedIn, domain.PlatformX, domain.PlatformReddit:
		return true
	}
	return false
}

func (s *Service) voiceoverText(item *domain.MediaInboxItem, prompt *domain.FlowPrompt) string {
	if prompt != nil && strings.TrimSpace(prompt.VoiceoverScript) != "" {
		return strings.TrimSpace(prompt.VoiceoverScript)
	}
	caption, _ := s.buildCaptionAndHashtags(item, prompt)
	return caption
}

func (s *Service) buildCaptionAndHashtags(item *domain.MediaInboxItem, prompt *domain.FlowPrompt) (string, []string) {
	br := s.brand()
	var caption string
	var tags []string
	if prompt != nil {
		if strings.TrimSpace(prompt.VoiceoverScript) != "" {
			caption = strings.TrimSpace(prompt.VoiceoverScript)
		} else {
			caption = strings.TrimSpace(prompt.Title)
		}
		tags = append(tags, prompt.SuggestedHashtags...)
	}
	if caption == "" {
		base := strings.TrimSpace(item.Options.Title)
		if base == "" {
			base = strings.TrimSuffix(item.Filename, filepath.Ext(item.Filename))
			base = strings.ReplaceAll(strings.ReplaceAll(base, "_", " "), "-", " ")
		}
		brandName := nonEmpty(strings.TrimSpace(br.Name), "Zenit Hosting")
		caption = fmt.Sprintf("%s — neu produziert für %s.", strings.TrimSpace(base), brandName)
	}
	if len(tags) == 0 {
		tags = append(tags, br.DefaultHashtags...)
		if len(tags) == 0 {
			tags = []string{"ZenitHosting"}
		}
	}
	return caption, tags
}

func mergeDraftMedia(existing json.RawMessage, item *domain.MediaInboxItem) (json.RawMessage, error) {
	var dm DraftMedia
	rawObj := map[string]json.RawMessage{}
	if len(existing) > 0 && string(existing) != "null" {
		_ = json.Unmarshal(existing, &rawObj)
		_ = json.Unmarshal(existing, &dm)
	}
	att := MediaAttachment{
		ID:          item.ID,
		Kind:        item.MediaKind,
		MimeType:    item.MimeType,
		URL:         fmt.Sprintf("/api/media/inbox/%s/file", item.ID),
		Filename:    item.Filename,
		SizeBytes:   item.SizeBytes,
		Width:       item.Width,
		Height:      item.Height,
		DurationSec: item.DurationSec,
		AspectRatio: item.AspectRatio,
		Source:      "google_flow_inbox",
	}
	replaced := false
	for i := range dm.Attachments {
		if dm.Attachments[i].ID == item.ID {
			dm.Attachments[i] = att
			replaced = true
			break
		}
	}
	if !replaced {
		dm.Attachments = append(dm.Attachments, att)
	}
	if item.VoiceoverPath != "" {
		dm.Voiceover = &MediaVoiceover{
			URL:      fmt.Sprintf("/api/media/inbox/%s/voiceover", item.ID),
			MimeType: "audio/mpeg",
			Status:   "COMPLETED",
		}
	}
	if len(rawObj) == 0 {
		return json.Marshal(dm)
	}
	attRaw, err := json.Marshal(dm.Attachments)
	if err != nil {
		return nil, err
	}
	rawObj["attachments"] = attRaw
	if dm.Voiceover != nil {
		voRaw, err := json.Marshal(dm.Voiceover)
		if err != nil {
			return nil, err
		}
		rawObj["voiceover"] = voRaw
	}
	return json.Marshal(rawObj)
}

func decorateURLs(item *domain.MediaInboxItem) {
	if item == nil {
		return
	}
	item.FileURL = fmt.Sprintf("/api/media/inbox/%s/file", item.ID)
	if item.VoiceoverPath != "" {
		item.VoiceoverURL = fmt.Sprintf("/api/media/inbox/%s/voiceover", item.ID)
	}
}

func nonEmpty(v, fallback string) string {
	if strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}
