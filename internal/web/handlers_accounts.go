package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// listPlatforms answers GET /api/platforms. With ?accountId= the entry of
// that account's platform carries the account-specific capabilities (e.g.
// the character limit of a Mastodon instance).
func (s *Server) listPlatforms(w http.ResponseWriter, r *http.Request) {
	id, err := queryUUID(r, "accountId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if id == nil {
		writeJSON(w, http.StatusOK, s.opts.Registry.Info())
		return
	}
	stored, err := s.st.GetPlatformAccount(r.Context(), *id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.fail(w, r, invalid("accountId", "Dieses Konto gibt es nicht."))
			return
		}
		s.fail(w, r, err)
		return
	}
	// Only the non-secret settings are needed for the limits.
	acc := &publish.Account{ID: stored.ID, Platform: stored.Platform, DisplayName: stored.DisplayName, Settings: stored.Settings}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.opts.Registry.InfoFor(ctx, acc))
}

func (s *Server) oauthPlatform(r *http.Request) (string, error) {
	p := r.PathValue("platform")
	if _, ok := s.opts.Registry.OAuth(p); !ok {
		return "", newError(http.StatusNotFound, "not_found", "Diese Plattform wird nicht per OAuth verbunden.")
	}
	return p, nil
}

func (s *Server) getOAuthClient(w http.ResponseWriter, r *http.Request) {
	p, err := s.oauthPlatform(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c, err := s.vault.OAuthClient(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clientId": c.ClientID, "configured": c.ClientID != "" && c.ClientSecret != "",
		"redirectUri": s.redirectURI(p)})
}

func (s *Server) putOAuthClient(w http.ResponseWriter, r *http.Request) {
	p, err := s.oauthPlatform(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		ClientID     string  `json:"clientId"`
		ClientSecret *string `json:"clientSecret"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	cur, err := s.vault.OAuthClient(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	c := OAuthClient{ClientID: strings.TrimSpace(in.ClientID), ClientSecret: cur.ClientSecret}
	if in.ClientSecret != nil {
		c.ClientSecret = strings.TrimSpace(*in.ClientSecret)
	}
	if c.ClientID == "" {
		s.fail(w, r, invalid("clientId", "Gib die Client-ID ein."))
		return
	}
	if err := s.vault.SetOAuthClient(r.Context(), p, c); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionOAuthClientUpdate, audit.TargetPlatform, p, map[string]any{"secretChanged": in.ClientSecret != nil})
	writeJSON(w, http.StatusOK, map[string]any{"clientId": c.ClientID, "configured": c.ClientSecret != "", "redirectUri": s.redirectURI(p)})
}

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListPlatformAccounts(r.Context(), r.URL.Query().Get("platform"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func validObject(raw json.RawMessage) bool {
	var m map[string]json.RawMessage
	return len(raw) > 0 && json.Unmarshal(raw, &m) == nil && m != nil
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Platform    string          `json:"platform"`
		DisplayName string          `json:"displayName"`
		Settings    json.RawMessage `json:"settings"`
		Credentials json.RawMessage `json:"credentials"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	conn, ok := s.opts.Registry.Get(in.Platform)
	if !ok {
		s.fail(w, r, invalid("platform", "Diese Plattform gibt es nicht."))
		return
	}
	authKind := conn.Capabilities().Auth
	if authKind == publish.AuthOAuth {
		s.fail(w, r, invalid("platform", "Diese Plattform wird per OAuth verbunden."))
		return
	}
	name := strings.TrimSpace(in.DisplayName)
	appPassword, isAppPassword := conn.(publish.AppPasswordConnector)
	isAppPassword = isAppPassword && authKind == publish.AuthAppPassword
	if (name == "" && !isAppPassword) || len([]rune(name)) > 200 {
		s.fail(w, r, invalid("displayName", "Gib einen Namen mit höchstens 200 Zeichen ein."))
		return
	}
	if len(in.Settings) == 0 || string(in.Settings) == "null" {
		in.Settings = json.RawMessage(`{}`)
	}
	if !validObject(in.Settings) {
		s.fail(w, r, invalid("settings", "Die Einstellungen müssen ein JSON-Objekt sein."))
		return
	}
	if !validObject(in.Credentials) {
		s.fail(w, r, invalid("credentials", "Gib die Zugangsdaten an."))
		return
	}
	if isAppPassword {
		s.createAppPasswordAccount(w, r, appPassword, name, in.Settings, in.Credentials)
		return
	}
	if in.Platform == domain.PlatformDiscord {
		var c discord.Credentials
		_ = json.Unmarshal(in.Credentials, &c)
		if strings.EqualFold(strings.TrimSpace(c.Mode), discord.ModeBot) {
			var st discord.Settings
			_ = json.Unmarshal(in.Settings, &st)
			if !isDiscordSnowflake(strings.TrimSpace(st.GuildID)) {
				s.fail(w, r, invalid("settings.guildId", "Gib eine gültige Discord-Server-ID (nur Ziffern) an."))
				return
			}
			if !isDiscordSnowflake(strings.TrimSpace(st.ChannelID)) {
				s.fail(w, r, invalid("settings.channelId", "Gib eine gültige Discord-Kanal-ID (nur Ziffern) an."))
				return
			}
			botToken := strings.TrimSpace(c.BotToken)
			if botToken != "" && (len(botToken) > maxMediaSecretLen || hasControlChar(botToken)) {
				s.fail(w, r, invalid("credentials.botToken", "Gib einen gültigen Bot-Token ein."))
				return
			}
			if botToken == "" {
				hasBot, err := s.vault.HasDiscordBot(r.Context())
				if err != nil {
					s.fail(w, r, err)
					return
				}
				if !hasBot {
					s.fail(w, r, invalid("credentials.botToken", "Hinterlege zuerst einen zentralen Discord-Bot oder gib einen Bot-Token an."))
					return
				}
				globalToken, err := s.vault.GlobalBotToken(r.Context())
				if err != nil {
					s.fail(w, r, err)
					return
				}
				if globalToken == "" {
					s.fail(w, r, invalid("credentials.botToken", "Hinterlege zuerst einen zentralen Discord-Bot oder gib einen Bot-Token an."))
					return
				}
			}
		} else {
			if msg := s.checkWebhook(c.WebhookURL); msg != "" {
				s.fail(w, r, invalid("credentials.webhookUrl", msg))
				return
			}
		}
	}
	acc := &domain.PlatformAccount{Platform: in.Platform, DisplayName: name, Settings: in.Settings}
	if err := s.vault.CreateAccount(r.Context(), acc, in.Credentials); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAccountCreate, audit.TargetAccount, acc.ID.String(),
		map[string]any{"platform": acc.Platform, "displayName": acc.DisplayName})
	writeJSON(w, http.StatusCreated, acc)
}

// createAppPasswordAccount connects an account from identifier + app
// password (Bluesky): the connector logs in once to verify them, and only
// the credentials it returns (session tokens and, for re-login, the app
// password) are stored, encrypted. Nothing secret is returned.
func (s *Server) createAppPasswordAccount(w http.ResponseWriter, r *http.Request, conn publish.AppPasswordConnector,
	name string, settings, credentials json.RawMessage) {
	var in struct {
		Identifier  string `json:"identifier"`
		AppPassword string `json:"appPassword"`
	}
	_ = json.Unmarshal(credentials, &in)
	if strings.TrimSpace(in.Identifier) == "" {
		s.fail(w, r, invalid("credentials.identifier", "Gib den Handle des Kontos an."))
		return
	}
	if strings.TrimSpace(in.AppPassword) == "" {
		s.fail(w, r, invalid("credentials.appPassword", "Gib ein App-Passwort an."))
		return
	}
	settings = aliasSetting(settings, "service", "serviceUrl")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := conn.Connect(ctx, settings, in.Identifier, in.AppPassword)
	if err != nil {
		var pe *publish.Error
		if !errors.As(err, &pe) {
			s.fail(w, r, err)
			return
		}
		s.log.Info("app password connect failed", "platform", conn.Platform(), "code", pe.Code)
		msg := publish.Redact(pe.Message, in.AppPassword)
		switch {
		case pe.Code == publish.CodeAuth:
			writeErr(w, http.StatusUnprocessableEntity, "connect_failed", msg,
				[]Detail{{Path: "credentials.appPassword", Message: msg}})
		case pe.Kind == publish.KindTransient:
			writeErr(w, http.StatusBadGateway, "upstream_unavailable", msg, nil)
		default:
			writeErr(w, http.StatusUnprocessableEntity, "connect_failed", msg, nil)
		}
		return
	}
	if name == "" {
		name = res.DisplayName
	}
	if name == "" {
		name = conn.Platform()
	}
	if len(res.Settings) == 0 {
		res.Settings = settings
	}
	acc := &domain.PlatformAccount{Platform: conn.Platform(), DisplayName: name, Settings: res.Settings,
		TokenExpiresAt: res.ExpiresAt}
	if err := s.vault.CreateAccount(r.Context(), acc, res.Credentials); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAccountCreate, audit.TargetAccount, acc.ID.String(),
		map[string]any{"platform": acc.Platform, "displayName": acc.DisplayName, "method": string(publish.AuthAppPassword)})
	writeJSON(w, http.StatusCreated, acc)
}

// aliasSetting renames the settings key from to the key to unless to is
// already set. settings must be a JSON object.
func aliasSetting(settings json.RawMessage, from, to string) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(settings, &m) != nil {
		return settings
	}
	v, ok := m[from]
	if !ok {
		return settings
	}
	delete(m, from)
	if _, set := m[to]; !set {
		m[to] = v
	}
	out, err := json.Marshal(m)
	if err != nil {
		return settings
	}
	return out
}

// checkWebhook validates a Discord webhook URL and returns a UI-safe
// problem description ("" when the URL is fine).
func (s *Server) checkWebhook(raw string) string {
	if s.opts.AllowAnyWebhookHost {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return "Die Webhook-Adresse ist ungültig."
		}
		return ""
	}
	if err := discord.ValidateWebhookURL(raw); err != nil {
		return publishMessage(err)
	}
	return ""
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	acc, err := s.st.GetPlatformAccount(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Drafts keep a deleted account as NULL, and NULL means "any account
	// of the platform": scheduled posts would silently go out on another
	// account. Disconnecting is refused until they are unscheduled.
	// Approved (and failed) drafts of the account lose their approval: it
	// covered this account, and scheduling them later must not pick another
	// one without a new review. The drafts are locked, so a draft cannot be
	// scheduled between the check and the deletion.
	err = s.st.WithTx(r.Context(), func(q *store.Store) error {
		drafts, err := q.LockDraftsByAccount(r.Context(), id)
		if err != nil {
			return err
		}
		// Checked up front so the drafts are not touched in vain; a
		// publication added meanwhile still fails the delete (RESTRICT),
		// which maps to the same answer below.
		used, err := q.AccountHasPublications(r.Context(), id)
		if err != nil {
			return err
		}
		if used {
			return errAccountHasPublications
		}
		for _, d := range drafts {
			if d.Status == domain.DraftScheduled || d.Status == domain.DraftPublishing {
				return errAccountScheduled
			}
		}
		rv := s.review.WithStore(q)
		for _, d := range drafts {
			if d.Status != domain.DraftApproved && d.Status != domain.DraftFailed {
				continue
			}
			if _, err := rv.Edit(r.Context(), d.ID, review.EditInput{ClearAccount: true, Comment: accountRemovedComment},
				auth.Actor(r.Context())); err != nil {
				return err
			}
		}
		return q.DeletePlatformAccount(r.Context(), id)
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			// The only restricting reference is publication.account_id.
			err = errAccountHasPublications
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAccountDelete, audit.TargetAccount, id.String(),
		map[string]any{"platform": acc.Platform, "displayName": acc.DisplayName})
	noContent(w)
}

// errAccountScheduled answers disconnecting an account with drafts that are
// scheduled or being published.
var errAccountScheduled = newError(http.StatusConflict, "account_scheduled",
	"Für dieses Konto sind noch Posts geplant. Nimm sie zuerst aus der Planung, dann trenne das Konto.")

// errAccountHasPublications answers disconnecting an account that published
// posts went out on. The publications keep the account for their statistics
// (links, metrics), so it cannot be deleted; there is no deactivation of a
// single account.
var errAccountHasPublications = newError(http.StatusConflict, "account_has_publications",
	"Über dieses Konto wurden schon Beiträge veröffentlicht. Es bleibt für die Statistik dieser Beiträge erhalten und kann deshalb nicht getrennt werden. Plane neue Beiträge einfach mit einem anderen Konto.")

// accountRemovedComment is the review comment on drafts whose approval is
// withdrawn because their account was disconnected.
const accountRemovedComment = "Das Konto wurde getrennt. Wähle ein Konto und gib den Entwurf erneut frei."

func (s *Server) testAccount(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	stored, err := s.st.GetPlatformAccount(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ok, msg, status := s.runAccountTest(r.Context(), stored)
	details := map[string]any{"platform": stored.Platform, "ok": ok}
	if status != "" {
		details["status"] = status
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAccountTest, audit.TargetAccount, id.String(), details)
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "message": msg})
}

// runAccountTest checks the stored credentials with the platform's
// connection test and updates the account status. status is the new
// status when it changed, else "".
func (s *Server) runAccountTest(ctx context.Context, stored *domain.PlatformAccount) (ok bool, msg, status string) {
	conn, found := s.opts.Registry.Get(stored.Platform)
	if !found {
		return false, "Für diese Plattform ist kein Connector verfügbar.", ""
	}
	tester, can := conn.(publish.ConnectionTester)
	if !can {
		return true, "Diese Plattform bietet keinen Verbindungstest. Die Zugangsdaten sind gespeichert.", ""
	}
	acc, err := s.vault.Account(stored)
	if err != nil {
		return false, publishMessage(err), ""
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	msg, err = tester.TestConnection(tctx, acc)
	if err != nil {
		if publish.ErrorCode(err) == publish.CodeAuth {
			_ = s.st.SetPlatformAccountStatus(ctx, stored.ID, AccountExpired)
			status = AccountExpired
		}
		return false, publishMessage(err), status
	}
	if stored.Status != AccountConnected {
		_ = s.st.SetPlatformAccountStatus(ctx, stored.ID, AccountConnected)
		status = AccountConnected
	}
	return true, msg, status
}

func publishMessage(err error) string {
	var pe *publish.Error
	if errors.As(err, &pe) && pe.Message != "" {
		return publish.Redact(pe.Message)
	}
	return "Die Verbindung konnte nicht geprüft werden."
}

// --- OAuth --------------------------------------------------------------------

func (s *Server) redirectURI(platform string) string {
	return s.opts.PublicURL + "/api/oauth/" + platform + "/callback"
}

func (s *Server) oauthKey(state string) string {
	return s.opts.Prefix + "oauth:state:" + crypto.HashToken(state)
}

// pendingOAuth is kept in Redis between start and callback.
type pendingOAuth struct {
	Platform          string          `json:"platform"`
	DisplayName       string          `json:"displayName"`
	Settings          json.RawMessage `json:"settings,omitempty"`
	Pending           *crypto.Sealed  `json:"pending,omitempty"`
	Mode              string          `json:"mode,omitempty"`
	AutoConnectSingle bool            `json:"autoConnectSingle,omitempty"`
	Actor             string          `json:"actor"`
	SessionID         string          `json:"sessionId"`
	UserID            string          `json:"userId"`
}

func (s *Server) oauthStart(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	conn, ok := s.opts.Registry.OAuth(platform)
	if !ok {
		s.fail(w, r, newError(http.StatusNotFound, "not_found", "Diese Plattform wird nicht per OAuth verbunden."))
		return
	}
	if s.opts.PublicURL == "" {
		s.fail(w, r, newError(http.StatusServiceUnavailable, "unavailable", "ZENITCAST_PUBLIC_URL ist nicht gesetzt."))
		return
	}
	var in struct {
		DisplayName string          `json:"displayName"`
		Settings    json.RawMessage `json:"settings"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in.Settings) == 0 || string(in.Settings) == "null" {
		in.Settings = json.RawMessage(`{}`)
	}
	if !validObject(in.Settings) {
		s.fail(w, r, invalid("settings", "Die Einstellungen müssen ein JSON-Objekt sein."))
		return
	}
	displayName := strings.TrimSpace(in.DisplayName)
	if utf8.RuneCountInString(displayName) > 200 || hasControlChar(displayName) {
		s.fail(w, r, invalid("displayName", "Der Anzeigename darf höchstens 200 Zeichen lang sein."))
		return
	}
	state, err := crypto.RandomToken(32)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	begin, err := conn.BeginOAuth(ctx, in.Settings, s.redirectURI(platform), state)
	if err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) {
			writeErr(w, http.StatusUnprocessableEntity, "oauth_failed", publish.Redact(pe.Message), nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	p := pendingOAuth{Platform: platform, DisplayName: displayName, Settings: begin.Settings,
		Actor: auth.Actor(r.Context())}
	if pr, ok := auth.PrincipalFrom(r.Context()); ok {
		p.SessionID = pr.SessionID.String()
		p.UserID = pr.User.ID.String()
	}
	if len(p.Settings) == 0 {
		p.Settings = in.Settings
	}
	if len(begin.Pending) > 0 {
		sealed, err := s.opts.Keyring.Seal(begin.Pending, []byte("oauth:"+state))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		p.Pending = &sealed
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
	writeJSON(w, http.StatusOK, map[string]string{"authorizeUrl": begin.AuthorizeURL})
}

func (s *Server) oauthRedirect(w http.ResponseWriter, r *http.Request, query string) {
	http.Redirect(w, r, s.opts.PublicURL+"/accounts?"+query, http.StatusSeeOther)
}

// oauthProviderMessage maps the error code a platform sends to the OAuth
// callback onto a German hint. Only known codes are mapped; the provider's
// own text is never shown.
func oauthProviderMessage(code, redirectURI string) string {
	switch code {
	case "access_denied", "user_denied":
		return "Du hast den Zugriff nicht erlaubt."
	case "unauthorized_scope_error", "invalid_scope":
		return "Deiner App fehlt eine Berechtigung bzw. ein Produkt (siehe Anleitung der Plattform)."
	case "redirect_uri_mismatch":
		return "Die Redirect-URL in deiner App stimmt nicht mit " + redirectURI + " überein."
	}
	return "Die Plattform hat die Anmeldung abgelehnt."
}

// truncateRunes shortens s to at most n runes (n >= 1), the last of them
// "…" when s was cut.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

var oauthConsumeScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	platform := r.PathValue("platform")
	q := r.URL.Query()
	fail := func(msg string) {
		s.oauthRedirect(w, r, "error="+url.QueryEscape(msg))
	}
	state := q.Get("state")
	if state == "" {
		fail("Die Anmeldung ist ungültig oder abgelaufen.")
		return
	}
	key := s.oauthKey(state)
	raw, err := s.opts.Redis.Get(r.Context(), key).Bytes()
	if err != nil {
		fail("Die Anmeldung ist ungültig oder abgelaufen.")
		return
	}
	var p pendingOAuth
	if err := json.Unmarshal(raw, &p); err != nil || p.Platform != platform {
		fail("Die Anmeldung ist ungültig oder abgelaufen.")
		return
	}
	pr, ok := auth.PrincipalFrom(r.Context())
	if !ok || !pr.HasRole(domain.RoleAdmin) ||
		p.SessionID == "" || !crypto.Equal(pr.SessionID.String(), p.SessionID) ||
		p.UserID == "" || !crypto.Equal(pr.User.ID.String(), p.UserID) {
		fail("Die Anmeldung gehört nicht zu dieser Sitzung.")
		return
	}
	deleted, err := oauthConsumeScript.Run(r.Context(), s.opts.Redis, []string{key}, raw).Int64()
	if err != nil || deleted != 1 {
		fail("Die Anmeldung ist ungültig oder abgelaufen.")
		return
	}
	if e := q.Get("error"); e != "" {
		desc := q.Get("error_description")
		if desc == "" {
			desc = q.Get("error_reason")
		}
		s.log.Warn("oauth provider error", "platform", platform, "error", truncateRunes(e, 64),
			"description", truncateRunes(desc, 200))
		fail(oauthProviderMessage(e, s.redirectURI(platform)))
		return
	}
	code := q.Get("code")
	if code == "" {
		fail("Die Plattform hat keinen Anmeldecode geliefert.")
		return
	}
	conn, ok := s.opts.Registry.OAuth(platform)
	if !ok {
		fail("Diese Plattform wird nicht per OAuth verbunden.")
		return
	}
	if platform == domain.PlatformMeta && p.Mode == metaOAuthModeDiscover {
		s.handleMetaDiscoverCallback(w, r, conn, p, code)
		return
	}
	var pending json.RawMessage
	if p.Pending != nil {
		pt, err := s.opts.Keyring.Open(*p.Pending, []byte("oauth:"+state))
		if err != nil {
			fail("Die Anmeldung ist ungültig oder abgelaufen.")
			return
		}
		pending = pt
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := conn.CompleteOAuth(ctx, p.Settings, pending, s.redirectURI(platform), code)
	if err != nil {
		s.log.Warn("oauth completion failed", "platform", platform, "err", publish.Redact(err.Error(), code))
		fail(publishMessage(err))
		return
	}
	name := p.DisplayName
	if name == "" {
		name = res.DisplayName
	}
	if name == "" {
		name = platform
	}
	settings := res.Settings
	if len(settings) == 0 {
		settings = p.Settings
	}
	acc := &domain.PlatformAccount{ID: uuid.New(), Platform: platform, DisplayName: name, Settings: settings,
		TokenExpiresAt: res.ExpiresAt}
	if err := s.vault.CreateAccount(r.Context(), acc, res.Credentials); err != nil {
		s.log.Error("store oauth account", "platform", platform, "err", publish.Redact(err.Error(), code))
		fail("Das Konto konnte nicht gespeichert werden.")
		return
	}
	_ = s.opts.Audit.Log(r.Context(), p.Actor, audit.ActionAccountCreate, audit.TargetAccount, acc.ID.String(),
		map[string]any{"platform": platform, "displayName": name, "method": "oauth"})
	s.oauthRedirect(w, r, "connected="+url.QueryEscape(platform))
}

// --- campaigns ----------------------------------------------------------------

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type campaignInput struct {
	Slug        *string      `json:"slug"`
	Name        *string      `json:"name"`
	Description *string      `json:"description"`
	StartsAt    optionalTime `json:"startsAt"`
	EndsAt      optionalTime `json:"endsAt"`
	Active      *bool        `json:"active"`
	ID          *string      `json:"id"` // ignored
}

// optionalTime distinguishes an absent field, null and a value.
type optionalTime struct {
	Set   bool
	Value *time.Time
}

func (o *optionalTime) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" || string(b) == `""` {
		o.Value = nil
		return nil
	}
	var t time.Time
	if err := json.Unmarshal(b, &t); err != nil {
		return err
	}
	t = t.UTC()
	o.Value = &t
	return nil
}

func applyCampaign(c *domain.Campaign, in campaignInput) error {
	if in.Slug != nil {
		c.Slug = strings.TrimSpace(*in.Slug)
	}
	if !slugRe.MatchString(c.Slug) {
		return invalid("slug", "Der Slug besteht aus Kleinbuchstaben, Ziffern, - und _ (höchstens 64 Zeichen).")
	}
	if in.Name != nil {
		c.Name = strings.TrimSpace(*in.Name)
	}
	if c.Name == "" || len([]rune(c.Name)) > 200 {
		return invalid("name", "Gib einen Namen mit höchstens 200 Zeichen ein.")
	}
	if in.Description != nil {
		c.Description = *in.Description
	}
	if in.StartsAt.Set {
		c.StartsAt = in.StartsAt.Value
	}
	if in.EndsAt.Set {
		c.EndsAt = in.EndsAt.Value
	}
	if c.StartsAt != nil && c.EndsAt != nil && c.EndsAt.Before(*c.StartsAt) {
		return invalid("endsAt", "Das Ende liegt vor dem Beginn.")
	}
	if in.Active != nil {
		c.Active = *in.Active
	}
	return nil
}

func (s *Server) listCampaigns(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListCampaigns(r.Context(), r.URL.Query().Get("active") == "true")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createCampaign(w http.ResponseWriter, r *http.Request) {
	var in campaignInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	c := &domain.Campaign{Active: true}
	if err := applyCampaign(c, in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.CreateCampaign(r.Context(), c); err != nil {
		if errors.Is(err, store.ErrConflict) {
			s.fail(w, r, &apiError{status: http.StatusConflict, code: "conflict", message: "Diesen Slug gibt es schon.",
				details: []Detail{{Path: "slug", Message: "Diesen Slug gibt es schon."}}})
			return
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionCampaignCreate, audit.TargetCampaign, c.ID.String(),
		map[string]any{"slug": c.Slug, "name": c.Name, "active": c.Active})
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) updateCampaign(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in campaignInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	// Lock the campaign row, check the slug against drafts with links and
	// write it in one transaction: draft generation takes a key-share lock
	// on the campaign, so no draft with the old slug can appear in between.
	var c *domain.Campaign
	err = s.st.WithTx(r.Context(), func(q *store.Store) error {
		cur, err := q.GetCampaignForUpdate(r.Context(), id)
		if err != nil {
			return err
		}
		oldSlug := cur.Slug
		if err := applyCampaign(cur, in); err != nil {
			return err
		}
		if err := checkSlugChange(r.Context(), q, cur, oldSlug); err != nil {
			return err
		}
		if err := q.UpdateCampaign(r.Context(), cur); err != nil {
			return err
		}
		c = cur
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			s.fail(w, r, &apiError{status: http.StatusConflict, code: "conflict", message: "Diesen Slug gibt es schon.",
				details: []Detail{{Path: "slug", Message: "Diesen Slug gibt es schon."}}})
			return
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionCampaignUpdate, audit.TargetCampaign, c.ID.String(),
		campaignChanges(c, in))
	writeJSON(w, http.StatusOK, c)
}

// campaignChanges lists the fields a PATCH sent, with their new values.
func campaignChanges(c *domain.Campaign, in campaignInput) map[string]any {
	ch := map[string]any{}
	if in.Slug != nil {
		ch["slug"] = c.Slug
	}
	if in.Name != nil {
		ch["name"] = c.Name
	}
	if in.Description != nil {
		ch["description"] = "changed"
	}
	if in.StartsAt.Set {
		ch["startsAt"] = c.StartsAt
	}
	if in.EndsAt.Set {
		ch["endsAt"] = c.EndsAt
	}
	if in.Active != nil {
		ch["active"] = c.Active
	}
	return ch
}

func (s *Server) deleteCampaign(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.DeleteCampaign(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, http.StatusConflict, "conflict", "Die Kampagne wird noch verwendet. Deaktiviere sie stattdessen.", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionCampaignDelete, audit.TargetCampaign, id.String(), nil)
	noContent(w)
}

func (s *Server) campaignReport(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit", store.DefaultReportPosts, store.MaxReportPosts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	offset, err := queryInt(r, "offset", 0, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rep, err := s.st.CampaignReportPage(r.Context(), id, limit, offset)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// --- dashboard ----------------------------------------------------------------

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := s.now()
	counts, err := s.st.DashboardCounts(ctx, now)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	next, err := s.st.ListScheduleEntries(ctx, store.ScheduleFilter{From: now.Add(-time.Hour),
		Statuses: []domain.ScheduleStatus{domain.SchedulePlanned, domain.ScheduleDue}, Limit: 5})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	adapters, err := s.adapterViews(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recent, err := s.st.RecentPublications(ctx, 10)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	setup, err := s.st.DashboardSetupCounts(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	workerAlive := false
	if s.opts.Queue != nil {
		workerAlive, _ = s.opts.Queue.WorkerAlive(ctx)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pendingReview":      counts.PendingReview,
		"scheduledNext":      next,
		"failed":             counts.Failed,
		"adapters":           adapters,
		"recentPublications": recent,
		"newIdeas":           counts.NewIdeas,
		"scheduled":          counts.Scheduled,
		"failedEntries":      counts.FailedEntries,
		"publishedLastWeek":  counts.PublishedLastWeek,
		"runningJobs":        counts.RunningJobs,
		"failedJobs":         counts.FailedJobs,
		"workerAlive":        workerAlive,
		"accountsConnected":  setup.AccountsConnected,
		"sources":            setup.Sources,
	})
}
