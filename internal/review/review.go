// Package review owns the status machine of platform drafts (ARCHITECTURE
// section 8). Every status change of a draft goes through a Service: it
// checks that the transition is allowed, performs it as a conditional update
// in the store (so concurrent requests or app instances cannot race), and
// writes a review_event plus an audit entry in the same transaction.
//
// Status machine:
//
//	DRAFT      -> IN_REVIEW (submit), APPROVED (auto-approve)
//	IN_REVIEW  -> APPROVED (approve, auto-approve), REJECTED (reject)
//	APPROVED   -> SCHEDULED (schedule), DRAFT (unschedule), IN_REVIEW (edit)
//	REJECTED   -> DRAFT (reopen, edit)
//	SCHEDULED  -> PUBLISHING (scheduler), DRAFT (unschedule), IN_REVIEW (edit),
//	              APPROVED (last planned entry cancelled; approval kept)
//	PUBLISHING -> PUBLISHED, FAILED, SCHEDULED (retry later / next occurrence)
//	FAILED     -> SCHEDULED (retry), DRAFT (unschedule), IN_REVIEW (edit)
//	PUBLISHED  -> (final)
//
// Only the selected variant of a post and platform may be approved,
// scheduled, retried or published (ErrNotSelected); there is no A/B
// publishing of several variants.
//
// An approval is valid for exactly one version (approved_version). Editing an
// APPROVED, SCHEDULED or FAILED draft increments the version, clears the
// approval, cancels its planned schedule entries, removes its recurrences and
// moves it back to IN_REVIEW.
package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Well-known actors used by automatic transitions.
const (
	ActorAutoApprove = "system:auto-approve"
	ActorScheduler   = "system:scheduler"
)

// Review actions as stored in review_event.action. The audit action is
// "draft." + action.
const (
	ActionSubmit      = "submit"
	ActionApprove     = "approve"
	ActionAutoApprove = "auto-approve"
	ActionReject      = "reject"
	ActionEdit        = "edit"
	ActionSelect      = "select"
	ActionReopen      = "reopen"
	ActionSchedule    = "schedule"
	ActionUnschedule  = "unschedule"
	ActionPublishing  = "publishing"
	ActionPublished   = "published"
	ActionRequeue     = "requeue"
	ActionFailed      = "failed"
	ActionRetry       = "retry"
	ActionUnplanned   = "unplanned"
)

// AuditTargetType is the audit_log.target_type of draft transitions.
const AuditTargetType = "draft"

var (
	// ErrInvalidTransition is returned when the draft's current status does
	// not allow the requested action.
	ErrInvalidTransition = errors.New("review: transition not allowed")
	// ErrCommentRequired is returned by Reject without a comment.
	ErrCommentRequired = errors.New("review: comment required")
	// ErrNotApproved is returned when an action needs a valid approval of
	// the current version (approved_version == version) and there is none.
	ErrNotApproved = errors.New("review: current version is not approved")
	// ErrActorRequired is returned when no actor is given.
	ErrActorRequired = errors.New("review: actor required")
	// ErrNotSelected is returned when a draft that is not the selected
	// variant of its post and platform is to be approved, scheduled,
	// retried or published. Only one variant per post and platform goes
	// out; there is no A/B publishing. It also matches ErrInvalidTransition.
	ErrNotSelected error = notSelectedError{}
	// ErrResetRequired is returned by PrepareRegenerate for an APPROVED,
	// SCHEDULED or FAILED draft when the caller did not confirm that the
	// approval and the plan are withdrawn.
	ErrResetRequired = errors.New("review: regenerating withdraws the approval; confirmation required")
)

type notSelectedError struct{}

func (notSelectedError) Error() string        { return "review: draft is not the selected variant" }
func (notSelectedError) Is(target error) bool { return target == ErrInvalidTransition }

// TransitionError describes a rejected transition. It matches
// ErrInvalidTransition with errors.Is.
type TransitionError struct {
	Action string
	From   domain.DraftStatus
	To     domain.DraftStatus
}

func (e *TransitionError) Error() string {
	if e.To == "" {
		return fmt.Sprintf("review: %s not allowed in status %s", e.Action, e.From)
	}
	return fmt.Sprintf("review: %s not allowed: %s -> %s", e.Action, e.From, e.To)
}

func (e *TransitionError) Is(target error) bool { return target == ErrInvalidTransition }

var transitions = map[domain.DraftStatus][]domain.DraftStatus{
	domain.DraftDraft:      {domain.DraftInReview, domain.DraftApproved},
	domain.DraftInReview:   {domain.DraftApproved, domain.DraftRejected},
	domain.DraftApproved:   {domain.DraftScheduled, domain.DraftDraft, domain.DraftInReview},
	domain.DraftRejected:   {domain.DraftDraft},
	domain.DraftScheduled:  {domain.DraftPublishing, domain.DraftDraft, domain.DraftInReview, domain.DraftApproved},
	domain.DraftPublishing: {domain.DraftPublished, domain.DraftFailed, domain.DraftScheduled},
	domain.DraftFailed:     {domain.DraftScheduled, domain.DraftDraft, domain.DraftInReview},
	domain.DraftPublished:  nil,
}

// CanTransition reports whether the status machine allows from -> to.
func CanTransition(from, to domain.DraftStatus) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// IsApproved reports whether the draft's current version is approved.
func IsApproved(d *domain.PlatformDraft) bool {
	return d != nil && d.ApprovedVersion != nil && *d.ApprovedVersion == d.Version
}

// Validator computes warnings for a draft (e.g. connector validation and
// forbidden phrases). It must not perform slow I/O.
type Validator func(ctx context.Context, d *domain.PlatformDraft) []domain.Warning

// Options configure a Service.
type Options struct {
	// Validate, when set, recomputes the warnings stored on a draft on
	// every Edit. It runs outside the draft row lock transaction.
	Validate Validator
	// ValidateLocal, when set, recomputes warnings without slow I/O inside
	// a transaction (e.g. when the draft changed between pre-validation and
	// locking, or when Validate is nil).
	ValidateLocal Validator
}

// Service performs draft transitions. It is safe for concurrent use.
type Service struct {
	st   *store.Store
	opts Options
}

// New returns a review service on st.
func New(st *store.Store, opts Options) *Service {
	return &Service{st: st, opts: opts}
}

// WithStore returns a copy of the service that uses q, typically a store
// bound to a transaction (store.WithTx), so that transitions take part in
// the caller's transaction.
func (s *Service) WithStore(q *store.Store) *Service {
	return &Service{st: q, opts: s.opts}
}

// WithoutValidators returns a copy of the service with Validate and
// ValidateLocal cleared, for callers that already computed warnings outside
// the row lock transaction.
func (s *Service) WithoutValidators() *Service {
	opts := s.opts
	opts.Validate = nil
	opts.ValidateLocal = nil
	return &Service{st: s.st, opts: opts}
}

// change describes one transition.
type change struct {
	action  string
	actor   string
	comment string
	// allowedFrom restricts the start statuses (nil = any start status that
	// may reach to).
	allowedFrom []domain.DraftStatus
	to          domain.DraftStatus
	// expectVersion requires the current version (approve exactly what was seen).
	expectVersion *int
	// needApproval requires approved_version == version before the change.
	needApproval bool
	// needSelected requires the draft to be the selected variant (or the
	// only one) of its post and platform.
	needSelected bool
	setApproved  bool
	clearApprove bool
	// cancelEntries cancels PLANNED/DUE entries and removes recurrences.
	cancelEntries bool
	details       map[string]any
}

func (c *change) fromAllowed(from domain.DraftStatus) bool {
	if c.allowedFrom == nil {
		return true
	}
	for _, s := range c.allowedFrom {
		if s == from {
			return true
		}
	}
	return false
}

// apply runs c inside a transaction.
func (s *Service) apply(ctx context.Context, id uuid.UUID, c change) (*domain.PlatformDraft, error) {
	if strings.TrimSpace(c.actor) == "" {
		return nil, ErrActorRequired
	}
	var out *domain.PlatformDraft
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		cur, err := q.GetDraftForUpdate(ctx, id)
		if err != nil {
			return err
		}
		upd, err := s.applyLocked(ctx, q, cur, c)
		if err != nil {
			return err
		}
		out = upd
		return nil
	})
	return out, err
}

// applyLocked executes c against an already-locked draft row inside q's transaction.
func (s *Service) applyLocked(ctx context.Context, q *store.Store, cur *domain.PlatformDraft, c change) (*domain.PlatformDraft, error) {
	if !c.fromAllowed(cur.Status) || !CanTransition(cur.Status, c.to) {
		return nil, &TransitionError{Action: c.action, From: cur.Status, To: c.to}
	}
	if c.expectVersion != nil && *c.expectVersion != cur.Version {
		return nil, fmt.Errorf("%w: draft is at version %d, not %d", store.ErrVersionConflict, cur.Version, *c.expectVersion)
	}
	if c.needApproval && !IsApproved(cur) {
		return nil, ErrNotApproved
	}
	if c.needSelected {
		if err := checkSelected(ctx, q, cur); err != nil {
			return nil, err
		}
	}
	v := cur.Version
	upd, err := q.UpdateDraftStatus(ctx, cur.ID, cur.Status, c.to, store.DraftStatusUpdate{
		By: c.actor, ExpectVersion: &v, SetApprovedVersion: c.setApproved, ClearApprovedVersion: c.clearApprove,
	})
	if err != nil {
		return nil, err
	}
	if c.cancelEntries {
		if err := cancelSchedule(ctx, q, cur.ID); err != nil {
			return nil, err
		}
	}
	if err := record(ctx, q, upd, c.actor, c.action, cur.Status, c.to, c.comment, c.details); err != nil {
		return nil, err
	}
	return upd, nil
}

// checkSelected returns ErrNotSelected unless d is the selected variant of
// its post and platform or has no sibling variant on that platform.
func checkSelected(ctx context.Context, q *store.Store, d *domain.PlatformDraft) error {
	if d.Selected {
		return nil
	}
	siblings, err := q.ListDraftsByPost(ctx, d.PostID)
	if err != nil {
		return err
	}
	for _, sib := range siblings {
		if sib.ID != d.ID && sib.Platform == d.Platform {
			return ErrNotSelected
		}
	}
	return nil
}

// cancelSchedule cancels open entries and removes the recurrences of a draft
// so that the rolling generator does not extend them when the draft is
// scheduled again.
func cancelSchedule(ctx context.Context, q *store.Store, draftID uuid.UUID) error {
	if _, err := q.CancelDraftEntries(ctx, draftID); err != nil {
		return err
	}
	recs, err := q.ListRecurrencesByDraft(ctx, draftID)
	if err != nil {
		return err
	}
	for _, r := range recs {
		if err := q.DeleteRecurrence(ctx, r.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// record writes the review event and the audit entry of a transition.
func record(ctx context.Context, q *store.Store, d *domain.PlatformDraft, actor, action string,
	from, to domain.DraftStatus, comment string, extra map[string]any) error {
	if err := q.InsertReviewEvent(ctx, &domain.ReviewEvent{
		DraftID: d.ID, Actor: actor, Action: action, FromStatus: from, ToStatus: to,
		Comment: comment, DraftVersion: d.Version,
	}); err != nil {
		return err
	}
	details := map[string]any{"from": from, "to": to, "version": d.Version, "platform": d.Platform}
	if comment != "" {
		details["comment"] = comment
	}
	for k, v := range extra {
		details[k] = v
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return q.InsertAudit(ctx, &domain.AuditEntry{
		Actor: actor, Action: "draft." + action, TargetType: AuditTargetType, TargetID: d.ID.String(), Details: raw,
	})
}

// Submit moves a DRAFT to IN_REVIEW.
func (s *Service) Submit(ctx context.Context, id uuid.UUID, actor string) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionSubmit, actor: actor, to: domain.DraftInReview,
		allowedFrom: []domain.DraftStatus{domain.DraftDraft}})
}

// Approve approves the current version of an IN_REVIEW draft and sets
// approved_version = version.
func (s *Service) Approve(ctx context.Context, id uuid.UUID, actor, comment string) (*domain.PlatformDraft, error) {
	return s.ApproveVersion(ctx, id, nil, actor, comment)
}

// ApproveVersion is Approve with an optimistic version check: when version
// is non-nil the draft must still be at that version (the one the reviewer
// saw), otherwise store.ErrVersionConflict is returned.
func (s *Service) ApproveVersion(ctx context.Context, id uuid.UUID, version *int, actor, comment string) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionApprove, actor: actor, comment: comment, to: domain.DraftApproved,
		allowedFrom: []domain.DraftStatus{domain.DraftInReview}, expectVersion: version, setApproved: true,
		needSelected: true})
}

// AutoApprove approves a DRAFT or IN_REVIEW draft with the actor
// system:auto-approve (sources with autoApprove). The event is visible in the
// review history and the audit log.
func (s *Service) AutoApprove(ctx context.Context, id uuid.UUID, comment string) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionAutoApprove, actor: ActorAutoApprove, comment: comment,
		to: domain.DraftApproved, allowedFrom: []domain.DraftStatus{domain.DraftDraft, domain.DraftInReview}, setApproved: true,
		needSelected: true})
}

// Reject moves an IN_REVIEW draft to REJECTED. A comment is required.
func (s *Service) Reject(ctx context.Context, id uuid.UUID, actor, comment string) (*domain.PlatformDraft, error) {
	return s.RejectVersion(ctx, id, nil, actor, comment)
}

// RejectVersion is Reject with an optimistic version check like
// ApproveVersion: when version is non-nil the draft must still be at that
// version, otherwise store.ErrVersionConflict is returned.
func (s *Service) RejectVersion(ctx context.Context, id uuid.UUID, version *int, actor, comment string) (*domain.PlatformDraft, error) {
	if strings.TrimSpace(comment) == "" {
		return nil, ErrCommentRequired
	}
	return s.apply(ctx, id, change{action: ActionReject, actor: actor, comment: comment, to: domain.DraftRejected,
		allowedFrom: []domain.DraftStatus{domain.DraftInReview}, expectVersion: version, clearApprove: true})
}

// Reopen moves a REJECTED draft back to DRAFT (e.g. before regenerating).
func (s *Service) Reopen(ctx context.Context, id uuid.UUID, actor, comment string) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionReopen, actor: actor, comment: comment, to: domain.DraftDraft,
		allowedFrom: []domain.DraftStatus{domain.DraftRejected}})
}

// Unschedule withdraws an APPROVED, SCHEDULED or FAILED draft back to DRAFT:
// the approval is cleared, open schedule entries are cancelled and the
// draft's recurrences are removed.
func (s *Service) Unschedule(ctx context.Context, id uuid.UUID, actor, comment string) (*domain.PlatformDraft, error) {
	return s.UnscheduleVersion(ctx, id, nil, actor, comment)
}

// UnscheduleVersion is Unschedule with an optimistic version check like
// ApproveVersion: when version is non-nil the draft must still be at that
// version, otherwise store.ErrVersionConflict is returned.
func (s *Service) UnscheduleVersion(ctx context.Context, id uuid.UUID, version *int, actor, comment string) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionUnschedule, actor: actor, comment: comment, to: domain.DraftDraft,
		allowedFrom:   []domain.DraftStatus{domain.DraftApproved, domain.DraftScheduled, domain.DraftFailed},
		expectVersion: version, clearApprove: true, cancelEntries: true})
}

// MarkScheduled moves an APPROVED draft with a valid approval to SCHEDULED.
// A draft that is already SCHEDULED is returned unchanged (adding further
// entries). Used by package schedule inside its transaction (WithStore);
// the draft row stays locked until that transaction ends, so a concurrent
// Edit or Unschedule cannot miss the entries it adds.
func (s *Service) MarkScheduled(ctx context.Context, id uuid.UUID, actor string, details map[string]any) (*domain.PlatformDraft, error) {
	if strings.TrimSpace(actor) == "" {
		return nil, ErrActorRequired
	}
	var out *domain.PlatformDraft
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		d, err := q.GetDraftForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if d.Status == domain.DraftScheduled {
			if !IsApproved(d) {
				return ErrNotApproved
			}
			if err := checkSelected(ctx, q, d); err != nil {
				return err
			}
			out = d
			return nil
		}
		res, err := s.applyLocked(ctx, q, d, change{action: ActionSchedule, actor: actor, to: domain.DraftScheduled,
			allowedFrom: []domain.DraftStatus{domain.DraftApproved}, needApproval: true, needSelected: true, details: details})
		if err != nil {
			return err
		}
		out = res
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// MarkUnplanned moves a SCHEDULED draft back to APPROVED, keeping the
// approval. Package schedule calls it when the last open entry of a draft
// was cancelled and no recurrence remains.
func (s *Service) MarkUnplanned(ctx context.Context, id uuid.UUID, actor, comment string) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionUnplanned, actor: actor, comment: comment, to: domain.DraftApproved,
		allowedFrom: []domain.DraftStatus{domain.DraftScheduled}})
}

// StartPublishing moves a SCHEDULED draft to PUBLISHING. version must equal
// both the draft's current version and its approved_version; otherwise
// store.ErrVersionConflict or ErrNotApproved is returned.
func (s *Service) StartPublishing(ctx context.Context, id uuid.UUID, version int, details map[string]any) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionPublishing, actor: ActorScheduler, to: domain.DraftPublishing,
		allowedFrom: []domain.DraftStatus{domain.DraftScheduled}, expectVersion: &version, needApproval: true,
		needSelected: true, details: details})
}

// FinishPublishing ends a PUBLISHING phase. to is PUBLISHED (done),
// SCHEDULED (transient error retried later, or further occurrences of a
// recurring draft remain) or FAILED.
func (s *Service) FinishPublishing(ctx context.Context, id uuid.UUID, to domain.DraftStatus, action, comment string, details map[string]any) (*domain.PlatformDraft, error) {
	if action == "" {
		switch to {
		case domain.DraftPublished:
			action = ActionPublished
		case domain.DraftFailed:
			action = ActionFailed
		default:
			action = ActionRequeue
		}
	}
	return s.apply(ctx, id, change{action: action, actor: ActorScheduler, comment: comment, to: to,
		allowedFrom: []domain.DraftStatus{domain.DraftPublishing}, details: details})
}

// Retry moves a FAILED draft with a valid approval back to SCHEDULED.
func (s *Service) Retry(ctx context.Context, id uuid.UUID, actor string, details map[string]any) (*domain.PlatformDraft, error) {
	return s.apply(ctx, id, change{action: ActionRetry, actor: actor, to: domain.DraftScheduled,
		allowedFrom: []domain.DraftStatus{domain.DraftFailed}, needApproval: true, needSelected: true, details: details})
}

// SelectVariant marks the draft as the selected variant of its post and
// platform (the other variants are deselected). The status is unchanged.
// It fails with ErrInvalidTransition when the draft is PUBLISHING or
// PUBLISHED, or when the currently selected sibling is SCHEDULED, FAILED,
// PUBLISHING or PUBLISHED (withdraw its plan first).
func (s *Service) SelectVariant(ctx context.Context, id uuid.UUID, actor string) (*domain.PlatformDraft, error) {
	if strings.TrimSpace(actor) == "" {
		return nil, ErrActorRequired
	}
	var out *domain.PlatformDraft
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		// SelectDraftVariant rewrites every sibling; lock them all in id
		// order first so concurrent selections cannot deadlock.
		if err := q.LockDraftVariants(ctx, id); err != nil {
			return err
		}
		cur, err := q.GetDraftForUpdate(ctx, id)
		if err != nil {
			return err
		}
		if cur.Status == domain.DraftPublishing || cur.Status == domain.DraftPublished {
			return &TransitionError{Action: ActionSelect, From: cur.Status}
		}
		// The selection also stays with a sibling that is being or was
		// published; moving it would hide which variant went out. A
		// sibling with a plan (SCHEDULED, FAILED) keeps it too: only the
		// selected variant may be published, so moving the selection would
		// silently break its plan.
		siblings, err := q.ListDraftsByPost(ctx, cur.PostID)
		if err != nil {
			return err
		}
		for _, sib := range siblings {
			if sib.ID != id && sib.Platform == cur.Platform && sib.Selected &&
				(sib.Status == domain.DraftPublishing || sib.Status == domain.DraftPublished ||
					sib.Status == domain.DraftScheduled || sib.Status == domain.DraftFailed) {
				return &TransitionError{Action: ActionSelect, From: sib.Status}
			}
		}
		if err := q.SelectDraftVariant(ctx, id); err != nil {
			return err
		}
		cur.Selected = true
		if err := record(ctx, q, cur, actor, ActionSelect, cur.Status, cur.Status, "", nil); err != nil {
			return err
		}
		out = cur
		return nil
	})
	return out, err
}

// EditInput is a partial update of a draft's content. Nil fields keep the
// current value.
type EditInput struct {
	// Version, when non-zero, must equal the draft's current version
	// (optimistic locking); otherwise store.ErrVersionConflict.
	Version  int
	Text     *string
	Hashtags *[]string
	LinkURL  *string
	// AccountID sets the account; ClearAccount removes it.
	AccountID    *uuid.UUID
	ClearAccount bool
	Media        *json.RawMessage
	// Options replaces platform-specific options; nil keeps the current value,
	// empty JSON, null or {} clears the stored options.
	Options *json.RawMessage
	// Warnings replaces the stored warnings unless Options.Validate is set
	// (then warnings are recomputed).
	Warnings *[]domain.Warning
	Comment  string
}

func (in EditInput) hasNonOptionFields() bool {
	return in.Text != nil || in.Hashtags != nil || in.LinkURL != nil ||
		in.AccountID != nil || in.ClearAccount || in.Media != nil || in.Warnings != nil
}

// normalizeOptions canonicalizes JSON for comparison and storage, returning
// nil for empty input, null, or an empty object ({}).
func normalizeOptions(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return trimmed
	}
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok && len(m) == 0 {
		return nil
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return trimmed
	}
	out, err := json.Marshal(v)
	if err != nil {
		return trimmed
	}
	if bytes.Equal(out, []byte("{}")) || bytes.Equal(out, []byte("null")) {
		return nil
	}
	return out
}

func optionsEqual(a, b json.RawMessage) bool {
	return bytes.Equal(normalizeOptions(a), normalizeOptions(b))
}

var errEditRetry = errors.New("review: draft changed during edit pre-validation")

func applyEdit(cur *domain.PlatformDraft, in EditInput) domain.PlatformDraft {
	next := *cur
	if in.Text != nil {
		next.Text = *in.Text
	}
	if in.Hashtags != nil {
		next.Hashtags = append([]string{}, (*in.Hashtags)...)
	}
	if in.LinkURL != nil {
		next.LinkURL = *in.LinkURL
	}
	if in.ClearAccount {
		next.AccountID = nil
	} else if in.AccountID != nil {
		a := *in.AccountID
		next.AccountID = &a
	}
	if in.Media != nil {
		next.Media = *in.Media
	}
	if in.Options != nil {
		next.Options = normalizeOptions(*in.Options)
	}
	if in.Warnings != nil {
		next.Warnings = *in.Warnings
	}
	return next
}

// Edit changes the content of a draft and increments its version. PUBLISHING
// and PUBLISHED drafts cannot be edited. APPROVED, SCHEDULED and FAILED
// drafts go back to IN_REVIEW (approval cleared, open entries cancelled,
// recurrences removed); REJECTED drafts go back to DRAFT; DRAFT and
// IN_REVIEW keep their status.
func (s *Service) Edit(ctx context.Context, id uuid.UUID, in EditInput, actor string) (*domain.PlatformDraft, error) {
	if strings.TrimSpace(actor) == "" {
		return nil, ErrActorRequired
	}
	const maxRetries = 2
	for attempt := 0; attempt <= maxRetries; attempt++ {
		var pre *domain.PlatformDraft
		var preWarnings []domain.Warning
		skipPreValidate := false
		if s.opts.Validate != nil {
			var err error
			pre, err = s.st.GetDraft(ctx, id)
			if err != nil {
				return nil, err
			}
			if pre.Status == domain.DraftPublishing || pre.Status == domain.DraftPublished {
				return nil, &TransitionError{Action: ActionEdit, From: pre.Status}
			}
			if in.Version != 0 && in.Version != pre.Version {
				return nil, fmt.Errorf("%w: draft is at version %d, not %d", store.ErrVersionConflict, pre.Version, in.Version)
			}
			skipPreValidate = !in.hasNonOptionFields() && in.Options != nil && optionsEqual(pre.Options, *in.Options)
			if !skipPreValidate {
				candidate := applyEdit(pre, in)
				preWarnings = s.opts.Validate(ctx, &candidate)
			}
		}
		var out *domain.PlatformDraft
		err := s.st.WithTx(ctx, func(q *store.Store) error {
			cur, err := q.GetDraftForUpdate(ctx, id)
			if err != nil {
				return err
			}
			if cur.Status == domain.DraftPublishing || cur.Status == domain.DraftPublished {
				return &TransitionError{Action: ActionEdit, From: cur.Status}
			}
			if in.Version != 0 && in.Version != cur.Version {
				return fmt.Errorf("%w: draft is at version %d, not %d", store.ErrVersionConflict, cur.Version, in.Version)
			}
			optionsChanged := in.Options != nil && !optionsEqual(cur.Options, *in.Options)
			if !in.hasNonOptionFields() && in.Options != nil && !optionsChanged {
				out = cur
				return nil
			}
			next := applyEdit(cur, in)
			switch {
			case s.opts.Validate != nil:
				if pre != nil && cur.Version == pre.Version && !skipPreValidate {
					next.Warnings = preWarnings
				} else if s.opts.ValidateLocal != nil {
					next.Warnings = s.opts.ValidateLocal(ctx, &next)
				} else {
					return errEditRetry
				}
			case s.opts.ValidateLocal != nil:
				next.Warnings = s.opts.ValidateLocal(ctx, &next)
			}
			upd, err := q.UpdateDraftContent(ctx, id, cur.Version, store.DraftContent{
				Text: next.Text, Hashtags: next.Hashtags, LinkURL: next.LinkURL, AccountID: next.AccountID,
				Media: next.Media, Options: next.Options, Warnings: next.Warnings,
			}, actor)
			if err != nil {
				return err
			}
			to := cur.Status
			switch cur.Status {
			case domain.DraftApproved, domain.DraftScheduled, domain.DraftFailed:
				to = domain.DraftInReview
			case domain.DraftRejected:
				to = domain.DraftDraft
			}
			if to != cur.Status || upd.ApprovedVersion != nil {
				v := upd.Version
				upd, err = q.UpdateDraftStatus(ctx, id, cur.Status, to, store.DraftStatusUpdate{
					By: actor, ExpectVersion: &v, ClearApprovedVersion: true,
				})
				if err != nil {
					return err
				}
			}
			if cur.Status == domain.DraftApproved || cur.Status == domain.DraftScheduled || cur.Status == domain.DraftFailed {
				if err := cancelSchedule(ctx, q, id); err != nil {
					return err
				}
			}
			extra := map[string]any{"previousVersion": cur.Version}
			if cur.Status == domain.DraftApproved || cur.Status == domain.DraftScheduled || cur.Status == domain.DraftFailed {
				// Visible in the history: the new text replaced an approved or
				// planned one, whose approval and plan are gone with it.
				extra["approvalWithdrawn"] = true
			}
			if err := record(ctx, q, upd, actor, ActionEdit, cur.Status, to, in.Comment, extra); err != nil {
				return err
			}
			out = upd
			return nil
		})
		if errors.Is(err, errEditRetry) {
			if attempt < maxRetries {
				continue
			}
			return nil, fmt.Errorf("%w: draft changed concurrently during edit", store.ErrVersionConflict)
		}
		return out, err
	}
	return nil, fmt.Errorf("%w: draft changed concurrently during edit", store.ErrVersionConflict)
}

// PrepareRegenerate checks, with the draft row locked, whether a draft may be
// rewritten, and withdraws the approval and the plan of an APPROVED,
// SCHEDULED or FAILED draft (back to DRAFT, open entries cancelled) when
// confirmReset is set (version, when set, must then equal the draft's
// current version); without it such a draft yields ErrResetRequired.
// Status check and withdrawal happen in one transaction, so a draft approved
// or scheduled concurrently cannot slip past the confirmation. PUBLISHING
// and PUBLISHED drafts yield ErrInvalidTransition.
//
// A rewrite result that arrives after the draft was approved or scheduled
// again is applied through Edit, which withdraws that approval and plan in
// the same transaction as the text change (back to IN_REVIEW), so an
// approved text is never replaced silently.
func (s *Service) PrepareRegenerate(ctx context.Context, id uuid.UUID, version *int, confirmReset bool, actor, comment string) (*domain.PlatformDraft, error) {
	if strings.TrimSpace(actor) == "" {
		return nil, ErrActorRequired
	}
	var out *domain.PlatformDraft
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		cur, err := q.GetDraftForUpdate(ctx, id)
		if err != nil {
			return err
		}
		switch cur.Status {
		case domain.DraftPublishing, domain.DraftPublished:
			return &TransitionError{Action: ActionEdit, From: cur.Status}
		case domain.DraftApproved, domain.DraftScheduled, domain.DraftFailed:
			if !confirmReset {
				return ErrResetRequired
			}
			upd, err := s.WithStore(q).UnscheduleVersion(ctx, id, version, actor, comment)
			if err != nil {
				return err
			}
			out = upd
			return nil
		}
		out = cur
		return nil
	})
	return out, err
}
