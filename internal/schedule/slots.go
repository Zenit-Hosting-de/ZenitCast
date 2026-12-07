package schedule

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// ErrNoSlot is returned when no free time slot exists within the slot
// horizon (or neither an active slot nor a default slot is configured for
// the platform).
var ErrNoSlot = errors.New("schedule: no free time slot")

// ParseLocalTime parses "HH:MM" (24h) into hour and minute.
func ParseLocalTime(s string) (hour, minute int, err error) {
	h, m, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok || !twoDigits(h) || !twoDigits(m) {
		return 0, 0, fmt.Errorf("schedule: invalid local time %q (want HH:MM)", s)
	}
	hour, err1 := strconv.Atoi(h)
	minute, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("schedule: invalid local time %q (want HH:MM)", s)
	}
	return hour, minute, nil
}

func twoDigits(s string) bool {
	return len(s) == 2 && s[0] >= '0' && s[0] <= '9' && s[1] >= '0' && s[1] <= '9'
}

// slotLocation returns the slot's own timezone or def.
func slotLocation(slot domain.TimeSlot, def *time.Location) (*time.Location, error) {
	if slot.Timezone == "" {
		return def, nil
	}
	loc, err := time.LoadLocation(slot.Timezone)
	if err != nil {
		return nil, fmt.Errorf("schedule: slot %s: timezone %q: %w", slot.ID, slot.Timezone, err)
	}
	return loc, nil
}

// SlotTimes returns the occurrences of the given slots in [from, to), sorted
// and de-duplicated, computed in each slot's timezone (default def).
func SlotTimes(slots []domain.TimeSlot, def *time.Location, from, to time.Time) ([]time.Time, error) {
	seen := map[int64]bool{}
	var out []time.Time
	for _, slot := range slots {
		loc, err := slotLocation(slot, def)
		if err != nil {
			return nil, err
		}
		hh, mm, err := ParseLocalTime(slot.LocalTime)
		if err != nil {
			return nil, err
		}
		start := from.In(loc)
		day := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
		for ; day.Before(to); day = time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, loc) {
			if day.Weekday() != slot.Weekday {
				continue
			}
			t := time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, loc).UTC()
			if t.Before(from) || !t.Before(to) || seen[t.Unix()] {
				continue
			}
			seen[t.Unix()] = true
			out = append(out, t)
		}
	}
	sortTimes(out)
	return out, nil
}

func sortTimes(v []time.Time) {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j].Before(v[j-1]); j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
}

// NextSlot returns the next free slot time strictly after `after` for the
// platform (and account). A slot is taken when a PLANNED, DUE or DONE entry
// of a draft for the same platform (and, with an account, the same account
// or no account) is planned in the same minute, or when a not yet
// materialised occurrence of such a draft's active recurrence falls into it.
func (s *Service) NextSlot(ctx context.Context, platform string, accountID *uuid.UUID, after time.Time) (time.Time, error) {
	t, _, err := s.nextSlot(ctx, s.st, platform, accountID, after)
	return t, err
}

// nextSlot is NextSlot that also returns the timezone of the slot the time
// belongs to, so a recurrence started from it keeps the slot's wall clock.
// It reads through q (the planning transaction, see Store.LockSlots).
func (s *Service) nextSlot(ctx context.Context, q *store.Store, platform string, accountID *uuid.UUID, after time.Time) (time.Time, *time.Location, error) {
	slots, err := q.ListActiveTimeSlots(ctx, platform, accountID)
	if err != nil {
		return time.Time{}, nil, err
	}
	if len(slots) == 0 && s.cfg.DefaultSlots != nil {
		slots = s.cfg.DefaultSlots(platform)
	}
	if len(slots) == 0 {
		return time.Time{}, nil, ErrNoSlot
	}
	from := after.Truncate(time.Minute)
	if !from.After(after) {
		from = from.Add(time.Minute)
	}
	to := from.Add(s.cfg.SlotHorizon)
	times, err := SlotTimes(slots, s.location(), from, to)
	if err != nil {
		return time.Time{}, nil, err
	}
	entries, err := q.ListScheduleEntries(ctx, store.ScheduleFilter{
		From: from, To: to.Add(time.Minute), Platform: platform,
		Statuses: []domain.ScheduleStatus{domain.SchedulePlanned, domain.ScheduleDue, domain.ScheduleDone},
		Limit:    100000,
	})
	if err != nil {
		return time.Time{}, nil, err
	}
	taken := map[int64]bool{}
	for _, e := range entries {
		if accountID != nil && e.Draft.AccountID != nil && *e.Draft.AccountID != *accountID {
			continue
		}
		taken[e.PlannedAt.Truncate(time.Minute).Unix()] = true
	}
	if err := s.markRecurrencesTaken(ctx, q, taken, platform, accountID, from, to); err != nil {
		return time.Time{}, nil, err
	}
	for _, t := range times {
		if !taken[t.Unix()] {
			return t, slotLocationAt(slots, s.location(), t), nil
		}
	}
	return time.Time{}, nil, ErrNoSlot
}

// markRecurrencesTaken marks the occurrences in [from, to] of the active
// recurrences of the platform (and account) that are not materialised yet as
// taken: they get their entries only Horizon ahead, but will occupy the slot.
func (s *Service) markRecurrencesTaken(ctx context.Context, q *store.Store, taken map[int64]bool, platform string, accountID *uuid.UUID, from, to time.Time) error {
	recs, err := q.ListActiveRecurrences(ctx)
	if err != nil {
		return err
	}
	for _, r := range recs {
		d, err := q.GetDraft(ctx, r.DraftID)
		if err != nil {
			return err
		}
		if d.Platform != platform || (accountID != nil && d.AccountID != nil && *d.AccountID != *accountID) {
			continue
		}
		_, last, err := q.RecurrenceProgress(ctx, r.ID)
		if err != nil {
			return err
		}
		start := from
		if last != nil && !last.Before(start) {
			start = last.Add(time.Second)
		}
		times, err := Occurrences(r, start, to)
		if err != nil {
			continue // invalid rules are skipped by the generator as well
		}
		for _, t := range times {
			taken[t.Truncate(time.Minute).Unix()] = true
		}
	}
	return nil
}

// slotLocationAt returns the timezone of the first slot that occurs at t, or
// def.
func slotLocationAt(slots []domain.TimeSlot, def *time.Location, t time.Time) *time.Location {
	for _, slot := range slots {
		loc, err := slotLocation(slot, def)
		if err != nil {
			continue
		}
		hh, mm, err := ParseLocalTime(slot.LocalTime)
		if err != nil {
			continue
		}
		lt := t.In(loc)
		if lt.Weekday() == slot.Weekday && lt.Hour() == hh && lt.Minute() == mm {
			return loc
		}
	}
	return def
}
