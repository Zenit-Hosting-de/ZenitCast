package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Run executes maintenance once and then ticks every Config.Tick and runs
// maintenance every Config.MaintenanceInterval until ctx is cancelled. It
// returns nil on cancellation. Publishing in progress finishes its database
// writes even after cancellation.
func (s *Service) Run(ctx context.Context) error {
	if s.cfg.Registry == nil || s.cfg.Accounts == nil {
		return errors.New("schedule: Registry and Accounts are required to run the scheduler")
	}
	s.running.Store(true)
	defer s.running.Store(false)
	if err := s.Maintain(ctx); err != nil {
		s.log.Warn("schedule maintenance failed", "err", err)
	}
	tick := time.NewTicker(s.cfg.Tick)
	defer tick.Stop()
	maint := time.NewTicker(s.cfg.MaintenanceInterval)
	defer maint.Stop()
	var refreshCh <-chan time.Time
	if s.cfg.TokenRefresher != nil && s.cfg.TokenRefreshInterval > 0 {
		rt := time.NewTicker(s.cfg.TokenRefreshInterval)
		defer rt.Stop()
		refreshCh = rt.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if _, err := s.Tick(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("schedule tick failed", "err", err)
			}
		case <-maint.C:
			if err := s.Maintain(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("schedule maintenance failed", "err", err)
			}
		case <-refreshCh:
			if _, err := s.RefreshExpiringTokens(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("proactive token refresh failed", "err", err)
			}
		}
	}
}

// Maintain materialises recurrences, rebuilds the Redis index, refreshes
// expiring tokens and recovers stuck entries. Errors of the steps are joined.
func (s *Service) Maintain(ctx context.Context) error {
	_, err1 := s.MaterializeRecurrences(ctx)
	err2 := s.RebuildIndex(ctx)
	var err3, err4 error
	if s.cfg.TokenRefresher != nil {
		_, err3 = s.RefreshExpiringTokens(ctx)
	}
	if s.cfg.Registry != nil && s.cfg.Accounts != nil {
		_, err4 = s.RecoverStuck(ctx)
	}
	return errors.Join(err1, err2, err3, err4)
}

// materializeChunk is the number of recurrences MaterializeRecurrences
// handles per transaction. It is a constant, not a setting: it only trades
// round trips against transaction size (up to 24 occurrences per day and
// recurrence for the whole Horizon), and 500 keeps one transaction's rows,
// memory and lock time small while a failure affects a bounded set. A
// failed chunk is rolled back as a whole, logged with the ids of its
// recurrences and retried at the next maintenance run; no entry is lost
// because the cursors are advanced in the same transaction.
const materializeChunk = 500

// MaterializeRecurrences creates the entries of all recurrences of
// SCHEDULED drafts up to now+Horizon. Occurrences before now or not after a
// recurrence's latest materialised occurrence are never created, so the call
// is idempotent; moving an entry by hand does not change that cursor.
// Recurrences are handled in chunks, each with one insert and one cursor
// update in a transaction. It returns the number of created entries.
func (s *Service) MaterializeRecurrences(ctx context.Context) (int, error) {
	recs, err := s.st.ListActiveRecurrences(ctx)
	if err != nil {
		return 0, err
	}
	now := s.now()
	end := now.Add(s.cfg.Horizon)
	created := 0
	var errs []error
	for len(recs) > 0 {
		n := min(len(recs), materializeChunk)
		c, err := s.materialize(ctx, recs[:n], now, end)
		created += c
		if err != nil {
			errs = append(errs, err)
		}
		recs = recs[n:]
	}
	return created, errors.Join(errs...)
}

// materialize creates the entries of recs up to end and advances their
// cursors in one transaction.
func (s *Service) materialize(ctx context.Context, recs []store.ActiveRecurrence, now, end time.Time) (int, error) {
	var occ []store.Occurrence
	var ids []uuid.UUID
	var upto []time.Time
	for _, r := range recs {
		from := now
		if last := r.MaterializedUntil; last != nil && !last.Before(from) {
			from = last.Add(time.Second)
		}
		times, err := Occurrences(r.Recurrence, from, end)
		if err != nil {
			s.log.Warn("invalid recurrence", "recurrence", r.ID, "err", err)
			continue
		}
		if len(times) == 0 {
			continue
		}
		for _, t := range times {
			occ = append(occ, store.Occurrence{RecurrenceID: r.ID, PlannedAt: t})
		}
		ids = append(ids, r.ID)
		upto = append(upto, times[len(times)-1])
	}
	if len(occ) == 0 {
		return 0, nil
	}
	var added []domain.ScheduleEntry
	var err error
	for attempt := 1; ; attempt++ {
		err = s.st.WithTx(ctx, func(q *store.Store) error {
			var err error
			if added, err = q.CreateRecurrenceEntries(ctx, occ); err != nil {
				return err
			}
			return q.AdvanceRecurrences(ctx, ids, upto)
		})
		// ErrConflict: a recurrence was deleted while the insert ran (its
		// draft was unscheduled or edited). Run the chunk again; deleted
		// recurrences are skipped then.
		if err == nil || !errors.Is(err, store.ErrConflict) || attempt == 3 {
			break
		}
	}
	if err != nil {
		affected := make([]string, len(ids))
		for i, id := range ids {
			affected[i] = id.String()
		}
		s.log.Error("materialising recurrences failed, chunk rolled back; retried at the next maintenance run",
			"count", len(ids), "recurrences", affected, "err", err)
		return 0, fmt.Errorf("schedule: materialise %d recurrences: %w", len(ids), err)
	}
	s.indexAdd(ctx, added...)
	return len(added), nil
}

func (s *Service) shouldPoll(ctx context.Context, now time.Time) bool {
	s.mu.Lock()
	stale := now.Sub(s.lastPoll) >= s.cfg.FallbackPoll || now.Before(s.lastPoll)
	s.mu.Unlock()
	if stale {
		return true
	}
	due, ok := s.indexHasDue(ctx, now)
	return due || !ok
}

// Tick claims and publishes due entries once and returns how many entries
// were processed. It consults the Redis index first and only queries the
// database when something is due or FallbackPoll has passed.
func (s *Service) Tick(ctx context.Context) (int, error) {
	now := s.now()
	if !s.shouldPoll(ctx, now) {
		return 0, nil
	}
	s.mu.Lock()
	s.lastPoll = now
	s.mu.Unlock()
	total := 0
	for ctx.Err() == nil {
		entries, err := s.st.ClaimDue(ctx, now, s.cfg.ClaimBatch)
		if err != nil {
			return total, err
		}
		if len(entries) == 0 {
			break
		}
		for _, e := range entries {
			s.indexRemove(ctx, e.ID)
		}
		s.processAll(ctx, entries, false)
		total += len(entries)
		if len(entries) < s.cfg.ClaimBatch {
			break
		}
	}
	return total, nil
}

func (s *Service) processAll(ctx context.Context, entries []domain.ScheduleEntry, recovering bool) {
	sem := make(chan struct{}, s.cfg.Workers)
	var wg sync.WaitGroup
	for i, e := range entries {
		acquired := false
		select {
		case sem <- struct{}{}:
			acquired = true
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			// Shutdown: entries that have not started go back to PLANNED
			// (recovered entries simply stay DUE).
			if acquired {
				<-sem
			}
			if !recovering {
				s.unclaim(ctx, entries[i:]...)
			}
			break
		}
		wg.Add(1)
		go func(e domain.ScheduleEntry) {
			defer func() { <-sem; wg.Done() }()
			if err := s.process(ctx, e, recovering); err != nil {
				s.log.Error("publishing entry failed", "entry", e.ID, "draft", e.DraftID, "err", err)
			}
		}(e)
	}
	wg.Wait()
}

// unclaim puts claimed entries that were not processed back from DUE to
// PLANNED, without counting an attempt.
func (s *Service) unclaim(ctx context.Context, entries ...domain.ScheduleEntry) {
	dbctx := context.WithoutCancel(ctx)
	planned := make([]domain.ScheduleEntry, 0, len(entries))
	for _, e := range entries {
		x, err := s.st.UpdateScheduleEntryStatus(dbctx, e.ID, domain.ScheduleDue, domain.SchedulePlanned)
		if err != nil {
			if !errors.Is(err, store.ErrConflict) {
				s.log.Warn("putting back unprocessed entry failed; it is recovered later", "entry", e.ID, "err", err)
			}
			continue
		}
		planned = append(planned, *x)
	}
	s.indexAdd(dbctx, planned...)
}

// RecoverStuck processes DUE entries planned more than StuckAfter ago whose
// draft lock is free, e.g. after a crash while PUBLISHING. A publication
// that already has an external id is finalised without posting again.
func (s *Service) RecoverStuck(ctx context.Context) (int, error) {
	rows, err := s.st.ListScheduleEntries(ctx, store.ScheduleFilter{
		To: s.now().Add(-s.cfg.StuckAfter), Statuses: []domain.ScheduleStatus{domain.ScheduleDue}, Limit: 100,
	})
	if err != nil {
		return 0, err
	}
	entries := make([]domain.ScheduleEntry, len(rows))
	for i, r := range rows {
		entries[i] = r.ScheduleEntry
	}
	s.processAll(ctx, entries, true)
	return len(entries), nil
}

// process publishes one DUE entry. Fresh entries come from ClaimDue;
// recovering entries were found DUE by RecoverStuck.
func (s *Service) process(ctx context.Context, e domain.ScheduleEntry, recovering bool) error {
	if ctx.Err() != nil {
		if !recovering {
			s.unclaim(ctx, e)
		}
		return nil
	}
	release, ok, err := s.lockDraft(ctx, e.DraftID)
	if err != nil {
		if recovering {
			return nil // never recover without the lock
		}
		if ctx.Err() != nil {
			// Shutting down, not a Redis failure: do not start.
			s.unclaim(ctx, e)
			return nil
		}
		s.log.Warn("draft lock unavailable, publishing without lock", "draft", e.DraftID, "err", err)
	} else if !ok {
		// Another worker publishes this draft. Leave the entry DUE; it is
		// picked up by RecoverStuck once the lock is free.
		return nil
	}
	defer release()
	// Database writes after this point must not be lost on shutdown.
	dbctx := context.WithoutCancel(ctx)

	cur, err := s.st.GetScheduleEntry(dbctx, e.ID)
	if err != nil {
		return err
	}
	if cur.Status != domain.ScheduleDue {
		return nil
	}
	e = *cur
	d, err := s.st.GetDraft(dbctx, e.DraftID)
	if err != nil {
		return err
	}
	key := IdempotencyKey(e.ID)
	pub, err := s.st.GetPublicationByIdempotencyKey(dbctx, key)
	if errors.Is(err, store.ErrNotFound) {
		pub, err = nil, nil
	}
	if err != nil {
		return err
	}

	// Already posted (crash after the connector call, or the result could
	// not be stored, see succeed): finalise only.
	posted, havePosted := s.postedResult(dbctx, key)
	if pub != nil && (pub.Status == domain.PublicationPublished || pub.ExternalPostID != "" || havePosted) {
		res := publish.PublishResult{ExternalID: pub.ExternalPostID, URL: pub.ExternalURL}
		if havePosted && pub.ExternalPostID == "" && pub.Status != domain.PublicationPublished {
			res = posted
		}
		if d.Status == domain.DraftScheduled && review.IsApproved(d) {
			if d, err = s.rv.StartPublishing(dbctx, d.ID, d.Version, map[string]any{"entryId": e.ID, "recovered": true}); err != nil {
				return err
			}
		}
		return s.succeed(dbctx, e, d, pub, res)
	}

	switch d.Status {
	case domain.DraftScheduled:
	case domain.DraftPublishing:
		if !recovering {
			return nil // left DUE for recovery
		}
	default:
		return s.cancel(dbctx, e, fmt.Sprintf("draft is %s", d.Status))
	}
	if !review.IsApproved(d) {
		return s.cancel(dbctx, e, "draft version is not approved")
	}
	// Not started yet: a post far past its planned time (e.g. after
	// downtime) is not sent any more.
	missed := d.Status == domain.DraftScheduled && s.cfg.MaxLateness > 0 && s.now().Sub(e.PlannedAt) > s.cfg.MaxLateness
	if d.Status == domain.DraftScheduled {
		d, err = s.rv.StartPublishing(dbctx, d.ID, d.Version, map[string]any{"entryId": e.ID})
		if err != nil {
			var te *review.TransitionError
			if errors.As(err, &te) && te.From == domain.DraftPublishing {
				// Another worker (e.g. without the Redis lock) publishes
				// this draft right now: left DUE for recovery.
				return nil
			}
			if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrVersionConflict) ||
				errors.Is(err, review.ErrInvalidTransition) || errors.Is(err, review.ErrNotApproved) {
				return s.cancel(dbctx, e, err.Error())
			}
			return err
		}
	}

	if missed {
		return s.handleError(dbctx, e, d, pub, publish.Permanent(publish.CodeMissed, fmt.Sprintf(
			"Verpasst: Der Termin (%s) war beim Senden schon mehr als %s überfällig, der Post wurde nicht gesendet. Plane ihn neu oder klick auf „Erneut versuchen“, um ihn sofort zu senden.",
			e.PlannedAt.In(s.location()).Format("02.01.2006 15:04"), lateness(s.cfg.MaxLateness)), nil))
	}

	// A platform turned off after the draft was planned never gets posts:
	// the entry fails with a reason the user sees in the schedule.
	if !s.platformEnabled(d.Platform) {
		return s.handleError(dbctx, e, d, pub, publish.Permanent(publish.CodePlatformDisabled,
			fmt.Sprintf("Die Plattform „%s“ ist deaktiviert. Aktiviere sie und plane den Post erneut.", d.Platform), nil))
	}
	acc, err := s.cfg.Accounts.ResolveAccount(dbctx, d.Platform, d.AccountID)
	if err != nil {
		return s.handleError(dbctx, e, d, pub, err)
	}
	// An account the platform rejected (see handleError) is not tried
	// again until it is reconnected, which sets it back to connected.
	var storedAcc *domain.PlatformAccount
	if stored, err := s.st.GetPlatformAccount(dbctx, acc.ID); err == nil {
		storedAcc = stored
		if stored.Status == accountExpired {
			return s.handleError(dbctx, e, d, pub, publish.Permanent(publish.CodeAuth,
				accountExpiredMessage, nil))
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("account status unavailable", "account", acc.ID, "err", err)
	}
	conn, err := s.cfg.Registry.MustGet(d.Platform)
	if err != nil {
		return s.handleError(dbctx, e, d, pub, err)
	}
	// The account is rate limited: wait without calling the platform and
	// without counting an attempt.
	if until, ok := s.rateLimitGate(dbctx, d.Platform, acc.ID); ok && until.After(s.now()) {
		name := conn.Capabilities().DisplayName
		if name == "" {
			name = d.Platform
		}
		msg := fmt.Sprintf("Wartet auf das Rate-Limit von %s bis %s.", name, until.In(s.location()).Format("02.01.2006 15:04"))
		if err := s.requeue(dbctx, e, d, until, msg, map[string]any{"entryId": e.ID, "rateLimitedUntil": until}); err != nil {
			return err
		}
		accID := acc.ID
		s.setRetryQueueEntry(dbctx, RetryQueueEntry{
			EntryID:     e.ID,
			DraftID:     d.ID,
			Platform:    d.Platform,
			AccountID:   &accID,
			Excerpt:     textExcerpt(d.Text, 140),
			Attempt:     0,
			MaxAttempts: s.cfg.Retry.MaxAttempts,
			NextRetryAt: until,
			RateLimited: true,
			ErrorCode:   publish.CodeRateLimit,
			LastError:   msg,
		})
		s.log.Info("account rate limited, entry waits", "entry", e.ID, "account", acc.ID, "until", until)
		return nil
	}
	// Proactively renew an expiring/expired token right before Publish().
	if refreshedAcc, rerr := s.prePublishRefresh(dbctx, storedAcc, acc, d.Platform); rerr != nil {
		return s.handleError(dbctx, e, d, pub, rerr)
	} else {
		acc = refreshedAcc
	}
	created := false
	if pub == nil {
		pub = &domain.Publication{ScheduleEntryID: e.ID, DraftID: d.ID, Platform: d.Platform, AccountID: acc.ID, IdempotencyKey: key,
			CreatedAt: s.now()}
		created = true
		if err := s.st.CreatePublication(dbctx, pub); err != nil {
			if !errors.Is(err, store.ErrConflict) {
				return err
			}
			created = false
			if pub, err = s.st.GetPublicationByIdempotencyKey(dbctx, key); err != nil {
				return err
			}
		}
	}
	pub.Attempts++
	// A publication that existed before this run belongs to a retry: an
	// earlier attempt may have posted (RetryEntry resets Attempts).
	attempt := publish.Attempt{Number: 1, FirstAttemptAt: pub.CreatedAt, State: pub.AttemptState,
		SaveState: func(ctx context.Context, state json.RawMessage) error {
			if err := s.st.SetPublicationAttemptState(ctx, pub.ID, state); err != nil {
				return err
			}
			pub.AttemptState = state
			return nil
		}}
	if !created {
		attempt.Number = max(pub.Attempts, 2)
	}
	pub.Status = domain.PublicationPending
	if err := s.st.UpdatePublication(dbctx, pub); err != nil {
		return err
	}

	// Pre-publish token refresh for OAuth connectors implementing
	// publish.TokenRefresher when the stored token is expired or about to
	// expire within TokenRefreshLeeway.
	if storedAcc != nil && storedAcc.TokenExpiresAt != nil && !s.now().Add(s.cfg.TokenRefreshLeeway).Before(*storedAcc.TokenExpiresAt) {
		refreshed, rerr := s.refreshAccountToken(dbctx, conn, acc)
		if rerr != nil {
			return s.handleError(dbctx, e, d, pub, rerr)
		}
		acc = refreshed
	}

	// The connector call is not aborted on shutdown either: the platform has
	// usually posted already, and a retry after an abort would post again.
	// Run waits for it (bounded by PublishTimeout).
	pctx, cancel := context.WithTimeout(dbctx, s.cfg.PublishTimeout)
	pctx = publish.WithAttempt(pctx, attempt)
	content := publish.PostContent{Text: d.Text, Hashtags: d.Hashtags, LinkURL: d.LinkURL, MediaMeta: d.Media}
	if dm, err := publish.ParseDraftMedia(d.Media); err == nil {
		content.Media = dm.ReadyAssets()
		if len(content.Media) == 0 && len(dm.Assets) == 0 {
			content.Media = publish.ParseMedia(d.Media)
		}
	} else {
		s.log.Warn("invalid draft media json", "draft", d.ID, "err", err)
	}
	if !e.PlannedAt.IsZero() {
		planned := e.PlannedAt
		content.ScheduledAt = &planned
	}
	res, perr := conn.Publish(pctx, acc, content, key)
	cancel()
	if perr != nil {
		return s.handleError(dbctx, e, d, pub, perr)
	}
	return s.succeed(dbctx, e, d, pub, res)
}

type tokenPersister interface {
	OnRefresh(ctx context.Context, acc publish.Account, res publish.OAuthResult) error
}

type credentialsRefresher interface {
	RefreshCredentials(ctx context.Context, acc publish.Account) (publish.OAuthResult, error)
}

// refreshAccountToken refreshes an expiring account token via conn when conn
// implements publish.TokenRefresher (or RefreshCredentials) and persists the
// renewed credentials via Config.OnRefresh (or Accounts if it implements OnRefresh).
func (s *Service) refreshAccountToken(ctx context.Context, conn publish.Connector, acc publish.Account) (publish.Account, error) {
	var refreshFn func(context.Context, publish.Account) (publish.OAuthResult, error)
	switch r := conn.(type) {
	case publish.TokenRefresher:
		refreshFn = r.RefreshToken
	case credentialsRefresher:
		refreshFn = r.RefreshCredentials
	default:
		return acc, nil
	}
	rctx, cancel := context.WithTimeout(ctx, s.cfg.PublishTimeout)
	defer cancel()
	res, err := refreshFn(rctx, acc)
	if err != nil {
		return acc, err
	}
	if len(res.Credentials) > 0 {
		acc.Credentials = res.Credentials
	}
	if len(res.Settings) > 0 {
		acc.Settings = res.Settings
	}
	if err := s.persistRefresh(ctx, acc, res); err != nil {
		s.log.Warn("persisting refreshed token failed", "platform", acc.Platform, "account", acc.ID, "err", err)
	}
	return acc, nil
}

func (s *Service) persistRefresh(ctx context.Context, acc publish.Account, res publish.OAuthResult) error {
	if s.cfg.OnRefresh != nil {
		return s.cfg.OnRefresh(ctx, acc, res)
	}
	if p, ok := s.cfg.Accounts.(tokenPersister); ok {
		return p.OnRefresh(ctx, acc, res)
	}
	return nil
}

func (s *Service) succeed(ctx context.Context, e domain.ScheduleEntry, d *domain.PlatformDraft, pub *domain.Publication, res publish.PublishResult) error {
	now := s.now()
	pub.ExternalPostID, pub.ExternalURL = res.ExternalID, res.URL
	pub.Status, pub.LastError = domain.PublicationPublished, ""
	if pub.PublishedAt == nil {
		pub.PublishedAt = &now
	}
	// The post exists now: keep the result in Redis too, so a failed
	// database write is finalised by recovery instead of posting again.
	var redisErr error
	if raw, err := json.Marshal(postedResult{ExternalID: res.ExternalID, URL: res.URL}); err == nil {
		redisErr = s.cfg.Redis.Set(ctx, s.postedKey(pub.IdempotencyKey), raw, postedTTL).Err()
	} else {
		redisErr = err
	}
	if err := s.persist(ctx, func() error { return s.st.UpdatePublication(ctx, pub) }); err != nil {
		if redisErr != nil {
			s.log.Error("publish result lost: posted but neither the database nor Redis stored it; check the platform before retrying",
				"entry", e.ID, "draft", d.ID, "externalId", res.ExternalID, "url", res.URL, "err", err, "redisErr", redisErr)
		}
		return err
	}
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		if _, err := q.UpdateScheduleEntryStatus(ctx, e.ID, domain.ScheduleDue, domain.ScheduleDone); err != nil {
			return err
		}
		if d.Status != domain.DraftPublishing {
			return nil
		}
		to := domain.DraftPublished
		more, err := s.hasFuture(ctx, q, d.ID)
		if err != nil {
			return err
		}
		if more {
			to = domain.DraftScheduled
		}
		_, err = s.rv.WithStore(q).FinishPublishing(ctx, d.ID, to, review.ActionPublished, "",
			map[string]any{"entryId": e.ID, "publicationId": pub.ID, "externalUrl": res.URL})
		return err
	})
	if err == nil {
		s.clearRetryQueueEntry(ctx, e.ID)
	}
	return err
}

// nextAttempt returns when a transiently failed entry is tried again: the
// time the platform allows a retry (publish.RetryAt: Retry-After or a rate
// limit reset), but never earlier than now+backoff.
func nextAttempt(now time.Time, backoff time.Duration, perr error) time.Time {
	next := now.Add(backoff)
	if at, ok := publish.RetryAt(perr, now); ok && at.After(next) {
		next = at
	}
	return next
}

// handleError retries transient errors with backoff or fails the entry.
func (s *Service) handleError(ctx context.Context, e domain.ScheduleEntry, d *domain.PlatformDraft, pub *domain.Publication, perr error) error {
	msg := perr.Error()
	code := publish.ErrorCode(perr)
	rateLimited := false
	free := 0 // rate-limited runs of the entry that are no attempts
	if pub != nil {
		// Earlier rate-limited runs with a known retry time stay exempt,
		// whatever this run's error is (also a 429 without retry time).
		free = s.rateLimitedRuns(ctx, e.ID)
		switch code {
		case publish.CodeRateLimit:
			if at, ok := publish.RetryAt(perr, s.now()); ok {
				s.setRateLimitGate(ctx, pub.Platform, pub.AccountID, at)
				var n int
				n, rateLimited = s.countRateLimited(ctx, e.ID)
				free = min(n, maxRateLimitedRuns)
			}
		case publish.CodeAuth:
			// The platform rejected the credentials: mark the account so
			// further posts fail at once instead of hitting the platform.
			// A 403 often refuses only this post or target (content,
			// missing role on one page) while the credentials still work,
			// so it fails just this post.
			if credentialsRejected(perr) {
				if err := s.st.SetPlatformAccountStatus(ctx, pub.AccountID, accountExpired); err != nil && !errors.Is(err, store.ErrNotFound) {
					s.log.Warn("marking account expired failed", "account", pub.AccountID, "err", err)
				}
			}
		}
	}
	attempts := 1
	if pub != nil {
		// pub.Attempts counts every connector call; rate-limited runs
		// with a known retry time (up to maxRateLimitedRuns) do not count
		// against Retry.MaxAttempts.
		attempts = max(pub.Attempts-free, 0)
		pub.LastError = msg
	} else if publish.IsTransient(perr) {
		// No publication yet (e.g. the account could not be resolved):
		// count the attempts in Redis.
		key := s.attemptsKey(e.ID)
		if n, err := s.cfg.Redis.Incr(ctx, key).Result(); err == nil {
			s.cfg.Redis.Expire(ctx, key, 7*24*time.Hour)
			attempts = int(n)
		} else {
			// Redis is unavailable: count this as the first attempt rather
			// than failing the entry for good.
			s.log.Warn("attempt counter unavailable", "entry", e.ID, "err", err)
		}
	}
	if publish.IsTransient(perr) && (rateLimited || attempts < s.cfg.Retry.MaxAttempts) {
		next := nextAttempt(s.now(), s.cfg.Retry.BackoffWithRand(max(attempts, 1), s.cfg.RetryRand), perr)
		if pub != nil {
			if err := s.st.UpdatePublication(ctx, pub); err != nil {
				return err
			}
		}
		if err := s.requeue(ctx, e, d, next, msg, map[string]any{"entryId": e.ID, "attempt": attempts, "retryAt": next}); err != nil {
			return err
		}
		var accID *uuid.UUID
		if pub != nil && pub.AccountID != uuid.Nil {
			id := pub.AccountID
			accID = &id
		} else if d.AccountID != nil {
			accID = d.AccountID
		}
		s.setRetryQueueEntry(ctx, RetryQueueEntry{
			EntryID:     e.ID,
			DraftID:     d.ID,
			Platform:    d.Platform,
			AccountID:   accID,
			Excerpt:     textExcerpt(d.Text, 140),
			Attempt:     attempts,
			MaxAttempts: s.cfg.Retry.MaxAttempts,
			NextRetryAt: next,
			RateLimited: rateLimited || code == publish.CodeRateLimit,
			ErrorCode:   code,
			LastError:   msg,
		})
		s.log.Warn("publishing failed, will retry", "entry", e.ID, "attempt", attempts, "retryAt", next, "err", msg)
		return nil
	}

	if pub != nil {
		pub.Status = domain.PublicationFailed
		if err := s.st.UpdatePublication(ctx, pub); err != nil {
			return err
		}
	}
	s.log.Warn("publishing failed", "entry", e.ID, "draft", d.ID, "code", publish.ErrorCode(perr), "err", msg)
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		if _, err := q.UpdateScheduleEntryStatus(ctx, e.ID, domain.ScheduleDue, domain.ScheduleFailed); err != nil {
			return err
		}
		to := domain.DraftFailed
		more, err := s.hasFuture(ctx, q, d.ID)
		if err != nil {
			return err
		}
		if more {
			to = domain.DraftScheduled
		}
		_, err = s.rv.WithStore(q).FinishPublishing(ctx, d.ID, to, review.ActionFailed, msg,
			map[string]any{"entryId": e.ID, "code": publish.ErrorCode(perr)})
		return err
	})
	if err == nil {
		s.clearRetryQueueEntry(ctx, e.ID)
	}
	return err
}

// requeue puts a DUE entry of a PUBLISHING draft back to PLANNED at next
// and the draft back to SCHEDULED, noting msg in the draft history.
func (s *Service) requeue(ctx context.Context, e domain.ScheduleEntry, d *domain.PlatformDraft, next time.Time, msg string, details map[string]any) error {
	var planned *domain.ScheduleEntry
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		if _, err := q.UpdateScheduleEntryStatus(ctx, e.ID, domain.ScheduleDue, domain.SchedulePlanned); err != nil {
			return err
		}
		var err error
		if planned, err = q.RescheduleEntry(ctx, e.ID, next); err != nil {
			return err
		}
		_, err = s.rv.WithStore(q).FinishPublishing(ctx, d.ID, domain.DraftScheduled, review.ActionRequeue, msg, details)
		return err
	})
	if err != nil {
		return err
	}
	s.indexAdd(ctx, *planned)
	return nil
}

// accountExpiredMessage is the failure reason of a post whose account is
// marked expired. Reconnecting creates a new account, so it names the
// steps that actually help.
const accountExpiredMessage = "Das Konto ist abgelaufen oder wurde getrennt. Klick auf der Seite Konten bei diesem Konto auf „Testen“ und danach hier auf „Erneut versuchen“. " +
	"Schlägt der Test fehl, verbinde das Konto neu, stell den Entwurf auf das neue Konto um und plane ihn neu."

// lateness formats a duration for the missed-post message in German.
func lateness(d time.Duration) string {
	switch {
	case d%time.Hour == 0 && d >= time.Hour:
		if h := int(d / time.Hour); h != 1 {
			return fmt.Sprintf("%d Stunden", h)
		}
		return "1 Stunde"
	case d%time.Minute == 0 && d >= time.Minute:
		if m := int(d / time.Minute); m != 1 {
			return fmt.Sprintf("%d Minuten", m)
		}
		return "1 Minute"
	default:
		return d.String()
	}
}

// credentialsRejected reports whether an auth error means the account's
// credentials are no longer valid: an HTTP 401 or a connector's own
// token-expired error (no HTTP status), but not an HTTP 403.
func credentialsRejected(err error) bool {
	var pe *publish.Error
	if !errors.As(err, &pe) {
		return true
	}
	return pe.Status != http.StatusForbidden
}

// accountExpired is the account status (web.AccountExpired) of an account
// whose credentials the platform rejected.
const accountExpired = "expired"

// maxRateLimitedRuns bounds the rate-limited runs of an entry that are not
// counted as attempts; later ones count.
const maxRateLimitedRuns = 20

// countRateLimited counts a rate-limited run of an entry and returns the
// number of such runs and whether this one is within maxRateLimitedRuns.
func (s *Service) countRateLimited(ctx context.Context, entryID uuid.UUID) (int, bool) {
	key := s.rateLimitedKey(entryID)
	n, err := s.cfg.Redis.Incr(ctx, key).Result()
	if err != nil {
		s.log.Warn("rate limit counter unavailable", "entry", entryID, "err", err)
		return 0, false
	}
	s.cfg.Redis.Expire(ctx, key, 7*24*time.Hour)
	return int(n), n <= maxRateLimitedRuns
}

// rateLimitedRuns returns how many rate-limited runs of an entry do not
// count as attempts.
func (s *Service) rateLimitedRuns(ctx context.Context, entryID uuid.UUID) int {
	n, err := s.cfg.Redis.Get(ctx, s.rateLimitedKey(entryID)).Int()
	if err != nil {
		return 0
	}
	return min(n, maxRateLimitedRuns)
}

// setRateLimitGate records that an account is rate limited until at. The
// key expires at that time.
func (s *Service) setRateLimitGate(ctx context.Context, platform string, accountID uuid.UUID, at time.Time) {
	sec := at.Unix()
	if at.After(time.Unix(sec, 0)) {
		sec++ // round up to whole seconds
	}
	ttl := time.Unix(sec, 0).Sub(s.now())
	if ttl <= 0 {
		return
	}
	if err := s.cfg.Redis.Set(ctx, s.rateLimitGateKey(platform, accountID), sec, ttl).Err(); err != nil {
		s.log.Warn("storing rate limit failed", "platform", platform, "account", accountID, "err", err)
	}
}

// rateLimitGate returns until when an account is rate limited, if known.
func (s *Service) rateLimitGate(ctx context.Context, platform string, accountID uuid.UUID) (time.Time, bool) {
	sec, err := s.cfg.Redis.Get(ctx, s.rateLimitGateKey(platform, accountID)).Int64()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			s.log.Warn("reading rate limit failed", "platform", platform, "account", accountID, "err", err)
		}
		return time.Time{}, false
	}
	return time.Unix(sec, 0).UTC(), true
}

// postedTTL is how long a publish result is kept in Redis.
const postedTTL = 7 * 24 * time.Hour

type postedResult struct {
	ExternalID string `json:"externalId"`
	URL        string `json:"url"`
}

// postedResult returns the result of a connector call kept in Redis by
// succeed, if any.
func (s *Service) postedResult(ctx context.Context, idempotencyKey string) (publish.PublishResult, bool) {
	raw, err := s.cfg.Redis.Get(ctx, s.postedKey(idempotencyKey)).Bytes()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			s.log.Warn("reading publish result failed", "key", idempotencyKey, "err", err)
		}
		return publish.PublishResult{}, false
	}
	var r postedResult
	if err := json.Unmarshal(raw, &r); err != nil {
		s.log.Warn("invalid publish result in Redis", "key", idempotencyKey, "err", err)
		return publish.PublishResult{}, false
	}
	return publish.PublishResult{ExternalID: r.ExternalID, URL: r.URL}, true
}

// persistTries bounds persist: with the default PersistBackoff of 1s the
// waits are 1+2+4+8+16 = 31s.
const persistTries = 6

// persist runs a database write with bounded exponential backoff. ctx
// must not be cancelled by shutdown (dbctx).
func (s *Service) persist(ctx context.Context, write func() error) error {
	wait := s.cfg.PersistBackoff
	var err error
	for try := 1; ; try++ {
		if err = write(); err == nil || errors.Is(err, store.ErrNotFound) || try == persistTries {
			return err
		}
		s.log.Warn("storing publish result failed, retrying", "try", try, "err", err)
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return err
		}
		wait *= 2
	}
}

// cancel marks a DUE entry CANCELLED because its draft cannot be published.
func (s *Service) cancel(ctx context.Context, e domain.ScheduleEntry, reason string) error {
	s.log.Warn("cancelling due entry", "entry", e.ID, "draft", e.DraftID, "reason", reason)
	_, err := s.st.UpdateScheduleEntryStatus(ctx, e.ID, domain.ScheduleDue, domain.ScheduleCancelled)
	if errors.Is(err, store.ErrConflict) {
		s.clearRetryQueueEntry(ctx, e.ID)
		return nil
	}
	if err == nil {
		s.clearRetryQueueEntry(ctx, e.ID)
	}
	return err
}
