package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/subtitles"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
)

const subtitleProcessTimeout = 2 * time.Minute

type draftSubtitlesInput struct {
	Script          string              `json:"script"`
	DurationSeconds float64             `json:"durationSeconds"`
	Segments        []subtitles.Segment `json:"segments"`
	Format          subtitles.Format    `json:"format"`
	BurnIn          bool                `json:"burnIn"`
	VideoPath       string              `json:"videoPath"`
	Style           subtitles.Style     `json:"style"`
}

func (s *Server) generateDraftSubtitles(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in draftSubtitlesInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ctx := r.Context()
	d, err := s.st.GetDraft(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Status == domain.DraftPublishing || d.Status == domain.DraftPublished {
		s.fail(w, r, &review.TransitionError{Action: review.ActionEdit, From: d.Status})
		return
	}

	req := buildSubtitlesRequest(d, in)
	pctx, cancel := context.WithTimeout(ctx, subtitleProcessTimeout)
	defer cancel()
	res, err := s.subtitles.Process(pctx, req)
	if err != nil {
		mapped := mapSubtitlesError(err)
		if mapped == nil {
			if s.log != nil {
				s.log.Warn("subtitle processing failed", "draft", d.ID, "err", err)
			}
			mapped = newError(http.StatusUnprocessableEntity, "subtitles_failed", "Die Untertitel konnten nicht verarbeitet werden.")
		}
		s.fail(w, r, mapped)
		return
	}

	merged, err := mergeDraftSubtitlesMedia(d.Media, res, s.now())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.review.Edit(ctx, d.ID, review.EditInput{
		Version: d.Version,
		Media:   &merged,
		Comment: "Untertitel generiert",
	}, auth.Actor(ctx)); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func buildSubtitlesRequest(d *domain.PlatformDraft, in draftSubtitlesInput) subtitles.Request {
	script := in.Script
	if strings.TrimSpace(script) == "" && len(in.Segments) == 0 {
		script = d.Text
	}
	videoPath := strings.TrimSpace(in.VideoPath)
	if videoPath == "" && in.BurnIn {
		videoPath = extractDraftVideoPath(d.Media)
	}
	style := in.Style
	if style.Preset == "" {
		style.Preset = defaultPresetForPlatform(d.Platform)
	}
	return subtitles.Request{
		Script:          script,
		DurationSeconds: in.DurationSeconds,
		Segments:        in.Segments,
		Format:          in.Format,
		BurnIn:          in.BurnIn,
		VideoPath:       videoPath,
		Style:           style,
		FilenameBase:    "draft-" + d.ID.String(),
	}
}

func defaultPresetForPlatform(platform string) subtitles.Preset {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "tiktok":
		return subtitles.PresetTikTok
	case domain.PlatformMeta, "instagram":
		return subtitles.PresetReels
	default:
		return subtitles.PresetShorts
	}
}

type draftMediaAttachment struct {
	Kind     string `json:"kind"`
	Type     string `json:"type"`
	Path     string `json:"path"`
	MimeType string `json:"mimeType"`
}

func extractDraftVideoPath(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var m struct {
		VideoPath   string                 `json:"videoPath"`
		Attachments []draftMediaAttachment `json:"attachments"`
	}
	if json.Unmarshal(raw, &m) == nil {
		if p := strings.TrimSpace(m.VideoPath); p != "" {
			return p
		}
		if p := findVideoAttachmentPath(m.Attachments); p != "" {
			return p
		}
		return ""
	}
	var arr []draftMediaAttachment
	if json.Unmarshal(raw, &arr) == nil {
		return findVideoAttachmentPath(arr)
	}
	return ""
}

func findVideoAttachmentPath(atts []draftMediaAttachment) string {
	for _, a := range atts {
		kind := strings.ToLower(strings.TrimSpace(a.Kind))
		typ := strings.ToLower(strings.TrimSpace(a.Type))
		if kind == "video" || typ == "video" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.MimeType)), "video/") {
			if p := strings.TrimSpace(a.Path); p != "" {
				return p
			}
		}
	}
	return ""
}

func mapSubtitlesError(err error) error {
	switch {
	case errors.Is(err, subtitles.ErrEmptyInput):
		return invalid("script", "Gib ein Skript oder Segmente für die Untertitel an.")
	case errors.Is(err, subtitles.ErrInvalidFormat):
		return invalid("format", "Das Untertitelformat muss „srt“ oder „vtt“ sein.")
	case errors.Is(err, subtitles.ErrInvalidTiming):
		return invalid("segments", "Die Zeitstempel oder Dauer sind ungültig (endMs muss größer als startMs sein).")
	case errors.Is(err, subtitles.ErrInvalidPreset):
		return invalid("style.preset", "Das Preset muss „shorts“, „reels“ oder „tiktok“ sein.")
	case errors.Is(err, subtitles.ErrPathNotAllowed):
		return invalid("videoPath", "Der Videopfad liegt außerhalb des erlaubten Medienverzeichnisses.")
	case errors.Is(err, subtitles.ErrVideoNotAccessible):
		return invalid("videoPath", "Die angegebene Videodatei wurde nicht gefunden oder ist nicht lesbar.")
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		return context.Canceled
	default:
		return nil
	}
}

// mergeDraftSubtitlesMedia writes the subtitles metadata block into an
// existing draft.Media JSON object without losing any other media fields.
func mergeDraftSubtitlesMedia(existing json.RawMessage, res subtitles.Result, now time.Time) (json.RawMessage, error) {
	obj := map[string]any{}
	if len(existing) > 0 && string(existing) != "null" {
		var parsed map[string]any
		if json.Unmarshal(existing, &parsed) == nil && parsed != nil {
			obj = parsed
		} else {
			var arr []any
			if json.Unmarshal(existing, &arr) == nil && arr != nil {
				obj["attachments"] = arr
			}
		}
	}
	sub := map[string]any{
		"format":          res.SubtitleAttachment.Format,
		"filename":        res.SubtitleAttachment.Filename,
		"cueCount":        res.CueCount,
		"burnedIn":        res.BurnedIn,
		"ffmpegAvailable": res.FFmpegAvailable,
		"srt":             res.SRT,
		"vtt":             res.VTT,
		"updatedAt":       now.UTC().Format(time.RFC3339),
	}
	if res.FallbackReason != "" {
		sub["fallbackReason"] = res.FallbackReason
	}
	if res.OutputVideoPath != "" {
		sub["outputVideoPath"] = res.OutputVideoPath
	}
	obj["subtitles"] = sub
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
