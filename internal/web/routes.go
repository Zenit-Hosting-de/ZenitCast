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
	s.handle("POST /api/ideas/{id}/accept", editor, s.acceptIdea)
	s.handle("POST /api/ideas/{id}/discard", editor, s.discardIdea)

	// Drafts and review.
	s.handle("GET /api/drafts", anyUser, s.listDrafts)
	s.handle("GET /api/drafts/{id}", anyUser, s.getDraft)
	s.handle("PATCH /api/drafts/{id}", editor, s.patchDraft)
	s.handle("POST /api/drafts/{id}/submit", editor, s.submitDraft)
	s.handle("POST /api/drafts/{id}/approve", reviewer, s.approveDraft)
	s.handle("POST /api/drafts/{id}/reject", reviewer, s.rejectDraft)
	s.handle("POST /api/drafts/{id}/select", editor, s.selectDraft)
	s.handle("POST /api/drafts/{id}/regenerate", editor, s.regenerateDraft)
	s.handle("POST /api/drafts/{id}/media/regenerate", editor, s.regenerateDraftMedia)
	s.handle("POST /api/drafts/{id}/media/upload", editor, s.uploadDraftMedia)
	s.handle("DELETE /api/drafts/{id}/media/{assetId}", editor, s.deleteDraftMedia)
	s.handle("POST /api/drafts/{id}/subtitles", editor, s.generateDraftSubtitles)
	s.handle("POST /api/drafts/{id}/schedule", reviewer, s.scheduleDraft)
	s.handle("POST /api/drafts/{id}/unschedule", reviewer, s.unscheduleDraft)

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
	s.handle("POST /api/accounts/verify-all", admin, s.verifyAllAccounts)
	s.handle("POST /api/accounts/{id}/test", admin, s.testAccount)
	s.handle("POST /api/accounts/{id}/refresh", admin, s.refreshAccount)

	// Campaigns, templates, suggestions, reports, dashboard.
	s.handle("GET /api/campaigns", anyUser, s.listCampaigns)
	s.handle("POST /api/campaigns", editor, s.createCampaign)
	s.handle("GET /api/campaigns/templates", anyUser, s.listCampaignTemplates)
	s.handle("POST /api/campaigns/from-template", editor, s.createCampaignFromTemplate)
	s.handle("GET /api/campaigns/suggestions", anyUser, s.listCampaignSuggestions)
	s.handle("POST /api/campaigns/suggestions/{id}/accept", editor, s.acceptCampaignSuggestion)
	s.handle("POST /api/campaigns/suggestions/{id}/dismiss", editor, s.dismissCampaignSuggestion)
	s.handle("PATCH /api/campaigns/{id}", editor, s.updateCampaign)
	s.handle("DELETE /api/campaigns/{id}", editor, s.deleteCampaign)
	s.handle("GET /api/campaigns/{id}/report", anyUser, s.campaignReport)
	s.handle("GET /api/analytics/performance", anyUser, s.performanceAnalytics)
	s.handle("GET /api/dashboard", anyUser, s.dashboard)

	// MCP servers, media providers, routing, budgets & assets.
	s.handle("GET /api/media/assets/{id}", anyUser, s.getMediaAsset)
	s.handle("GET /api/media/settings", anyUser, s.getMediaSettings)
	s.handle("PATCH /api/media/providers/gemini", admin, s.patchGeminiProvider)
	s.handle("POST /api/media/providers/gemini/test", admin, s.testGeminiProvider)
	s.handle("PUT /api/media/routing", admin, s.putMediaRouting)
	s.handle("GET /api/media/budgets", anyUser, s.listMediaBudgets)
	s.handle("PUT /api/media/budgets/{providerId}", admin, s.putMediaBudget)
	s.handle("POST /api/media/budgets/{providerId}/reset", admin, s.resetMediaBudget)
	s.handle("GET /api/mcp/presets", anyUser, s.listMCPPresets)
	s.handle("GET /api/mcp/servers", anyUser, s.listMCPServers)
	s.handle("GET /api/mcp/servers/{id}", anyUser, s.getMCPServer)
	s.handle("POST /api/mcp/servers", admin, s.createMCPServer)
	s.handle("PATCH /api/mcp/servers/{id}", admin, s.patchMCPServer)
	s.handle("DELETE /api/mcp/servers/{id}", admin, s.deleteMCPServer)
	s.handle("POST /api/mcp/servers/{id}/test", admin, s.testMCPServer)
	s.handle("GET /api/mcp/servers/{id}/tools", admin, s.listMCPServerTools)

	// Publishing autopilot.
	s.handle("GET /api/autopilot/status", anyUser, s.autopilotStatus)
	s.handle("POST /api/autopilot/token-refresh", admin, s.autopilotTokenRefresh)
	s.handle("POST /api/autopilot/crosspost", editor, s.autopilotCrosspost)
	s.handle("POST /api/autopilot/retry-failed", reviewer, s.autopilotRetryFailed)

	// Google Flow Prompt-Studio.
	s.handle("GET /api/flow/presets", anyUser, s.flowPresets)
	s.handle("GET /api/flow/context-items", anyUser, s.flowContextItems)
	s.handle("GET /api/flow/prompts", anyUser, s.listFlowPrompts)
	s.handle("POST /api/flow/prompts", editor, s.createFlowPrompt)
	s.handle("GET /api/flow/prompts/{id}", anyUser, s.getFlowPrompt)
	s.handle("DELETE /api/flow/prompts/{id}", editor, s.deleteFlowPrompt)

	// Automatic Media-Inbox (Watch-Folder + HTTP Upload).
	s.handle("GET /api/media/inbox/status", anyUser, s.mediaInboxStatus)
	s.handle("GET /api/media/inbox", anyUser, s.listMediaInbox)
	s.handle("POST /api/media/inbox/upload", editor, s.uploadMediaInbox)
	s.handle("POST /api/media/inbox/scan", editor, s.scanMediaInbox)
	s.handle("GET /api/media/inbox/{id}", anyUser, s.getMediaInbox)
	s.handle("GET /api/media/inbox/{id}/file", anyUser, s.serveMediaInboxFile)
	s.handle("GET /api/media/inbox/{id}/voiceover", anyUser, s.serveMediaInboxVoiceover)
	s.handle("POST /api/media/inbox/{id}/assign", editor, s.assignMediaInbox)
	s.handle("POST /api/media/inbox/{id}/process", editor, s.processMediaInbox)
	s.handle("DELETE /api/media/inbox/{id}", editor, s.deleteMediaInbox)

	// Unknown API paths answer JSON 404; everything else is the frontend.
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", "Diesen API-Endpunkt gibt es nicht.", nil)
	})
	s.mux.Handle("/", s.frontend())
}
