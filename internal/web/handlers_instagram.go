package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	_ "golang.org/x/image/webp"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	metaOAuthModeDiscover   = "discover"
	metaDiscoveryTTL        = 15 * time.Minute
	metaDiscoveryAADPrefix  = "meta-discovery:"
	metaMaxDiscoveryTokLen  = 256
	metaMaxConnectItems     = 50
	metaDiscoverTimeout     = 30 * time.Second
	publicMediaRatePerMin   = 120
	publicMediaBurst        = 40
	publicMediaCacheControl = "private, max-age=300"
	maxMetaImageURLLen      = 2048
	maxPublicImageDim       = 8192
	maxPublicImagePixels    = int64(40_000_000)
	maxTranscodeConcurrency = 4
	publicJPEGQuality       = 92
)

var transcodeSem = make(chan struct{}, maxTranscodeConcurrency)

// metaDiscoverConnector is implemented by *meta.Connector (and fakes in tests).
type metaDiscoverConnector interface {
	AuthorizeURLWithOptions(clientID, redirectURI, state string, rerequest bool) string
	DiscoverPages(ctx context.Context, redirectURI, code string) ([]meta.Page, error)
}

var _ metaDiscoverConnector = (*meta.Connector)(nil)

type instagramConnectedSummaryDTO struct {
	ID                string `json:"id"`
	DisplayName       string `json:"displayName"`
	Target            string `json:"target"`
	PageID            string `json:"pageId"`
	PageName          string `json:"pageName,omitempty"`
	InstagramUserID   string `json:"instagramUserId,omitempty"`
	InstagramUsername string `json:"instagramUsername,omitempty"`
	ImageURL          string `json:"imageUrl,omitempty"`
	Status            string `json:"status"`
}

type instagramOneClickStatusDTO struct {
	AppConfigured           bool                           `json:"appConfigured"`
	AppID                   string                         `json:"appId,omitempty"`
	RedirectURI             string                         `json:"redirectUri,omitempty"`
	PublicMediaReady        bool                           `json:"publicMediaReady"`
	PublicURL               string                         `json:"publicUrl,omitempty"`
	ConnectedInstagramCount int                            `json:"connectedInstagramCount"`
	ConnectedFacebookCount  int                            `json:"connectedFacebookCount"`
	Accounts                []instagramConnectedSummaryDTO `json:"accounts"`
}

type instagramDiscoverPageDTO struct {
	PageID                    string `json:"pageId"`
	PageName                  string `json:"pageName"`
	HasInstagram              bool   `json:"hasInstagram"`
	InstagramUserID           string `json:"instagramUserId,omitempty"`
	InstagramUsername         string `json:"instagramUsername,omitempty"`
	InstagramName             string `json:"instagramName,omitempty"`
	ProfilePictureURL         string `json:"profilePictureUrl,omitempty"`
	FollowersCount            int    `json:"followersCount,omitempty"`
	MediaCount                int    `json:"mediaCount,omitempty"`
	AlreadyConnectedInstagram bool   `json:"alreadyConnectedInstagram"`
	AlreadyConnectedPage      bool   `json:"alreadyConnectedPage"`
}

type instagramDiscoverySessionDTO struct {
	ExpiresAt string                     `json:"expiresAt"`
	Pages     []instagramDiscoverPageDTO `json:"pages"`
}

type instagramConnectItemInput struct {
	PageID      string `json:"pageId"`
	Target      string `json:"target"`
	DisplayName string `json:"displayName"`
	ImageURL    string `json:"imageUrl"`
}

type instagramSkippedItemDTO struct {
	PageID string `json:"pageId"`
	Target string `json:"target"`
	Reason string `json:"reason"`
}

type instagramConnectResultDTO struct {
	Accounts []*domain.PlatformAccount `json:"accounts"`
	Skipped  []instagramSkippedItemDTO `json:"skipped"`
}

type sealedMetaDiscovery struct {
	Pages     []meta.Page `json:"pages"`
	Actor     string      `json:"actor"`
	SessionID string      `json:"sessionId"`
	UserID    string      `json:"userId"`
	ExpiresAt time.Time   `json:"expiresAt"`
}

func (s *Server) allowPublicMedia(w http.ResponseWriter, r *http.Request) bool {
	s.publicMediaLimitOnce.Do(func() {
		s.publicMediaLimiter = newMediaLimiter(publicMediaRatePerMin, publicMediaBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.publicMediaLimiter)
}

func (s *Server) metaPublicBaseURL() string {
	return strings.TrimRight(strings.TrimSpace(s.opts.PublicURL), "/")
}

func (s *Server) publicMediaReady() bool {
	if s.opts.Keyring == nil {
		return false
	}
	base := s.metaPublicBaseURL()
	if base == "" {
		return false
	}
	u, err := url.Parse(base)
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

func (s *Server) metaDiscoveryKey(token string) string {
	return s.opts.Prefix + "meta:discovery:" + crypto.HashToken(token)
}

func metaTargetValue(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), meta.TargetInstagram) {
		return meta.TargetInstagram
	}
	return meta.TargetPage
}

func hasUsableInstagram(p meta.Page) bool {
	return strings.TrimSpace(p.ID) != "" &&
		p.AccessToken != "" &&
		p.InstagramBusinessAccount != nil &&
		strings.TrimSpace(p.InstagramBusinessAccount.ID) != ""
}

func normalizeMetaImageURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > maxMetaImageURLLen {
		return "", errors.New("die Bild-URL ist zu lang")
	}
	if hasControlChar(trimmed) {
		return "", errors.New("die Bild-URL darf keine Steuerzeichen enthalten")
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil {
		return "", errors.New("die Bild-URL muss mit https:// beginnen")
	}
	return trimmed, nil
}

func connectedMetaIndex(accounts []domain.PlatformAccount) (igByPage, pageByPage map[string]bool) {
	igByPage = make(map[string]bool)
	pageByPage = make(map[string]bool)
	for _, acc := range accounts {
		var st meta.Settings
		if len(acc.Settings) > 0 {
			_ = json.Unmarshal(acc.Settings, &st)
		}
		pageID := strings.TrimSpace(st.PageID)
		if pageID == "" {
			continue
		}
		if metaTargetValue(st.Target) == meta.TargetInstagram {
			igByPage[pageID] = true
		} else {
			pageByPage[pageID] = true
		}
	}
	return igByPage, pageByPage
}

func metaDisplayNameForPage(page meta.Page, target, override string) string {
	if name := strings.TrimSpace(override); name != "" {
		return name
	}
	if target == meta.TargetInstagram && page.InstagramBusinessAccount != nil {
		if u := strings.TrimSpace(page.InstagramBusinessAccount.Username); u != "" {
			return "@" + strings.TrimPrefix(u, "@")
		}
		if n := strings.TrimSpace(page.InstagramBusinessAccount.Name); n != "" {
			return n
		}
		if n := strings.TrimSpace(page.Name); n != "" {
			return n
		}
		return strings.TrimSpace(page.InstagramBusinessAccount.ID)
	}
	if n := strings.TrimSpace(page.Name); n != "" {
		return n
	}
	return strings.TrimSpace(page.ID)
}

func (s *Server) createMetaAccountFromPage(
	ctx context.Context,
	page meta.Page,
	target, displayNameOverride, imageURL string,
	allPages []meta.Page,
	actor string,
) (*domain.PlatformAccount, error) {
	st := meta.Settings{
		Target:   target,
		PageID:   strings.TrimSpace(page.ID),
		PageName: strings.TrimSpace(page.Name),
		ImageURL: imageURL,
	}
	if target == meta.TargetInstagram && page.InstagramBusinessAccount != nil {
		st.InstagramUserID = strings.TrimSpace(page.InstagramBusinessAccount.ID)
		st.InstagramUsername = strings.TrimPrefix(strings.TrimSpace(page.InstagramBusinessAccount.Username), "@")
	}
	refs := make([]meta.PageRef, 0, len(allPages))
	for _, p := range allPages {
		ref := meta.PageRef{
			ID:   strings.TrimSpace(p.ID),
			Name: strings.TrimSpace(p.Name),
		}
		if p.InstagramBusinessAccount != nil {
			ref.InstagramUsername = strings.TrimPrefix(strings.TrimSpace(p.InstagramBusinessAccount.Username), "@")
		}
		refs = append(refs, ref)
	}
	if len(refs) > 0 {
		st.AvailablePages = refs
	}
	stJSON, err := json.Marshal(st)
	if err != nil {
		return nil, err
	}
	credsJSON, err := json.Marshal(meta.Credentials{PageAccessToken: page.AccessToken})
	if err != nil {
		return nil, err
	}
	acc := &domain.PlatformAccount{
		ID:          uuid.New(),
		Platform:    domain.PlatformMeta,
		DisplayName: metaDisplayNameForPage(page, target, displayNameOverride),
		Settings:    stJSON,
	}
	if err := s.vault.CreateAccount(ctx, acc, credsJSON); err != nil {
		return nil, err
	}
	_ = s.opts.Audit.Log(ctx, actor, audit.ActionAccountCreate, audit.TargetAccount, acc.ID.String(), map[string]any{
		"platform":    domain.PlatformMeta,
		"target":      target,
		"pageId":      st.PageID,
		"displayName": acc.DisplayName,
		"method":      "oauth_discover",
	})
	return acc, nil
}

func (s *Server) metaInstagramStatus(w http.ResponseWriter, r *http.Request) {
	client, err := s.vault.OAuthClient(r.Context(), domain.PlatformMeta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	accounts, err := s.st.ListPlatformAccounts(r.Context(), domain.PlatformMeta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	base := s.metaPublicBaseURL()
	out := instagramOneClickStatusDTO{
		AppConfigured:    client.ClientID != "" && client.ClientSecret != "",
		AppID:            client.ClientID,
		PublicMediaReady: s.publicMediaReady(),
		PublicURL:        base,
		Accounts:         make([]instagramConnectedSummaryDTO, 0, len(accounts)),
	}
	if base != "" {
		out.RedirectURI = s.redirectURI(domain.PlatformMeta)
	}
	for _, acc := range accounts {
		var st meta.Settings
		if len(acc.Settings) > 0 {
			_ = json.Unmarshal(acc.Settings, &st)
		}
		target := metaTargetValue(st.Target)
		if target == meta.TargetInstagram {
			out.ConnectedInstagramCount++
		} else {
			out.ConnectedFacebookCount++
		}
		out.Accounts = append(out.Accounts, instagramConnectedSummaryDTO{
			ID:                acc.ID.String(),
			DisplayName:       acc.DisplayName,
			Target:            target,
			PageID:            st.PageID,
			PageName:          st.PageName,
			InstagramUserID:   st.InstagramUserID,
			InstagramUsername: st.InstagramUsername,
			ImageURL:          st.ImageURL,
			Status:            acc.Status,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) metaInstagramDiscoverStart(w http.ResponseWriter, r *http.Request) {
	if s.metaPublicBaseURL() == "" {
		s.fail(w, r, newError(http.StatusServiceUnavailable, "unavailable", "ZENITCAST_PUBLIC_URL ist nicht gesetzt."))
		return
	}
	var in struct {
		AutoConnectSingle bool `json:"autoConnectSingle"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	conn, ok := s.opts.Registry.OAuth(domain.PlatformMeta)
	if !ok {
		s.fail(w, r, newError(http.StatusNotFound, "not_found", "Meta OAuth ist auf dieser Instanz nicht verfügbar."))
		return
	}
	mc, ok := conn.(metaDiscoverConnector)
	if !ok {
		s.fail(w, r, newError(http.StatusServiceUnavailable, "unavailable", "Der Meta-Connector unterstützt keine 1-Klick-Erkennung."))
		return
	}
	client, err := s.vault.OAuthClient(r.Context(), domain.PlatformMeta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if client.ClientID == "" || client.ClientSecret == "" {
		writeErr(w, http.StatusUnprocessableEntity, "not_configured", "Hinterlege zuerst die Meta App-ID und das App-Secret.", nil)
		return
	}
	state, err := crypto.RandomToken(32)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	p := pendingOAuth{
		Platform:          domain.PlatformMeta,
		Mode:              metaOAuthModeDiscover,
		AutoConnectSingle: in.AutoConnectSingle,
		Actor:             auth.Actor(r.Context()),
	}
	if pr, ok := auth.PrincipalFrom(r.Context()); ok {
		p.SessionID = pr.SessionID.String()
		p.UserID = pr.User.ID.String()
	}
	raw, err := json.Marshal(p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.opts.Redis.Set(r.Context(), s.oauthKey(state), raw, OAuthStateTTL).Err(); err != nil {
		s.fail(w, r, err)
		return
	}
	authURL := mc.AuthorizeURLWithOptions(client.ClientID, s.redirectURI(domain.PlatformMeta), state, true)
	writeJSON(w, http.StatusOK, map[string]string{"authorizeUrl": authURL})
}

func (s *Server) handleMetaDiscoverCallback(w http.ResponseWriter, r *http.Request, conn publish.OAuthConnector, p pendingOAuth, code string) {
	fail := func(msg string) {
		s.oauthRedirect(w, r, "error="+url.QueryEscape(msg))
	}
	mc, ok := conn.(metaDiscoverConnector)
	if !ok {
		fail("Der Meta-Connector unterstützt keine 1-Klick-Erkennung.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), metaDiscoverTimeout)
	defer cancel()
	pages, err := mc.DiscoverPages(ctx, s.redirectURI(domain.PlatformMeta), code)
	if err != nil {
		s.log.Warn("meta discover failed", "err", publish.Redact(err.Error(), code))
		fail(publishMessage(err))
		return
	}
	if p.AutoConnectSingle {
		existing, err := s.st.ListPlatformAccounts(r.Context(), domain.PlatformMeta)
		if err != nil {
			s.log.Error("list meta accounts during discover callback", "err", err)
			fail("Die bestehenden Konten konnten nicht geprüft werden.")
			return
		}
		connectedIG, _ := connectedMetaIndex(existing)
		var candidates []meta.Page
		for _, pg := range pages {
			if hasUsableInstagram(pg) && !connectedIG[strings.TrimSpace(pg.ID)] {
				candidates = append(candidates, pg)
			}
		}
		if len(candidates) == 1 {
			acc, err := s.createMetaAccountFromPage(r.Context(), candidates[0], meta.TargetInstagram, "", "", pages, p.Actor)
			if err != nil {
				s.log.Error("auto-connect meta instagram account", "err", publish.Redact(err.Error(), code))
				fail("Das Instagram-Konto konnte nicht gespeichert werden.")
				return
			}
			s.oauthRedirect(w, r, "connected=instagram&account="+url.QueryEscape(acc.ID.String()))
			return
		}
	}

	token, err := crypto.RandomToken(32)
	if err != nil {
		s.log.Error("generate meta discovery token", "err", err)
		fail("Die Discovery-Sitzung konnte nicht angelegt werden.")
		return
	}
	payload := sealedMetaDiscovery{
		Pages:     pages,
		Actor:     p.Actor,
		SessionID: p.SessionID,
		UserID:    p.UserID,
		ExpiresAt: s.now().Add(metaDiscoveryTTL),
	}
	sealed, err := s.opts.Keyring.SealJSON(payload, []byte(metaDiscoveryAADPrefix+token))
	if err != nil {
		s.log.Error("seal meta discovery payload", "err", err)
		fail("Die Discovery-Sitzung konnte nicht verschlüsselt werden.")
		return
	}
	raw, err := json.Marshal(sealed)
	if err != nil {
		s.log.Error("marshal sealed meta discovery", "err", err)
		fail("Die Discovery-Sitzung konnte nicht gespeichert werden.")
		return
	}
	if err := s.opts.Redis.Set(r.Context(), s.metaDiscoveryKey(token), raw, metaDiscoveryTTL).Err(); err != nil {
		s.log.Error("store meta discovery payload", "err", err)
		fail("Die Discovery-Sitzung konnte nicht gespeichert werden.")
		return
	}
	s.oauthRedirect(w, r, "igDiscovery="+url.QueryEscape(token))
}

func (s *Server) loadMetaDiscovery(ctx context.Context, r *http.Request, token string) (*sealedMetaDiscovery, error) {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > metaMaxDiscoveryTokLen {
		return nil, newError(http.StatusNotFound, "not_found", "Die Discovery-Sitzung ist abgelaufen oder ungültig.")
	}
	raw, err := s.opts.Redis.Get(ctx, s.metaDiscoveryKey(token)).Bytes()
	if err != nil {
		return nil, newError(http.StatusNotFound, "not_found", "Die Discovery-Sitzung ist abgelaufen oder ungültig.")
	}
	var sealed crypto.Sealed
	if err := json.Unmarshal(raw, &sealed); err != nil {
		return nil, newError(http.StatusNotFound, "not_found", "Die Discovery-Sitzung ist abgelaufen oder ungültig.")
	}
	var payload sealedMetaDiscovery
	if err := s.opts.Keyring.OpenJSON(sealed, []byte(metaDiscoveryAADPrefix+token), &payload); err != nil {
		return nil, newError(http.StatusNotFound, "not_found", "Die Discovery-Sitzung ist abgelaufen oder ungültig.")
	}
	if !payload.ExpiresAt.IsZero() && !s.now().Before(payload.ExpiresAt) {
		return nil, newError(http.StatusNotFound, "not_found", "Die Discovery-Sitzung ist abgelaufen oder ungültig.")
	}
	pr, ok := auth.PrincipalFrom(r.Context())
	if !ok || payload.SessionID == "" || payload.UserID == "" ||
		!crypto.Equal(pr.SessionID.String(), payload.SessionID) ||
		!crypto.Equal(pr.User.ID.String(), payload.UserID) {
		return nil, newError(http.StatusForbidden, "forbidden", "Diese Discovery-Sitzung gehört nicht zu deiner Sitzung.")
	}
	return &payload, nil
}

func (s *Server) metaInstagramDiscoverGet(w http.ResponseWriter, r *http.Request) {
	payload, err := s.loadMetaDiscovery(r.Context(), r, r.PathValue("token"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	existing, err := s.st.ListPlatformAccounts(r.Context(), domain.PlatformMeta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	connectedIG, connectedPage := connectedMetaIndex(existing)
	pages := make([]instagramDiscoverPageDTO, 0, len(payload.Pages))
	for _, pg := range payload.Pages {
		pageID := strings.TrimSpace(pg.ID)
		dto := instagramDiscoverPageDTO{
			PageID:                    pageID,
			PageName:                  strings.TrimSpace(pg.Name),
			HasInstagram:              hasUsableInstagram(pg),
			AlreadyConnectedInstagram: connectedIG[pageID],
			AlreadyConnectedPage:      connectedPage[pageID],
		}
		if pg.InstagramBusinessAccount != nil && strings.TrimSpace(pg.InstagramBusinessAccount.ID) != "" {
			dto.InstagramUserID = strings.TrimSpace(pg.InstagramBusinessAccount.ID)
			dto.InstagramUsername = strings.TrimPrefix(strings.TrimSpace(pg.InstagramBusinessAccount.Username), "@")
			dto.InstagramName = strings.TrimSpace(pg.InstagramBusinessAccount.Name)
			dto.ProfilePictureURL = strings.TrimSpace(pg.InstagramBusinessAccount.ProfilePictureURL)
			dto.FollowersCount = pg.InstagramBusinessAccount.FollowersCount
			dto.MediaCount = pg.InstagramBusinessAccount.MediaCount
		}
		pages = append(pages, dto)
	}
	writeJSON(w, http.StatusOK, instagramDiscoverySessionDTO{
		ExpiresAt: payload.ExpiresAt.UTC().Format(time.RFC3339),
		Pages:     pages,
	})
}

func (s *Server) metaInstagramConnect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DiscoveryToken string                      `json:"discoveryToken"`
		Items          []instagramConnectItemInput `json:"items"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in.Items) == 0 || len(in.Items) > metaMaxConnectItems {
		s.fail(w, r, invalid("items", "Wähle zwischen 1 und 50 Konten aus."))
		return
	}
	type cleanItem struct {
		pageID      string
		target      string
		displayName string
		imageURL    string
	}
	cleaned := make([]cleanItem, 0, len(in.Items))
	for _, it := range in.Items {
		target := strings.ToLower(strings.TrimSpace(it.Target))
		if target != meta.TargetInstagram && target != meta.TargetPage {
			s.fail(w, r, invalid("items.target", "Ziel muss „instagram“ oder „page“ sein."))
			return
		}
		displayName := strings.TrimSpace(it.DisplayName)
		if utf8.RuneCountInString(displayName) > 200 || hasControlChar(displayName) {
			s.fail(w, r, invalid("items.displayName", "Der Anzeigename darf höchstens 200 Zeichen lang sein."))
			return
		}
		imgURL, err := normalizeMetaImageURL(it.ImageURL)
		if err != nil {
			s.fail(w, r, invalid("items.imageUrl", "Die Bild-URL muss leer sein oder mit https:// beginnen."))
			return
		}
		cleaned = append(cleaned, cleanItem{
			pageID:      strings.TrimSpace(it.PageID),
			target:      target,
			displayName: displayName,
			imageURL:    imgURL,
		})
	}

	payload, err := s.loadMetaDiscovery(r.Context(), r, in.DiscoveryToken)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	existing, err := s.st.ListPlatformAccounts(r.Context(), domain.PlatformMeta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	connectedIG, connectedPage := connectedMetaIndex(existing)
	pageByID := make(map[string]meta.Page, len(payload.Pages))
	for _, pg := range payload.Pages {
		if id := strings.TrimSpace(pg.ID); id != "" {
			pageByID[id] = pg
		}
	}

	actor := auth.Actor(r.Context())
	res := instagramConnectResultDTO{
		Accounts: make([]*domain.PlatformAccount, 0, len(cleaned)),
		Skipped:  make([]instagramSkippedItemDTO, 0),
	}
	for _, it := range cleaned {
		pg, ok := pageByID[it.pageID]
		if !ok || it.pageID == "" {
			res.Skipped = append(res.Skipped, instagramSkippedItemDTO{
				PageID: it.pageID,
				Target: it.target,
				Reason: "Seite wurde in dieser Discovery-Sitzung nicht gefunden.",
			})
			continue
		}
		if pg.AccessToken == "" {
			res.Skipped = append(res.Skipped, instagramSkippedItemDTO{
				PageID: it.pageID,
				Target: it.target,
				Reason: "Für diese Seite liegt kein Zugriffstoken vor.",
			})
			continue
		}
		if it.target == meta.TargetInstagram {
			if !hasUsableInstagram(pg) {
				res.Skipped = append(res.Skipped, instagramSkippedItemDTO{
					PageID: it.pageID,
					Target: it.target,
					Reason: "Mit dieser Seite ist kein Instagram-Business-Konto verknüpft.",
				})
				continue
			}
			if connectedIG[it.pageID] {
				res.Skipped = append(res.Skipped, instagramSkippedItemDTO{
					PageID: it.pageID,
					Target: it.target,
					Reason: "Dieses Instagram-Konto ist bereits verbunden.",
				})
				continue
			}
		} else if connectedPage[it.pageID] {
			res.Skipped = append(res.Skipped, instagramSkippedItemDTO{
				PageID: it.pageID,
				Target: it.target,
				Reason: "Diese Facebook-Seite ist bereits verbunden.",
			})
			continue
		}
		acc, err := s.createMetaAccountFromPage(r.Context(), pg, it.target, it.displayName, it.imageURL, payload.Pages, actor)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if it.target == meta.TargetInstagram {
			connectedIG[it.pageID] = true
		} else {
			connectedPage[it.pageID] = true
		}
		res.Accounts = append(res.Accounts, acc)
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) patchMetaAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		DisplayName *string `json:"displayName"`
		ImageURL    *string `json:"imageUrl"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	acc, err := s.st.GetPlatformAccount(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if acc.Platform != domain.PlatformMeta {
		s.fail(w, r, newError(http.StatusNotFound, "not_found", "Dieses Konto ist kein Meta-Konto."))
		return
	}
	var st meta.Settings
	if len(acc.Settings) > 0 {
		if err := json.Unmarshal(acc.Settings, &st); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if in.DisplayName != nil {
		name := strings.TrimSpace(*in.DisplayName)
		if name == "" {
			s.fail(w, r, invalid("displayName", "Der Anzeigename darf nicht leer sein."))
			return
		}
		if utf8.RuneCountInString(name) > 200 || hasControlChar(name) {
			s.fail(w, r, invalid("displayName", "Der Anzeigename darf höchstens 200 Zeichen lang sein."))
			return
		}
		acc.DisplayName = name
	}
	if in.ImageURL != nil {
		imgURL, err := normalizeMetaImageURL(*in.ImageURL)
		if err != nil {
			s.fail(w, r, invalid("imageUrl", "Die Bild-URL muss leer sein oder mit https:// beginnen."))
			return
		}
		st.ImageURL = imgURL
	}
	settingsJSON, err := json.Marshal(st)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	acc.Settings = settingsJSON
	if err := s.st.UpdatePlatformAccount(r.Context(), acc); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionAccountSettingsUpdate, audit.TargetAccount, acc.ID.String(), map[string]any{
		"platform":    acc.Platform,
		"target":      metaTargetValue(st.Target),
		"displayName": acc.DisplayName,
		"hasImageUrl": st.ImageURL != "",
	})
	writeJSON(w, http.StatusOK, acc)
}

func normalizeMediaMIME(raw string) string {
	mime := strings.TrimSpace(raw)
	if idx := strings.IndexByte(mime, ';'); idx >= 0 {
		mime = strings.TrimSpace(mime[:idx])
	}
	return strings.ToLower(mime)
}

var errImageBomb = errors.New("image dimensions exceed limit")

func transcodeToJPEG(rs io.ReadSeeker) ([]byte, error) {
	return transcodeToJPEGContext(context.Background(), rs)
}

func transcodeToJPEGContext(ctx context.Context, rs io.ReadSeeker) ([]byte, error) {
	select {
	case transcodeSem <- struct{}{}:
		defer func() { <-transcodeSem }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	cfg, _, err := image.DecodeConfig(rs)
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxPublicImageDim || cfg.Height > maxPublicImageDim ||
		int64(cfg.Width)*int64(cfg.Height) > maxPublicImagePixels {
		return nil, errImageBomb
	}
	if _, err := rs.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(rs)
	if err != nil {
		return nil, err
	}
	bounds := src.Bounds()
	dst := image.NewRGBA(bounds)
	draw.Draw(dst, bounds, image.White, image.Point{}, draw.Src)
	draw.Draw(dst, bounds, src, bounds.Min, draw.Over)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: publicJPEGQuality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (s *Server) servePublicMedia(w http.ResponseWriter, r *http.Request) {
	if !s.allowPublicMedia(w, r) {
		return
	}
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	format := q.Get("fmt")
	expRaw := q.Get("exp")
	sig := q.Get("sig")
	if (format != "orig" && format != "jpeg") || expRaw == "" || sig == "" {
		writeErr(w, http.StatusForbidden, "forbidden", "Ungültiger oder abgelaufener Medien-Link.", nil)
		return
	}
	expUnix, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil || !s.opts.Keyring.VerifyMediaToken(id.String(), format, expUnix, sig, s.now()) {
		writeErr(w, http.StatusForbidden, "forbidden", "Ungültiger oder abgelaufener Medien-Link.", nil)
		return
	}
	asset, rs, fi, err := svc.OpenAsset(r.Context(), id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not_found", "Die Mediendatei ist nicht mehr verfügbar.", nil)
			return
		}
		s.mediaFail(w, r, err)
		return
	}
	defer rs.Close()

	if asset.Status != domain.MediaStatusReady {
		writeErr(w, http.StatusNotFound, "not_found", "Die Mediendatei ist nicht verfügbar.", nil)
		return
	}
	baseMIME := normalizeMediaMIME(asset.MIMEType)
	if !strings.HasPrefix(baseMIME, "image/") && !strings.HasPrefix(baseMIME, "video/") {
		writeErr(w, http.StatusNotFound, "not_found", "Die Mediendatei ist nicht verfügbar.", nil)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", publicMediaCacheControl)

	sha := strings.TrimSpace(asset.SHA256)
	modTime := asset.UpdatedAt
	if fi != nil && !fi.ModTime().IsZero() {
		modTime = fi.ModTime()
	}

	if format == "jpeg" {
		switch baseMIME {
		case "image/png", "image/gif", "image/webp":
			if sha != "" {
				w.Header().Set("ETag", `"`+sha+`-jpeg"`)
			}
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Type", "image/jpeg")
				w.WriteHeader(http.StatusOK)
				return
			}
			data, err := transcodeToJPEGContext(r.Context(), rs)
			if err != nil {
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					return
				}
				if errors.Is(err, errImageBomb) {
					writeErr(w, http.StatusUnprocessableEntity, "image_too_large", "Das Bild überschreitet die zulässige Größe.", nil)
					return
				}
				writeErr(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Das Bild konnte nicht nach JPEG konvertiert werden.", nil)
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
			return
		case "image/jpeg":
			if sha != "" {
				w.Header().Set("ETag", `"`+sha+`"`)
			}
			w.Header().Set("Content-Type", "image/jpeg")
			http.ServeContent(w, r, filepath.Base(asset.ID.String()+".jpg"), modTime, rs)
			return
		default:
			writeErr(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Dieses Format kann nicht als JPEG ausgeliefert werden.", nil)
			return
		}
	}

	if sha != "" {
		w.Header().Set("ETag", `"`+sha+`"`)
	}
	w.Header().Set("Content-Type", baseMIME)
	ext := media.ExtensionForMIME(baseMIME)
	http.ServeContent(w, r, filepath.Base(asset.ID.String()+ext), modTime, rs)
}
