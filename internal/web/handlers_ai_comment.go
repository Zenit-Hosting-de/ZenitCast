package web

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

const (
	auditActionDraftAIComment = "draft.ai_comment"
	auditTargetDraft          = "draft"
	maxAICommentRunes         = 2000
)

var aiCommentAspectRe = regexp.MustCompile(`^[1-9][0-9]?:[1-9][0-9]?$`)

type draftAICommentRequest struct {
	Comment          string `json:"comment"`
	Target           string `json:"target"`
	Provider         string `json:"provider,omitempty"`
	AspectRatio      string `json:"aspectRatio,omitempty"`
	IncludeVoiceover *bool  `json:"includeVoiceover,omitempty"`
	AudioMode        string `json:"audioMode,omitempty"`
	ResetApproval    bool   `json:"resetApproval,omitempty"`
	Version          *int   `json:"version,omitempty"`
}

type draftAICommentResponse struct {
	Target     string              `json:"target"`
	Comment    string              `json:"comment"`
	PromptUsed string              `json:"promptUsed,omitempty"`
	Asset      *domain.MediaAsset  `json:"asset,omitempty"`
	TextJobID  *uuid.UUID          `json:"textJobId,omitempty"`
	Event      *domain.ReviewEvent `json:"event,omitempty"`
}

func hasUnsafeCommentControlChar(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func aiCommentTargetLabelDE(target string) string {
	switch target {
	case "image":
		return "Bild"
	case "video":
		return "Reel"
	case "text":
		return "Text"
	case "both":
		return "Text & Bild"
	default:
		return target
	}
}

func (s *Server) applyDraftAIComment(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.opts.Media == nil && s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in draftAICommentRequest
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	comment := strings.TrimSpace(in.Comment)
	if comment == "" || utf8.RuneCountInString(comment) > maxAICommentRunes || hasUnsafeCommentControlChar(comment) {
		s.fail(w, r, invalid("comment", "Gib einen KI-Kommentar zwischen 1 und 2000 Zeichen ein."))
		return
	}

	target := strings.ToLower(strings.TrimSpace(in.Target))
	if target == "" {
		target = "image"
	}
	switch target {
	case "image", "video", "text", "both":
	default:
		s.fail(w, r, invalid("target", "Wähle image, video, text oder both."))
		return
	}

	prov := strings.ToLower(strings.TrimSpace(in.Provider))
	if prov == "auto" {
		prov = ""
	}
	if prov != "" && !isValidMediaProviderID(prov) {
		s.fail(w, r, invalid("provider", "Ungültiger Medien-Anbieter."))
		return
	}

	aspect := strings.TrimSpace(in.AspectRatio)
	if aspect != "" && !aiCommentAspectRe.MatchString(aspect) {
		s.fail(w, r, invalid("aspectRatio", "Ungültiges Seitenverhältnis (z. B. 4:5 oder 9:16)."))
		return
	}

	audioMode := strings.ToLower(strings.TrimSpace(in.AudioMode))
	switch audioMode {
	case "", "voiceover", "voiceover_bed":
	default:
		s.fail(w, r, invalid("audioMode", "Wähle voiceover oder voiceover_bed."))
		return
	}

	wantText := target == "text" || target == "both"
	wantMedia := target == "image" || target == "video" || target == "both"

	if wantMedia && s.opts.Media == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if wantText && s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if wantMedia && !s.allowMediaGen(w, r) {
		return
	}

	ctx := r.Context()
	draft, err := s.st.GetDraft(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	actor := auth.Actor(ctx)
	resp := draftAICommentResponse{
		Target:  target,
		Comment: comment,
	}

	if wantText {
		if _, err := s.review.PrepareRegenerate(ctx, id, in.Version, in.ResetApproval, actor,
			"KI-Kommentar: Freigabe und Planung aufgehoben"); err != nil {
			if errors.Is(err, review.ErrResetRequired) {
				err = errResetRequired
			}
			s.fail(w, r, err)
			return
		}
		job, err := s.opts.Pipeline.Regenerate(ctx, id, comment, actor)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		jid := job.ID
		resp.TextJobID = &jid
	}

	if wantMedia {
		kind := domain.MediaKindImage
		if target == "video" {
			kind = domain.MediaKindVideo
		}
		if aspect == "" {
			if kind == domain.MediaKindVideo {
				aspect = "9:16"
			} else if draft.Platform == "instagram" || draft.Platform == "meta" {
				aspect = "4:5"
			}
		}
		includeVO := kind == domain.MediaKindVideo
		if in.IncludeVoiceover != nil {
			includeVO = *in.IncludeVoiceover
		}

		sugg, serr := s.opts.Media.SuggestPrompt(ctx, id, media.PromptSuggestInput{
			Kind:             kind,
			Style:            comment,
			IncludeVoiceover: includeVO,
		})
		promptUsed := comment
		altText := ""
		negPrompt := ""
		durSecs := 0
		voScript := ""
		if serr == nil && strings.TrimSpace(sugg.Prompt) != "" {
			promptUsed = strings.TrimSpace(sugg.Prompt)
			altText = strings.TrimSpace(sugg.AltText)
			negPrompt = strings.TrimSpace(sugg.NegativePrompt)
			durSecs = sugg.DurationSeconds
			voScript = strings.TrimSpace(sugg.VoiceoverScript)
		} else {
			baseText := strings.TrimSpace(draft.Text)
			if r := []rune(baseText); len(r) > 600 {
				baseText = strings.TrimSpace(string(r[:600]))
			}
			if baseText != "" {
				promptUsed = comment + "\n\nBezug zum Beitrag: " + baseText
			}
			altText = comment
			if r := []rune(altText); len(r) > 160 {
				altText = strings.TrimSpace(string(r[:160]))
			}
		}

		var params map[string]any
		if prov == "social-card" && s.opts.Pipeline != nil {
			if spec, cerr := s.opts.Pipeline.SuggestCardSpecWithComment(ctx, *draft, "", aspect, comment); cerr == nil && spec != nil {
				params = map[string]any{"cardSpec": *spec}
			}
		}

		genIn := media.GenerateInput{
			Kind:            kind,
			Provider:        prov,
			Prompt:          promptUsed,
			NegativePrompt:  negPrompt,
			AltText:         altText,
			AspectRatio:     aspect,
			DurationSeconds: durSecs,
			Params:          params,
		}
		if kind == domain.MediaKindVideo && includeVO {
			if voScript == "" && s.opts.Pipeline != nil {
				voScript, _, _ = s.opts.Pipeline.SuggestVoiceoverForCardWithComment(ctx, *draft, nil, 12, comment)
			}
			if voScript == "" {
				voScript = draft.Text
			}
			effMode := audioMode
			if effMode == "" && s.opts.Settings != nil {
				cfgMode := strings.ToLower(strings.TrimSpace(s.opts.Settings.Media().Defaults.ReelAudioMode))
				if cfgMode == settings.ReelAudioModeVoiceover || cfgMode == settings.ReelAudioModeVoiceoverBed {
					effMode = cfgMode
				}
			}
			if effMode == "" {
				effMode = settings.ReelAudioModeVoiceoverBed
			}
			genIn.VoiceoverScript = voScript
			genIn.ReelAudioMode = effMode
		}

		res, gerr := s.opts.Media.Generate(ctx, id, genIn, actor)
		if gerr != nil {
			s.mediaFail(w, r, gerr)
			return
		}
		asset := res.Asset
		resp.Asset = &asset
		resp.PromptUsed = promptUsed
	}

	ev := &domain.ReviewEvent{
		DraftID:      id,
		Actor:        actor,
		Action:       "ai_comment",
		FromStatus:   draft.Status,
		ToStatus:     draft.Status,
		Comment:      "[" + aiCommentTargetLabelDE(target) + "] " + comment,
		DraftVersion: draft.Version,
	}
	if err := s.st.InsertReviewEvent(ctx, ev); err == nil {
		resp.Event = ev
	}

	details := map[string]any{
		"target":   target,
		"provider": prov,
		"hasText":  resp.TextJobID != nil,
		"hasMedia": resp.Asset != nil,
	}
	if resp.Asset != nil {
		details["assetId"] = resp.Asset.ID.String()
	}
	if resp.TextJobID != nil {
		details["textJobId"] = resp.TextJobID.String()
	}
	_ = s.opts.Audit.Log(ctx, actor, auditActionDraftAIComment, auditTargetDraft, id.String(), details)

	writeJSON(w, http.StatusAccepted, resp)
}
