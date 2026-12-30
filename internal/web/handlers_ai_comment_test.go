package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func jsonBodyReader(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

func TestDraftAICommentValidationAndRBAC(t *testing.T) {
	fm := &fakeMediaService{}
	s := newTestMediaServer(fm)
	id := uuid.New().String()

	// Reviewer must be rejected (403).
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": "Anderes Bild", "target": "image"}), domain.RoleReviewer))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer = %d, want 403", rec.Code)
	}

	// Empty comment -> 422.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": "   ", "target": "image"}), domain.RoleEditor))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty comment = %d, want 422 (%s)", rec.Code, rec.Body.String())
	}

	// Invalid target -> 422.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": "Anderes Bild", "target": "podcast"}), domain.RoleEditor))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid target = %d, want 422", rec.Code)
	}

	// Too long comment -> 422.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": strings.Repeat("x", 2001), "target": "image"}), domain.RoleEditor))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("too long comment = %d, want 422", rec.Code)
	}

	// Invalid audioMode -> 422.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": "Neues Reel", "target": "video", "audioMode": "karaoke"}), domain.RoleEditor))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid audioMode = %d, want 422", rec.Code)
	}

	// Invalid aspectRatio -> 422.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": "Anderes Bild", "target": "image", "aspectRatio": "wide"}), domain.RoleEditor))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid aspectRatio = %d, want 422", rec.Code)
	}

	// Missing media service -> 503.
	sNoMedia := newTestMediaServer(nil)
	rec = httptest.NewRecorder()
	sNoMedia.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": "Anderes Bild", "target": "image"}), domain.RoleEditor))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil media = %d, want 503", rec.Code)
	}

	// Missing pipeline for text target -> 503.
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+id+"/ai-comment",
		jsonBodyReader(map[string]any{"comment": "Text kürzer", "target": "text"}), domain.RoleEditor))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil pipeline = %d, want 503", rec.Code)
	}
}

func TestDraftAICommentImageAndVideoWithStore(t *testing.T) {
	st := storetest.New(t)
	ctx := context.Background()

	idea := &domain.Idea{Title: "Minecraft Night", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "test"}
	if err := st.CreateIdea(ctx, idea); err != nil {
		t.Fatalf("CreateIdea: %v", err)
	}
	post := &domain.Post{IdeaID: idea.ID}
	if err := st.CreatePost(ctx, post); err != nil {
		t.Fatalf("CreatePost: %v", err)
	}
	draft := &domain.PlatformDraft{
		PostID:   post.ID,
		Platform: "instagram",
		Text:     "Starte deinen eigenen Minecraft-Server mit Backups.",
		Status:   domain.DraftInReview,
		Version:  1,
		Selected: true,
	}
	if err := st.CreateDraft(ctx, draft); err != nil {
		t.Fatalf("CreateDraft: %v", err)
	}

	newAssetID := uuid.New()
	fm := &fakeMediaService{
		suggest: domain.MediaPromptSuggestion{
			Prompt:          "Dunkle Minecraft-Landschaft bei Nacht mit Fackeln, editorial look",
			AltText:         "Dunkle Minecraft-Landschaft",
			VoiceoverScript: "Starte heute Nacht deine eigene Minecraft-Welt bei Zenit Hosting.",
		},
		genRes: media.GenerateJobResult{
			Asset: domain.MediaAsset{
				ID:      newAssetID,
				DraftID: draft.ID,
				Kind:    domain.MediaKindImage,
				Status:  domain.MediaStatusQueued,
			},
		},
	}
	s := &Server{
		opts: Options{
			Store:               st,
			Audit:               audit.New(st, slog.New(slog.NewTextHandler(io.Discard, nil))),
			Media:               fm,
			MaxBodyBytes:        DefaultMaxBodyBytes,
			MaxUploadBytes:      DefaultMaxUploadBytes,
			MaxMediaUploadBytes: 1 << 20,
			Now:                 time.Now,
		},
		st:  st,
		log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		mux: http.NewServeMux(),
	}
	s.routes()

	// 1. Image comment
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+draft.ID.String()+"/ai-comment", jsonBodyReader(map[string]any{
		"comment":  "Anderes Bild: dunkle Minecraft-Landschaft bei Nacht",
		"target":   "image",
		"provider": "gemini",
	}), domain.RoleEditor))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("image ai-comment = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}
	var resp draftAICommentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Asset == nil || resp.Asset.ID != newAssetID {
		t.Fatalf("expected asset %s, got %+v", newAssetID, resp.Asset)
	}
	if fm.lastGenInput.Provider != "gemini" || fm.lastGenInput.AspectRatio != "4:5" {
		t.Fatalf("unexpected media gen input: %+v", fm.lastGenInput)
	}
	if resp.Event == nil || resp.Event.Action != "ai_comment" {
		t.Fatalf("expected persisted ai_comment review event, got %+v", resp.Event)
	}

	// 2. Video Reel comment with voiceover_bed
	rec = httptest.NewRecorder()
	s.mux.ServeHTTP(rec, reqWithRole(http.MethodPost, "/api/drafts/"+draft.ID.String()+"/ai-comment", jsonBodyReader(map[string]any{
		"comment":   "Dynamischeres Reel mit Stimme",
		"target":    "video",
		"audioMode": "voiceover_bed",
	}), domain.RoleEditor))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("video ai-comment = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}
	if fm.lastGenInput.Kind != domain.MediaKindVideo || fm.lastGenInput.ReelAudioMode != "voiceover_bed" || fm.lastGenInput.AspectRatio != "9:16" {
		t.Fatalf("unexpected video gen input: %+v", fm.lastGenInput)
	}
	if fm.lastGenInput.VoiceoverScript == "" {
		t.Fatalf("expected voiceover script set for video comment")
	}

	// Verify both events persisted in DB.
	events, err := st.ListReviewEvents(ctx, draft.ID)
	if err != nil {
		t.Fatalf("ListReviewEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 review events, got %d", len(events))
	}
}
