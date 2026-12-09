package web

import (
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func (s *Server) listSchedule(w http.ResponseWriter, r *http.Request) {
	from, err := queryTime(r, "from")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	to, err := queryTime(r, "to")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	draft, err := queryUUID(r, "draftId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit", 1000, 5000)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := store.ScheduleFilter{Platform: r.URL.Query().Get("platform"), DraftID: draft, Limit: limit}
	if from != nil {
		f.From = *from
	}
	if to != nil {
		f.To = *to
	}
	for _, st := range r.URL.Query()["status"] {
		if st != "" {
			f.Statuses = append(f.Statuses, domain.ScheduleStatus(st))
		}
	}
	list, err := s.st.ListScheduleEntries(r.Context(), f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) entryAction(w http.ResponseWriter, r *http.Request, fn func(id uuid.UUID, actor string) (*domain.ScheduleEntry, error)) {
	if s.opts.Schedule == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	e, err := fn(id, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (s *Server) moveEntry(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PlannedAt *time.Time `json:"plannedAt"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.PlannedAt == nil {
		s.fail(w, r, invalid("plannedAt", "Gib einen Zeitpunkt an."))
		return
	}
	s.entryAction(w, r, func(id uuid.UUID, actor string) (*domain.ScheduleEntry, error) {
		return s.opts.Schedule.Reschedule(r.Context(), id, in.PlannedAt.UTC(), actor)
	})
}

func (s *Server) cancelEntry(w http.ResponseWriter, r *http.Request) {
	s.entryAction(w, r, func(id uuid.UUID, actor string) (*domain.ScheduleEntry, error) {
		return s.opts.Schedule.CancelEntry(r.Context(), id, actor)
	})
}

func (s *Server) retryEntry(w http.ResponseWriter, r *http.Request) {
	s.entryAction(w, r, func(id uuid.UUID, actor string) (*domain.ScheduleEntry, error) {
		return s.opts.Schedule.RetryEntry(r.Context(), id, actor)
	})
}

// --- time slots ---------------------------------------------------------------

type slotInput struct {
	Platform  *string       `json:"platform"`
	AccountID optionalUUID  `json:"accountId"`
	Weekday   *time.Weekday `json:"weekday"`
	LocalTime *string       `json:"localTime"`
	Timezone  *string       `json:"timezone"`
	Active    *bool         `json:"active"`
	ID        *string       `json:"id"` // ignored
}

func (s *Server) applySlot(r *http.Request, ts *domain.TimeSlot, in slotInput) error {
	if in.Platform != nil {
		ts.Platform = strings.TrimSpace(*in.Platform)
	}
	if _, ok := s.opts.Registry.Get(ts.Platform); !ok {
		return invalid("platform", "Diese Plattform gibt es nicht.")
	}
	if in.AccountID.Set {
		ts.AccountID = in.AccountID.Value
	}
	if ts.AccountID != nil {
		acc, err := s.st.GetPlatformAccount(r.Context(), *ts.AccountID)
		if err != nil || acc.Platform != ts.Platform {
			return invalid("accountId", "Dieses Konto passt nicht zur Plattform.")
		}
	}
	if in.Weekday != nil {
		ts.Weekday = *in.Weekday
	}
	if ts.Weekday < time.Sunday || ts.Weekday > time.Saturday {
		return invalid("weekday", "Der Wochentag muss zwischen 0 (Sonntag) und 6 (Samstag) liegen.")
	}
	if in.LocalTime != nil {
		ts.LocalTime = strings.TrimSpace(*in.LocalTime)
	}
	if _, _, err := schedule.ParseLocalTime(ts.LocalTime); err != nil {
		return invalid("localTime", "Gib die Uhrzeit als HH:MM an.")
	}
	if in.Timezone != nil {
		ts.Timezone = strings.TrimSpace(*in.Timezone)
	}
	if ts.Timezone != "" {
		if _, err := time.LoadLocation(ts.Timezone); err != nil {
			return invalid("timezone", "Diese Zeitzone ist unbekannt.")
		}
	}
	if in.Active != nil {
		ts.Active = *in.Active
	}
	return nil
}

// slotDetails describes a slot in the audit log.
func slotDetails(ts *domain.TimeSlot) map[string]any {
	return map[string]any{"platform": ts.Platform, "accountId": ts.AccountID, "weekday": int(ts.Weekday),
		"localTime": ts.LocalTime, "timezone": ts.Timezone, "active": ts.Active}
}

// slotChanges lists the fields a PATCH sent, with their new values.
func slotChanges(ts *domain.TimeSlot, in slotInput) map[string]any {
	all := slotDetails(ts)
	sent := map[string]bool{"platform": in.Platform != nil, "accountId": in.AccountID.Set, "weekday": in.Weekday != nil,
		"localTime": in.LocalTime != nil, "timezone": in.Timezone != nil, "active": in.Active != nil}
	ch := map[string]any{}
	for k, ok := range sent {
		if ok {
			ch[k] = all[k]
		}
	}
	return ch
}

func (s *Server) listSlots(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListTimeSlots(r.Context(), r.URL.Query().Get("platform"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createSlot(w http.ResponseWriter, r *http.Request) {
	var in slotInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ts := &domain.TimeSlot{Active: true}
	if err := s.applySlot(r, ts, in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.CreateTimeSlot(r.Context(), ts); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSlotCreate, audit.TargetSlot, ts.ID.String(), slotDetails(ts))
	writeJSON(w, http.StatusCreated, ts)
}

func (s *Server) updateSlot(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in slotInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ts, err := s.st.GetTimeSlot(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.applySlot(r, ts, in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.UpdateTimeSlot(r.Context(), ts); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSlotUpdate, audit.TargetSlot, ts.ID.String(), slotChanges(ts, in))
	writeJSON(w, http.StatusOK, ts)
}

func (s *Server) deleteSlot(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.DeleteTimeSlot(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSlotDelete, audit.TargetSlot, id.String(), nil)
	noContent(w)
}

func (s *Server) nextSlot(w http.ResponseWriter, r *http.Request) {
	if s.opts.Schedule == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	platform := r.URL.Query().Get("platform")
	if platform == "" {
		s.fail(w, r, invalid("platform", "Gib eine Plattform an."))
		return
	}
	acc, err := queryUUID(r, "accountId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	after := s.now()
	if a, err := queryTime(r, "after"); err != nil {
		s.fail(w, r, err)
		return
	} else if a != nil && a.After(after) {
		after = *a
	}
	t, err := s.opts.Schedule.NextSlot(r.Context(), platform, acc, after)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]time.Time{"plannedAt": t.UTC()})
}
