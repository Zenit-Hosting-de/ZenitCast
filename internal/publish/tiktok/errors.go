package tiktok

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// tiktokTransport rewrites TikTok v2 nested {"error":{"code":...,"message":...}}
// HTTP 4xx/5xx error bodies so publish.HTTP classifies them accurately and
// shows clear German messages.
type tiktokTransport struct {
	base http.RoundTripper
}

func newHTTP(o publish.HTTPOptions) *publish.HTTP {
	base := o.Transport
	if base == nil {
		base = publish.NewTransport(o)
	}
	o.Transport = tiktokTransport{base: base}
	return publish.NewHTTP(o)
}

func (t tiktokTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp.StatusCode < 400 {
		return resp, err
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if rerr != nil {
		return resp, nil
	}
	var env struct {
		Error *apiError `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil || env.Error == nil || env.Error.isOK() {
		return resp, nil
	}
	mapped := mapAPIError(*env.Error, resp.StatusCode)
	if pe, ok := mapped.(*publish.Error); ok {
		status := resp.StatusCode
		switch pe.Code {
		case publish.CodeRateLimit:
			status = http.StatusTooManyRequests
		case publish.CodeAuth:
			if status != http.StatusUnauthorized && status != http.StatusForbidden {
				status = http.StatusUnauthorized
			}
		case publish.CodeServer:
			if status < 500 {
				status = http.StatusServiceUnavailable
			}
		case publish.CodeRejected:
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				status = http.StatusBadRequest
			}
		}
		if status != resp.StatusCode {
			resp.StatusCode = status
			resp.Status = fmt.Sprintf("%d %s", status, http.StatusText(status))
		}
		nb, _ := json.Marshal(map[string]string{"error": pe.Message})
		resp.Body = io.NopCloser(bytes.NewReader(nb))
		resp.ContentLength = int64(len(nb))
		resp.Header.Del("Content-Length")
	}
	return resp, nil
}

// apiError is the error object returned inside every TikTok Open API v2 JSON response.
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	LogID   string `json:"log_id"`
}

func (e apiError) isOK() bool {
	c := strings.TrimSpace(strings.ToLower(e.Code))
	return c == "" || c == "ok"
}

// mapAPIError translates a TikTok API error envelope into a classified *publish.Error
// with a clear German UI message.
func mapAPIError(e apiError, status int, secrets ...string) error {
	if e.isOK() {
		return nil
	}
	code := strings.TrimSpace(strings.ToLower(e.Code))
	detail := publish.Redact(strings.TrimSpace(e.Message), secrets...)

	appendDetail := func(base string) string {
		if detail != "" {
			return strings.TrimSuffix(base, ".") + " (" + detail + ")."
		}
		return base
	}

	switch code {
	case "access_token_invalid", "invalid_grant", "unauthorized", "invalid_client":
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeAuth,
			Status:  status,
			Message: "TikTok: Zugriffstoken ist ungültig oder abgelaufen. Verbinde das Konto neu.",
		}
	case "scope_not_authorized", "scope_permission_missed":
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeAuth,
			Status:  status,
			Message: "TikTok: Fehlende Berechtigung (Scope). Verbinde das Konto neu und erteile alle erforderlichen Freigaben.",
		}
	case "rate_limit_exceeded", "spam_risk_too_many_posts", "spam_risk_too_many_pending_share":
		return &publish.Error{
			Kind:    publish.KindTransient,
			Code:    publish.CodeRateLimit,
			Status:  http.StatusTooManyRequests,
			Message: "TikTok: Rate-Limit erreicht. Bitte versuche es später erneut.",
		}
	case "spam_risk_user_banned_from_posting", "reached_active_user_cap", "spam_risk_detected":
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeRejected,
			Status:  status,
			Message: appendDetail("TikTok hat den Beitrag aus Spam- oder Richtliniengründen blockiert."),
		}
	case "unaudited_client_can_only_post_to_private_accounts":
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeRejected,
			Status:  status,
			Message: "TikTok: Ungeprüfte Apps dürfen nur privat (SELF_ONLY) veröffentlichen. Stelle die Sichtbarkeit auf „SELF_ONLY“ um oder schließe das TikTok-App-Audit ab.",
		}
	case "privacy_level_option_mismatch", "invalid_privacy_level":
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeRejected,
			Status:  status,
			Message: "TikTok: Die gewählte Privatsphäre-Einstellung ist für dieses Konto nicht zulässig.",
		}
	case "url_ownership_unverified":
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeRejected,
			Status:  status,
			Message: "TikTok: Die Domain der Medien-URL ist in der TikTok-App nicht verifiziert (URL-Ownership). Verifiziere die Domain im TikTok Developer Portal oder nutze FILE_UPLOAD.",
		}
	case "file_format_check_failed", "invalid_file_upload", "picture_size_check_failed",
		"video_duration_check_failed", "video_frame_rate_check_failed", "video_resolution_check_failed",
		"invalid_params", "invalid_param":
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeRejected,
			Status:  status,
			Message: appendDetail("TikTok: Ungültiges Medienformat oder fehlerhafte Parameter."),
		}
	case "internal_error", "service_unavailable":
		return &publish.Error{
			Kind:    publish.KindTransient,
			Code:    publish.CodeServer,
			Status:  http.StatusServiceUnavailable,
			Message: "TikTok: Vorübergehender Serverfehler. Der Versuch wird wiederholt.",
		}
	}

	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return &publish.Error{
			Kind:    publish.KindPermanent,
			Code:    publish.CodeAuth,
			Status:  status,
			Message: "TikTok: Zugriff verweigert. Verbinde das Konto neu.",
		}
	}
	if status == http.StatusTooManyRequests {
		return &publish.Error{
			Kind:    publish.KindTransient,
			Code:    publish.CodeRateLimit,
			Status:  status,
			Message: "TikTok: Rate-Limit erreicht. Bitte versuche es später erneut.",
		}
	}
	if status >= 500 {
		return &publish.Error{
			Kind:    publish.KindTransient,
			Code:    publish.CodeServer,
			Status:  status,
			Message: "TikTok: Serverfehler. Der Versuch wird wiederholt.",
		}
	}
	return &publish.Error{
		Kind:    publish.KindPermanent,
		Code:    publish.CodeRejected,
		Status:  status,
		Message: appendDetail("TikTok hat die Anfrage abgelehnt (" + code + ")."),
	}
}

// mapFailReason translates a TikTok publish status fail_reason into a clear
// German *publish.Error.
func mapFailReason(reason string) error {
	r := strings.TrimSpace(strings.ToLower(reason))
	switch r {
	case "file_format_check_failed":
		return publish.Permanent(publish.CodeRejected, "TikTok konnte die Mediendatei nicht verarbeiten: nicht unterstütztes Dateiformat.", nil)
	case "duration_check_failed", "video_duration_check_failed":
		return publish.Permanent(publish.CodeRejected, "TikTok hat das Video abgelehnt: Videodauer außerhalb des erlaubten Bereichs.", nil)
	case "frame_rate_check_failed", "video_frame_rate_check_failed":
		return publish.Permanent(publish.CodeRejected, "TikTok hat das Video abgelehnt: Bildwiederholrate nicht unterstützt.", nil)
	case "picture_size_check_failed", "video_resolution_check_failed":
		return publish.Permanent(publish.CodeRejected, "TikTok hat die Medien abgelehnt: Auflösung oder Dateigröße nicht zulässig.", nil)
	case "video_pull_failed", "photo_pull_failed":
		return publish.Permanent(publish.CodeRejected, "TikTok konnte die Medien nicht von der angegebenen URL abrufen.", nil)
	case "auth_removed":
		return publish.Permanent(publish.CodeAuth, "TikTok: Die App-Berechtigung wurde widerrufen. Verbinde das Konto neu.", nil)
	case "spam_risk_detected", "spam_risk_user_banned_from_posting":
		return publish.Permanent(publish.CodeRejected, "TikTok hat die Veröffentlichung aus Spam- oder Richtliniengründen blockiert.", nil)
	case "privacy_level_option_mismatch":
		return publish.Permanent(publish.CodeRejected, "TikTok: Die gewählte Privatsphäre-Einstellung ist nicht zulässig.", nil)
	case "publish_cancelled":
		return publish.Permanent(publish.CodeRejected, "Die Veröffentlichung auf TikTok wurde abgebrochen.", nil)
	case "internal":
		return publish.Transient(publish.CodeServer, "TikTok: Interner Verarbeitungsfehler bei der Veröffentlichung.", nil)
	case "":
		return publish.Permanent(publish.CodeRejected, "TikTok konnte den Beitrag nicht veröffentlichen.", nil)
	default:
		return publish.Permanent(publish.CodeRejected, "TikTok konnte den Beitrag nicht veröffentlichen ("+publish.Redact(r)+").", nil)
	}
}
