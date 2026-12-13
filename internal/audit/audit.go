// Package audit writes audit_log entries for logins, configuration changes,
// approvals, CLI installations and login sessions.
package audit

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Common action names. Other packages may use their own "area.verb" names.
// Stored values must never change: the audit filter matches old rows by them.
const (
	ActionSetupComplete     = "setup.complete"
	ActionLogin             = "auth.login"
	ActionLoginFailed       = "auth.login_failed"
	ActionLogout            = "auth.logout"
	ActionUserCreate        = "user.create"
	ActionUserUpdate        = "user.update"
	ActionUserDelete        = "user.delete"
	ActionUserPasswordReset = "user.password_reset"
	// ActionUserPasswordChange is a user changing their own password.
	ActionUserPasswordChange    = "user.password_change"
	ActionConfigUpdate          = "config.update"
	ActionConfigRestore         = "config.restore"
	ActionConfigImport          = "config.import"
	ActionDraftApprove          = "draft.approve"
	ActionDraftReject           = "draft.reject"
	ActionAdapterInstall        = "llm.install"
	ActionAdapterUninstall      = "llm.uninstall"
	ActionAdapterLogin          = "llm.login"
	ActionAdapterToken          = "llm.token"
	ActionAccountCreate         = "account.create"
	ActionAccountDelete         = "account.delete"
	ActionAccountTest           = "account.test"
	ActionAccountRefresh        = "account.refresh"
	ActionAccountVerifyAll      = "account.verify_all"
	ActionOAuthClientUpdate     = "oauth.client.update"
	ActionAdapterUnpause        = "llm.unpause"
	ActionAdapterProbe          = "llm.probe"
	ActionJobRetry              = "llm.job_retry"
	ActionSlotCreate            = "slot.create"
	ActionSlotUpdate            = "slot.update"
	ActionSlotDelete            = "slot.delete"
	ActionCampaignCreate        = "campaign.create"
	ActionCampaignUpdate        = "campaign.update"
	ActionCampaignDelete            = "campaign.delete"
	ActionCampaignSuggestionAccept  = "campaign.suggestion.accept"
	ActionCampaignSuggestionDismiss = "campaign.suggestion.dismiss"
	ActionSourceCreate              = "source.create"
	ActionSourceUpdate              = "source.update"
	ActionSourceDelete              = "source.delete"
	ActionSourcePoll                = "source.poll"
	ActionSourceItemIdeas           = "source.item.ideas"
	ActionMCPServerCreate           = "mcp.server.create"
	ActionMCPServerUpdate           = "mcp.server.update"
	ActionMCPServerDelete           = "mcp.server.delete"
	ActionMCPServerTest             = "mcp.server.test"
	ActionAutopilotTokenRefresh     = "autopilot.token_refresh"
	ActionAutopilotCrosspost        = "autopilot.crosspost"
	ActionAutopilotRetryFailed      = "autopilot.retry_failed"
	ActionFlowPromptCreate          = "flow.prompt.create"
	ActionFlowPromptDelete          = "flow.prompt.delete"
	ActionMediaInboxUpload          = "media.inbox.upload"
	ActionMediaInboxScan            = "media.inbox.scan"
	ActionMediaInboxAssign          = "media.inbox.assign"
	ActionMediaInboxProcess         = "media.inbox.process"
	ActionMediaInboxDelete          = "media.inbox.delete"
	ActionMediaProviderUpdate       = "media.provider.update"
	ActionMediaProviderTest         = "media.provider.test"
	ActionMediaRoutingUpdate        = "media.routing.update"
	ActionMediaBudgetUpdate         = "media.budget.update"
	ActionMediaBudgetReset          = "media.budget.reset"
)

// Common target types.
const (
	TargetUser               = "user"
	TargetConfig             = "config"
	TargetDraft              = "draft"
	TargetAdapter            = "adapter"
	TargetAccount            = "account"
	TargetSystem             = "system"
	TargetPlatform           = "platform"
	TargetSlot               = "slot"
	TargetCampaign           = "campaign"
	TargetCampaignSuggestion = "campaign_suggestion"
	TargetSource             = "source"
	TargetSourceItem         = "source_item"
	TargetJob                = "llm_job"
	TargetMCPServer          = "mcp_server"
	TargetPost               = "post"
	TargetFlowPrompt         = "flow_prompt"
	TargetMediaInboxItem     = "media_inbox_item"
	TargetMediaProvider      = "media_provider"
)

// Inserter is the part of the store the logger needs
// (*store.Store implements it).
type Inserter interface {
	InsertAudit(ctx context.Context, e *domain.AuditEntry) error
}

// Logger writes audit entries. A nil *Logger is valid and does nothing, so
// callers do not need to check whether auditing is configured.
type Logger struct {
	st  Inserter
	log *slog.Logger
	now func() time.Time
}

// New creates a logger. log may be nil (slog.Default).
func New(st Inserter, log *slog.Logger) *Logger {
	if log == nil {
		log = slog.Default()
	}
	return &Logger{st: st, log: log, now: time.Now}
}

// Log records one entry. details is marshalled to JSON (nil = no details;
// json.RawMessage and []byte are used as is). It must never contain
// secrets. Errors are logged and returned; callers usually ignore them so
// that a failing audit write does not break the action itself.
func (l *Logger) Log(ctx context.Context, actor, action, targetType, targetID string, details any) error {
	if l == nil {
		return nil
	}
	e := domain.AuditEntry{Actor: actor, Action: action, TargetType: targetType, TargetID: targetID}
	switch d := details.(type) {
	case nil:
	case json.RawMessage:
		e.Details = d
	case []byte:
		e.Details = d
	default:
		b, err := json.Marshal(d)
		if err != nil {
			l.log.Error("audit: marshal details", "action", action, "err", err)
			return err
		}
		e.Details = b
	}
	return l.Record(ctx, &e)
}

// Record stores a prepared entry (CreatedAt defaults to now).
func (l *Logger) Record(ctx context.Context, e *domain.AuditEntry) error {
	if l == nil {
		return nil
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = l.now().UTC()
	}
	if e.Actor == "" {
		e.Actor = "system"
	}
	if err := l.st.InsertAudit(ctx, e); err != nil {
		l.log.Error("audit: insert failed", "action", e.Action, "actor", e.Actor, "err", err)
		return err
	}
	l.log.Info("audit", "action", e.Action, "actor", e.Actor, "targetType", e.TargetType, "targetId", e.TargetID)
	return nil
}
