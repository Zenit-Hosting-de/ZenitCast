package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brandstyle"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

const (
	styleImportRatePerMin = 10
	styleImportBurst      = 3
	styleImportTimeout    = 90 * time.Second

	auditActionBrandStyleImport       = "media.style.import"
	auditActionBrandStyleUpdate       = "media.style.update"
	auditActionBrandStylePresetSave   = "media.style.preset.save"
	auditActionBrandStylePresetDelete = "media.style.preset.delete"
	auditActionMediaSettingsUpdate    = "media.settings.update"
	auditTargetBrandStyle             = "media_style"
	auditTargetMediaSettings          = "media_settings"

	defaultStyleImportLimit      = 12
	maxStyleImportLimit          = 25
	maxManualCaptions            = 25
	maxManualCaptionRunes        = 4000
	maxStyleNotesRunes           = 2000
	maxSettingsCommentRunes      = 500
	maxBrandStylePresets         = 25
	maxBrandStylePresetNameRunes = 120
	maxBrandStylePresetDescRunes = 500
	maxStyleImagesMultipartBytes = int64(brandstyle.MaxUploadImages*brandstyle.MaxUploadImageBytes + (2 << 20))
)

var (
	presetIDRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	styleHexColorRe = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	styleHashtagRe  = regexp.MustCompile(`^#?[\p{L}\p{N}_]+$`)
	styleUploadSem  = make(chan struct{}, 2)
)

func validateBrandStyleProfile(p *domain.BrandStyleProfile) error {
	if p == nil {
		return invalid("profile", "Gib das zu speichernde Stil-Profil an.")
	}
	if utf8.RuneCountInString(p.VisualStyle) > 2000 || hasControlChar(p.VisualStyle) {
		return invalid("profile.visualStyle", "Der Bildstil ist ungültig oder zu lang (max. 2000 Zeichen).")
	}
	if ar := strings.TrimSpace(p.PreferredAspectRatio); ar != "" && !validAspectRatios[ar] {
		return invalid("profile.preferredAspectRatio", "Ungültiges Seitenverhältnis.")
	}
	if len(p.ColorPalette) > 12 {
		return invalid("profile.colorPalette", "Es sind höchstens 12 Palettenfarben erlaubt.")
	}
	for _, c := range p.ColorPalette {
		if !styleHexColorRe.MatchString(strings.TrimSpace(c)) {
			return invalid("profile.colorPalette", "Alle Palettenfarben müssen das Format #RRGGBB haben.")
		}
	}
	if p.ColorRoles != nil {
		for _, c := range []string{p.ColorRoles.Background, p.ColorRoles.Surface, p.ColorRoles.Accent, p.ColorRoles.Text} {
			if trimmed := strings.TrimSpace(c); trimmed != "" && !styleHexColorRe.MatchString(trimmed) {
				return invalid("profile.colorRoles", "Alle Farbrollen müssen das Format #RRGGBB haben oder leer sein.")
			}
		}
	}
	if len(p.SignatureHashtags) > 30 {
		return invalid("profile.signatureHashtags", "Es sind höchstens 30 Hashtags erlaubt.")
	}
	for _, tag := range p.SignatureHashtags {
		if !styleHashtagRe.MatchString(strings.TrimSpace(tag)) {
			return invalid("profile.signatureHashtags", "Hashtags dürfen nur Buchstaben, Ziffern und Unterstriche enthalten.")
		}
	}
	if len(p.DoRules) > 20 || len(p.DontRules) > 20 {
		return invalid("profile.doRules", "Es sind höchstens 20 Do-/Don't-Regeln erlaubt.")
	}
	for _, r := range append(append([]string(nil), p.DoRules...), p.DontRules...) {
		if utf8.RuneCountInString(r) > 500 || hasControlChar(r) {
			return invalid("profile.doRules", "Eine Stilregel ist ungültig oder zu lang (max. 500 Zeichen).")
		}
	}
	if len(p.VisualElements) > 12 {
		return invalid("profile.visualElements", "Es sind höchstens 12 visuelle Elemente erlaubt.")
	}
	if utf8.RuneCountInString(p.ImagePromptGuide) > 2000 || utf8.RuneCountInString(p.VideoPromptGuide) > 2000 {
		return invalid("profile.imagePromptGuide", "Prompt-Leitfäden dürfen höchstens 2000 Zeichen lang sein.")
	}
	return nil
}

var validAspectRatios = map[string]bool{
	"1:1":  true,
	"4:5":  true,
	"4:3":  true,
	"3:4":  true,
	"16:9": true,
	"9:16": true,
}

func (s *Server) allowStyleImport(w http.ResponseWriter, r *http.Request) bool {
	s.styleImportLimitOnce.Do(func() {
		s.styleImportLimiter = newMediaLimiter(styleImportRatePerMin, styleImportBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.styleImportLimiter)
}

func (s *Server) hasVaultStore() bool {
	return s.vault != nil && s.vault.st != nil
}

func (s *Server) metaOAuthRedirectURI() string {
	base := strings.TrimRight(strings.TrimSpace(s.opts.PublicURL), "/")
	if base == "" {
		return ""
	}
	return base + "/api/oauth/meta/callback"
}

func metaScopes() []string {
	parts := strings.Split(meta.DefaultScopes, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func googleScopes() []string {
	out := make([]string, len(provider.DefaultGoogleOAuthScopes))
	copy(out, provider.DefaultGoogleOAuthScopes)
	return out
}

// mediaSetupGuide serves GET /api/media/setup-guide with live readiness data
// and German instructions for every backend requirement.
func (s *Server) mediaSetupGuide(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := settings.MediaConfig{}
	if s.opts.Settings != nil {
		cfg = s.opts.Settings.Media()
	}

	publicURL := strings.TrimRight(strings.TrimSpace(s.opts.PublicURL), "/")
	dataDir := strings.TrimSpace(s.opts.DataDir)
	metaCallback := s.metaOAuthRedirectURI()
	googleCallback := s.googleOAuthRedirectURI()

	var (
		hasGeminiKey     bool
		hasOpenAIKey     bool
		hasElevenLabsKey bool
		hasFalKey        bool
		hasGoogleClient  bool
		hasGoogleToken   bool
		hasS3Creds       bool
		hasMetaClient    bool
	)
	if s.hasVaultStore() {
		hasGeminiKey, _ = s.vault.HasMediaProviderKey(ctx, "gemini")
		hasOpenAIKey, _ = s.vault.HasMediaProviderKey(ctx, "openai")
		hasElevenLabsKey, _ = s.vault.HasMediaProviderKey(ctx, "elevenlabs")
		hasFalKey, _ = s.vault.HasMediaProviderKey(ctx, "fal")
		hasGoogleClient, _ = s.vault.HasGoogleOAuthClient(ctx)
		hasGoogleToken, _ = s.vault.HasGoogleOAuthToken(ctx)
		hasS3Creds, _ = s.vault.HasMediaStorageCredentials(ctx)
		if mc, err := s.vault.OAuthClient(ctx, domain.PlatformMeta); err == nil {
			hasMetaClient = strings.TrimSpace(mc.ClientID) != "" && strings.TrimSpace(mc.ClientSecret) != ""
		}
	}

	googleConnected := hasGoogleToken || hasGeminiKey
	googleClientConfigured := hasGoogleClient
	if s.opts.GoogleFlow != nil {
		st := s.opts.GoogleFlow.GoogleOAuthStatus(ctx, googleCallback)
		if st.Connected {
			googleConnected = true
		}
		if st.ClientConfigured {
			googleClientConfigured = true
		}
	}

	antigravityReady := false
	piperReady := false
	if s.opts.Media != nil {
		caps := s.opts.Media.Capabilities(ctx)
		for _, p := range caps.Providers {
			if p.ID == "antigravity" {
				antigravityReady = p.Enabled && p.Configured
			}
			if p.ID == "piper" {
				piperReady = p.Enabled && p.Configured
			}
		}
	}
	if piperSvc := s.piperTTSService(); piperSvc != nil {
		st := piperSvc.PiperStatus(ctx)
		if st.Installed {
			for _, v := range st.Voices {
				if v.Installed {
					piperReady = true
					break
				}
			}
		}
	}
	imageProviderReady := googleConnected || antigravityReady

	storageBackend := strings.TrimSpace(cfg.Storage.Backend)
	if storageBackend == "" {
		storageBackend = settings.StorageBackendLocal
	}
	s3BucketConfigured := strings.TrimSpace(cfg.Storage.S3.Bucket) != ""
	s3Configured := s3BucketConfigured && hasS3Creds &&
		(storageBackend == settings.StorageBackendS3 || storageBackend == settings.StorageBackendHybrid)
	if s.opts.MediaStorage != nil {
		st := s.opts.MediaStorage.StorageStatus(ctx)
		if strings.TrimSpace(st.Backend) != "" {
			storageBackend = st.Backend
		}
		if st.Configured && (storageBackend == settings.StorageBackendS3 || storageBackend == settings.StorageBackendHybrid) {
			s3Configured = true
		}
	}

	var accounts []domain.StyleImportAccount
	if s.opts.BrandStyle != nil {
		if list, err := s.opts.BrandStyle.ListEligibleAccounts(ctx); err == nil {
			accounts = list
		} else {
			s.log.Warn("setup guide: list style accounts failed", "err", err)
		}
	}
	accountConnected := len(accounts) > 0
	instagramConnected := false
	for _, acc := range accounts {
		if acc.Platform == domain.PlatformMeta && strings.EqualFold(acc.Target, meta.TargetInstagram) {
			instagramConnected = true
			break
		}
	}

	styleImported := (cfg.BrandStyle != nil && strings.TrimSpace(cfg.BrandStyle.VisualStyle) != "") ||
		strings.TrimSpace(cfg.Defaults.BrandVisualStyle) != ""
	autopilotEnabled := cfg.Autopilot.Enabled
	autopilotHasPlatforms := len(cfg.Autopilot.TargetPlatforms) > 0
	retentionConfigured := cfg.Storage.RetentionDays >= 1
	geminiCfg := cfg.Providers["gemini"]
	vertexConfigured := strings.TrimSpace(geminiCfg.GCPProjectID) != ""
	otherProviderKeys := hasOpenAIKey || hasElevenLabsKey || hasFalKey
	mcpConfigured := len(cfg.MCPServers) > 0

	accountStepStatus := "action_needed"
	accountSummary := "Verbinde ein Instagram-Business-/Creator-Konto (oder Bluesky/Mastodon) unter Konten."
	if instagramConnected {
		accountStepStatus = "ready"
		accountSummary = "Instagram-Konto ist verbunden und für Markenstil-Import sowie Autopilot nutzbar."
	} else if accountConnected {
		accountStepStatus = "ready"
		accountSummary = "Social-Konto ist verbunden. Optional kannst du zusätzlich Instagram verbinden."
	}

	styleStepStatus := "optional"
	styleSummary := "Importiere Farben, Bildstimmung, Hashtags und Schreibstil aus deinen bisherigen Beiträgen."
	if styleImported {
		styleStepStatus = "ready"
		styleSummary = "Markenstil ist gespeichert und wird bei Prompts und im Autopilot berücksichtigt."
	}

	googleStepStatus := "action_needed"
	googleSummary := "Verbinde ein Google-Konto per OAuth 2.0, hinterlege einen Gemini API-Key oder nutze die Antigravity CLI (agy) für Bilder."
	if googleConnected {
		googleStepStatus = "ready"
		googleSummary = "Google Flow (Nano Banana & Veo 3.1) ist einsatzbereit."
	} else if antigravityReady {
		googleStepStatus = "ready"
		googleSummary = "Antigravity CLI (agy) ist für Bildgenerierung (Nano Banana) einsatzbereit. Optional Google Flow für Veo 3.1 verbinden."
	}

	autonomousStepStatus := "action_needed"
	autonomousSummary := "Aktiviere Hybrid-S3 (60 Tage Aufbewahrung) und schalte den täglichen Autopilot ein."
	if s3Configured && autopilotEnabled {
		autonomousStepStatus = "ready"
		autonomousSummary = "S3-Speicher (60 Tage) und täglicher Autopilot sind vollständig eingerichtet."
	} else if s3Configured && !autopilotEnabled {
		autonomousStepStatus = "optional"
		autonomousSummary = "S3-Speicher ist aktiv. Aktiviere optional den täglichen Autopilot in den Einstellungen."
	} else if !s3Configured && autopilotEnabled {
		autonomousStepStatus = "action_needed"
		autonomousSummary = "Der Autopilot läuft bereits. Ergänze S3/Hybrid-Speicher für 60 Tage ausfallsichere Ablage."
	}

	steps := []domain.SetupGuideStep{
		{
			ID:             "account",
			Title:          "Instagram- oder Social-Konto verbinden",
			Status:         accountStepStatus,
			Summary:        accountSummary,
			Route:          "/accounts",
			OptimalDefault: "Instagram Business/Creator per Meta OAuth (oder Bluesky/Mastodon)",
		},
		{
			ID:             "style",
			Title:          "Markenstil importieren",
			Status:         styleStepStatus,
			Summary:        styleSummary,
			Route:          "/studio?tab=style",
			OptimalDefault: "Letzte 12 Beiträge analysieren (Farbpalette, Format, Tonalität, Hashtags)",
		},
		{
			ID:             "google",
			Title:          "Google Flow (Bild- & Video-KI) verbinden",
			Status:         googleStepStatus,
			Summary:        googleSummary,
			Route:          "/studio?tab=settings",
			OptimalDefault: "Nano Banana 3 (gemini-nano-banana-3) & Veo 3.1 (veo-3.1-generate-preview)",
		},
		{
			ID:             "autonomous",
			Title:          "S3 60-Tage-Speicher & Täglicher Autopilot",
			Status:         autonomousStepStatus,
			Summary:        autonomousSummary,
			Route:          "/studio?tab=settings",
			OptimalDefault: "Hybrid-S3 (eu-central-1, 60 Tage) & Autopilot täglich 09:00 Uhr",
		},
	}

	completed := 0
	for _, st := range steps {
		if st.Status == "ready" {
			completed++
		}
	}
	total := len(steps)
	readiness := 0
	if total > 0 {
		readiness = (completed * 100) / total
	}
	autonomousReady := accountConnected && imageProviderReady && s3Configured && autopilotEnabled

	mScopes := metaScopes()
	gScopes := googleScopes()
	reqs := []domain.BackendDataRequirement{
		// Infrastructure
		{
			ID:               "public_url",
			Category:         "infrastructure",
			Name:             "Öffentliche URL (Public URL)",
			Required:         true,
			Configured:       publicURL != "",
			Source:           "Umgebungsvariable (.env)",
			KeyName:          "ZENITCAST_PUBLIC_URL",
			WhereToGet:       "Deine HTTPS-Domain der ZenitCast-Instanz (z. B. https://cast.deine-domain.de).",
			HowBackendUsesIt: "Erzeugt OAuth-Callback-URLs für Meta/Google und setzt CORS-/HSTS-Sicherheitsregeln.",
			OptimalDefault:   "https://cast.deine-domain.de",
		},
		{
			ID:               "data_dir",
			Category:         "infrastructure",
			Name:             "Lokales Datenverzeichnis",
			Required:         true,
			Configured:       dataDir != "",
			Source:           "Umgebungsvariable (.env)",
			KeyName:          "ZENITCAST_DATA_DIR",
			WhereToGet:       "Beschreibbares Verzeichnis / Docker-Volume auf dem Server.",
			HowBackendUsesIt: "Speichert lokale Medienkopien (und Spiegelungen im Hybrid-Modus) unter <dataDir>/media.",
			OptimalDefault:   "/var/lib/zenitcast",
		},
		{
			ID:               "encryption_key",
			Category:         "infrastructure",
			Name:             "Verschlüsselungsschlüssel (Vault)",
			Required:         true,
			Configured:       s.opts.Keyring != nil,
			Source:           "Umgebungsvariable (.env)",
			KeyName:          "ZENITCAST_ENCRYPTION_KEY",
			WhereToGet:       "Zufälliger 32-Byte-Schlüssel (Base64/Hex), sicher in deinem Secret-Manager hinterlegen.",
			HowBackendUsesIt: "Verschlüsselt OAuth-Tokens, API-Keys und S3-Zugangsdaten mit AES-GCM in PostgreSQL.",
			OptimalDefault:   "Einmalig erzeugen und in Backups getrennt sichern",
		},
		// Instagram / Meta
		{
			ID:               "meta_oauth_client",
			Category:         "instagram",
			Name:             "Meta App (OAuth Client ID & Secret)",
			Required:         true,
			Configured:       hasMetaClient,
			Source:           "Tresor (Einstellungen → Konten)",
			KeyName:          "oauth.client/meta",
			WhereToGet:       "Meta for Developers → App anlegen → Facebook Login → App-ID & App-Geheimnis.",
			HowBackendUsesIt: "Ermöglicht den sicheren OAuth-Login für Facebook-Seiten und verknüpfte Instagram-Konten.",
			OptimalDefault:   "Callback-URI exakt in den Meta-Login-Einstellungen eintragen",
			CallbackURL:      metaCallback,
			Scopes:           mScopes,
		},
		{
			ID:               "social_account",
			Category:         "instagram",
			Name:             "Verbundenes Instagram-/Social-Konto",
			Required:         true,
			Configured:       accountConnected,
			Source:           "Konten (/accounts)",
			KeyName:          "platform_account",
			WhereToGet:       "Unter „Konten“ Instagram Business/Creator (oder Bluesky/Mastodon) verbinden.",
			HowBackendUsesIt: "Dient als Quelle für den Markenstil-Import und als Ziel für automatische Veröffentlichungen.",
			OptimalDefault:   "Instagram Business/Creator für visuelle Stil-Analyse empfohlen",
			CallbackURL:      metaCallback,
			Scopes:           mScopes,
		},
		{
			ID:               "brand_style_profile",
			Category:         "instagram",
			Name:             "Importiertes Markenstil-Profil",
			Required:         false,
			Configured:       styleImported,
			Source:           "Konfiguration (media.brandStyle)",
			KeyName:          "media.brandStyle",
			WhereToGet:       "Im Studio (/studio?tab=style) aus deinen letzten Beiträgen, Screenshots oder Website-Tokens importieren.",
			HowBackendUsesIt: "Reichert Bild-/Video-Prompts sowie den Tages-Autopilot mit Farben, Lichtstimmung, Tonalität und Hashtags an.",
			OptimalDefault:   "12 Beiträge importieren und auf Standardwerte + Autopilot anwenden",
		},
		// Google Flow
		{
			ID:               "google_oauth_client",
			Category:         "google_flow",
			Name:             "Google OAuth Client (ID & Secret)",
			Required:         false,
			Configured:       googleClientConfigured,
			Source:           "Tresor (KI-Medien → Google Flow)",
			KeyName:          "media.google.oauth.client",
			WhereToGet:       "Google Cloud Console → APIs & Dienste → Anmeldedaten → OAuth-2.0-Client-ID (Webanwendung).",
			HowBackendUsesIt: "Startet den PKCE-gesicherten OAuth-Flow für ein einzelnes Google-Konto (Nano Banana + Veo).",
			OptimalDefault:   "Redirect-URI exakt in Google Cloud freischalten",
			CallbackURL:      googleCallback,
			Scopes:           gScopes,
		},
		{
			ID:               "google_flow_auth",
			Category:         "google_flow",
			Name:             "Google-Konto (OAuth) oder Gemini API-Key",
			Required:         true,
			Configured:       googleConnected,
			Source:           "Tresor (KI-Medien)",
			KeyName:          "media.google.oauth.token / media.provider/gemini",
			WhereToGet:       "Entweder über „Mit Google-Konto verbinden“ oder über einen API-Key aus Google AI Studio.",
			HowBackendUsesIt: "Authentifiziert sowohl Bildgenerierung (Nano Banana) als auch Videogenerierung (Veo 2/3/3.1).",
			OptimalDefault:   "Ein Google-Konto mit Nano Banana + Veo 3.1 Preview",
			CallbackURL:      googleCallback,
			Scopes:           gScopes,
		},
		{
			ID:               "google_vertex_routing",
			Category:         "google_flow",
			Name:             "Optionales GCP-Projekt & Region (Vertex AI)",
			Required:         false,
			Configured:       vertexConfigured,
			Source:           "Konfiguration (media.providers.gemini)",
			KeyName:          "gcpProjectId / gcpLocation",
			WhereToGet:       "Google Cloud Console → Projekt-ID & Vertex-AI-Region (z. B. us-central1 oder europe-west4).",
			HowBackendUsesIt: "Leitet Google-Flow-Aufrufe bei Bedarf über Vertex AI statt über die Gemini-Endpunkte.",
			OptimalDefault:   "Leer lassen für Gemini API oder z. B. europe-west4 für Vertex AI",
		},
		// S3 Storage
		{
			ID:               "s3_bucket_config",
			Category:         "s3_storage",
			Name:             "S3-Bucket, Endpoint & Region",
			Required:         false,
			Configured:       s3Configured,
			Source:           "Konfiguration (media.storage.s3)",
			KeyName:          "media.storage.backend / s3.bucket",
			WhereToGet:       "AWS S3, Cloudflare R2, Hetzner Object Storage oder eigenes MinIO.",
			HowBackendUsesIt: "Speichert generierte Bilder, Videos und Audio-Dateien dauerhaft und skalierbar (Hybrid oder S3).",
			OptimalDefault:   "backend: hybrid, region: eu-central-1, prefix: zenitcast/media, localMirror: true",
		},
		{
			ID:               "s3_credentials",
			Category:         "s3_storage",
			Name:             "S3 Access Key ID & Secret Access Key",
			Required:         false,
			Configured:       hasS3Creds,
			Source:           "Tresor (KI-Medien → Objektspeicher)",
			KeyName:          "media.storage/s3",
			WhereToGet:       "IAM-Benutzer / Zugriffsschlüssel mit Lese-/Schreibrechten auf den gewählten Bucket.",
			HowBackendUsesIt: "Signiert Uploads, Downloads und Speichertests (verschlüsselt im Vault, nie in JSON-Exports).",
			OptimalDefault:   "Minimalrechte (nur eigener Bucket & Präfix zenitcast/media/*)",
		},
		{
			ID:               "retention_policy",
			Category:         "s3_storage",
			Name:             "Aufbewahrungsdauer (60 Tage)",
			Required:         false,
			Configured:       retentionConfigured,
			Source:           "Konfiguration (media.storage.retentionDays)",
			KeyName:          "media.storage.retentionDays",
			WhereToGet:       "In den optimierten Medieneinstellungen direkt anpassbar.",
			HowBackendUsesIt: "Bereinigt abgelaufene Medien-Assets automatisch beim stündlichen Housekeeping-Lauf.",
			OptimalDefault:   "60 Tage",
		},
		// Providers & MCP
		{
			ID:               "antigravity_cli",
			Category:         "providers_mcp",
			Name:             "Antigravity CLI (agy)",
			Required:         false,
			Configured:       antigravityReady,
			Source:           "cli",
			KeyName:          "agy CLI (/llm)",
			WhereToGet:       "LLM-Seite (/llm) installieren und anmelden",
			HowBackendUsesIt: "Nutzt das integrierte Antigravity image-generator Subagent-Tool (Nano Banana) für kostenlose/abo-basierte Bildgenerierung.",
			OptimalDefault:   "Optional — kostenlose/abo-basierte Bildgenerierung über den Worker",
		},
		{
			ID:               "piper_local_tts",
			Category:         "providers_mcp",
			Name:             "Piper TTS (Lokale KI-Stimme DE)",
			Required:         false,
			Configured:       piperReady,
			Source:           "local",
			KeyName:          "media.tts.piper (/studio?tab=settings)",
			WhereToGet:       "Im Studio unter Einstellungen per 1-Klick-Installation herunterladen (kein API-Key nötig).",
			HowBackendUsesIt: "Synthetisiert natürliche deutsche Voiceovers für Reels komplett lokal und kostenlos ohne externe API.",
			OptimalDefault:   "Optional — de_DE-thorsten-high lokal installiert (kostenloses deutsches Reel-Voiceover)",
		},
		{
			ID:               "other_provider_keys",
			Category:         "providers_mcp",
			Name:             "Weitere KI-Provider-Keys (optional)",
			Required:         false,
			Configured:       otherProviderKeys,
			Source:           "Tresor (KI-Medien → Anbieter)",
			KeyName:          "media.provider/{openai,elevenlabs,fal}",
			WhereToGet:       "API-Dashboard von OpenAI, ElevenLabs (TTS/SFX) oder fal.ai.",
			HowBackendUsesIt: "Ergänzt Fallback-Ketten für Bilder, Videos, Voiceovers oder Soundeffekte.",
			OptimalDefault:   "Optional — Google Flow deckt Bild & Video bereits vollständig ab",
		},
		{
			ID:               "mcp_servers",
			Category:         "providers_mcp",
			Name:             "MCP-Medienserver (optional)",
			Required:         false,
			Configured:       mcpConfigured,
			Source:           "Konfiguration (media.mcpServers)",
			KeyName:          "media.mcpServers",
			WhereToGet:       "Eigener ComfyUI-/FFmpeg-/Medien-MCP-Server (Streamable HTTP, SSE oder stdio).",
			HowBackendUsesIt: "Bindet benutzerdefinierte Generierungs-Tools mit Allowlist in die Routing-Kette ein.",
			OptimalDefault:   "Optional für spezialisierte Self-Hosted-Workflows",
		},
		// Autopilot
		{
			ID:               "autopilot_schedule",
			Category:         "autopilot",
			Name:             "Täglicher Autopilot-Zeitplan",
			Required:         false,
			Configured:       autopilotEnabled,
			Source:           "Konfiguration (media.autopilot)",
			KeyName:          "media.autopilot.enabled / dailyTime",
			WhereToGet:       "Direkt in den optimierten Einstellungen im Studio (/studio?tab=settings) aktivierbar.",
			HowBackendUsesIt: "Erstellt einmal täglich automatisch eine Post-Idee inkl. Entwurf und KI-Medien aus den Top-Insights.",
			OptimalDefault:   "09:00 Uhr, Lookback 60 Tage, 1 Beitrag/Tag, Audio optional (false)",
		},
		{
			ID:               "autopilot_platforms",
			Category:         "autopilot",
			Name:             "Autopilot-Zielplattformen",
			Required:         false,
			Configured:       autopilotHasPlatforms,
			Source:           "Konfiguration (media.autopilot.targetPlatforms)",
			KeyName:          "media.autopilot.targetPlatforms",
			WhereToGet:       "Auswahl der Plattformen, für die der Autopilot täglich Entwürfe vorbereitet.",
			HowBackendUsesIt: "Bestimmt die Plattform-Entwürfe und das passende Seitenverhältnis (z. B. 4:5 für Instagram).",
			OptimalDefault:   "Meta/Instagram (4:5) sowie weitere verbundene Kanäle (16:9)",
		},
		{
			ID:               "autopilot_style",
			Category:         "autopilot",
			Name:             "Importierten Markenstil im Autopilot nutzen",
			Required:         false,
			Configured:       cfg.Autopilot.UseImportedStyle,
			Source:           "Konfiguration (media.autopilot.useImportedStyle)",
			KeyName:          "media.autopilot.useImportedStyle",
			WhereToGet:       "Standardmäßig aktiviert in den optimalen Einstellungen.",
			HowBackendUsesIt: "Übergibt Tonalität, Schreibstil, Signatur-Hashtags und Do-Regeln in die tägliche Ideenplanung.",
			OptimalDefault:   "true",
		},
	}

	writeJSON(w, http.StatusOK, domain.SetupGuideResponse{
		ReadinessPercent: readiness,
		CompletedSteps:   completed,
		TotalSteps:       total,
		AutonomousReady:  autonomousReady,
		Steps:            steps,
		Requirements:     reqs,
	})
}

// Optional capability interfaces implemented by *brandstyle.Service.
type visionStatusProvider interface {
	VisionStatus(ctx context.Context) (bool, string)
}

type detailedStyleImporter interface {
	ImportFromAccountDetailed(ctx context.Context, req brandstyle.ImportRequest) (brandstyle.ImportResult, error)
}

type imagesStyleImporter interface {
	ImportFromImages(ctx context.Context, req brandstyle.ImagesImportRequest) (brandstyle.ImportResult, error)
}

type websiteStyleImporter interface {
	ImportFromWebsite(ctx context.Context, req brandstyle.WebsiteImportRequest) (brandstyle.ImportResult, error)
}

func (s *Server) metaAppSecret(ctx context.Context) string {
	if !s.hasVaultStore() {
		return ""
	}
	mc, err := s.vault.OAuthClient(ctx, domain.PlatformMeta)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(mc.ClientSecret)
}

// getMediaStyle serves GET /api/media/style.
func (s *Server) getMediaStyle(w http.ResponseWriter, r *http.Request) {
	cfg := settings.MediaConfig{}
	if s.opts.Settings != nil {
		cfg = s.opts.Settings.Media()
	}
	accounts := []domain.StyleImportAccount{}
	var visionReady bool
	var visionProvider string
	if s.opts.BrandStyle != nil {
		list, err := s.opts.BrandStyle.ListEligibleAccounts(r.Context())
		if err != nil {
			s.log.Warn("list eligible style import accounts failed", "err", err)
		} else if list != nil {
			accounts = list
		}
		if vp, ok := s.opts.BrandStyle.(visionStatusProvider); ok {
			visionReady, visionProvider = vp.VisionStatus(r.Context())
		}
	}
	writeJSON(w, http.StatusOK, domain.BrandStyleState{
		Profile:          cfg.BrandStyle,
		BrandVisualStyle: cfg.Defaults.BrandVisualStyle,
		Accounts:         accounts,
		VisionReady:      visionReady,
		VisionProvider:   visionProvider,
	})
}

// importMediaStyle serves POST /api/media/style/import (preview only, does NOT persist).
func (s *Server) importMediaStyle(w http.ResponseWriter, r *http.Request) {
	if s.opts.BrandStyle == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if !s.allowStyleImport(w, r) {
		return
	}
	var in struct {
		AccountID      *string  `json:"accountId"`
		Limit          int      `json:"limit"`
		ManualCaptions []string `json:"manualCaptions"`
		StyleNotes     string   `json:"styleNotes"`
		UseVision      *bool    `json:"useVision"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	var parsedID *uuid.UUID
	if in.AccountID != nil {
		rawID := strings.TrimSpace(*in.AccountID)
		if rawID != "" {
			id, err := uuid.Parse(rawID)
			if err != nil {
				s.fail(w, r, invalid("accountId", "Gib eine gültige Konto-ID (UUID) an."))
				return
			}
			parsedID = &id
		}
	}

	limit := in.Limit
	if limit == 0 {
		limit = defaultStyleImportLimit
	} else if limit < 0 || limit > maxStyleImportLimit {
		s.fail(w, r, invalid("limit", "Gib eine Anzahl zwischen 1 und 25 an."))
		return
	}

	if len(in.ManualCaptions) > maxManualCaptions {
		s.fail(w, r, invalid("manualCaptions", "Es sind höchstens 25 Beispiel-Captions erlaubt."))
		return
	}
	captions := make([]string, 0, len(in.ManualCaptions))
	for _, c := range in.ManualCaptions {
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			continue
		}
		if utf8.RuneCountInString(trimmed) > maxManualCaptionRunes {
			s.fail(w, r, invalid("manualCaptions", "Eine Beispiel-Caption ist zu lang (max. 4000 Zeichen)."))
			return
		}
		captions = append(captions, trimmed)
	}

	styleNotes := strings.TrimSpace(in.StyleNotes)
	if utf8.RuneCountInString(styleNotes) > maxStyleNotesRunes {
		s.fail(w, r, invalid("styleNotes", "Die Stil-Notizen sind zu lang (max. 2000 Zeichen)."))
		return
	}
	if parsedID == nil && len(captions) == 0 && styleNotes == "" {
		s.fail(w, r, invalid("accountId", "Wähle ein verbundenes Konto aus oder füge Beispiel-Captions hinzu."))
		return
	}

	importCtx, cancel := context.WithTimeout(r.Context(), styleImportTimeout)
	defer cancel()

	importReq := brandstyle.ImportRequest{
		AccountID:      parsedID,
		Limit:          limit,
		ManualCaptions: captions,
		StyleNotes:     styleNotes,
		UseVision:      in.UseVision,
	}
	if parsedID != nil {
		importReq.AppSecret = s.metaAppSecret(importCtx)
	}

	var result brandstyle.ImportResult
	var err error
	if di, ok := s.opts.BrandStyle.(detailedStyleImporter); ok {
		result, err = di.ImportFromAccountDetailed(importCtx, importReq)
	} else {
		var p domain.BrandStyleProfile
		p, err = s.opts.BrandStyle.ImportFromAccount(importCtx, importReq)
		result.Profile = p
	}
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "style_import_failed", truncateRunes(publish.Redact(err.Error()), 300), nil)
		return
	}
	profile := result.Profile
	targetID := "manual"
	if parsedID != nil {
		targetID = parsedID.String()
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionBrandStyleImport, auditTargetBrandStyle, targetID,
		map[string]any{
			"hasAccountId":         parsedID != nil,
			"sourcePlatform":       profile.SourcePlatform,
			"limit":                limit,
			"sampleCount":          profile.SampleCount,
			"analyzedImages":       profile.AnalyzedImages,
			"visionAnalyzedImages": profile.VisionAnalyzedImages,
			"visionProvider":       profile.VisionProvider,
			"warningCount":         len(result.Warnings),
			"hasVisionError":       result.VisionError != "",
			"captionCount":         len(captions),
			"hasStyleNotes":        styleNotes != "",
		})
	resp := map[string]any{"profile": profile}
	if len(result.Warnings) > 0 {
		resp["warnings"] = result.Warnings
	}
	if result.VisionError != "" {
		resp["visionError"] = publish.Redact(result.VisionError)
	}
	writeJSON(w, http.StatusOK, resp)
}

// importMediaStyleImages serves POST /api/media/style/import-images.
// Accepts 1–6 multipart images (PNG, JPEG, WebP, max 8 MiB each, magic-byte validated).
func (s *Server) importMediaStyleImages(w http.ResponseWriter, r *http.Request) {
	if s.opts.BrandStyle == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	imp, ok := s.opts.BrandStyle.(imagesStyleImporter)
	if !ok {
		s.fail(w, r, errUnavailable)
		return
	}
	if !s.allowStyleImport(w, r) {
		return
	}

	select {
	case styleUploadSem <- struct{}{}:
		defer func() { <-styleUploadSem }()
	case <-r.Context().Done():
		return
	default:
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "Es laufen bereits mehrere Bild-Analysen. Bitte warte kurz.", nil)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxStyleImagesMultipartBytes)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		s.fail(w, r, invalid("images", "Upload konnte nicht gelesen werden (max. 6 Bilder je 8 MiB)."))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	totalFiles := 0
	for _, list := range r.MultipartForm.File {
		totalFiles += len(list)
	}
	if totalFiles > brandstyle.MaxUploadImages {
		s.fail(w, r, invalid("images", fmt.Sprintf("Es sind höchstens %d Bilder gleichzeitig erlaubt.", brandstyle.MaxUploadImages)))
		return
	}
	var headers []*multipart.FileHeader
	headers = r.MultipartForm.File["images"]
	if len(headers) == 0 {
		headers = r.MultipartForm.File["image"]
	}
	if len(headers) == 0 {
		s.fail(w, r, invalid("images", "Lade mindestens 1 Bild (PNG, JPEG oder WebP) hoch."))
		return
	}

	styleNotes := strings.TrimSpace(r.FormValue("styleNotes"))
	if utf8.RuneCountInString(styleNotes) > maxStyleNotesRunes {
		s.fail(w, r, invalid("styleNotes", "Die Stil-Notizen sind zu lang (max. 2000 Zeichen)."))
		return
	}
	var useVision *bool
	if raw := strings.TrimSpace(strings.ToLower(r.FormValue("useVision"))); raw != "" {
		b := raw == "true" || raw == "1" || raw == "yes"
		useVision = &b
	}

	uploads := make([]brandstyle.UploadedImage, 0, len(headers))
	for _, fh := range headers {
		if fh.Size > brandstyle.MaxUploadImageBytes {
			s.fail(w, r, invalid("images", fmt.Sprintf("%s überschreitet das Limit von 8 MiB.", fh.Filename)))
			return
		}
		f, err := fh.Open()
		if err != nil {
			s.fail(w, r, invalid("images", "Eine hochgeladene Datei konnte nicht geöffnet werden."))
			return
		}
		data, rerr := io.ReadAll(io.LimitReader(f, brandstyle.MaxUploadImageBytes+1))
		_ = f.Close()
		if rerr != nil {
			s.fail(w, r, invalid("images", "Eine hochgeladene Datei konnte nicht gelesen werden."))
			return
		}
		if len(data) > brandstyle.MaxUploadImageBytes {
			s.fail(w, r, invalid("images", fmt.Sprintf("%s überschreitet das Limit von 8 MiB.", fh.Filename)))
			return
		}
		if _, err := brandstyle.DetectAllowedImageMIME(data); err != nil {
			s.fail(w, r, invalid("images", err.Error()))
			return
		}
		uploads = append(uploads, brandstyle.UploadedImage{
			Filename: fh.Filename,
			Data:     data,
		})
	}

	importCtx, cancel := context.WithTimeout(r.Context(), styleImportTimeout)
	defer cancel()

	result, err := imp.ImportFromImages(importCtx, brandstyle.ImagesImportRequest{
		Images:     uploads,
		StyleNotes: styleNotes,
		UseVision:  useVision,
	})
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "style_import_failed", truncateRunes(publish.Redact(err.Error()), 300), nil)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionBrandStyleImport, auditTargetBrandStyle, "upload",
		map[string]any{
			"sourcePlatform":       result.Profile.SourcePlatform,
			"imageCount":           len(uploads),
			"analyzedImages":       result.Profile.AnalyzedImages,
			"visionAnalyzedImages": result.Profile.VisionAnalyzedImages,
			"visionProvider":       result.Profile.VisionProvider,
			"warningCount":         len(result.Warnings),
			"hasVisionError":       result.VisionError != "",
		})
	resp := map[string]any{"profile": result.Profile}
	if len(result.Warnings) > 0 {
		resp["warnings"] = result.Warnings
	}
	if result.VisionError != "" {
		resp["visionError"] = publish.Redact(result.VisionError)
	}
	writeJSON(w, http.StatusOK, resp)
}

// importMediaStyleURL serves POST /api/media/style/import-url.
func (s *Server) importMediaStyleURL(w http.ResponseWriter, r *http.Request) {
	if s.opts.BrandStyle == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	imp, ok := s.opts.BrandStyle.(websiteStyleImporter)
	if !ok {
		s.fail(w, r, errUnavailable)
		return
	}
	if !s.allowStyleImport(w, r) {
		return
	}
	var in struct {
		URL        string `json:"url"`
		StyleNotes string `json:"styleNotes"`
		UseVision  *bool  `json:"useVision"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	rawURL := strings.TrimSpace(in.URL)
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
		s.fail(w, r, invalid("url", "Gib eine gültige http(s)-Website-URL ohne Zugangsdaten an."))
		return
	}
	styleNotes := strings.TrimSpace(in.StyleNotes)
	if utf8.RuneCountInString(styleNotes) > maxStyleNotesRunes {
		s.fail(w, r, invalid("styleNotes", "Die Stil-Notizen sind zu lang (max. 2000 Zeichen)."))
		return
	}

	importCtx, cancel := context.WithTimeout(r.Context(), styleImportTimeout)
	defer cancel()

	result, err := imp.ImportFromWebsite(importCtx, brandstyle.WebsiteImportRequest{
		URL:          parsed.String(),
		StyleNotes:   styleNotes,
		UseVision:    in.UseVision,
		AllowPrivate: false,
	})
	if err != nil {
		writeErr(w, http.StatusUnprocessableEntity, "style_import_failed", truncateRunes(publish.Redact(err.Error()), 300), nil)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionBrandStyleImport, auditTargetBrandStyle, "website",
		map[string]any{
			"sourcePlatform":       result.Profile.SourcePlatform,
			"host":                 parsed.Hostname(),
			"analyzedImages":       result.Profile.AnalyzedImages,
			"visionAnalyzedImages": result.Profile.VisionAnalyzedImages,
			"warningCount":         len(result.Warnings),
			"hasVisionError":       result.VisionError != "",
		})
	resp := map[string]any{"profile": result.Profile}
	if len(result.Warnings) > 0 {
		resp["warnings"] = result.Warnings
	}
	if result.VisionError != "" {
		resp["visionError"] = publish.Redact(result.VisionError)
	}
	writeJSON(w, http.StatusOK, resp)
}

func slugifyPresetID(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	prevDash := false
	for _, r := range lower {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == 'ä':
			b.WriteString("ae")
			prevDash = false
		case r == 'ö':
			b.WriteString("oe")
			prevDash = false
		case r == 'ü':
			b.WriteString("ue")
			prevDash = false
		case r == 'ß':
			b.WriteString("ss")
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 60 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "preset-" + uuid.New().String()[:8]
	}
	return out
}

// listMediaStylePresets serves GET /api/media/style/presets.
func (s *Server) listMediaStylePresets(w http.ResponseWriter, r *http.Request) {
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	doc, err := s.opts.Settings.Get(r.Context(), settings.KeyMedia)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	cfg := s.opts.Settings.Media()
	presets := cfg.BrandStylePresets
	if presets == nil {
		presets = []settings.BrandStylePreset{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"presets":       presets,
		"configVersion": doc.Version,
	})
}

// saveMediaStylePreset serves POST /api/media/style/presets.
func (s *Server) saveMediaStylePreset(w http.ResponseWriter, r *http.Request) {
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		ID          string                    `json:"id"`
		Name        string                    `json:"name"`
		Description string                    `json:"description"`
		Profile     *domain.BrandStyleProfile `json:"profile"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxBrandStylePresetNameRunes || hasControlChar(name) {
		s.fail(w, r, invalid("name", "Gib einen Namen (1–120 Zeichen) für das Stil-Preset an."))
		return
	}
	desc := strings.TrimSpace(in.Description)
	if utf8.RuneCountInString(desc) > maxBrandStylePresetDescRunes || hasControlChar(desc) {
		s.fail(w, r, invalid("description", "Die Beschreibung darf höchstens 500 Zeichen lang sein."))
		return
	}
	if in.Profile == nil {
		s.fail(w, r, invalid("profile", "Gib das zu speichernde Stil-Profil an."))
		return
	}
	if err := validateBrandStyleProfile(in.Profile); err != nil {
		s.fail(w, r, err)
		return
	}

	id := strings.ToLower(strings.TrimSpace(in.ID))
	if id == "" {
		id = slugifyPresetID(name)
	}
	if !presetIDRe.MatchString(id) {
		s.fail(w, r, invalid("id", "Die Preset-ID darf nur Kleinbuchstaben, Ziffern, Bindestriche und Unterstriche enthalten."))
		return
	}

	doc, err := s.opts.Settings.Get(r.Context(), settings.KeyMedia)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var cfg settings.MediaConfig
	if len(doc.Data) > 0 && string(doc.Data) != "null" {
		if err := json.Unmarshal(doc.Data, &cfg); err != nil {
			s.fail(w, r, err)
			return
		}
	} else {
		cfg = s.opts.Settings.Media()
	}

	now := s.now().UTC()
	var savedPreset settings.BrandStylePreset
	updated := false
	for i := range cfg.BrandStylePresets {
		if cfg.BrandStylePresets[i].ID == id {
			savedPreset = settings.BrandStylePreset{
				ID:          id,
				Name:        name,
				Description: desc,
				Profile:     *in.Profile,
				CreatedAt:   cfg.BrandStylePresets[i].CreatedAt,
				UpdatedAt:   now,
			}
			cfg.BrandStylePresets[i] = savedPreset
			updated = true
			break
		}
	}
	if !updated {
		if len(cfg.BrandStylePresets) >= maxBrandStylePresets {
			s.fail(w, r, invalid("presets", fmt.Sprintf("Es sind höchstens %d Stil-Presets erlaubt.", maxBrandStylePresets)))
			return
		}
		savedPreset = settings.BrandStylePreset{
			ID:          id,
			Name:        name,
			Description: desc,
			Profile:     *in.Profile,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		cfg.BrandStylePresets = append(cfg.BrandStylePresets, savedPreset)
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved, err := s.opts.Settings.Save(r.Context(), settings.KeyMedia, raw, doc.Version, auth.Actor(r.Context()), "Stil-Preset gespeichert: "+name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionBrandStylePresetSave, auditTargetBrandStyle, id,
		map[string]any{
			"name":          name,
			"updated":       updated,
			"configVersion": saved.Version,
		})
	writeJSON(w, http.StatusOK, map[string]any{
		"preset":        savedPreset,
		"presets":       cfg.BrandStylePresets,
		"configVersion": saved.Version,
	})
}

// deleteMediaStylePreset serves DELETE /api/media/style/presets/{id}.
func (s *Server) deleteMediaStylePreset(w http.ResponseWriter, r *http.Request) {
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id := strings.ToLower(strings.TrimSpace(r.PathValue("id")))
	if !presetIDRe.MatchString(id) {
		s.fail(w, r, invalid("id", "Ungültige Preset-ID."))
		return
	}
	doc, err := s.opts.Settings.Get(r.Context(), settings.KeyMedia)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var cfg settings.MediaConfig
	if len(doc.Data) > 0 && string(doc.Data) != "null" {
		if err := json.Unmarshal(doc.Data, &cfg); err != nil {
			s.fail(w, r, err)
			return
		}
	} else {
		cfg = s.opts.Settings.Media()
	}

	next := make([]settings.BrandStylePreset, 0, len(cfg.BrandStylePresets))
	found := false
	for _, p := range cfg.BrandStylePresets {
		if p.ID == id {
			found = true
			continue
		}
		next = append(next, p)
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not_found", "Stil-Preset wurde nicht gefunden.", nil)
		return
	}
	cfg.BrandStylePresets = next

	raw, err := json.Marshal(cfg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved, err := s.opts.Settings.Save(r.Context(), settings.KeyMedia, raw, doc.Version, auth.Actor(r.Context()), "Stil-Preset gelöscht: "+id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionBrandStylePresetDelete, auditTargetBrandStyle, id,
		map[string]any{
			"configVersion": saved.Version,
		})
	writeJSON(w, http.StatusOK, map[string]any{
		"presets":       cfg.BrandStylePresets,
		"configVersion": saved.Version,
	})
}

// putMediaStyle serves PUT /api/media/style and persists the imported profile
// into the versioned "media" configuration document.
func (s *Server) putMediaStyle(w http.ResponseWriter, r *http.Request) {
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		Profile          *domain.BrandStyleProfile `json:"profile"`
		ApplyToDefaults  *bool                     `json:"applyToDefaults"`
		ApplyToAutopilot *bool                     `json:"applyToAutopilot"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Profile == nil {
		s.fail(w, r, invalid("profile", "Gib das zu speichernde Markenstil-Profil an."))
		return
	}

	doc, err := s.opts.Settings.Get(r.Context(), settings.KeyMedia)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var cfg settings.MediaConfig
	if len(doc.Data) > 0 && string(doc.Data) != "null" {
		if err := json.Unmarshal(doc.Data, &cfg); err != nil {
			s.fail(w, r, err)
			return
		}
	} else {
		cfg = s.opts.Settings.Media()
	}

	cfg.BrandStyle = in.Profile
	applyDefaults := in.ApplyToDefaults == nil || *in.ApplyToDefaults
	if applyDefaults {
		if vs := strings.TrimSpace(in.Profile.VisualStyle); vs != "" {
			cfg.Defaults.BrandVisualStyle = vs
		}
		if ar := strings.TrimSpace(in.Profile.PreferredAspectRatio); validAspectRatios[ar] {
			if cfg.Defaults.AspectRatios == nil {
				cfg.Defaults.AspectRatios = map[string]string{}
			}
			cfg.Defaults.AspectRatios["meta"] = ar
			cfg.Defaults.AspectRatios["instagram"] = ar
		}
	}
	applyAutopilot := in.ApplyToAutopilot != nil && *in.ApplyToAutopilot
	if applyAutopilot {
		cfg.Autopilot.UseImportedStyle = true
		switch kind := strings.ToLower(strings.TrimSpace(in.Profile.PreferredMediaKind)); kind {
		case settings.AutopilotMediaKindAuto, settings.AutopilotMediaKindImage, settings.AutopilotMediaKindVideo:
			cfg.Autopilot.PreferredMediaKind = kind
		}
	}

	raw, err := json.Marshal(cfg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved, err := s.opts.Settings.Save(r.Context(), settings.KeyMedia, raw, doc.Version, auth.Actor(r.Context()), "Markenstil gespeichert")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionBrandStyleUpdate, auditTargetBrandStyle, "profile",
		map[string]any{
			"sourcePlatform":       in.Profile.SourcePlatform,
			"applyToDefaults":      applyDefaults,
			"applyToAutopilot":     applyAutopilot,
			"configVersion":        saved.Version,
			"colorCount":           len(in.Profile.ColorPalette),
			"hashtagCount":         len(in.Profile.SignatureHashtags),
			"visionAnalyzedImages": in.Profile.VisionAnalyzedImages,
			"visionProvider":       in.Profile.VisionProvider,
		})
	writeJSON(w, http.StatusOK, map[string]any{
		"profile":       in.Profile,
		"configVersion": saved.Version,
	})
}

// getMediaSettings serves GET /api/media/settings with the current versioned
// configuration and curated optimal defaults (zero secrets).
func (s *Server) getMediaSettings(w http.ResponseWriter, r *http.Request) {
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	doc, err := s.opts.Settings.Get(r.Context(), settings.KeyMedia)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":         doc.Version,
		"config":          s.opts.Settings.Media(),
		"optimalDefaults": settings.OptimalMediaConfig(),
	})
}

// putMediaSettings serves PUT /api/media/settings with optimistic concurrency
// (409 on version conflict) and full schema + semantic validation (422).
func (s *Server) putMediaSettings(w http.ResponseWriter, r *http.Request) {
	if s.opts.Settings == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		Version        int                   `json:"version"`
		Config         *settings.MediaConfig `json:"config"`
		ResetToOptimal bool                  `json:"resetToOptimal"`
		Comment        string                `json:"comment"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Version < 0 {
		s.fail(w, r, invalid("version", "Die Versionsnummer muss >= 0 sein."))
		return
	}
	comment := strings.TrimSpace(in.Comment)
	if utf8.RuneCountInString(comment) > maxSettingsCommentRunes || hasControlChar(comment) {
		s.fail(w, r, invalid("comment", "Der Kommentar ist ungültig oder zu lang."))
		return
	}

	var next settings.MediaConfig
	if in.ResetToOptimal {
		next = settings.OptimalMediaConfig()
		cur := s.opts.Settings.Media()
		if cur.BrandStyle != nil {
			next.BrandStyle = cur.BrandStyle
		}
		if len(cur.BrandStylePresets) > 0 {
			next.BrandStylePresets = cur.BrandStylePresets
		}
		if strings.TrimSpace(cur.Defaults.BrandVisualStyle) != "" {
			next.Defaults.BrandVisualStyle = cur.Defaults.BrandVisualStyle
		}
		if comment == "" {
			comment = "Auf optimale Standardwerte zurückgesetzt"
		}
	} else {
		if in.Config == nil {
			s.fail(w, r, invalid("config", "Gib die Medieneinstellungen an."))
			return
		}
		next = *in.Config
		if comment == "" {
			comment = "Medieneinstellungen aktualisiert"
		}
	}

	raw, err := json.Marshal(next)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved, err := s.opts.Settings.Save(r.Context(), settings.KeyMedia, raw, in.Version, auth.Actor(r.Context()), comment)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	savedCfg := next
	if len(saved.Data) > 0 && string(saved.Data) != "null" {
		var decoded settings.MediaConfig
		if err := json.Unmarshal(saved.Data, &decoded); err == nil {
			savedCfg = decoded
		}
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaSettingsUpdate, auditTargetMediaSettings, settings.KeyMedia,
		map[string]any{
			"version":          saved.Version,
			"resetToOptimal":   in.ResetToOptimal,
			"storageBackend":   savedCfg.Storage.Backend,
			"retentionDays":    savedCfg.Storage.RetentionDays,
			"autopilotEnabled": savedCfg.Autopilot.Enabled,
		})
	writeJSON(w, http.StatusOK, map[string]any{
		"version": saved.Version,
		"config":  savedCfg,
	})
}
