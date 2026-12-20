package media

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	defaultGoogleFlowImageModel = "gemini-2.5-flash-image"
	defaultGoogleFlowVideoModel = "veo-3.1-generate-preview"
)

type resolvedGeminiAuth struct {
	authMode     string
	apiKey       string
	accessToken  string
	gcpProjectID string
	gcpLocation  string
	token        provider.GoogleOAuthToken
	secrets      []string
	errMsg       string
}

func (a resolvedGeminiAuth) configured() bool {
	return a.accessToken != "" || a.apiKey != ""
}

func (s *Service) resolveGCPSettings(ctx context.Context, pc ProviderConfig) (projectID, location string, clientConfigured bool) {
	projectID = strings.TrimSpace(pc.GCPProjectID)
	location = strings.TrimSpace(pc.GCPLocation)
	if s.opts.GoogleOAuth == nil {
		return projectID, location, false
	}
	hasClient, err := s.opts.GoogleOAuth.HasGoogleOAuthClient(ctx)
	if err != nil {
		s.log.Warn("check google oauth client failed", "err", redactSecrets(err.Error()))
		return projectID, location, false
	}
	clientConfigured = hasClient
	if !hasClient {
		return projectID, location, false
	}
	client, err := s.opts.GoogleOAuth.GoogleOAuthClient(ctx)
	if err != nil {
		s.log.Warn("load google oauth client failed", "err", redactSecrets(err.Error()))
		return projectID, location, clientConfigured
	}
	if p := strings.TrimSpace(client.GCPProjectID); p != "" {
		projectID = p
	}
	if l := strings.TrimSpace(client.GCPLocation); l != "" {
		location = l
	}
	return projectID, location, clientConfigured
}

func (s *Service) resolveGeminiAuth(ctx context.Context, pc ProviderConfig) resolvedGeminiAuth {
	projectID, location, _ := s.resolveGCPSettings(ctx, pc)
	out := resolvedGeminiAuth{
		authMode:     "none",
		gcpProjectID: projectID,
		gcpLocation:  location,
	}

	if s.opts.GoogleOAuth != nil {
		hasToken, err := s.opts.GoogleOAuth.HasGoogleOAuthToken(ctx)
		if err != nil {
			s.log.Warn("check google oauth token failed", "err", redactSecrets(err.Error()))
			out.errMsg = redactSecrets(err.Error())
		} else if hasToken {
			tok, err := s.opts.GoogleOAuth.GoogleOAuthToken(ctx)
			if err != nil {
				s.log.Warn("load google oauth token failed", "err", redactSecrets(err.Error()))
				out.errMsg = redactSecrets(err.Error())
			} else if strings.TrimSpace(tok.AccessToken) != "" {
				out.authMode = "oauth"
				out.accessToken = strings.TrimSpace(tok.AccessToken)
				out.token = tok
				out.secrets = append(out.secrets, tok.AccessToken)
				if tok.RefreshToken != "" {
					out.secrets = append(out.secrets, tok.RefreshToken)
				}
				return out
			}
		}
	}

	if s.opts.Secrets != nil {
		key, err := s.opts.Secrets.MediaProviderKey(ctx, "gemini")
		if err != nil {
			s.log.Warn("load gemini api key failed", "err", redactSecrets(err.Error()))
			if out.errMsg == "" {
				out.errMsg = redactSecrets(err.Error())
			}
		} else if strings.TrimSpace(key) != "" {
			out.authMode = "api-key"
			out.apiKey = strings.TrimSpace(key)
			out.secrets = append(out.secrets, key)
			out.errMsg = ""
			return out
		}
	}

	return out
}

func (s *Service) hasGeminiAuth(ctx context.Context) (bool, error) {
	if s.opts.GoogleOAuth != nil {
		hasToken, err := s.opts.GoogleOAuth.HasGoogleOAuthToken(ctx)
		if err == nil && hasToken {
			return true, nil
		}
		if err != nil {
			s.log.Warn("check google oauth token failed", "err", redactSecrets(err.Error()))
		}
	}
	if s.opts.Secrets != nil {
		hasKey, err := s.opts.Secrets.HasMediaProviderKey(ctx, "gemini")
		if err != nil {
			return false, fmt.Errorf("media: check gemini api key: %s", redactSecrets(err.Error()))
		}
		if hasKey {
			return true, nil
		}
	}
	return false, nil
}

// GoogleOAuthStatus reports single-account Google Flow authentication status,
// Vertex AI project/location settings, and the available Nano Banana and Veo
// model lists from the Gemini provider.
func (s *Service) GoogleOAuthStatus(ctx context.Context, redirectURI string) domain.GoogleOAuthStatus {
	cfg := s.config()
	pc := cfg.Providers["gemini"]
	projectID, location, clientConfigured := s.resolveGCPSettings(ctx, pc)

	caps := provider.NewGemini(provider.ProviderConfig{}).Capabilities()
	imgModels := append([]string(nil), caps.Models[provider.KindImage]...)
	vidModels := append([]string(nil), caps.Models[provider.KindVideo]...)
	if imgModels == nil {
		imgModels = []string{}
	}
	if vidModels == nil {
		vidModels = []string{}
	}

	st := domain.GoogleOAuthStatus{
		Connected:        false,
		AuthMode:         "none",
		ClientConfigured: clientConfigured,
		RedirectURI:      strings.TrimSpace(redirectURI),
		GCPProjectID:     projectID,
		GCPLocation:      location,
		Models: domain.GoogleFlowModels{
			Image: imgModels,
			Video: vidModels,
		},
	}

	if s.opts.GoogleOAuth != nil {
		hasToken, err := s.opts.GoogleOAuth.HasGoogleOAuthToken(ctx)
		if err != nil {
			s.log.Warn("check google oauth token status failed", "err", redactSecrets(err.Error()))
		} else if hasToken {
			tok, err := s.opts.GoogleOAuth.GoogleOAuthToken(ctx)
			if err != nil {
				s.log.Warn("load google oauth token status failed", "err", redactSecrets(err.Error()))
			} else if strings.TrimSpace(tok.AccessToken) != "" {
				st.Connected = true
				st.AuthMode = "oauth"
				st.Email = strings.TrimSpace(tok.Email)
				st.DisplayName = strings.TrimSpace(tok.DisplayName)
				if !tok.ExpiresAt.IsZero() {
					exp := tok.ExpiresAt
					st.ExpiresAt = &exp
				}
				return st
			}
		}
	}

	if s.opts.Secrets != nil {
		hasKey, err := s.opts.Secrets.HasMediaProviderKey(ctx, "gemini")
		if err != nil {
			s.log.Warn("check gemini api key status failed", "err", redactSecrets(err.Error()))
		} else if hasKey {
			st.Connected = true
			st.AuthMode = "api-key"
		}
	}

	return st
}

// StartGoogleFlow validates and starts a 2-stage asynchronous Google Flow job
// (Nano Banana keyframe generation -> Veo image-to-video generation).
// Both linked MediaAsset rows are returned immediately.
func (s *Service) StartGoogleFlow(ctx context.Context, draftID uuid.UUID, req domain.GoogleFlowRequest, createdBy string) (domain.GoogleFlowResponse, error) {
	if s.st == nil {
		return domain.GoogleFlowResponse{}, fmt.Errorf("%w: media service store is not configured", ErrInvalidMedia)
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil {
		return domain.GoogleFlowResponse{}, err
	}
	if activeSt == nil {
		return domain.GoogleFlowResponse{}, fmt.Errorf("%w: media service storage is not configured", ErrInvalidMedia)
	}

	req.ImagePrompt = strings.TrimSpace(req.ImagePrompt)
	req.VideoPrompt = strings.TrimSpace(req.VideoPrompt)
	req.NegativePrompt = strings.TrimSpace(req.NegativePrompt)
	req.AltText = strings.TrimSpace(req.AltText)
	req.ImageModel = strings.TrimSpace(req.ImageModel)
	req.VideoModel = strings.TrimSpace(req.VideoModel)
	req.AspectRatio = strings.TrimSpace(req.AspectRatio)

	if req.ImagePrompt == "" {
		return domain.GoogleFlowResponse{}, fmt.Errorf("%w: imagePrompt is required", ErrInvalidMedia)
	}
	if req.VideoPrompt == "" {
		return domain.GoogleFlowResponse{}, fmt.Errorf("%w: videoPrompt is required", ErrInvalidMedia)
	}

	draft, err := s.st.GetDraft(ctx, draftID)
	if err != nil {
		return domain.GoogleFlowResponse{}, err
	}

	cfg := s.config()
	count, err := s.st.CountMediaAssetsByDraft(ctx, draftID)
	if err != nil {
		return domain.GoogleFlowResponse{}, err
	}
	limit := cfg.maxAssetsPerDraft()
	if count+2 > limit {
		return domain.GoogleFlowResponse{}, fmt.Errorf("%w: draft needs room for 2 assets (%d/%d used)", ErrInvalidMedia, count, limit)
	}

	var refData []byte
	var refMIME string
	if req.ReferenceAssetID != nil {
		refAsset, err := s.st.GetMediaAsset(ctx, *req.ReferenceAssetID)
		if err != nil {
			return domain.GoogleFlowResponse{}, fmt.Errorf("media: load reference asset: %w", err)
		}
		if refAsset.DraftID != draftID {
			return domain.GoogleFlowResponse{}, fmt.Errorf("%w: reference asset must belong to this draft", ErrInvalidMedia)
		}
		if refAsset.Kind != domain.MediaKindImage || refAsset.Status != domain.MediaStatusReady {
			return domain.GoogleFlowResponse{}, fmt.Errorf("%w: reference asset must be a ready image asset", ErrInvalidMedia)
		}
		if refAsset.StorageKey == "" {
			return domain.GoogleFlowResponse{}, fmt.Errorf("%w: reference asset has no storage key", ErrInvalidMedia)
		}
		refData, err = activeSt.Read(ctx, refAsset.StorageKey, cfg.maxBytesForKind(domain.MediaKindImage))
		if err != nil {
			return domain.GoogleFlowResponse{}, fmt.Errorf("media: read reference asset: %w", err)
		}
		refMIME = refAsset.MIMEType
	}

	hasAuth, err := s.hasGeminiAuth(ctx)
	if err != nil {
		return domain.GoogleFlowResponse{}, err
	}
	if !hasAuth && !s.opts.UseStub {
		return domain.GoogleFlowResponse{}, fmt.Errorf("%w: google flow (gemini) is not configured", provider.ErrNotConfigured)
	}

	pc := cfg.Providers["gemini"]
	imageModel := req.ImageModel
	if imageModel == "" {
		imageModel = strings.TrimSpace(pc.DefaultImageModel)
	}
	if imageModel == "" {
		imageModel = defaultGoogleFlowImageModel
	}
	videoModel := req.VideoModel
	if videoModel == "" {
		videoModel = strings.TrimSpace(pc.DefaultVideoModel)
	}
	if videoModel == "" {
		videoModel = defaultGoogleFlowVideoModel
	}

	aspectRatio := req.AspectRatio
	if aspectRatio == "" {
		aspectRatio = cfg.aspectRatio(draft.Platform)
	}

	keyframeAlt := req.AltText
	if keyframeAlt == "" {
		keyframeAlt = defaultAltText(domain.MediaKindImage, req.ImagePrompt)
	}
	videoAlt := req.AltText
	if videoAlt == "" {
		videoAlt = defaultAltText(domain.MediaKindVideo, req.VideoPrompt)
	}

	jobID := uuid.NewString()
	keyframeAsset := &domain.MediaAsset{
		ID:             uuid.New(),
		DraftID:        draftID,
		Kind:           domain.MediaKindImage,
		Status:         domain.MediaStatusGenerating,
		Source:         domain.MediaSourceAI,
		Provider:       "gemini",
		Model:          imageModel,
		Prompt:         req.ImagePrompt,
		NegativePrompt: req.NegativePrompt,
		AltText:        keyframeAlt,
		AspectRatio:    aspectRatio,
		AudioMode:      domain.AudioModeNone,
		SourceAssetID:  req.ReferenceAssetID,
		Selected:       false,
		CostHint:       "gemini:" + imageModel,
		JobID:          jobID,
		CreatedBy:      createdBy,
	}
	keyframeID := keyframeAsset.ID
	videoAsset := &domain.MediaAsset{
		ID:             uuid.New(),
		DraftID:        draftID,
		Kind:           domain.MediaKindVideo,
		Status:         domain.MediaStatusQueued,
		Source:         domain.MediaSourceAI,
		Provider:       "gemini",
		Model:          videoModel,
		Prompt:         req.VideoPrompt,
		NegativePrompt: req.NegativePrompt,
		AltText:        videoAlt,
		AspectRatio:    aspectRatio,
		AudioMode:      domain.AudioModeNone,
		SourceAssetID:  &keyframeID,
		Selected:       true,
		CostHint:       "gemini:" + videoModel,
		JobID:          jobID,
		CreatedBy:      createdBy,
	}

	if err := s.st.CreateMediaAsset(ctx, keyframeAsset); err != nil {
		return domain.GoogleFlowResponse{}, err
	}
	if err := s.st.CreateMediaAsset(ctx, videoAsset); err != nil {
		_ = s.st.DeleteMediaAsset(context.WithoutCancel(ctx), keyframeAsset.ID)
		return domain.GoogleFlowResponse{}, err
	}
	s.closeMu.Lock()
	closed := s.closed
	if !closed {
		s.wg.Add(1)
	}
	s.closeMu.Unlock()
	if closed {
		noCancel := context.WithoutCancel(ctx)
		msg := "media service shutting down"
		keyframeAsset.Status = domain.MediaStatusFailed
		keyframeAsset.Error = msg
		videoAsset.Status = domain.MediaStatusFailed
		videoAsset.Error = msg
		s.logStep(*keyframeAsset, "failed", "error", "Abgebrochen: Dienst wird beendet", 0)
		s.logStep(*videoAsset, "failed", "error", "Abgebrochen: Dienst wird beendet", 0)
		_, _ = s.st.UpdateMediaAssetStatus(noCancel, keyframeAsset.ID, domain.MediaStatusFailed, msg)
		_, _ = s.st.UpdateMediaAssetStatus(noCancel, videoAsset.ID, domain.MediaStatusFailed, msg)
		return domain.GoogleFlowResponse{}, context.Canceled
	}

	keyframeAsset.ProgressPct = 0
	videoAsset.ProgressPct = 0
	s.logStepProgress(*keyframeAsset, "queued", "info", "Google Flow Stufe 1 (Keyframe) eingereiht", 0, 0, 0)
	s.logStepProgress(*videoAsset, "queued", "info", "Google Flow Stufe 2 (Video) wartet auf Keyframe", 0, 0, 0)

	go func(reqCopy domain.GoogleFlowRequest, kf, vid domain.MediaAsset, refBytes []byte, refCT string) {
		defer s.wg.Done()
		s.runGoogleFlow(reqCopy, kf, vid, refBytes, refCT)
	}(req, *keyframeAsset, *videoAsset, refData, refMIME)

	s.tracker().Enrich(keyframeAsset)
	s.tracker().Enrich(videoAsset)
	return domain.GoogleFlowResponse{
		KeyframeAsset: *keyframeAsset,
		VideoAsset:    *videoAsset,
		JobID:         jobID,
	}, nil
}

func (s *Service) runGoogleFlow(req domain.GoogleFlowRequest, keyframeAsset, videoAsset domain.MediaAsset, refData []byte, refMIME string) {
	abortShutdown := func() {
		noCancel := context.WithoutCancel(s.baseCtx)
		msg := "generation canceled during shutdown"
		keyframeAsset.Status = domain.MediaStatusFailed
		keyframeAsset.Error = msg
		videoAsset.Status = domain.MediaStatusFailed
		videoAsset.Error = msg
		s.logStep(keyframeAsset, "failed", "error", "Abgebrochen: Dienst wird beendet", 0)
		s.logStep(videoAsset, "failed", "error", "Abgebrochen: Dienst wird beendet", 0)
		_, _ = s.st.UpdateMediaAssetStatus(noCancel, keyframeAsset.ID, domain.MediaStatusFailed, msg)
		_, _ = s.st.UpdateMediaAssetStatus(noCancel, videoAsset.ID, domain.MediaStatusFailed, msg)
		s.recordGeneration(keyframeAsset.Kind, keyframeAsset.Source, "error", 0)
		s.recordGeneration(videoAsset.Kind, videoAsset.Source, "error", 0)
	}
	if s.baseCtx.Err() != nil {
		abortShutdown()
		return
	}
	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
		if s.baseCtx.Err() != nil {
			abortShutdown()
			return
		}
	case <-s.baseCtx.Done():
		abortShutdown()
		return
	}

	ctx := s.baseCtx
	noCancel := context.WithoutCancel(ctx)
	cfg := s.config()
	pc := cfg.Providers["gemini"]
	stage1Started := time.Now()

	auth := s.resolveGeminiAuth(ctx, pc)
	secretsUsed := auth.secrets
	keyframeAsset.ProgressPct = 5
	s.logStepProgress(keyframeAsset, "auth", "info", fmt.Sprintf("Google-Flow-Authentifizierung geladen (%s)", auth.authMode), time.Since(stage1Started), 5, 0, secretsUsed...)

	var (
		imgGen provider.ImageGenerator
		vidGen provider.VideoGenerator
	)
	if auth.configured() {
		p, err := s.buildProviderWithAuth("gemini", pc, auth.apiKey, auth.accessToken, auth.gcpProjectID, auth.gcpLocation)
		if err != nil {
			msg := redactSecrets(err.Error(), secretsUsed...)
			keyframeAsset.Status = domain.MediaStatusFailed
			keyframeAsset.Error = msg
			videoAsset.Status = domain.MediaStatusFailed
			videoAsset.Error = msg
			s.logStep(keyframeAsset, "failed", "error", fmt.Sprintf("Anbieter konnte nicht initialisiert werden: %s", msg), time.Since(stage1Started), secretsUsed...)
			s.logStep(videoAsset, "failed", "error", fmt.Sprintf("Video übersprungen: %s", msg), time.Since(stage1Started), secretsUsed...)
			_, _ = s.st.UpdateMediaAssetStatus(noCancel, keyframeAsset.ID, domain.MediaStatusFailed, msg)
			_, _ = s.st.UpdateMediaAssetStatus(noCancel, videoAsset.ID, domain.MediaStatusFailed, msg)
			s.recordGeneration(keyframeAsset.Kind, keyframeAsset.Source, "error", time.Since(stage1Started))
			s.recordGeneration(videoAsset.Kind, videoAsset.Source, "error", 0)
			return
		}
		imgGen = p.(*provider.Gemini)
		vidGen = p.(*provider.Gemini)
	} else if s.opts.UseStub {
		stub := provider.NewStub()
		imgGen = stub
		vidGen = stub
	} else {
		msg := auth.errMsg
		if msg == "" {
			msg = provider.ErrNotConfigured.Error() + ": google flow (gemini) is not configured"
		}
		keyframeAsset.Status = domain.MediaStatusFailed
		keyframeAsset.Error = msg
		videoAsset.Status = domain.MediaStatusFailed
		videoAsset.Error = msg
		s.logStep(keyframeAsset, "failed", "error", fmt.Sprintf("Nicht konfiguriert: %s", msg), time.Since(stage1Started), secretsUsed...)
		s.logStep(videoAsset, "failed", "error", fmt.Sprintf("Video übersprungen: %s", msg), time.Since(stage1Started), secretsUsed...)
		_, _ = s.st.UpdateMediaAssetStatus(noCancel, keyframeAsset.ID, domain.MediaStatusFailed, msg)
		_, _ = s.st.UpdateMediaAssetStatus(noCancel, videoAsset.ID, domain.MediaStatusFailed, msg)
		s.recordGeneration(keyframeAsset.Kind, keyframeAsset.Source, "error", time.Since(stage1Started))
		s.recordGeneration(videoAsset.Kind, videoAsset.Source, "error", 0)
		return
	}

	failBoth := func(err error) {
		msg := redactSecrets(err.Error(), secretsUsed...)
		keyframeAsset.Status = domain.MediaStatusFailed
		keyframeAsset.Error = msg
		videoAsset.Status = domain.MediaStatusFailed
		videoAsset.Error = msg
		s.logStep(keyframeAsset, "failed", "error", fmt.Sprintf("Keyframe fehlgeschlagen: %s", msg), time.Since(stage1Started), secretsUsed...)
		s.logStep(videoAsset, "failed", "error", fmt.Sprintf("Video übersprungen (Stufe 1 fehlgeschlagen): %s", msg), time.Since(stage1Started), secretsUsed...)
		if _, uerr := s.st.UpdateMediaAssetStatus(noCancel, keyframeAsset.ID, domain.MediaStatusFailed, msg); uerr != nil {
			s.log.Warn("mark google flow keyframe failed error", "assetId", keyframeAsset.ID, "err", redactSecrets(uerr.Error(), secretsUsed...))
		}
		if _, uerr := s.st.UpdateMediaAssetStatus(noCancel, videoAsset.ID, domain.MediaStatusFailed, msg); uerr != nil {
			s.log.Warn("mark google flow video failed error", "assetId", videoAsset.ID, "err", redactSecrets(uerr.Error(), secretsUsed...))
		}
		s.recordGeneration(keyframeAsset.Kind, keyframeAsset.Source, "error", time.Since(stage1Started))
		s.recordGeneration(videoAsset.Kind, videoAsset.Source, "error", 0)
	}

	// Stage 1: Nano Banana keyframe image generation.
	keyframeAsset.ProgressPct = 10
	s.logStepProgress(keyframeAsset, "keyframe_generating", "info", fmt.Sprintf("Nano Banana Keyframe (%s) wird generiert …", keyframeAsset.Model), time.Since(stage1Started), 10, 0, secretsUsed...)
	var kfMu sync.Mutex
	kfCtx := s.withAssetProgress(ctx, &keyframeAsset, &kfMu, stage1Started, secretsUsed)
	imgOut, err := imgGen.GenerateImage(kfCtx, provider.ImageRequest{
		Prompt:         keyframeAsset.Prompt,
		NegativePrompt: keyframeAsset.NegativePrompt,
		Model:          keyframeAsset.Model,
		AspectRatio:    keyframeAsset.AspectRatio,
		SourceImage:    refData,
		SourceMIME:     refMIME,
	})
	if err != nil {
		failBoth(err)
		return
	}
	if maxBytes := cfg.maxBytesForKind(domain.MediaKindImage); maxBytes > 0 && int64(len(imgOut.Data)) > maxBytes {
		failBoth(fmt.Errorf("%w: %d bytes exceeds %s limit of %d bytes", ErrTooLarge, len(imgOut.Data), domain.MediaKindImage, maxBytes))
		return
	}

	keyframeAsset.ProgressPct = 96
	s.logStepProgress(keyframeAsset, "storing", "info", fmt.Sprintf("Keyframe wird geprüft und gespeichert (%d Bytes, %s) …", len(imgOut.Data), imgOut.MIMEType), time.Since(stage1Started), 96, 0, secretsUsed...)
	imgExt := ExtensionForMIME(imgOut.MIMEType)
	if imgExt == "" {
		imgExt = imgOut.Extension
	}
	if imgExt == "" {
		imgExt = ".bin"
	}
	activeSt, _, _, err := s.activeStorage(ctx)
	if err != nil || activeSt == nil {
		if err == nil {
			err = fmt.Errorf("%w: media storage is not configured", ErrInvalidMedia)
		}
		failBoth(err)
		return
	}
	imgKey := buildStorageKey(keyframeAsset.DraftID, keyframeAsset.ID, imgExt)
	storedImg, err := activeSt.Put(ctx, imgKey, domain.MediaKindImage, imgOut.Data)
	if err != nil {
		failBoth(err)
		return
	}

	if _, err := s.st.UpdateMediaAssetResult(noCancel, keyframeAsset.ID, store.MediaAssetResult{
		Status:     domain.MediaStatusReady,
		StorageKey: storedImg.Key,
		MIMEType:   storedImg.MIMEType,
		SizeBytes:  storedImg.SizeBytes,
		Width:      imgOut.Width,
		Height:     imgOut.Height,
		SHA256:     storedImg.SHA256,
	}); err != nil {
		_ = activeSt.Delete(noCancel, storedImg.Key)
		s.log.Warn("persist google flow keyframe result failed", "assetId", keyframeAsset.ID, "err", redactSecrets(err.Error(), secretsUsed...))
		failBoth(err)
		return
	}
	keyframeAsset.Status = domain.MediaStatusReady
	keyframeAsset.ProgressPct = 100
	s.logStepProgress(keyframeAsset, "keyframe_ready", "info", fmt.Sprintf("Keyframe fertiggestellt in %.1f s (%d Bytes, %s)", time.Since(stage1Started).Seconds(), storedImg.SizeBytes, storedImg.MIMEType), time.Since(stage1Started), 100, 0, secretsUsed...)
	s.recordGeneration(keyframeAsset.Kind, keyframeAsset.Source, "ok", time.Since(stage1Started))

	// Stage 2: Veo image-to-video generation using the Stage 1 keyframe.
	stage2Started := time.Now()
	failVideoOnly := func(err error) {
		msg := redactSecrets(err.Error(), secretsUsed...)
		videoAsset.Status = domain.MediaStatusFailed
		videoAsset.Error = msg
		s.logStep(videoAsset, "failed", "error", fmt.Sprintf("Veo-Video fehlgeschlagen: %s", msg), time.Since(stage2Started), secretsUsed...)
		if _, uerr := s.st.UpdateMediaAssetStatus(noCancel, videoAsset.ID, domain.MediaStatusFailed, msg); uerr != nil {
			s.log.Warn("mark google flow video failed error", "assetId", videoAsset.ID, "err", redactSecrets(uerr.Error(), secretsUsed...))
		}
		if serr := s.st.SyncDraftMedia(noCancel, videoAsset.DraftID); serr != nil {
			s.log.Warn("sync draft media after google flow stage 2 failure failed", "draftId", videoAsset.DraftID, "err", redactSecrets(serr.Error(), secretsUsed...))
		}
		s.recordGeneration(videoAsset.Kind, videoAsset.Source, "error", time.Since(stage2Started))
	}

	if _, err := s.st.UpdateMediaAssetStatus(ctx, videoAsset.ID, domain.MediaStatusGenerating, ""); err != nil {
		s.log.Warn("mark google flow video generating failed", "assetId", videoAsset.ID, "err", redactSecrets(err.Error(), secretsUsed...))
		failVideoOnly(err)
		return
	}
	videoAsset.Status = domain.MediaStatusGenerating
	videoAsset.ProgressPct = 10
	s.logStepProgress(videoAsset, "video_generating", "info", fmt.Sprintf("Veo-Video (%s) wird aus Keyframe animiert (Polling aktiv) …", videoAsset.Model), time.Since(stage2Started), 10, 0, secretsUsed...)

	vr := provider.VideoRequest{
		Prompt:          videoAsset.Prompt,
		NegativePrompt:  videoAsset.NegativePrompt,
		Model:           videoAsset.Model,
		AspectRatio:     videoAsset.AspectRatio,
		DurationSeconds: req.DurationSeconds,
		SourceImage:     imgOut.Data,
		SourceMIME:      storedImg.MIMEType,
	}
	if req.GenerateAudio {
		vr.Params = map[string]any{"generateAudio": true}
	}

	var vidMu sync.Mutex
	vidCtx := s.withAssetProgress(ctx, &videoAsset, &vidMu, stage2Started, secretsUsed)
	vidOut, err := vidGen.GenerateVideo(vidCtx, vr)
	if err != nil {
		failVideoOnly(err)
		return
	}
	if maxBytes := cfg.maxBytesForKind(domain.MediaKindVideo); maxBytes > 0 && int64(len(vidOut.Data)) > maxBytes {
		failVideoOnly(fmt.Errorf("%w: %d bytes exceeds %s limit of %d bytes", ErrTooLarge, len(vidOut.Data), domain.MediaKindVideo, maxBytes))
		return
	}

	videoAsset.ProgressPct = 96
	s.logStepProgress(videoAsset, "storing", "info", fmt.Sprintf("Google-Flow-Video wird geprüft und gespeichert (%d Bytes, %s) …", len(vidOut.Data), vidOut.MIMEType), time.Since(stage2Started), 96, 0, secretsUsed...)
	vidExt := ExtensionForMIME(vidOut.MIMEType)
	if vidExt == "" {
		vidExt = vidOut.Extension
	}
	if vidExt == "" {
		vidExt = ".bin"
	}
	vidKey := buildStorageKey(videoAsset.DraftID, videoAsset.ID, vidExt)
	storedVid, err := activeSt.Put(ctx, vidKey, domain.MediaKindVideo, vidOut.Data)
	if err != nil {
		failVideoOnly(err)
		return
	}

	if _, err := s.st.UpdateMediaAssetResult(noCancel, videoAsset.ID, store.MediaAssetResult{
		Status:     domain.MediaStatusReady,
		StorageKey: storedVid.Key,
		MIMEType:   storedVid.MIMEType,
		SizeBytes:  storedVid.SizeBytes,
		Width:      vidOut.Width,
		Height:     vidOut.Height,
		DurationMS: vidOut.DurationMS,
		SHA256:     storedVid.SHA256,
	}); err != nil {
		_ = activeSt.Delete(noCancel, storedVid.Key)
		s.log.Warn("persist google flow video result failed", "assetId", videoAsset.ID, "err", redactSecrets(err.Error(), secretsUsed...))
		failVideoOnly(err)
		return
	}
	if err := s.st.SyncDraftMedia(noCancel, videoAsset.DraftID); err != nil {
		s.log.Warn("sync draft media after google flow failed", "draftId", videoAsset.DraftID, "err", redactSecrets(err.Error(), secretsUsed...))
	}
	videoAsset.Status = domain.MediaStatusReady
	videoAsset.ProgressPct = 100
	s.logStepProgress(videoAsset, "ready", "info", fmt.Sprintf("Google-Flow-Video fertiggestellt in %.1f s (%d Bytes, %s)", time.Since(stage2Started).Seconds(), storedVid.SizeBytes, storedVid.MIMEType), time.Since(stage2Started), 100, 0, secretsUsed...)
	s.recordGeneration(videoAsset.Kind, videoAsset.Source, "ok", time.Since(stage2Started))
}
