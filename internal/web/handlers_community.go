package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	auditActionCommunityVoucherCreate  = "community.voucher.create"
	auditActionCommunityVoucherUpdate  = "community.voucher.update"
	auditActionCommunityVoucherDelete  = "community.voucher.delete"
	auditActionCommunityFAQCreate      = "community.faq.create"
	auditActionCommunityFAQUpdate      = "community.faq.update"
	auditActionCommunityFAQDelete      = "community.faq.delete"
	auditActionCommunitySettingsUpdate = "community.settings.update"
	auditActionCommunityBackendKeySet  = "community.backend.key.update"
	auditActionCommunityBackendSync    = "community.backend.sync"

	auditTargetCommunityVoucher  = "community_voucher"
	auditTargetCommunityFAQ      = "community_faq"
	auditTargetCommunitySettings = "community_settings"
	auditTargetCommunityBackend  = "community_backend"

	communityTestRatePerMin = 10
	communityTestBurst      = 4

	communityDefaultClaimsLimit   = 50
	communityMaxClaimsLimit       = 200
	communityDefaultActivityLimit = 50
	communityMaxActivityLimit     = 200
	communityMaxTitleRunes        = 200
	communityMaxQuestionRunes     = 500
	communityMaxAnswerRunes       = 4000
	communityMaxTestMessageRunes  = 2000
	communityMaxTestEmojis        = 10
	communityMaxEmojiRunes        = 64
	communityMaxPlatformLen       = 32
	communityMaxKindLen           = 64
	communityMaxVoucherCodes      = 5000
	communityMaxCodeLen           = 128
	communityMaxKeywords          = 50
	communityMaxKeywordRunes      = 64
)

var communitySlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func communityInvalid(path, message string) *apiError {
	return &apiError{
		status:  http.StatusBadRequest,
		code:    "invalid",
		message: "Prüfe deine Eingaben.",
		details: []Detail{{Path: path, Message: message}},
	}
}

func (s *Server) requireCommunity(w http.ResponseWriter, r *http.Request) CommunityService {
	if s.community == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.community
}

func (s *Server) allowCommunityTest(w http.ResponseWriter, r *http.Request) bool {
	s.communityTestLimitOnce.Do(func() {
		s.communityTestLimiter = newMediaLimiter(communityTestRatePerMin, communityTestBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.communityTestLimiter)
}

func (s *Server) communityFail(w http.ResponseWriter, r *http.Request, err error) {
	var sve *settings.ValidationError
	switch {
	case errors.As(err, &sve):
		details := make([]Detail, 0, len(sve.Fields))
		for _, f := range sve.Fields {
			details = append(details, Detail{Path: f.Path, Message: f.Message})
		}
		writeErr(w, http.StatusBadRequest, "invalid", "Die Community-Eingabe ist ungültig.", details)
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "Nicht gefunden.", nil)
	case errors.Is(err, settings.ErrVersionConflict):
		writeErr(w, http.StatusConflict, "version_conflict", "Der Datensatz wurde inzwischen geändert. Lade ihn neu.", nil)
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "conflict", "Der Vorgang steht im Konflikt mit dem aktuellen Zustand.", nil)
	default:
		s.fail(w, r, err)
	}
}

func parseCommunityBoolQuery(r *http.Request, name string) (bool, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return false, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, communityInvalid(name, "Gib true oder false an.")
	}
	return v, nil
}

func parseCommunityLimitQuery(r *http.Request, def, max int) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("limit"))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, communityInvalid("limit", "Gib eine ganze Zahl ab 1 an.")
	}
	if max > 0 && n > max {
		n = max
	}
	return n, nil
}

func validateCommunityHTTPURL(path, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", communityInvalid(path, "Gib eine gültige http- oder https-URL an.")
	}
	return trimmed, nil
}

func normalizeCommunityVoucher(v *domain.CommunityVoucher, isCreate bool) error {
	v.Slug = strings.TrimSpace(v.Slug)
	if !communitySlugRe.MatchString(v.Slug) {
		return communityInvalid("slug", "Der Slug muss aus Kleinbuchstaben, Ziffern, Bindestrich oder Unterstrich bestehen (max. 64 Zeichen).")
	}
	v.Title = strings.TrimSpace(v.Title)
	if v.Title == "" || utf8.RuneCountInString(v.Title) > communityMaxTitleRunes || hasControlChar(v.Title) {
		return communityInvalid("title", "Gib einen gültigen Titel an (max. 200 Zeichen).")
	}
	v.Description = strings.TrimSpace(v.Description)
	v.DiscountLabel = strings.TrimSpace(v.DiscountLabel)
	redeemURL, err := validateCommunityHTTPURL("redeemUrl", v.RedeemURL)
	if err != nil {
		return err
	}
	v.RedeemURL = redeemURL

	v.CodeMode = strings.TrimSpace(v.CodeMode)
	if v.CodeMode != domain.VoucherModeShared && v.CodeMode != domain.VoucherModeUniquePool {
		return communityInvalid("codeMode", "Wähle shared oder unique_pool.")
	}
	v.SharedCode = strings.TrimSpace(v.SharedCode)
	if len(v.SharedCode) > communityMaxCodeLen || hasControlChar(v.SharedCode) {
		return communityInvalid("sharedCode", "Der Gutschein-Code ist ungültig oder zu lang.")
	}
	if len(v.CodePool) > communityMaxVoucherCodes {
		return communityInvalid("codePool", "Zu viele Codes im Pool.")
	}
	if v.CodePool != nil {
		cleaned := make([]string, 0, len(v.CodePool))
		for _, c := range v.CodePool {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if len(c) > communityMaxCodeLen || hasControlChar(c) {
				return communityInvalid("codePool", "Mindestens ein Code im Pool ist ungültig oder zu lang.")
			}
			cleaned = append(cleaned, c)
		}
		v.CodePool = cleaned
	}
	if isCreate {
		if v.CodeMode == domain.VoucherModeShared && v.SharedCode == "" {
			return communityInvalid("sharedCode", "Gib einen Gutschein-Code für den Modus shared an.")
		}
		if v.CodeMode == domain.VoucherModeUniquePool && len(v.CodePool) == 0 {
			return communityInvalid("codePool", "Gib mindestens einen Code für den Modus unique_pool an.")
		}
	}
	if v.MaxClaims < 0 {
		return communityInvalid("maxClaims", "maxClaims darf nicht negativ sein.")
	}
	if v.PerUserLimit < 0 {
		return communityInvalid("perUserLimit", "perUserLimit darf nicht negativ sein.")
	}
	if v.CooldownSeconds < 0 {
		return communityInvalid("cooldownSeconds", "cooldownSeconds darf nicht negativ sein.")
	}
	if v.StartsAt != nil && v.EndsAt != nil && v.EndsAt.Before(*v.StartsAt) {
		return communityInvalid("endsAt", "Das Enddatum darf nicht vor dem Startdatum liegen.")
	}
	return nil
}

func normalizeCommunityFAQ(f *domain.CommunityFAQ) error {
	f.Slug = strings.TrimSpace(f.Slug)
	if !communitySlugRe.MatchString(f.Slug) {
		return communityInvalid("slug", "Der Slug muss aus Kleinbuchstaben, Ziffern, Bindestrich oder Unterstrich bestehen (max. 64 Zeichen).")
	}
	f.Topic = strings.TrimSpace(f.Topic)
	if hasControlChar(f.Topic) {
		return communityInvalid("topic", "Das Thema ist ungültig.")
	}
	f.Question = strings.TrimSpace(f.Question)
	if f.Question == "" || utf8.RuneCountInString(f.Question) > communityMaxQuestionRunes {
		return communityInvalid("question", "Gib eine gültige Frage an (max. 500 Zeichen).")
	}
	f.Answer = strings.TrimSpace(f.Answer)
	if f.Answer == "" || utf8.RuneCountInString(f.Answer) > communityMaxAnswerRunes {
		return communityInvalid("answer", "Gib eine gültige Antwort an (max. 4000 Zeichen).")
	}
	f.ActionLabel = strings.TrimSpace(f.ActionLabel)
	actionURL, err := validateCommunityHTTPURL("actionUrl", f.ActionURL)
	if err != nil {
		return err
	}
	f.ActionURL = actionURL
	if len(f.Keywords) > communityMaxKeywords {
		return communityInvalid("keywords", "Es sind höchstens 50 Schlüsselwörter erlaubt.")
	}
	cleaned := make([]string, 0, len(f.Keywords))
	for _, kw := range f.Keywords {
		kw = strings.TrimSpace(kw)
		if kw == "" {
			continue
		}
		if utf8.RuneCountInString(kw) > communityMaxKeywordRunes || hasControlChar(kw) {
			return communityInvalid("keywords", "Mindestens ein Schlüsselwort ist ungültig oder zu lang.")
		}
		cleaned = append(cleaned, kw)
	}
	f.Keywords = cleaned
	return nil
}

func voucherAuditDetails(v domain.CommunityVoucher) map[string]any {
	// Never log raw voucher codes or code pools.
	return map[string]any{
		"slug":         v.Slug,
		"codeMode":     v.CodeMode,
		"poolSize":     len(v.CodePool),
		"maxClaims":    v.MaxClaims,
		"perUserLimit": v.PerUserLimit,
		"active":       v.Active,
	}
}

func faqAuditDetails(f domain.CommunityFAQ) map[string]any {
	return map[string]any{
		"slug":         f.Slug,
		"topic":        f.Topic,
		"priority":     f.Priority,
		"active":       f.Active,
		"keywordCount": len(f.Keywords),
	}
}

func (s *Server) communityOverview(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	overview, err := svc.Overview(r.Context())
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	if overview.RecentActivity == nil {
		overview.RecentActivity = []domain.CommunityInteractionLog{}
	}
	writeJSON(w, http.StatusOK, overview)
}

func (s *Server) listCommunityVouchers(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	activeOnly, err := parseCommunityBoolQuery(r, "activeOnly")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := svc.ListVouchers(r.Context(), activeOnly)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	if items == nil {
		items = []domain.CommunityVoucher{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) allowLocalVoucherMutation(w http.ResponseWriter, r *http.Request) bool {
	if s.opts.Settings != nil && !s.opts.Settings.Community().Backend.AllowLocalVouchers {
		writeErr(w, http.StatusForbidden, "forbidden", "Rabattcodes und Kampagnen werden ausschließlich über das Zenit-Hosting-Backend verwaltet.", nil)
		return false
	}
	return true
}

func (s *Server) createCommunityVoucher(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	if !s.allowLocalVoucherMutation(w, r) {
		return
	}
	var in domain.CommunityVoucher
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := normalizeCommunityVoucher(&in, true); err != nil {
		s.fail(w, r, err)
		return
	}
	in.ID = uuid.Nil
	in.ClaimedCount = 0

	created, err := svc.CreateVoucher(r.Context(), in)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityVoucherCreate, auditTargetCommunityVoucher, created.ID.String(),
		voucherAuditDetails(created))
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) updateCommunityVoucher(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	if !s.allowLocalVoucherMutation(w, r) {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.CommunityVoucher
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := normalizeCommunityVoucher(&in, false); err != nil {
		s.fail(w, r, err)
		return
	}
	in.ID = id

	updated, err := svc.UpdateVoucher(r.Context(), in)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityVoucherUpdate, auditTargetCommunityVoucher, updated.ID.String(),
		voucherAuditDetails(updated))
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteCommunityVoucher(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	if !s.allowLocalVoucherMutation(w, r) {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := svc.DeleteVoucher(r.Context(), id); err != nil {
		s.communityFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityVoucherDelete, auditTargetCommunityVoucher, id.String(),
		map[string]any{"deleted": true})
	noContent(w)
}

func (s *Server) listCommunityVoucherClaims(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := parseCommunityLimitQuery(r, communityDefaultClaimsLimit, communityMaxClaimsLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := svc.ListVoucherClaims(r.Context(), id, limit)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	if items == nil {
		items = []domain.CommunityVoucherClaim{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) listCommunityFAQs(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	activeOnly, err := parseCommunityBoolQuery(r, "activeOnly")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := svc.ListFAQs(r.Context(), activeOnly)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	if items == nil {
		items = []domain.CommunityFAQ{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) createCommunityFAQ(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	var in domain.CommunityFAQ
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := normalizeCommunityFAQ(&in); err != nil {
		s.fail(w, r, err)
		return
	}
	in.ID = uuid.Nil
	in.HitCount = 0

	created, err := svc.CreateFAQ(r.Context(), in)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityFAQCreate, auditTargetCommunityFAQ, created.ID.String(),
		faqAuditDetails(created))
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) updateCommunityFAQ(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in domain.CommunityFAQ
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := normalizeCommunityFAQ(&in); err != nil {
		s.fail(w, r, err)
		return
	}
	in.ID = id

	updated, err := svc.UpdateFAQ(r.Context(), in)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityFAQUpdate, auditTargetCommunityFAQ, updated.ID.String(),
		faqAuditDetails(updated))
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteCommunityFAQ(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := svc.DeleteFAQ(r.Context(), id); err != nil {
		s.communityFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityFAQDelete, auditTargetCommunityFAQ, id.String(),
		map[string]any{"deleted": true})
	noContent(w)
}

func (s *Server) listCommunityActivity(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	q := r.URL.Query()
	platform := strings.ToLower(strings.TrimSpace(q.Get("platform")))
	if len(platform) > communityMaxPlatformLen || hasControlChar(platform) {
		s.fail(w, r, communityInvalid("platform", "Ungültiger Plattformfilter."))
		return
	}
	kind := strings.TrimSpace(q.Get("kind"))
	if len(kind) > communityMaxKindLen || hasControlChar(kind) {
		s.fail(w, r, communityInvalid("kind", "Ungültiger Typfilter."))
		return
	}
	limit, err := parseCommunityLimitQuery(r, communityDefaultActivityLimit, communityMaxActivityLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := svc.ListActivity(r.Context(), platform, kind, limit)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	if items == nil {
		items = []domain.CommunityInteractionLog{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getCommunitySettings(w http.ResponseWriter, r *http.Request) {
	if s.requireCommunity(w, r) == nil {
		return
	}
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	cfg := s.opts.Settings.Community()
	version := 0
	doc, err := s.opts.Settings.Get(r.Context(), settings.KeyCommunity)
	if err == nil && doc != nil {
		version = doc.Version
		if len(doc.Data) > 0 && string(doc.Data) != "null" {
			var decoded settings.CommunityConfig
			if uerr := json.Unmarshal(doc.Data, &decoded); uerr == nil {
				cfg = decoded
			}
		}
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.communityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":    cfg,
		"version": version,
	})
}

func (s *Server) putCommunitySettings(w http.ResponseWriter, r *http.Request) {
	if s.requireCommunity(w, r) == nil {
		return
	}
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		Data    *settings.CommunityConfig `json:"data"`
		Version int                       `json:"version"`
		Comment string                    `json:"comment"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Data == nil {
		s.fail(w, r, communityInvalid("data", "Gib die Community-Einstellungen an."))
		return
	}
	if in.Version < 0 {
		s.fail(w, r, communityInvalid("version", "Die Versionsnummer muss >= 0 sein."))
		return
	}
	comment := strings.TrimSpace(in.Comment)
	if utf8.RuneCountInString(comment) > maxSettingsCommentRunes || hasControlChar(comment) {
		s.fail(w, r, communityInvalid("comment", "Der Kommentar ist ungültig oder zu lang."))
		return
	}
	if comment == "" {
		comment = "Community-Einstellungen aktualisiert"
	}
	expectedVersion := in.Version
	if expectedVersion == 0 {
		cur, err := s.opts.Settings.Get(r.Context(), settings.KeyCommunity)
		if err == nil && cur != nil {
			expectedVersion = cur.Version
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			s.communityFail(w, r, err)
			return
		}
	}
	raw, err := json.Marshal(in.Data)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved, err := s.opts.Settings.Save(r.Context(), settings.KeyCommunity, raw, expectedVersion, auth.Actor(r.Context()), comment)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	savedCfg := *in.Data
	if len(saved.Data) > 0 && string(saved.Data) != "null" {
		var decoded settings.CommunityConfig
		if err := json.Unmarshal(saved.Data, &decoded); err == nil {
			savedCfg = decoded
		}
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunitySettingsUpdate, auditTargetCommunitySettings, settings.KeyCommunity,
		map[string]any{
			"version":          saved.Version,
			"enabled":          savedCfg.Enabled,
			"discordEnabled":   savedCfg.Discord.Enabled,
			"instagramEnabled": savedCfg.Instagram.Enabled,
		})
	writeJSON(w, http.StatusOK, map[string]any{
		"data":    savedCfg,
		"version": saved.Version,
	})
}

func (s *Server) communityDiscordDMTest(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	var in struct {
		UserID  string `json:"userId"`
		Message string `json:"message"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	userID := strings.TrimSpace(in.UserID)
	if !isDiscordSnowflake(userID) {
		s.fail(w, r, communityInvalid("userId", "Gib eine gültige Discord-Benutzer-ID (Snowflake) an."))
		return
	}
	message := strings.TrimSpace(in.Message)
	if message == "" || utf8.RuneCountInString(message) > communityMaxTestMessageRunes {
		s.fail(w, r, communityInvalid("message", "Gib eine Testnachricht an (max. 2000 Zeichen)."))
		return
	}
	if !s.allowCommunityTest(w, r) {
		return
	}
	if err := svc.SendTestDM(r.Context(), userID, message); err != nil {
		s.communityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) communityDiscordReactTest(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	var in struct {
		ChannelID string   `json:"channelId"`
		MessageID string   `json:"messageId"`
		Emojis    []string `json:"emojis"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	channelID := strings.TrimSpace(in.ChannelID)
	if !isDiscordSnowflake(channelID) {
		s.fail(w, r, communityInvalid("channelId", "Gib eine gültige Discord-Kanal-ID (Snowflake) an."))
		return
	}
	messageID := strings.TrimSpace(in.MessageID)
	if !isDiscordSnowflake(messageID) {
		s.fail(w, r, communityInvalid("messageId", "Gib eine gültige Discord-Nachrichten-ID (Snowflake) an."))
		return
	}
	if len(in.Emojis) == 0 || len(in.Emojis) > communityMaxTestEmojis {
		s.fail(w, r, communityInvalid("emojis", "Gib zwischen 1 und 10 Emojis an."))
		return
	}
	emojis := make([]string, 0, len(in.Emojis))
	for _, raw := range in.Emojis {
		e := strings.TrimSpace(raw)
		if e == "" || utf8.RuneCountInString(e) > communityMaxEmojiRunes || hasControlChar(e) {
			s.fail(w, r, communityInvalid("emojis", "Mindestens ein Emoji ist ungültig."))
			return
		}
		emojis = append(emojis, e)
	}
	if !s.allowCommunityTest(w, r) {
		return
	}
	applied, err := svc.SendTestReactions(r.Context(), channelID, messageID, emojis)
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	if applied == nil {
		applied = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"applied": applied,
	})
}

func (s *Server) communityBackendStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	status, err := svc.BackendStatus(r.Context())
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	if s.vault != nil {
		if hasKey, kerr := s.vault.HasCommunityBackendKey(r.Context()); kerr == nil {
			status.HasAPIKey = hasKey
		}
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) putCommunityBackendKey(w http.ResponseWriter, r *http.Request) {
	if s.requireCommunity(w, r) == nil {
		return
	}
	if s.vault == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		APIKey string `json:"apiKey"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	key := strings.TrimSpace(in.APIKey)
	if utf8.RuneCountInString(key) > 512 || hasControlChar(key) {
		s.fail(w, r, communityInvalid("apiKey", "Der API-Key ist ungültig oder zu lang."))
		return
	}
	if err := s.vault.PutCommunityBackendKey(r.Context(), key); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityBackendKeySet, auditTargetCommunityBackend, "api_key",
		map[string]any{"configured": key != ""})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hasApiKey": key != ""})
}

func (s *Server) testCommunityBackend(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	if !s.allowCommunityTest(w, r) {
		return
	}
	res, err := svc.TestBackendConnection(r.Context())
	if err != nil {
		s.communityFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) syncCommunityBackend(w http.ResponseWriter, r *http.Request) {
	svc := s.requireCommunity(w, r)
	if svc == nil {
		return
	}
	if !s.allowCommunityTest(w, r) {
		return
	}
	res, err := svc.SyncBackendCampaigns(r.Context())
	if err != nil {
		s.log.Warn("community backend sync failed", "err", err)
		writeJSON(w, http.StatusBadGateway, res)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionCommunityBackendSync, auditTargetCommunityBackend, "campaigns",
		map[string]any{"campaignsSynced": res.CampaignsSynced, "utmCampaignsSynced": res.UTMCampaignsSynced})
	writeJSON(w, http.StatusOK, res)
}
