package web

import (
	"errors"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/content"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/inbox"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// --- Google Flow Prompt-Studio ----------------------------------------------

func (s *Server) flowPresets(w http.ResponseWriter, r *http.Request) {
	if s.opts.FlowStudio == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, s.opts.FlowStudio.Presets())
}

func (s *Server) flowContextItems(w http.ResponseWriter, r *http.Request) {
	if s.opts.FlowStudio == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	sourceID, err := queryUUID(r, "sourceId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit", 50, 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.opts.FlowStudio.ListContextItems(r.Context(), sourceID, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) listFlowPrompts(w http.ResponseWriter, r *http.Request) {
	if s.opts.FlowStudio == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	campaignID, err := queryUUID(r, "campaignId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit", 50, 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := s.opts.FlowStudio.List(r.Context(), store.FlowPromptFilter{
		CampaignID:     campaignID,
		TargetPlatform: strings.ToLower(strings.TrimSpace(r.URL.Query().Get("targetPlatform"))),
		AspectRatio:    strings.TrimSpace(r.URL.Query().Get("aspectRatio")),
		Limit:          limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createFlowPrompt(w http.ResponseWriter, r *http.Request) {
	if s.opts.FlowStudio == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var req content.GenerateRequest
	if err := s.decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	actor := auth.Actor(r.Context())
	fp, err := s.opts.FlowStudio.Generate(r.Context(), req, actor)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved := req.Save == nil || *req.Save
	status := http.StatusCreated
	if !saved {
		status = http.StatusOK
	} else {
		_ = s.opts.Audit.Log(r.Context(), actor, audit.ActionFlowPromptCreate, audit.TargetFlowPrompt, fp.ID.String(),
			map[string]any{"title": fp.Title, "platform": fp.TargetPlatform, "aspectRatio": fp.AspectRatio, "durationSec": fp.DurationSec})
	}
	writeJSON(w, status, fp)
}

func (s *Server) getFlowPrompt(w http.ResponseWriter, r *http.Request) {
	if s.opts.FlowStudio == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	fp, err := s.opts.FlowStudio.Get(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fp)
}

func (s *Server) deleteFlowPrompt(w http.ResponseWriter, r *http.Request) {
	if s.opts.FlowStudio == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.opts.FlowStudio.Delete(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionFlowPromptDelete, audit.TargetFlowPrompt, id.String(), nil)
	noContent(w)
}

// --- Automatic Media-Inbox --------------------------------------------------

func (s *Server) mediaInboxStatus(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	st, err := s.opts.MediaInbox.Status(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) listMediaInbox(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	draftID, err := queryUUID(r, "draftId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	campaignID, err := queryUUID(r, "campaignId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit", 100, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := s.opts.MediaInbox.List(r.Context(), store.MediaInboxFilter{
		Status:     domain.MediaInboxStatus(strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))),
		MediaKind:  domain.MediaKind(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mediaKind")))),
		DraftID:    draftID,
		CampaignID: campaignID,
		Limit:      limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) uploadMediaInbox(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			s.fail(w, r, err)
			return
		}
		s.fail(w, r, &apiError{status: http.StatusBadRequest, code: "bad_request", message: "Die Anfrage muss als multipart/form-data mit einer Datei gesendet werden."})
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	file, hdr, err := r.FormFile("file")
	if err != nil {
		file, hdr, err = r.FormFile("media")
		if err != nil {
			s.fail(w, r, invalid("file", "Wähle eine Mediendatei (MP4, WebM, PNG oder JPG) aus."))
			return
		}
	}
	defer file.Close()

	draftID, err := formUUID(r, "draftId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	campaignID, err := formUUID(r, "campaignId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	flowPromptID, err := formUUID(r, "flowPromptId")
	if err != nil {
		s.fail(w, r, err)
		return
	}

	opts := domain.MediaInboxOptions{
		AutoMatch:      formBool(r, "autoMatch", true),
		AutoVoiceover:  formBool(r, "autoVoiceover", false),
		AutoCaptions:   formBool(r, "autoCaptions", false),
		AutoQueue:      formBool(r, "autoQueue", false),
		TargetPlatform: strings.TrimSpace(r.FormValue("targetPlatform")),
		VoiceID:        strings.TrimSpace(r.FormValue("voiceId")),
		Title:          strings.TrimSpace(r.FormValue("title")),
	}

	actor := auth.Actor(r.Context())
	item, err := s.opts.MediaInbox.Ingest(r.Context(), inbox.IngestRequest{
		Reader:       file,
		OriginalName: hdr.Filename,
		Source:       domain.MediaSourceUpload,
		DraftID:      draftID,
		CampaignID:   campaignID,
		FlowPromptID: flowPromptID,
		Options:      opts,
		Actor:        actor,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), actor, audit.ActionMediaInboxUpload, audit.TargetMediaInboxItem, item.ID.String(),
		map[string]any{"filename": item.Filename, "mimeType": item.MimeType, "sizeBytes": item.SizeBytes, "status": item.Status})
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) scanMediaInbox(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	summary, err := s.opts.MediaInbox.ScanOnce(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMediaInboxScan, audit.TargetMediaInboxItem, summary.WatchDir,
		map[string]any{"ingested": summary.Ingested, "duplicates": summary.Duplicates, "rejected": summary.Rejected, "skipped": summary.Skipped})
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) getMediaInbox(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.opts.MediaInbox.Get(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) serveMediaInboxFile(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f, item, err := s.opts.MediaInbox.OpenFile(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ct := "application/octet-stream"
	dispType := "attachment"
	if inbox.IsSupportedMimeType(item.MimeType) {
		ct = item.MimeType
		dispType = "inline"
	}
	w.Header().Set("Content-Type", ct)
	if cd := mime.FormatMediaType(dispType, map[string]string{"filename": item.Filename}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	http.ServeContent(w, r, item.Filename, stat.ModTime(), f)
}

func (s *Server) serveMediaInboxVoiceover(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f, item, err := s.opts.MediaInbox.OpenVoiceover(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "audio/mpeg")
	if cd := mime.FormatMediaType("inline", map[string]string{"filename": "voiceover-" + item.ID.String() + ".mp3"}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	http.ServeContent(w, r, "voiceover.mp3", stat.ModTime(), f)
}

func (s *Server) assignMediaInbox(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req inbox.AssignRequest
	if err := s.decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	actor := auth.Actor(r.Context())
	item, err := s.opts.MediaInbox.Assign(r.Context(), id, req, actor)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), actor, audit.ActionMediaInboxAssign, audit.TargetMediaInboxItem, item.ID.String(),
		map[string]any{"draftId": item.DraftID, "campaignId": item.CampaignID, "status": item.Status})
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) processMediaInbox(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req inbox.ProcessRequest
	if err := s.decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	actor := auth.Actor(r.Context())
	item, err := s.opts.MediaInbox.Process(r.Context(), id, req, actor)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), actor, audit.ActionMediaInboxProcess, audit.TargetMediaInboxItem, item.ID.String(),
		map[string]any{"draftId": item.DraftID, "status": item.Status})
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) deleteMediaInbox(w http.ResponseWriter, r *http.Request) {
	if s.opts.MediaInbox == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.opts.MediaInbox.Delete(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMediaInboxDelete, audit.TargetMediaInboxItem, id.String(), nil)
	noContent(w)
}

func formUUID(r *http.Request, name string) (*uuid.UUID, error) {
	v := strings.TrimSpace(r.FormValue(name))
	if v == "" {
		return nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return nil, invalid(name, "Ungültige UUID.")
	}
	return &id, nil
}

func formBool(r *http.Request, name string, def bool) bool {
	v := strings.TrimSpace(r.FormValue(name))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}
