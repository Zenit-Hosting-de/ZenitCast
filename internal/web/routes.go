package web

import (
	"net/http"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// access levels of docs/API.md.
type access int

const (
	public access = iota
	anyUser
	editor
	reviewer
	admin
)

func (s *Server) handle(pattern string, a access, h http.HandlerFunc) {
	var hh http.Handler = h
	switch a {
	case anyUser:
		hh = auth.RequireUser(hh)
	case editor:
		hh = auth.RequireRole(domain.RoleEditor)(hh)
	case reviewer:
		hh = auth.RequireRole(domain.RoleReviewer)(hh)
	case admin:
		hh = auth.RequireRole(domain.RoleAdmin)(hh)
	}
	s.mux.Handle(pattern, hh)
}

func (s *Server) routes() {
	// Health (no /api prefix) and metrics.
	s.mux.HandleFunc("GET /healthz", s.healthz)
	s.mux.HandleFunc("GET /readyz", s.readyz)
	if s.opts.SeparateMetrics {
		s.mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
			writeErr(w, http.StatusNotFound, "not_found", "Metriken werden auf einer eigenen Adresse angeboten.", nil)
		})
	} else {
		s.mux.Handle("GET /metrics", MetricsHandler(s.opts.Metrics))
	}
	s.handle("GET /api/health/llm", public, s.healthLLM)

	// Setup and auth.
	s.handle("GET /api/setup/status", public, s.setupStatus)
	s.handle("POST /api/setup", public, s.setup)
	s.handle("POST /api/auth/login", public, s.login)
	s.handle("POST /api/auth/logout", anyUser, s.logout)
	s.handle("GET /api/auth/me", anyUser, s.me)
	s.handle("POST /api/auth/password", anyUser, s.changePassword)
	s.handle("GET /api/users", admin, s.listUsers)
	s.handle("POST /api/users", admin, s.createUser)
	s.handle("PATCH /api/users/{id}", admin, s.updateUser)
	s.handle("DELETE /api/users/{id}", admin, s.deleteUser)

	// Configuration.
	s.handle("GET /api/config", admin, s.listConfig)
	s.handle("GET /api/config/export", admin, s.exportConfig)
	s.handle("POST /api/config/import", admin, s.importConfig)
	s.handle("GET /api/config/{key}", admin, s.getConfig)
	s.handle("PUT /api/config/{key}", admin, s.putConfig)
	s.handle("GET /api/config/{key}/history", admin, s.configHistory)
	s.handle("POST /api/config/{key}/restore/{version}", admin, s.restoreConfig)
	s.handle("GET /api/config/{key}/schema", admin, s.configSchema)
	s.handle("GET /api/audit", admin, s.listAudit)

	// LLM.
	s.handle("GET /api/llm/adapters", anyUser, s.listAdapters)
	s.handle("POST /api/llm/adapters/{id}/install", admin, s.startSession)
	s.handle("POST /api/llm/adapters/{id}/uninstall", admin, s.startSession)
	s.handle("POST /api/llm/adapters/{id}/login", admin, s.startSession)
	s.handle("POST /api/llm/adapters/{id}/credentials", admin, s.importCredentials)
	s.handle("PUT /api/llm/adapters/{id}/token", admin, s.putToken)
	s.handle("DELETE /api/llm/adapters/{id}/token", admin, s.deleteToken)
	s.handle("POST /api/llm/adapters/{id}/unpause", admin, s.unpauseAdapter)
	s.handle("POST /api/llm/adapters/{id}/probe", admin, s.probeAdapter)
	s.handle("GET /api/llm/stats", anyUser, s.llmStats)
	s.handle("GET /api/llm/calls", admin, s.llmCalls)
	s.handle("GET /api/llm/jobs", anyUser, s.llmJobs)
	s.handle("POST /api/llm/jobs/{id}/retry", editor, s.retryJob)
	s.handle("GET /api/ws/sessions/{id}", admin, s.sessionSocket)

	// Sources and ideas.
	s.handle("GET /api/sources", anyUser, s.listSources)
	s.handle("POST /api/sources", admin, s.createSource)
	s.handle("POST /api/sources/poll-all", editor, s.pollAllSources)
	s.handle("GET /api/sources/types", anyUser, s.sourceTypes)
	s.handle("GET /api/sources/{id}", anyUser, s.getSource)
	s.handle("PATCH /api/sources/{id}", admin, s.updateSource)
	s.handle("DELETE /api/sources/{id}", admin, s.deleteSource)
	s.handle("POST /api/sources/{id}/poll", editor, s.pollSource)
	s.handle("GET /api/sources/{id}/items", anyUser, s.sourceItems)
	s.handle("POST /api/sources/{id}/items/{itemId}/ideas", editor, s.generateItemIdeas)
	s.handle("GET /api/sources/{id}/context", anyUser, s.sourceContext)
	s.handle("GET /api/ideas", anyUser, s.listIdeas)
	s.handle("POST /api/ideas", editor, s.createIdea)
	s.handle("POST /api/ideas/bulk-discard", editor, s.bulkDiscardIdeas)
	s.handle("POST /api/ideas/{id}/accept", editor, s.acceptIdea)
	s.handle("POST /api/ideas/{id}/discard", editor, s.discardIdea)

	// Drafts and review.
	s.handle("GET /api/drafts", anyUser, s.listDrafts)
	s.handle("POST /api/drafts/bulk-approve", reviewer, s.bulkApproveDrafts)
	s.handle("GET /api/drafts/{id}", anyUser, s.getDraft)
	s.handle("PATCH /api/drafts/{id}", editor, s.patchDraft)
	s.handle("POST /api/drafts/{id}/submit", editor, s.submitDraft)
	s.handle("POST /api/drafts/{id}/approve", reviewer, s.approveDraft)
	s.handle("POST /api/drafts/{id}/reject", reviewer, s.rejectDraft)
	s.handle("POST /api/drafts/{id}/select", editor, s.selectDraft)
	s.handle("POST /api/drafts/{id}/regenerate", editor, s.regenerateDraft)
	s.handle("POST /api/drafts/{id}/ai-comment", editor, s.applyDraftAIComment)
	s.handle("POST /api/drafts/{id}/schedule", reviewer, s.scheduleDraft)
	s.handle("POST /api/drafts/{id}/unschedule", reviewer, s.unscheduleDraft)

	// Media and MCP.
	s.handle("GET /api/media/capabilities", anyUser, s.mediaCapabilities)
	s.handle("GET /api/media/logs", anyUser, s.mediaLogs)
	s.handle("GET /api/media/logs/stream", anyUser, s.mediaLogsStream)
	s.handle("GET /api/media/setup-guide", anyUser, s.mediaSetupGuide)
	s.handle("GET /api/media/style", anyUser, s.getMediaStyle)
	s.handle("POST /api/media/style/import", editor, s.importMediaStyle)
	s.handle("POST /api/media/style/import-images", editor, s.importMediaStyleImages)
	s.handle("POST /api/media/style/import-url", editor, s.importMediaStyleURL)
	s.handle("GET /api/media/style/presets", anyUser, s.listMediaStylePresets)
	s.handle("POST /api/media/style/presets", admin, s.saveMediaStylePreset)
	s.handle("DELETE /api/media/style/presets/{id}", admin, s.deleteMediaStylePreset)
	s.handle("PUT /api/media/style", admin, s.putMediaStyle)
	s.handle("GET /api/media/settings", anyUser, s.getMediaSettings)
	s.handle("PUT /api/media/settings", admin, s.putMediaSettings)
	s.handle("GET /api/media/storage/status", anyUser, s.mediaStorageStatus)
	s.handle("POST /api/media/storage/test", admin, s.testMediaStorage)
	s.handle("PUT /api/media/storage/credentials", admin, s.putMediaStorageCredentials)
	s.handle("DELETE /api/media/storage/credentials", admin, s.deleteMediaStorageCredentials)
	s.handle("GET /api/media/browser/status", anyUser, s.mediaBrowserStatus)
	s.handle("PUT /api/media/browser/credentials", admin, s.putMediaBrowserCredentials)
	s.handle("POST /api/media/browser/test", admin, s.testMediaBrowser)
	s.handle("GET /api/media/google/oauth/status", anyUser, s.googleOAuthStatus)
	s.handle("PUT /api/media/google/oauth/client", admin, s.putGoogleOAuthClient)
	s.handle("POST /api/media/google/oauth/start", admin, s.startGoogleOAuth)
	s.handle("GET /api/media/google/oauth/callback", public, s.googleOAuthCallback)
	s.handle("DELETE /api/media/google/oauth", admin, s.deleteGoogleOAuth)
	s.handle("GET /api/media/tts/piper/status", anyUser, s.mediaPiperStatus)
	s.handle("POST /api/media/tts/piper/install", admin, s.installMediaPiper)
	s.handle("POST /api/media/tts/piper/preview", editor, s.previewMediaPiper)
	s.handle("POST /api/drafts/{id}/media/prompt", editor, s.suggestMediaPrompt)
	s.handle("POST /api/drafts/{id}/media/generate", editor, s.generateMedia)
	s.handle("POST /api/drafts/{id}/media/google-flow", editor, s.startGoogleFlow)
	s.handle("POST /api/drafts/{id}/media/upload", editor, s.uploadMedia)
	s.handle("GET /api/drafts/{id}/media", anyUser, s.listDraftMedia)
	// Go's ServeMux matches both GET and HEAD on "GET /api/media/{id}" (an explicit
	// "HEAD /api/media/{id}" conflicts with literal GET /api/media/* routes).
	s.handle("GET /api/media/{id}", anyUser, s.serveMedia)
	s.handle("PATCH /api/media/{id}", editor, s.patchMedia)
	s.handle("DELETE /api/media/{id}", editor, s.deleteMedia)
	s.handle("POST /api/media/{id}/voiceover", editor, s.addMediaVoiceover)
	s.handle("PUT /api/media/providers/{id}/key", admin, s.putMediaProviderKey)
	s.handle("DELETE /api/media/providers/{id}/key", admin, s.deleteMediaProviderKey)
	s.handle("POST /api/media/providers/{id}/test", admin, s.testMediaProvider)
	s.handle("GET /api/media/providers/{id}/voices", anyUser, s.listMediaVoices)
	s.handle("GET /api/media/providers/{id}/account", anyUser, s.mediaProviderAccount)
	s.handle("GET /api/mcp/servers", anyUser, s.listMCPServers)
	s.handle("POST /api/mcp/servers/{id}/probe", admin, s.probeMCPServer)
	s.handle("PUT /api/mcp/servers/{id}/secret", admin, s.putMCPSecret)
	s.handle("DELETE /api/mcp/servers/{id}/secret", admin, s.deleteMCPSecret)

	// Insights and autopilot.
	s.handle("GET /api/events/upcoming", anyUser, s.listUpcomingEvents)
	s.handle("GET /api/insights/posts", anyUser, s.postInsights)
	s.handle("GET /api/insights/overview", anyUser, s.insightsOverview)
	s.handle("GET /api/insights/breakdown", anyUser, s.insightsBreakdown)
	s.handle("GET /api/insights/recommendations", anyUser, s.insightsRecommendations)
	s.handle("GET /api/insights/export", anyUser, s.insightsExport)
	s.handle("POST /api/insights/sync", editor, s.syncInsights)
	s.handle("GET /api/autopilot/status", anyUser, s.autopilotStatus)
	s.handle("POST /api/autopilot/run", editor, s.runAutopilot)
	s.handle("GET /api/autopilot/runs", anyUser, s.listAutopilotRuns)

	// Schedule and slots.
	s.handle("GET /api/schedule", anyUser, s.listSchedule)
	s.handle("PATCH /api/schedule/{id}", reviewer, s.moveEntry)
	s.handle("DELETE /api/schedule/{id}", reviewer, s.cancelEntry)
	s.handle("POST /api/schedule/{id}/retry", reviewer, s.retryEntry)
	s.handle("GET /api/slots", anyUser, s.listSlots)
	s.handle("POST /api/slots", admin, s.createSlot)
	s.handle("GET /api/slots/next", anyUser, s.nextSlot)
	s.handle("PATCH /api/slots/{id}", admin, s.updateSlot)
	s.handle("DELETE /api/slots/{id}", admin, s.deleteSlot)

	// Platforms, accounts, OAuth.
	s.handle("GET /api/platforms", anyUser, s.listPlatforms)
	s.handle("GET /api/platforms/{platform}/oauth-client", admin, s.getOAuthClient)
	s.handle("PUT /api/platforms/{platform}/oauth-client", admin, s.putOAuthClient)
	s.handle("GET /api/accounts", anyUser, s.listAccounts)
	s.handle("POST /api/accounts", admin, s.createAccount)
	s.handle("POST /api/accounts/oauth/{platform}/start", admin, s.oauthStart)
	s.handle("GET /api/oauth/{platform}/callback", public, s.oauthCallback)
	s.handle("DELETE /api/accounts/{id}", admin, s.deleteAccount)
	s.handle("POST /api/accounts/{id}/test", admin, s.testAccount)

	// Meta / Instagram 1-Click & signed public media delivery.
	s.handle("GET /api/meta/instagram/status", anyUser, s.metaInstagramStatus)
	s.handle("POST /api/meta/instagram/discover/start", admin, s.metaInstagramDiscoverStart)
	s.handle("GET /api/meta/instagram/discover/{token}", admin, s.metaInstagramDiscoverGet)
	s.handle("POST /api/meta/instagram/connect", admin, s.metaInstagramConnect)
	s.handle("PATCH /api/meta/accounts/{id}", admin, s.patchMetaAccount)
	s.handle("GET /api/media/public/{id}", public, s.servePublicMedia)
	s.handle("HEAD /api/media/public/{id}", public, s.servePublicMedia)

	// Discord bot.
	s.handle("GET /api/discord/bot/status", anyUser, s.discordBotStatus)
	s.handle("PUT /api/discord/bot/config", admin, s.putDiscordBotConfig)
	s.handle("DELETE /api/discord/bot/config", admin, s.deleteDiscordBotConfig)
	s.handle("POST /api/discord/bot/test", admin, s.testDiscordBot)
	s.handle("GET /api/discord/bot/guilds", admin, s.listDiscordBotGuilds)
	s.handle("GET /api/discord/bot/guilds/{guildId}/channels", admin, s.listDiscordGuildChannels)
	s.handle("POST /api/discord/bot/connect-channels", admin, s.connectDiscordChannels)
	s.handle("POST /api/discord/bot/commands/sync", admin, s.syncDiscordCommands)
	s.handle("POST /api/discord/bot/channels/{channelId}/test-message", admin, s.testDiscordChannelMessage)
	s.handle("DELETE /api/discord/bot/channels/{channelId}/messages/{messageId}", admin, s.deleteDiscordChannelMessage)
	s.handle("POST /api/discord/bot/review/test", admin, s.testDiscordReviewCard)
	s.handle("PATCH /api/discord/bot/accounts/{id}", admin, s.patchDiscordAccount)
	s.handle("POST /api/discord/interactions", public, s.discordInteractions)

	// Community hub (vouchers, FAQs, activity, settings, Discord test actions).
	s.handle("GET /api/community/overview", anyUser, s.communityOverview)
	s.handle("GET /api/community/vouchers", anyUser, s.listCommunityVouchers)
	s.handle("POST /api/community/vouchers", editor, s.createCommunityVoucher)
	s.handle("PUT /api/community/vouchers/{id}", editor, s.updateCommunityVoucher)
	s.handle("DELETE /api/community/vouchers/{id}", admin, s.deleteCommunityVoucher)
	s.handle("GET /api/community/vouchers/{id}/claims", editor, s.listCommunityVoucherClaims)
	s.handle("GET /api/community/faqs", anyUser, s.listCommunityFAQs)
	s.handle("POST /api/community/faqs", editor, s.createCommunityFAQ)
	s.handle("PUT /api/community/faqs/{id}", editor, s.updateCommunityFAQ)
	s.handle("DELETE /api/community/faqs/{id}", admin, s.deleteCommunityFAQ)
	s.handle("GET /api/community/activity", anyUser, s.listCommunityActivity)
	s.handle("GET /api/community/settings", anyUser, s.getCommunitySettings)
	s.handle("PUT /api/community/settings", admin, s.putCommunitySettings)
	s.handle("POST /api/community/discord/dm-test", editor, s.communityDiscordDMTest)
	s.handle("POST /api/community/discord/react-test", editor, s.communityDiscordReactTest)
	s.handle("GET /api/community/backend/status", anyUser, s.communityBackendStatus)
	s.handle("PUT /api/community/backend/key", admin, s.putCommunityBackendKey)
	s.handle("POST /api/community/backend/test", admin, s.testCommunityBackend)
	s.handle("POST /api/community/backend/sync", editor, s.syncCommunityBackend)

	// Authenticated source-sync push webhook.
	s.handle("POST /api/webhooks/source-sync", public, s.sourceSyncWebhook)
	s.handle("GET /api/webhooks/source-sync/status", admin, s.sourceSyncWebhookStatus)
	s.handle("PUT /api/webhooks/source-sync/secret", admin, s.putSourceSyncWebhookSecret)
	s.handle("DELETE /api/webhooks/source-sync/secret", admin, s.deleteSourceSyncWebhookSecret)

	// Campaigns, reports, dashboard.
	s.handle("GET /api/campaigns", anyUser, s.listCampaigns)
	s.handle("POST /api/campaigns", editor, s.createCampaign)
	s.handle("PATCH /api/campaigns/{id}", editor, s.updateCampaign)
	s.handle("DELETE /api/campaigns/{id}", editor, s.deleteCampaign)
	s.handle("GET /api/campaigns/{id}/report", anyUser, s.campaignReport)
	s.handle("GET /api/dashboard", anyUser, s.dashboard)

	// Unknown API paths answer JSON 404; everything else is the frontend.
	notFoundAPI := func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", "Diesen API-Endpunkt gibt es nicht.", nil)
	}
	s.mux.HandleFunc("/api", notFoundAPI)
	s.mux.HandleFunc("/api/", notFoundAPI)
	s.mux.Handle("/", s.frontend())
}
