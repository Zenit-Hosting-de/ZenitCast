package schedule

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestSignalWakeNilAndZeroService(t *testing.T) {
	t.Parallel()
	var nilSvc *Service
	nilSvc.signalWake()

	var zeroSvc Service
	zeroSvc.signalWake()
	if zeroSvc.wake != nil {
		t.Fatalf("expected zero Service wake channel to remain nil")
	}
}

func TestSignalWakeConcurrentCoalesces(t *testing.T) {
	t.Parallel()
	s := &Service{wake: make(chan struct{}, 1)}

	const callers = 64
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			<-start
			s.signalWake()
		}()
	}
	close(start)

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent signalWake calls blocked")
	}

	// Exactly one coalesced token should be buffered.
	select {
	case <-s.wake:
	default:
		t.Fatal("expected buffered wake signal")
	}
	select {
	case <-s.wake:
		t.Fatal("expected at most one coalesced wake signal")
	default:
	}

	// After draining, a subsequent signalWake delivers a fresh token.
	s.signalWake()
	select {
	case <-s.wake:
	default:
		t.Fatal("expected fresh wake signal after drain")
	}
}

func TestSignalWakeDrainAndResignalUnderLoad(t *testing.T) {
	t.Parallel()
	s := &Service{wake: make(chan struct{}, 1)}
	stop := make(chan struct{})

	var drained int
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		for {
			select {
			case <-s.wake:
				drained++
			case <-stop:
				return
			}
		}
	}()

	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 200 {
				s.signalWake()
			}
		}()
	}
	wg.Wait()
	close(stop)
	<-consumerDone

	// Drain any final token left between producer completion and consumer stop.
	select {
	case <-s.wake:
		drained++
	default:
	}
	if drained == 0 {
		t.Fatal("expected consumer to observe at least one wake signal")
	}
}

func TestResolveScheduleStartEdgeCases(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 9, 0, 0, 500_000_000, time.UTC)
	pastBeyond := now.Add(-2 * time.Minute)
	pastWithin := now.Add(-30 * time.Second)
	exactBound := now.Add(-time.Minute).Add(time.Second) // truncates to 08:59:01 >= 08:59:00.5
	truncPast := now.Add(-time.Minute)                   // 08:59:00.5 truncates to 08:59:00 < 08:59:00.5
	future := now.Add(2 * time.Hour)
	berlin := time.FixedZone("CET", 3600)
	berlinTime := time.Date(2026, 12, 7, 12, 30, 45, 999_000_000, berlin)

	s := &Service{cfg: Config{PastTolerance: time.Minute}}

	cases := []struct {
		name        string
		req         Request
		wantStart   time.Time
		wantUseSlot bool
		wantErr     error
	}{
		{
			name:    "immediate with rrule rejected",
			req:     Request{Immediate: true, RRule: "FREQ=DAILY"},
			wantErr: ErrInvalidRule,
		},
		{
			name:        "immediate with whitespace rrule allowed",
			req:         Request{Immediate: true, RRule: " \t\n "},
			wantStart:   now,
			wantUseSlot: false,
		},
		{
			name:        "immediate ignores future plannedAt and useNextSlot",
			req:         Request{Immediate: true, PlannedAt: &future, UseNextSlot: true},
			wantStart:   now,
			wantUseSlot: false,
		},
		{
			name:        "immediate ignores past plannedAt beyond tolerance",
			req:         Request{Immediate: true, PlannedAt: &pastBeyond},
			wantStart:   now,
			wantUseSlot: false,
		},
		{
			name:        "useNextSlot ignores past plannedAt beyond tolerance",
			req:         Request{UseNextSlot: true, PlannedAt: &pastBeyond},
			wantUseSlot: true,
		},
		{
			name:        "useNextSlot ignores future plannedAt",
			req:         Request{UseNextSlot: true, PlannedAt: &future},
			wantUseSlot: true,
		},
		{
			name:        "nil plannedAt uses next slot",
			req:         Request{},
			wantUseSlot: true,
		},
		{
			name:        "explicit non-UTC plannedAt converts to UTC and truncates seconds",
			req:         Request{PlannedAt: &berlinTime},
			wantStart:   time.Date(2026, 12, 7, 11, 30, 45, 0, time.UTC),
			wantUseSlot: false,
		},
		{
			name:        "explicit plannedAt within tolerance allowed",
			req:         Request{PlannedAt: &pastWithin},
			wantStart:   pastWithin.UTC().Truncate(time.Second),
			wantUseSlot: false,
		},
		{
			name:        "explicit plannedAt truncating to tolerance boundary allowed",
			req:         Request{PlannedAt: &exactBound},
			wantStart:   exactBound.UTC().Truncate(time.Second),
			wantUseSlot: false,
		},
		{
			name:    "explicit plannedAt truncating before tolerance rejected",
			req:     Request{PlannedAt: &truncPast},
			wantErr: ErrPastTime,
		},
		{
			name:    "explicit plannedAt far in past rejected",
			req:     Request{PlannedAt: &pastBeyond},
			wantErr: ErrPastTime,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotStart, gotUseSlot, err := s.resolveScheduleStart(tc.req, now)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if gotUseSlot != tc.wantUseSlot {
				t.Fatalf("useSlot = %v, want %v", gotUseSlot, tc.wantUseSlot)
			}
			if !gotStart.Equal(tc.wantStart) {
				t.Fatalf("start = %s, want %s", gotStart, tc.wantStart)
			}
		})
	}
}

func TestShouldWakeAfterSchedule(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	past := now.Add(-10 * time.Second)
	future := now.Add(time.Minute)

	cases := []struct {
		name      string
		immediate bool
		entries   []domain.ScheduleEntry
		want      bool
	}{
		{"immediate without entries wakes", true, nil, true},
		{"immediate with future entry wakes", true, []domain.ScheduleEntry{{PlannedAt: future}}, true},
		{"non-immediate without entries skips wake", false, nil, false},
		{"non-immediate future only skips wake", false, []domain.ScheduleEntry{{PlannedAt: future}}, false},
		{"non-immediate at now wakes", false, []domain.ScheduleEntry{{PlannedAt: now}}, true},
		{"non-immediate past entry wakes", false, []domain.ScheduleEntry{{PlannedAt: past}}, true},
		{"non-immediate mixed future and due wakes", false, []domain.ScheduleEntry{{PlannedAt: future}, {PlannedAt: now}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := shouldWakeAfterSchedule(tc.immediate, tc.entries, now); got != tc.want {
				t.Fatalf("shouldWakeAfterSchedule = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTickCancelledContextReturnsImmediately(t *testing.T) {
	t.Parallel()
	sentinel := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	s := &Service{
		cfg:      Config{Clock: ClockFunc(func() time.Time { return sentinel.Add(time.Minute) })},
		lastPoll: sentinel,
		wake:     make(chan struct{}, 1),
	}
	s.signalWake()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for _, force := range []bool{false, true} {
		n, err := s.tick(ctx, force)
		if n != 0 || err != nil {
			t.Fatalf("force=%v: got (%d, %v), want (0, nil)", force, n, err)
		}
	}
	if !s.lastPoll.Equal(sentinel) {
		t.Fatalf("lastPoll advanced to %s on cancelled context, want %s", s.lastPoll, sentinel)
	}
}

func TestRunZeroServiceRejectsMissingDeps(t *testing.T) {
	t.Parallel()
	var s Service
	if err := s.Run(context.Background()); err == nil {
		t.Fatal("expected error from Run on zero-initialized Service")
	}
}
