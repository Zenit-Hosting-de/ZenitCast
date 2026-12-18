package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// --- time slots ------------------------------------------------------------

// LockSlots serialises the choice of a free time slot of the platform until
// the transaction ends (PostgreSQL advisory lock), so that two concurrent
// next-slot plans do not both take the same slot. It must be called inside
// a transaction, before the slot is chosen.
func (s *Store) LockSlots(ctx context.Context, platform string) error {
	if !s.inTx {
		return errors.New("store: LockSlots outside a transaction")
	}
	_, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('zenitcast-slot:' || current_schema() || ':' || $1, 0))`, platform)
	return err
}

const slotCols = `id, platform, account_id, weekday, local_time, timezone, active`

func scanSlot(row pgx.Row) (*domain.TimeSlot, error) {
	var x domain.TimeSlot
	var wd int16
	if err := row.Scan(&x.ID, &x.Platform, &x.AccountID, &wd, &x.LocalTime, &x.Timezone, &x.Active); err != nil {
		return nil, notFound(err)
	}
	x.Weekday = time.Weekday(wd)
	return &x, nil
}

// CreateTimeSlot inserts a slot. LocalTime must be "HH:MM".
func (s *Store) CreateTimeSlot(ctx context.Context, x *domain.TimeSlot) error {
	newID(&x.ID)
	_, err := s.db.Exec(ctx, `INSERT INTO time_slot (`+slotCols+`) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		x.ID, x.Platform, x.AccountID, int16(x.Weekday), x.LocalTime, x.Timezone, x.Active)
	return mapErr(err)
}

// GetTimeSlot loads a slot.
func (s *Store) GetTimeSlot(ctx context.Context, id uuid.UUID) (*domain.TimeSlot, error) {
	return scanSlot(s.db.QueryRow(ctx, `SELECT `+slotCols+` FROM time_slot WHERE id = $1`, id))
}

// ListTimeSlots returns slots, optionally filtered by platform ("" = all),
// ordered by platform, weekday and time.
func (s *Store) ListTimeSlots(ctx context.Context, platform string) ([]domain.TimeSlot, error) {
	rows, err := s.db.Query(ctx, `SELECT `+slotCols+` FROM time_slot WHERE $1 = '' OR platform = $1
		ORDER BY platform, weekday, local_time, id`, platform)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSlot)
}

// ListActiveTimeSlots returns the active slots for a platform. With a
// non-nil accountID it returns the slots of that account plus the slots
// without account; with nil only slots without account.
func (s *Store) ListActiveTimeSlots(ctx context.Context, platform string, accountID *uuid.UUID) ([]domain.TimeSlot, error) {
	rows, err := s.db.Query(ctx, `SELECT `+slotCols+` FROM time_slot
		WHERE active AND platform = $1 AND (account_id IS NULL OR account_id = $2)
		ORDER BY weekday, local_time, id`, platform, accountID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanSlot)
}

// UpdateTimeSlot writes all fields of a slot.
func (s *Store) UpdateTimeSlot(ctx context.Context, x *domain.TimeSlot) error {
	return execOne(ctx, s.db, `UPDATE time_slot SET platform = $2, account_id = $3, weekday = $4, local_time = $5,
		timezone = $6, active = $7 WHERE id = $1`,
		x.ID, x.Platform, x.AccountID, int16(x.Weekday), x.LocalTime, x.Timezone, x.Active)
}

// DeleteTimeSlot removes a slot.
func (s *Store) DeleteTimeSlot(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM time_slot WHERE id = $1`, id)
}

// --- recurrences -----------------------------------------------------------

const recurrenceCols = `id, draft_id, rrule, timezone, until, max_count`

func scanRecurrence(row pgx.Row) (*domain.Recurrence, error) {
	var x domain.Recurrence
	if err := row.Scan(&x.ID, &x.DraftID, &x.RRule, &x.Timezone, &x.Until, &x.MaxCount); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// CreateRecurrence inserts a recurrence rule.
func (s *Store) CreateRecurrence(ctx context.Context, x *domain.Recurrence) error {
	newID(&x.ID)
	_, err := s.db.Exec(ctx, `INSERT INTO recurrence (`+recurrenceCols+`) VALUES ($1, $2, $3, $4, $5, $6)`,
		x.ID, x.DraftID, x.RRule, x.Timezone, x.Until, x.MaxCount)
	return mapErr(err)
}

// GetRecurrence loads a recurrence.
func (s *Store) GetRecurrence(ctx context.Context, id uuid.UUID) (*domain.Recurrence, error) {
	return scanRecurrence(s.db.QueryRow(ctx, `SELECT `+recurrenceCols+` FROM recurrence WHERE id = $1`, id))
}

// ActiveRecurrence is a recurrence of a SCHEDULED draft with its
// materialisation cursor.
type ActiveRecurrence struct {
	domain.Recurrence
	// MaterializedUntil is the latest occurrence materialised (nil if none),
	// as reported by RecurrenceProgress.
	MaterializedUntil *time.Time
	// Platform and AccountID are those of the draft.
	Platform  string
	AccountID *uuid.UUID
}

// ListActiveRecurrences returns all recurrences whose draft is SCHEDULED
// (the ones the rolling generator must extend) with their cursor, ordered
// by id.
func (s *Store) ListActiveRecurrences(ctx context.Context) ([]ActiveRecurrence, error) {
	return s.listActiveRecurrences(ctx, "", nil)
}

// ListActiveRecurrencesFor is ListActiveRecurrences restricted to drafts of
// the platform and, with an account, to drafts of that account or of no
// account (the recurrences that compete for the same time slots).
func (s *Store) ListActiveRecurrencesFor(ctx context.Context, platform string, accountID *uuid.UUID) ([]ActiveRecurrence, error) {
	return s.listActiveRecurrences(ctx, platform, accountID)
}

func (s *Store) listActiveRecurrences(ctx context.Context, platform string, accountID *uuid.UUID) ([]ActiveRecurrence, error) {
	rows, err := s.db.Query(ctx, `SELECT r.id, r.draft_id, r.rrule, r.timezone, r.until, r.max_count,
			COALESCE(r.materialized_until, (SELECT max(e.planned_at) FROM schedule_entry e WHERE e.recurrence_id = r.id)),
			d.platform, d.account_id
		FROM recurrence r JOIN platform_draft d ON d.id = r.draft_id
		WHERE d.status = 'SCHEDULED' AND ($1 = '' OR d.platform = $1)
			AND ($2::uuid IS NULL OR d.account_id IS NULL OR d.account_id = $2)
		ORDER BY r.id`, platform, accountID)
	if err != nil {
		return nil, err
	}
	return collect(rows, func(row pgx.Row) (*ActiveRecurrence, error) {
		var x ActiveRecurrence
		if err := row.Scan(&x.ID, &x.DraftID, &x.RRule, &x.Timezone, &x.Until, &x.MaxCount, &x.MaterializedUntil,
			&x.Platform, &x.AccountID); err != nil {
			return nil, err
		}
		return &x, nil
	})
}

// ListRecurrencesByDraft returns the recurrences of a draft.
func (s *Store) ListRecurrencesByDraft(ctx context.Context, draftID uuid.UUID) ([]domain.Recurrence, error) {
	rows, err := s.db.Query(ctx, `SELECT `+recurrenceCols+` FROM recurrence WHERE draft_id = $1 ORDER BY id`, draftID)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanRecurrence)
}

// DeleteRecurrence removes a recurrence (its entries keep existing with
// recurrence_id NULL).
func (s *Store) DeleteRecurrence(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM recurrence WHERE id = $1`, id)
}

// RecurrenceProgress reports how many entries a recurrence has produced so
// far and the latest occurrence materialised (nil if none). The latter is
// the cursor stored by AdvanceRecurrence; entries moved by hand do not
// change it. Without a cursor it falls back to the latest planned time.
func (s *Store) RecurrenceProgress(ctx context.Context, id uuid.UUID) (count int, last *time.Time, err error) {
	err = s.db.QueryRow(ctx, `SELECT (SELECT count(*) FROM schedule_entry WHERE recurrence_id = $1),
		COALESCE((SELECT materialized_until FROM recurrence WHERE id = $1),
			(SELECT max(planned_at) FROM schedule_entry WHERE recurrence_id = $1))`, id).Scan(&count, &last)
	return count, last, err
}

// AdvanceRecurrence moves the materialisation cursor of a recurrence to t
// unless it is already later.
func (s *Store) AdvanceRecurrence(ctx context.Context, id uuid.UUID, t time.Time) error {
	_, err := s.db.Exec(ctx, `UPDATE recurrence SET materialized_until = GREATEST(materialized_until, $2)
		WHERE id = $1`, id, t)
	return mapErr(err)
}

// Occurrence is one occurrence of a recurrence to materialise.
type Occurrence struct {
	RecurrenceID uuid.UUID
	PlannedAt    time.Time
}

// CreateRecurrenceEntries inserts PLANNED entries for the occurrences in one
// statement and returns the created ones in input order. Occurrences that
// already have an entry, that are not after the recurrence's current cursor
// (see RecurrenceProgress; it may have moved since the caller read it) or
// whose recurrence no longer exists are skipped; the draft is taken from the
// recurrence. A recurrence deleted while the
// statement runs yields ErrConflict (foreign key), like CreateScheduleEntry.
func (s *Store) CreateRecurrenceEntries(ctx context.Context, occ []Occurrence) ([]domain.ScheduleEntry, error) {
	if len(occ) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(occ))
	recs := make([]uuid.UUID, len(occ))
	ats := make([]time.Time, len(occ))
	for i, o := range occ {
		ids[i], recs[i], ats[i] = uuid.New(), o.RecurrenceID, o.PlannedAt
	}
	rows, err := s.db.Query(ctx, `INSERT INTO schedule_entry (id, draft_id, recurrence_id, planned_at, status)
		SELECT u.id, r.draft_id, u.rec, u.at, 'PLANNED'
		FROM unnest($1::uuid[], $2::uuid[], $3::timestamptz[]) WITH ORDINALITY AS u(id, rec, at, ord)
		JOIN recurrence r ON r.id = u.rec
		WHERE u.at > COALESCE(r.materialized_until,
			(SELECT max(e.planned_at) FROM schedule_entry e WHERE e.recurrence_id = r.id), '-infinity')
		ORDER BY u.ord
		ON CONFLICT (recurrence_id, planned_at) WHERE recurrence_id IS NOT NULL DO NOTHING
		RETURNING id, draft_id, recurrence_id, planned_at, status, created_at`, ids, recs, ats)
	if err != nil {
		return nil, mapErr(err)
	}
	out, err := collect(rows, scanEntry)
	if err != nil {
		return nil, mapErr(err)
	}
	pos := make(map[uuid.UUID]int, len(ids))
	for i, id := range ids {
		pos[id] = i
	}
	slices.SortFunc(out, func(a, b domain.ScheduleEntry) int { return cmp.Compare(pos[a.ID], pos[b.ID]) })
	return out, nil
}

// AdvanceRecurrences moves the materialisation cursors of the recurrences
// ids[i] to ts[i] in one statement, each unless it is already later.
// Missing recurrences are ignored.
func (s *Store) AdvanceRecurrences(ctx context.Context, ids []uuid.UUID, ts []time.Time) error {
	if len(ids) != len(ts) {
		return errors.New("store: AdvanceRecurrences: ids and times differ in length")
	}
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Exec(ctx, `UPDATE recurrence r SET materialized_until = GREATEST(r.materialized_until, u.t)
		FROM unnest($1::uuid[], $2::timestamptz[]) AS u(id, t) WHERE r.id = u.id`, ids, ts)
	return mapErr(err)
}

// --- schedule entries ------------------------------------------------------

const entryCols = `e.id, e.draft_id, e.recurrence_id, e.planned_at, e.status, e.created_at`

func entryDest(x *domain.ScheduleEntry, status *string) []any {
	return []any{&x.ID, &x.DraftID, &x.RecurrenceID, &x.PlannedAt, status, &x.CreatedAt}
}

func scanEntry(row pgx.Row) (*domain.ScheduleEntry, error) {
	var x domain.ScheduleEntry
	var status string
	if err := row.Scan(entryDest(&x, &status)...); err != nil {
		return nil, notFound(err)
	}
	x.Status = domain.ScheduleStatus(status)
	return &x, nil
}

// CreateScheduleEntry inserts an entry (Status defaults to PLANNED). An
// entry for the same (RecurrenceID, PlannedAt) yields ErrConflict, which
// makes the rolling recurrence generator idempotent.
func (s *Store) CreateScheduleEntry(ctx context.Context, x *domain.ScheduleEntry) error {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = domain.SchedulePlanned
	}
	return mapErr(s.db.QueryRow(ctx, `INSERT INTO schedule_entry (id, draft_id, recurrence_id, planned_at, status, created_at)
		VALUES ($1, $2, $3, $4, $5, COALESCE($6, now())) RETURNING created_at`,
		x.ID, x.DraftID, x.RecurrenceID, x.PlannedAt, string(x.Status), tsOrNil(x.CreatedAt)).Scan(&x.CreatedAt))
}

// GetScheduleEntry loads an entry.
func (s *Store) GetScheduleEntry(ctx context.Context, id uuid.UUID) (*domain.ScheduleEntry, error) {
	return scanEntry(s.db.QueryRow(ctx, `SELECT `+entryCols+` FROM schedule_entry e WHERE e.id = $1`, id))
}

// ScheduleEntryWithDraft is an entry with its draft and (latest)
// publication, as listed by GET /api/schedule.
type ScheduleEntryWithDraft struct {
	domain.ScheduleEntry
	Draft       domain.PlatformDraft `json:"draft"`
	Publication *domain.Publication  `json:"publication,omitempty"`
}

// ScheduleFilter selects schedule entries. From is inclusive, To exclusive;
// zero times mean unbounded.
type ScheduleFilter struct {
	From         time.Time
	To           time.Time
	Platform     string
	DraftID      *uuid.UUID
	RecurrenceID *uuid.UUID
	Statuses     []domain.ScheduleStatus
	Limit        int // default 1000
}

// ListScheduleEntries returns entries ordered by planned time with their
// draft and publication.
func (s *Store) ListScheduleEntries(ctx context.Context, f ScheduleFilter) ([]ScheduleEntryWithDraft, error) {
	statuses := make([]string, len(f.Statuses))
	for i, st := range f.Statuses {
		statuses[i] = string(st)
	}
	rows, err := s.db.Query(ctx, `SELECT `+entryCols+`, `+draftCols+`, `+prefixed("pb", publicationCols)+`
		FROM schedule_entry e JOIN platform_draft d ON d.id = e.draft_id
		LEFT JOIN LATERAL (SELECT * FROM publication p WHERE p.schedule_entry_id = e.id
			ORDER BY p.created_at DESC LIMIT 1) pb ON true
		WHERE ($1::timestamptz IS NULL OR e.planned_at >= $1) AND ($2::timestamptz IS NULL OR e.planned_at < $2)
			AND ($3 = '' OR d.platform = $3) AND ($4::uuid IS NULL OR e.draft_id = $4)
			AND ($5::uuid IS NULL OR e.recurrence_id = $5) AND (cardinality($6::text[]) = 0 OR e.status = ANY($6))
		ORDER BY e.planned_at, e.id LIMIT $7`,
		tsOrNil(f.From), tsOrNil(f.To), f.Platform, f.DraftID, f.RecurrenceID, statuses, limitOr(f.Limit, 1000))
	if err != nil {
		return nil, err
	}
	return collect(rows, func(r pgx.Row) (*ScheduleEntryWithDraft, error) {
		var x ScheduleEntryWithDraft
		var estatus, dstatus string
		var warnings []byte
		var pub nullPublication
		dest := entryDest(&x.ScheduleEntry, &estatus)
		dest = append(dest, draftDest(&x.Draft, &dstatus, &warnings)...)
		dest = append(dest, pub.dest()...)
		if err := r.Scan(dest...); err != nil {
			return nil, err
		}
		x.Status = domain.ScheduleStatus(estatus)
		x.Publication = pub.value()
		return &x, finishDraft(&x.Draft, dstatus, warnings)
	})
}

// ClaimDue atomically moves up to limit entries that are PLANNED, have
// planned_at <= now and whose draft is SCHEDULED to DUE, and returns them
// ordered by planned time. Rows are locked with FOR UPDATE SKIP LOCKED and
// the update re-checks the status, so concurrent callers (several app
// instances) never claim the same entry.
func (s *Store) ClaimDue(ctx context.Context, now time.Time, limit int) ([]domain.ScheduleEntry, error) {
	rows, err := s.db.Query(ctx, `
		WITH due AS (
			SELECT e.id FROM schedule_entry e JOIN platform_draft d ON d.id = e.draft_id
			WHERE e.status = 'PLANNED' AND e.planned_at <= $1 AND d.status = 'SCHEDULED'
			ORDER BY e.planned_at, e.id LIMIT $2
			FOR UPDATE OF e SKIP LOCKED
		)
		UPDATE schedule_entry e SET status = 'DUE' FROM due
		WHERE e.id = due.id AND e.status = 'PLANNED'
		RETURNING `+entryCols, now, limitOr(limit, 10))
	if err != nil {
		return nil, err
	}
	out, err := collect(rows, scanEntry)
	if err != nil {
		return nil, err
	}
	sortEntries(out)
	return out, nil
}

func sortEntries(v []domain.ScheduleEntry) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j].PlannedAt.Before(v[j-1].PlannedAt); j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

// UpdateScheduleEntryStatus moves an entry from -> to; ErrConflict if its
// current status differs, ErrNotFound if it does not exist.
func (s *Store) UpdateScheduleEntryStatus(ctx context.Context, id uuid.UUID, from, to domain.ScheduleStatus) (*domain.ScheduleEntry, error) {
	x, err := scanEntry(s.db.QueryRow(ctx, `UPDATE schedule_entry e SET status = $3 WHERE e.id = $1 AND e.status = $2
		RETURNING `+entryCols, id, string(from), string(to)))
	if err == ErrNotFound {
		return nil, s.conflictOrMissing(ctx, "schedule_entry", id)
	}
	return x, err
}

// RescheduleEntry changes planned_at of a PLANNED entry; ErrConflict if
// the entry is not PLANNED.
func (s *Store) RescheduleEntry(ctx context.Context, id uuid.UUID, plannedAt time.Time) (*domain.ScheduleEntry, error) {
	x, err := scanEntry(s.db.QueryRow(ctx, `UPDATE schedule_entry e SET planned_at = $2 WHERE e.id = $1 AND e.status = 'PLANNED'
		RETURNING `+entryCols, id, plannedAt))
	if err == ErrNotFound {
		return nil, s.conflictOrMissing(ctx, "schedule_entry", id)
	}
	return x, mapErr(err)
}

// CancelDraftEntries sets all PLANNED and DUE entries of a draft to
// CANCELLED and returns how many were changed.
func (s *Store) CancelDraftEntries(ctx context.Context, draftID uuid.UUID) (int64, error) {
	tag, err := s.db.Exec(ctx, `UPDATE schedule_entry SET status = 'CANCELLED'
		WHERE draft_id = $1 AND status IN ('PLANNED', 'DUE')`, draftID)
	return tag.RowsAffected(), err
}

// CountOpenDraftEntries returns the number of PLANNED or DUE entries of a
// draft (used to decide whether a recurring draft is finished).
func (s *Store) CountOpenDraftEntries(ctx context.Context, draftID uuid.UUID) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM schedule_entry WHERE draft_id = $1 AND status IN ('PLANNED', 'DUE')`, draftID).Scan(&n)
	return n, err
}

// ListPlannedEntries returns PLANNED entries with planned_at < before whose
// draft is SCHEDULED (for rebuilding the Redis index).
func (s *Store) ListPlannedEntries(ctx context.Context, before time.Time) ([]domain.ScheduleEntry, error) {
	rows, err := s.db.Query(ctx, `SELECT `+entryCols+` FROM schedule_entry e JOIN platform_draft d ON d.id = e.draft_id
		WHERE e.status = 'PLANNED' AND e.planned_at < $1 AND d.status = 'SCHEDULED' ORDER BY e.planned_at, e.id`, before)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanEntry)
}

// --- publications ----------------------------------------------------------

const publicationCols = `id, schedule_entry_id, draft_id, platform, account_id, idempotency_key, external_post_id,
	external_url, status, attempts, last_error, published_at, created_at, attempt_state`

// nullPublication scans an optional (LEFT JOIN) publication.
type nullPublication struct {
	id, entryID, draftID, accountID *uuid.UUID
	platform, key, extID, extURL    *string
	status, lastError               *string
	attempts                        *int
	publishedAt                     *time.Time
	createdAt                       *time.Time
	attemptState                    json.RawMessage
}

func (n *nullPublication) dest() []any {
	return []any{&n.id, &n.entryID, &n.draftID, &n.platform, &n.accountID, &n.key, &n.extID, &n.extURL, &n.status,
		&n.attempts, &n.lastError, &n.publishedAt, &n.createdAt, &n.attemptState}
}

func (n *nullPublication) value() *domain.Publication {
	if n.id == nil {
		return nil
	}
	return &domain.Publication{ID: *n.id, ScheduleEntryID: *n.entryID, DraftID: *n.draftID, Platform: *n.platform,
		AccountID: *n.accountID, IdempotencyKey: *n.key, ExternalPostID: *n.extID, ExternalURL: *n.extURL,
		Status: domain.PublicationStatus(*n.status), Attempts: *n.attempts, LastError: *n.lastError, PublishedAt: n.publishedAt,
		CreatedAt: *n.createdAt, AttemptState: n.attemptState}
}

func publicationDest(x *domain.Publication, status *string) []any {
	return []any{&x.ID, &x.ScheduleEntryID, &x.DraftID, &x.Platform, &x.AccountID, &x.IdempotencyKey,
		&x.ExternalPostID, &x.ExternalURL, status, &x.Attempts, &x.LastError, &x.PublishedAt, &x.CreatedAt, &x.AttemptState}
}

func scanPublication(row pgx.Row) (*domain.Publication, error) {
	var x domain.Publication
	var status string
	if err := row.Scan(publicationDest(&x, &status)...); err != nil {
		return nil, notFound(err)
	}
	x.Status = domain.PublicationStatus(status)
	return &x, nil
}

// CreatePublication inserts a publication (Status defaults to PENDING,
// CreatedAt to now). A duplicate IdempotencyKey yields ErrConflict.
func (s *Store) CreatePublication(ctx context.Context, x *domain.Publication) error {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = domain.PublicationPending
	}
	return mapErr(s.db.QueryRow(ctx, `INSERT INTO publication (`+publicationCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, COALESCE($13, now()), $14) RETURNING created_at`,
		x.ID, x.ScheduleEntryID, x.DraftID, x.Platform, x.AccountID, x.IdempotencyKey, x.ExternalPostID, x.ExternalURL,
		string(x.Status), x.Attempts, x.LastError, x.PublishedAt, tsOrNil(x.CreatedAt), jsonParam(x.AttemptState)).Scan(&x.CreatedAt))
}

// GetPublication loads a publication.
func (s *Store) GetPublication(ctx context.Context, id uuid.UUID) (*domain.Publication, error) {
	return scanPublication(s.db.QueryRow(ctx, `SELECT `+publicationCols+` FROM publication WHERE id = $1`, id))
}

// GetPublicationByIdempotencyKey loads a publication by its idempotency key.
func (s *Store) GetPublicationByIdempotencyKey(ctx context.Context, key string) (*domain.Publication, error) {
	return scanPublication(s.db.QueryRow(ctx, `SELECT `+publicationCols+` FROM publication WHERE idempotency_key = $1`, key))
}

// GetPublicationByScheduleEntry loads the latest publication of an entry.
func (s *Store) GetPublicationByScheduleEntry(ctx context.Context, entryID uuid.UUID) (*domain.Publication, error) {
	return scanPublication(s.db.QueryRow(ctx, `SELECT `+publicationCols+` FROM publication WHERE schedule_entry_id = $1
		ORDER BY created_at DESC LIMIT 1`, entryID))
}

// UpdatePublication writes external ids, status, attempts, last error and
// published time, and bumps updated_at.
func (s *Store) UpdatePublication(ctx context.Context, x *domain.Publication) error {
	return execOne(ctx, s.db, `UPDATE publication SET external_post_id = $2, external_url = $3, status = $4, attempts = $5,
		last_error = $6, published_at = $7, updated_at = now() WHERE id = $1`,
		x.ID, x.ExternalPostID, x.ExternalURL, string(x.Status), x.Attempts, x.LastError, x.PublishedAt)
}

// SetPublicationAttemptState stores the connector state of the latest
// attempt (see publish.Attempt.State); UpdatePublication leaves it alone.
func (s *Store) SetPublicationAttemptState(ctx context.Context, id uuid.UUID, state json.RawMessage) error {
	return execOne(ctx, s.db, `UPDATE publication SET attempt_state = $2, updated_at = now() WHERE id = $1`, id, jsonParam(state))
}

// ListStuckPublications returns PENDING publications not updated since
// olderThan (e.g. after a crash while PUBLISHING).
func (s *Store) ListStuckPublications(ctx context.Context, olderThan time.Time) ([]domain.Publication, error) {
	rows, err := s.db.Query(ctx, `SELECT `+publicationCols+` FROM publication WHERE status = 'PENDING' AND updated_at < $1
		ORDER BY updated_at, id`, olderThan)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPublication)
}

// PublicationFilter selects publications; zero values mean "any".
type PublicationFilter struct {
	Status         domain.PublicationStatus
	DraftID        *uuid.UUID
	CampaignID     *uuid.UUID // via draft -> post
	PublishedSince time.Time  // published_at >= PublishedSince
	Limit          int        // default 100
}

// ListPublications returns publications, most recently published (then
// created) first.
func (s *Store) ListPublications(ctx context.Context, f PublicationFilter) ([]domain.Publication, error) {
	rows, err := s.db.Query(ctx, `SELECT `+prefixed("pb", publicationCols)+` FROM publication pb
		JOIN platform_draft d ON d.id = pb.draft_id JOIN post p ON p.id = d.post_id
		WHERE ($1 = '' OR pb.status = $1) AND ($2::uuid IS NULL OR pb.draft_id = $2) AND ($3::uuid IS NULL OR p.campaign_id = $3)
			AND ($4::timestamptz IS NULL OR pb.published_at >= $4)
		ORDER BY pb.published_at DESC NULLS LAST, pb.created_at DESC, pb.id LIMIT $5`,
		string(f.Status), f.DraftID, f.CampaignID, tsOrNil(f.PublishedSince), limitOr(f.Limit, 100))
	if err != nil {
		return nil, err
	}
	return collect(rows, scanPublication)
}

// --- platform accounts -----------------------------------------------------

const accountCols = `id, platform, display_name, settings, credentials_enc, nonce, key_version, token_expires_at, status, created_at`

func scanAccount(row pgx.Row) (*domain.PlatformAccount, error) {
	var x domain.PlatformAccount
	if err := row.Scan(&x.ID, &x.Platform, &x.DisplayName, &x.Settings, &x.CredentialsEnc, &x.Nonce, &x.KeyVersion,
		&x.TokenExpiresAt, &x.Status, &x.CreatedAt); err != nil {
		return nil, notFound(err)
	}
	return &x, nil
}

// CreatePlatformAccount inserts an account (Status defaults to "connected").
func (s *Store) CreatePlatformAccount(ctx context.Context, x *domain.PlatformAccount) error {
	newID(&x.ID)
	if x.Status == "" {
		x.Status = "connected"
	}
	if x.KeyVersion == 0 {
		x.KeyVersion = 1
	}
	return mapErr(s.db.QueryRow(ctx, `INSERT INTO platform_account (`+accountCols+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, COALESCE($10, now())) RETURNING created_at`,
		x.ID, x.Platform, x.DisplayName, jsonParamDef(x.Settings, "{}"), x.CredentialsEnc, x.Nonce, x.KeyVersion,
		x.TokenExpiresAt, x.Status, tsOrNil(x.CreatedAt)).Scan(&x.CreatedAt))
}

// GetPlatformAccount loads an account including encrypted credentials.
func (s *Store) GetPlatformAccount(ctx context.Context, id uuid.UUID) (*domain.PlatformAccount, error) {
	return scanAccount(s.db.QueryRow(ctx, `SELECT `+accountCols+` FROM platform_account WHERE id = $1`, id))
}

// ListPlatformAccounts returns accounts, optionally of one platform.
func (s *Store) ListPlatformAccounts(ctx context.Context, platform string) ([]domain.PlatformAccount, error) {
	rows, err := s.db.Query(ctx, `SELECT `+accountCols+` FROM platform_account WHERE $1 = '' OR platform = $1
		ORDER BY platform, display_name, id`, platform)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanAccount)
}

// UpdatePlatformAccount writes display name, settings and status.
func (s *Store) UpdatePlatformAccount(ctx context.Context, x *domain.PlatformAccount) error {
	return execOne(ctx, s.db, `UPDATE platform_account SET display_name = $2, settings = $3, status = $4 WHERE id = $1`,
		x.ID, x.DisplayName, jsonParamDef(x.Settings, "{}"), x.Status)
}

// UpdatePlatformAccountCredentials replaces the encrypted credentials.
func (s *Store) UpdatePlatformAccountCredentials(ctx context.Context, id uuid.UUID, enc, nonce []byte, keyVersion int, tokenExpiresAt *time.Time) error {
	return execOne(ctx, s.db, `UPDATE platform_account SET credentials_enc = $2, nonce = $3, key_version = $4,
		token_expires_at = $5 WHERE id = $1`, id, enc, nonce, keyVersion, tokenExpiresAt)
}

// ReplaceAccountCredentialsIfUnchanged replaces the encrypted credentials of
// an account only while its stored ciphertext still equals oldEnc
// (compare-and-swap, e.g. for key rotation). A nil expiresAt keeps the
// existing token_expires_at value. It returns ErrNotFound when the account
// was changed or deleted meanwhile.
func (s *Store) ReplaceAccountCredentialsIfUnchanged(ctx context.Context, id uuid.UUID, enc, nonce []byte, keyVersion int, expiresAt *time.Time, oldEnc []byte) error {
	return execOne(ctx, s.db, `UPDATE platform_account SET credentials_enc = $2, nonce = $3, key_version = $4,
		token_expires_at = COALESCE($5, token_expires_at) WHERE id = $1 AND credentials_enc = $6`,
		id, enc, nonce, keyVersion, expiresAt, oldEnc)
}

// SetPlatformAccountStatus changes the status ("connected", "expired", "error").
func (s *Store) SetPlatformAccountStatus(ctx context.Context, id uuid.UUID, status string) error {
	return execOne(ctx, s.db, `UPDATE platform_account SET status = $2 WHERE id = $1`, id, status)
}

// ListAccountsExpiringBefore returns accounts with a token expiring before t.
func (s *Store) ListAccountsExpiringBefore(ctx context.Context, t time.Time) ([]domain.PlatformAccount, error) {
	rows, err := s.db.Query(ctx, `SELECT `+accountCols+` FROM platform_account
		WHERE token_expires_at IS NOT NULL AND token_expires_at < $1 ORDER BY token_expires_at`, t)
	if err != nil {
		return nil, err
	}
	return collect(rows, scanAccount)
}

// AccountHasPublications reports whether a publication references the
// account. Such an account cannot be deleted (ON DELETE RESTRICT): the
// published posts keep it for their statistics.
func (s *Store) AccountHasPublications(ctx context.Context, id uuid.UUID) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM publication WHERE account_id = $1)`, id).Scan(&ok)
	return ok, err
}

// DeletePlatformAccount removes an account. Accounts referenced by
// publications cannot be deleted (ErrConflict).
func (s *Store) DeletePlatformAccount(ctx context.Context, id uuid.UUID) error {
	return execOne(ctx, s.db, `DELETE FROM platform_account WHERE id = $1`, id)
}
