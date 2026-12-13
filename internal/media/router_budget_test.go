package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
)

type fakeRouterProvider struct {
	id       string
	name     string
	preset   string
	caps     []Capability
	costUSD  float64
	failErr  error
	delay    time.Duration
	genCalls atomic.Int32
}

func (f *fakeRouterProvider) ID() string     { return f.id }
func (f *fakeRouterProvider) Name() string   { return f.name }
func (f *fakeRouterProvider) Preset() string { return f.preset }
func (f *fakeRouterProvider) Capabilities() []Capability {
	return append([]Capability(nil), f.caps...)
}
func (f *fakeRouterProvider) Supports(c Capability) bool {
	for _, x := range f.caps {
		if x == c {
			return true
		}
	}
	return false
}
func (f *fakeRouterProvider) EstimateCostUSD(GenerateRequest) float64 { return f.costUSD }
func (f *fakeRouterProvider) TestConnection(context.Context) mcpclient.ProbeResult {
	return mcpclient.ProbeResult{OK: true}
}
func (f *fakeRouterProvider) Generate(ctx context.Context, req GenerateRequest) (*GenerateResult, error) {
	n := f.genCalls.Add(1)
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.failErr != nil {
		return nil, f.failErr
	}
	return &GenerateResult{
		ProviderID: f.id,
		ToolName:   "fake_" + string(req.Capability),
		Assets: []Asset{{
			ID:         fmt.Sprintf("%s-%s-%d", f.id, req.Capability, n),
			ProviderID: f.id,
			Kind:       req.Capability,
			MimeType:   "video/mp4",
			SizeBytes:  1024,
			Path:       f.id + ".mp4",
			CreatedAt:  time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC),
		}},
		Metadata: map[string]any{"estimatedCostUsd": f.costUSD},
	}, nil
}

func TestRouterSmartFallbackChainPriorityAndRateLimit(t *testing.T) {
	ctx := context.Background()
	gemini := &fakeRouterProvider{
		id:      "gemini",
		name:    "Google Gemini",
		preset:  "gemini",
		caps:    []Capability{CapabilityVideo, CapabilityImage},
		costUSD: 1.20,
		failErr: &ProviderError{ProviderID: "gemini", Code: "rate_limited", StatusCode: 429, Message: "429 quota exceeded", Retryable: true, Cause: ErrRateLimited},
	}
	openart := &fakeRouterProvider{
		id:      "openart",
		name:    "OpenArt",
		preset:  PresetOpenArt,
		caps:    []Capability{CapabilityVideo, CapabilityImage},
		costUSD: 0.50,
		failErr: &ProviderError{ProviderID: "openart", Code: "upstream_error", StatusCode: 503, Message: "openart down", Retryable: true, Cause: ErrProviderUnavailable},
	}
	custom := &fakeRouterProvider{
		id:      "custom-mcp",
		name:    "Custom MCP",
		preset:  PresetCustom,
		caps:    []Capability{CapabilityVideo},
		costUSD: 0.25,
	}

	reg := NewRegistry(gemini, openart, custom)
	router := NewRouter(RouterOptions{
		Registry: reg,
		Routing: RoutingConfig{
			Video: []string{"gemini", "openart", "custom-mcp"},
		},
	})

	// Priority order check: gemini -> openart -> custom-mcp
	ordered := router.OrderedProviders(CapabilityVideo)
	if len(ordered) != 3 || ordered[0].ID() != "gemini" || ordered[1].ID() != "openart" || ordered[2].ID() != "custom-mcp" {
		t.Fatalf("unexpected priority order: %v %v %v", ordered[0].ID(), ordered[1].ID(), ordered[2].ID())
	}

	// Gemini 429 -> OpenArt 503 -> Custom MCP succeeds!
	res, attempts, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "cloud demo"}, "")
	if err != nil {
		t.Fatalf("expected fallback to succeed on custom-mcp, got %v", err)
	}
	if res.ProviderID != "custom-mcp" || res.Metadata["fallbackUsed"] != true {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
	if len(attempts) != 2 || attempts[0].ProviderID != "gemini" || !attempts[0].RateLimited || attempts[1].ProviderID != "openart" {
		t.Fatalf("unexpected attempts: %+v", attempts)
	}

	// Dynamic routing update: disable fallbackOnError -> stops at first failure
	fbFalse := false
	router.UpdateRouting(RoutingConfig{
		Video:           []string{"gemini", "custom-mcp"},
		FallbackOnError: &fbFalse,
	})
	_, attempts, err = router.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "no fallback"}, "")
	if !errors.Is(err, ErrRateLimited) || len(attempts) != 1 {
		t.Fatalf("expected single rate-limit failure without fallback, got err=%v attempts=%+v", err, attempts)
	}
}

func TestBudgetGuardWarningHardStopFallbackAndFilePersistence(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	budgetPath := filepath.Join(t.TempDir(), "budget-usage.json")
	fileStore, err := NewFileBudgetStore(budgetPath)
	if err != nil {
		t.Fatal(err)
	}

	var warnMu sync.Mutex
	var warnings []ProviderBudgetStatus
	hardStop := true
	guard := NewBudgetGuard(BudgetGuardOptions{
		Store: fileStore,
		Policies: map[string]ProviderBudgetConfig{
			"gemini": {
				MonthlyCostLimitUSD: 2.50,
				MonthlyAssetLimit:   3,
				WarnThresholdPct:    80,
				HardStop:            &hardStop,
			},
			"openart": {
				MonthlyCostLimitUSD: 10.00,
				MonthlyAssetLimit:   20,
				WarnThresholdPct:    80,
				HardStop:            &hardStop,
			},
		},
		Now: func() time.Time { return now },
		OnWarning: func(st ProviderBudgetStatus) {
			warnMu.Lock()
			warnings = append(warnings, st)
			warnMu.Unlock()
		},
	})

	gemini := &fakeRouterProvider{id: "gemini", name: "Gemini", preset: "gemini", caps: []Capability{CapabilityVideo}, costUSD: 1.00}
	openart := &fakeRouterProvider{id: "openart", name: "OpenArt", preset: PresetOpenArt, caps: []Capability{CapabilityVideo}, costUSD: 0.50}
	reg := NewRegistry(gemini, openart)
	router := NewRouter(RouterOptions{
		Registry: reg,
		Budget:   guard,
		Routing:  RoutingConfig{Video: []string{"gemini", "openart"}},
		Now:      func() time.Time { return now },
	})

	// 1st call: $1.00 / $2.50 (40%) -> gemini OK
	res1, _, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "clip 1"}, "")
	if err != nil || res1.ProviderID != "gemini" {
		t.Fatalf("call 1: %+v %v", res1, err)
	}

	// 2nd call: $2.00 / $2.50 (80%) -> gemini succeeds AND triggers 80% warning!
	res2, _, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "clip 2"}, "")
	if err != nil || res2.ProviderID != "gemini" {
		t.Fatalf("call 2: %+v %v", res2, err)
	}
	st, err := guard.Status(ctx, "gemini", "")
	if err != nil || st.Status != BudgetHealthWarning || st.UsedAssets != 2 || st.UsedCostUSD != 2.00 {
		t.Fatalf("expected warning status after call 2, got %+v %v", st, err)
	}
	warnMu.Lock()
	warnCount := len(warnings)
	warnMu.Unlock()
	if warnCount == 0 {
		t.Fatal("expected budget warning callback to fire at 80% utilization")
	}

	// 3rd call: next gemini call ($1.00) would exceed $2.50 -> blocked by Budget-Guard,
	// Smart-Fallback automatically routes to OpenArt without calling Gemini again!
	res3, attempts3, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "clip 3"}, "")
	if err != nil || res3.ProviderID != "openart" {
		t.Fatalf("expected fallback to openart when gemini budget exceeded, got res=%+v err=%v", res3, err)
	}
	if gemini.genCalls.Load() != 2 || openart.genCalls.Load() != 1 {
		t.Fatalf("call counts gemini=%d openart=%d, want 2/1", gemini.genCalls.Load(), openart.genCalls.Load())
	}
	if len(attempts3) != 1 || !attempts3[0].BudgetStop || attempts3[0].ProviderID != "gemini" {
		t.Fatalf("expected budget_exceeded attempt for gemini, got %+v", attempts3)
	}

	// Forcing gemini explicitly returns ErrBudgetExceeded
	if _, _, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "clip 4"}, "gemini"); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded when forcing gemini, got %v", err)
	}

	// Verify FileBudgetStore persistence across restart!
	reloadedStore, err := NewFileBudgetStore(budgetPath)
	if err != nil {
		t.Fatal(err)
	}
	reloadedGuard := NewBudgetGuard(BudgetGuardOptions{
		Store:    reloadedStore,
		Policies: map[string]ProviderBudgetConfig{"gemini": guard.Policy("gemini")},
		Now:      func() time.Time { return now },
	})
	reloadedSt, err := reloadedGuard.Status(ctx, "gemini", "")
	if err != nil || reloadedSt.UsedAssets != 2 || reloadedSt.UsedCostUSD != 2.00 {
		t.Fatalf("persisted budget mismatch after reload: %+v %v", reloadedSt, err)
	}

	// Reset month clears counter and unblocks gemini
	resetSt, err := reloadedGuard.ResetMonth(ctx, "gemini", "")
	if err != nil || resetSt.UsedAssets != 0 || resetSt.UsedCostUSD != 0 || resetSt.Blocked {
		t.Fatalf("reset status mismatch: %+v %v", resetSt, err)
	}
}

func TestBudgetGuardFailedGenerationReleasesReservationAndConcurrentLimit(t *testing.T) {
	ctx := context.Background()
	hardStop := true
	guard := NewBudgetGuard(BudgetGuardOptions{
		Policies: map[string]ProviderBudgetConfig{
			"flaky": {MonthlyAssetLimit: 1, HardStop: &hardStop},
			"conc":  {MonthlyAssetLimit: 5, HardStop: &hardStop},
		},
	})

	// 1) Failed call releases reservation so the next successful call still fits limit=1.
	flaky := &fakeRouterProvider{id: "flaky", caps: []Capability{CapabilityImage}, failErr: errors.New("boom")}
	reg := NewRegistry(flaky)
	router := NewRouter(RouterOptions{Registry: reg, Budget: guard})
	if _, _, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityImage, Prompt: "p1"}, "flaky"); err == nil {
		t.Fatal("expected failure")
	}
	flaky.failErr = nil
	if _, _, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityImage, Prompt: "p2"}, "flaky"); err != nil {
		t.Fatalf("expected retry after released reservation to succeed, got %v", err)
	}

	// 2) Concurrent race safety: 20 goroutines against MonthlyAssetLimit=5 -> EXACTLY 5 succeed.
	conc := &fakeRouterProvider{id: "conc", caps: []Capability{CapabilityImage}, delay: 5 * time.Millisecond}
	reg.Upsert(conc)

	var succeeded, blocked atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := router.Generate(ctx, GenerateRequest{Capability: CapabilityImage, Prompt: "race"}, "conc")
			if err == nil {
				succeeded.Add(1)
			} else if errors.Is(err, ErrBudgetExceeded) {
				blocked.Add(1)
			}
		}()
	}
	wg.Wait()

	if succeeded.Load() != 5 || blocked.Load() != 15 {
		t.Fatalf("concurrent budget enforcement failed: succeeded=%d blocked=%d, want 5/15", succeeded.Load(), blocked.Load())
	}
}

type timeoutStubProvider struct {
	fakeRouterProvider
	timeout time.Duration
}

func (p *timeoutStubProvider) TimeoutFor(Capability) time.Duration { return p.timeout }

func TestBudgetGuardHardeningReentrantWarningSoftModeSymlinkAndTimeout(t *testing.T) {
	ctx := context.Background()

	// 1. Re-entrant OnWarning callback calling guard.Status() must NOT deadlock.
	var guard *BudgetGuard
	var callbackCalled atomic.Bool
	hardStopTrue := true
	guard = NewBudgetGuard(BudgetGuardOptions{
		Policies: map[string]ProviderBudgetConfig{
			"gemini": {MonthlyAssetLimit: 2, WarnThresholdPct: 50, HardStop: &hardStopTrue},
		},
		OnWarning: func(st ProviderBudgetStatus) {
			callbackCalled.Store(true)
			if _, err := guard.Status(context.Background(), st.ProviderID, st.Month); err != nil {
				t.Errorf("re-entrant Status() failed: %v", err)
			}
		},
	})
	resv, _, err := guard.Reserve(ctx, "gemini", CapabilityImage, 0.04)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resv.Commit(ctx, 1, 0.04); err != nil {
		t.Fatal(err)
	}
	if !callbackCalled.Load() {
		t.Fatal("expected re-entrant OnWarning callback to fire")
	}

	// 2. Soft-warning mode (hardStop=false) warns on >100% without blocking.
	hardStopFalse := false
	softGuard := NewBudgetGuard(BudgetGuardOptions{
		Policies: map[string]ProviderBudgetConfig{
			"soft": {MonthlyAssetLimit: 1, WarnThresholdPct: 80, HardStop: &hardStopFalse},
		},
	})
	r1, _, err := softGuard.Reserve(ctx, "soft", CapabilityImage, 0.04)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = r1.Commit(ctx, 1, 0.04)
	r2, st2, err := softGuard.Reserve(ctx, "soft", CapabilityImage, 0.04)
	if err != nil || st2.Blocked || st2.Status != BudgetHealthExceeded {
		t.Fatalf("soft-stop should allow with exceeded warning, got st=%+v err=%v", st2, err)
	}
	_, _ = r2.Commit(ctx, 1, 0.04)

	// 3. FileBudgetStore refuses symlink budget files.
	tmpDir := t.TempDir()
	target := filepath.Join(tmpDir, "outside.json")
	if err := os.WriteFile(target, []byte(`{"version":1,"entries":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(tmpDir, "budget-usage.json")
	if err := os.Symlink(target, linkPath); err != nil {
		t.Fatal(err)
	}
	fbs, err := NewFileBudgetStore(linkPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fbs.Load(ctx, "2026-12", "gemini"); err == nil {
		t.Fatal("expected FileBudgetStore to reject symlink")
	}

	// 4. Router honors provider TimeoutEstimator and FallbackError unwraps both ErrAllProvidersFailed & ErrTimeout.
	slow := &timeoutStubProvider{
		fakeRouterProvider: fakeRouterProvider{
			id:    "slow-prov",
			caps:  []Capability{CapabilityVideo},
			delay: 200 * time.Millisecond,
		},
		timeout: 25 * time.Millisecond,
	}
	reg := NewRegistry(slow)
	router := NewRouter(RouterOptions{Registry: reg})
	_, _, err = router.Generate(ctx, GenerateRequest{Capability: CapabilityVideo, Prompt: "timeout test"}, "")
	if !errors.Is(err, ErrAllProvidersFailed) || !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected both ErrAllProvidersFailed and ErrTimeout, got %v", err)
	}

	// 5. Parent context deadline wraps both ErrTimeout and context.DeadlineExceeded.
	parentCtx, cancel := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel()
	_, _, err = router.Generate(parentCtx, GenerateRequest{Capability: CapabilityVideo, Prompt: "parent deadline"}, "")
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected parent deadline to wrap ErrTimeout and context.DeadlineExceeded, got %v", err)
	}

	// 6. FileBudgetStore rejects non-regular directory at budget path, and NaN/Inf estimates fall back cleanly.
	dirBudgetPath := filepath.Join(t.TempDir(), "budget-dir")
	if err := os.Mkdir(dirBudgetPath, 0o750); err != nil {
		t.Fatal(err)
	}
	dirFBS, err := NewFileBudgetStore(dirBudgetPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dirFBS.Load(ctx, "2026-12", "gemini"); err == nil {
		t.Fatal("expected FileBudgetStore to reject directory at budget path")
	}
	if got := (ProviderBudgetConfig{}).EstimateAssetCost(CapabilityImage, math.NaN()); got != DefaultEstimatedCostUSD(CapabilityImage) {
		t.Fatalf("NaN estimate = %v, want default %v", got, DefaultEstimatedCostUSD(CapabilityImage))
	}

	// 7. RoutingConfig.MarshalJSON always emits empty arrays (never omitted or null).
	rawDefault, err := json.Marshal(RoutingConfig{})
	if err != nil {
		t.Fatal(err)
	}
	wantDefault := `{"image":[],"video":[],"audio":[],"fallbackOnError":true}`
	if string(rawDefault) != wantDefault {
		t.Fatalf("empty RoutingConfig JSON = %s, want %s", string(rawDefault), wantDefault)
	}
	fbFalse := false
	rawPartial, err := json.Marshal(RoutingConfig{Video: []string{"gemini"}, FallbackOnError: &fbFalse})
	if err != nil {
		t.Fatal(err)
	}
	wantPartial := `{"image":[],"video":["gemini"],"audio":[],"fallbackOnError":false}`
	if string(rawPartial) != wantPartial {
		t.Fatalf("partial RoutingConfig JSON = %s, want %s", string(rawPartial), wantPartial)
	}
}
