package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Default budget constants.
const (
	DefaultBudgetWarnThresholdPct = 80
	BudgetMonthLayout             = "2006-01"
	maxBudgetFileBytes            = 16 << 20
)

// DefaultEstimatedCostUSD provides sensible fallback per-asset USD estimates
// when neither a provider CostEstimator nor an explicit CostPerAssetUSD override
// is configured.
func DefaultEstimatedCostUSD(cap Capability) float64 {
	switch cap {
	case CapabilityImage:
		return 0.04
	case CapabilityVideo:
		return 0.50
	case CapabilityAudio:
		return 0.02
	default:
		return 0.05
	}
}

// BudgetHealth describes the current budget utilization state of a provider.
type BudgetHealth string

const (
	BudgetHealthUnlimited BudgetHealth = "unlimited"
	BudgetHealthOK        BudgetHealth = "ok"
	BudgetHealthWarning   BudgetHealth = "warning"
	BudgetHealthExceeded  BudgetHealth = "exceeded"
)

// ProviderBudgetConfig configures monthly cost and asset limits for one media provider.
type ProviderBudgetConfig struct {
	MonthlyCostLimitUSD float64            `json:"monthlyCostLimitUsd,omitempty"`
	MonthlyAssetLimit   int                `json:"monthlyAssetLimit,omitempty"`
	WarnThresholdPct    int                `json:"warnThresholdPct,omitempty"`
	HardStop            *bool              `json:"hardStop,omitempty"`
	CostPerAssetUSD     map[string]float64 `json:"costPerAssetUsd,omitempty"`
}

// EffectiveWarnThreshold returns the configured warning threshold (1..99) or DefaultBudgetWarnThresholdPct.
func (c ProviderBudgetConfig) EffectiveWarnThreshold() int {
	if c.WarnThresholdPct >= 1 && c.WarnThresholdPct <= 99 {
		return c.WarnThresholdPct
	}
	return DefaultBudgetWarnThresholdPct
}

// EffectiveHardStop reports whether reaching a limit automatically stops calls (default true).
func (c ProviderBudgetConfig) EffectiveHardStop() bool {
	if c.HardStop == nil {
		return true
	}
	return *c.HardStop
}

// HasLimits reports whether either a cost or an asset monthly limit is active.
func (c ProviderBudgetConfig) HasLimits() bool {
	return c.MonthlyCostLimitUSD > 0 || c.MonthlyAssetLimit > 0
}

// EstimateAssetCost resolves the USD cost for one generated asset of cap,
// preferring explicit per-provider CostPerAssetUSD overrides over providerEstimate
// and finally falling back to DefaultEstimatedCostUSD.
func (c ProviderBudgetConfig) EstimateAssetCost(cap Capability, providerEstimate float64) float64 {
	if c.CostPerAssetUSD != nil {
		if v, ok := c.CostPerAssetUSD[string(cap)]; ok && isFiniteNonNeg(v) {
			return roundUSD(v)
		}
	}
	if isFinitePos(providerEstimate) {
		return roundUSD(providerEstimate)
	}
	return DefaultEstimatedCostUSD(cap)
}

// MonthlyUsage tracks accumulated generated assets and estimated USD spend for
// one provider within a single calendar month ("YYYY-MM", UTC).
type MonthlyUsage struct {
	Month            string             `json:"month"`
	ProviderID       string             `json:"providerId"`
	AssetsGenerated  int                `json:"assetsGenerated"`
	AssetsByKind     map[Capability]int `json:"assetsByKind,omitempty"`
	EstimatedCostUSD float64            `json:"estimatedCostUsd"`
	UpdatedAt        time.Time          `json:"updatedAt"`
}

// ProviderBudgetStatus is the API/telemetry snapshot of a provider's monthly
// budget limits, current usage, warning state and hard-stop status.
type ProviderBudgetStatus struct {
	ProviderID          string             `json:"providerId"`
	Month               string             `json:"month"`
	MonthlyCostLimitUSD float64            `json:"monthlyCostLimitUsd"`
	MonthlyAssetLimit   int                `json:"monthlyAssetLimit"`
	WarnThresholdPct    int                `json:"warnThresholdPct"`
	HardStop            bool               `json:"hardStop"`
	CostPerAssetUSD     map[string]float64 `json:"costPerAssetUsd,omitempty"`
	UsedCostUSD         float64            `json:"usedCostUsd"`
	UsedAssets          int                `json:"usedAssets"`
	AssetsByKind        map[Capability]int `json:"assetsByKind"`
	CostUtilizationPct  float64            `json:"costUtilizationPct"`
	AssetUtilizationPct float64            `json:"assetUtilizationPct"`
	UtilizationPct      float64            `json:"utilizationPct"`
	Status              BudgetHealth       `json:"status"`
	Warning             string             `json:"warning,omitempty"`
	Blocked             bool               `json:"blocked"`
	UpdatedAt           *time.Time         `json:"updatedAt,omitempty"`
}

// BudgetExceededError wraps ErrBudgetExceeded with provider diagnostics.
type BudgetExceededError struct {
	ProviderID string
	Month      string
	Status     ProviderBudgetStatus
	Reason     string
}

func (e *BudgetExceededError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return fmt.Sprintf("Monatsbudget für Provider „%s“ (%s) überschritten", e.ProviderID, e.Month)
}

func (e *BudgetExceededError) Unwrap() error { return ErrBudgetExceeded }

// BudgetStore persists monthly media usage counters.
type BudgetStore interface {
	Load(ctx context.Context, month, providerID string) (MonthlyUsage, error)
	Save(ctx context.Context, usage MonthlyUsage) error
	ListMonth(ctx context.Context, month string) ([]MonthlyUsage, error)
	Reset(ctx context.Context, month, providerID string) error
}

// MemoryBudgetStore is a thread-safe in-memory BudgetStore.
type MemoryBudgetStore struct {
	mu   sync.RWMutex
	data map[string]MonthlyUsage // key: month + "/" + providerID
}

// NewMemoryBudgetStore creates an empty MemoryBudgetStore.
func NewMemoryBudgetStore() *MemoryBudgetStore {
	return &MemoryBudgetStore{data: map[string]MonthlyUsage{}}
}

func budgetKey(month, providerID string) string { return month + "/" + providerID }

func cloneUsage(u MonthlyUsage) MonthlyUsage {
	cp := u
	if u.AssetsByKind != nil {
		cp.AssetsByKind = make(map[Capability]int, len(u.AssetsByKind))
		for k, v := range u.AssetsByKind {
			cp.AssetsByKind[k] = v
		}
	}
	return cp
}

func (s *MemoryBudgetStore) Load(_ context.Context, month, providerID string) (MonthlyUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, ok := s.data[budgetKey(month, providerID)]
	if !ok {
		return MonthlyUsage{Month: month, ProviderID: providerID, AssetsByKind: map[Capability]int{}}, nil
	}
	return cloneUsage(u), nil
}

func (s *MemoryBudgetStore) Save(_ context.Context, usage MonthlyUsage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[budgetKey(usage.Month, usage.ProviderID)] = cloneUsage(usage)
	return nil
}

func (s *MemoryBudgetStore) ListMonth(_ context.Context, month string) ([]MonthlyUsage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []MonthlyUsage{}
	for _, u := range s.data {
		if u.Month == month {
			out = append(out, cloneUsage(u))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProviderID < out[j].ProviderID })
	return out, nil
}

func (s *MemoryBudgetStore) Reset(_ context.Context, month, providerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, budgetKey(month, providerID))
	return nil
}

// FileBudgetStore persists monthly usage counters atomically as JSON in a single file.
type FileBudgetStore struct {
	mu   sync.Mutex
	path string
	dir  string
}

type budgetFileDocument struct {
	Version int                     `json:"version"`
	Entries map[string]MonthlyUsage `json:"entries"`
}

// NewFileBudgetStore creates a FileBudgetStore backed by path (e.g. <mediaDir>/budget-usage.json).
func NewFileBudgetStore(path string) (*FileBudgetStore, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return nil, errors.New("media: Budget-Dateipfad darf nicht leer sein")
	}
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(abs)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("media: Budget-Verzeichnis anlegen: %w", err)
	}
	return &FileBudgetStore{path: abs, dir: dir}, nil
}

func (s *FileBudgetStore) readLocked() (budgetFileDocument, error) {
	doc := budgetFileDocument{Version: 1, Entries: map[string]MonthlyUsage{}}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doc, nil
		}
		return doc, err
	}
	defer root.Close()

	base := filepath.Base(s.path)
	lfi, err := root.Lstat(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doc, nil
		}
		return doc, err
	}
	if lfi.Mode()&os.ModeSymlink != 0 {
		return budgetFileDocument{}, errors.New("media: Budget-Datei darf kein Symlink sein")
	}
	if !lfi.Mode().IsRegular() {
		return budgetFileDocument{}, errors.New("media: Budget-Datei muss eine reguläre Datei sein")
	}

	f, err := root.Open(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return doc, nil
		}
		return doc, err
	}
	defer f.Close()

	ffi, err := f.Stat()
	if err != nil {
		return budgetFileDocument{}, err
	}
	if !ffi.Mode().IsRegular() || !os.SameFile(lfi, ffi) {
		return budgetFileDocument{}, errors.New("media: Budget-Datei wurde während des Lesens unerwartet geändert")
	}

	b, err := io.ReadAll(io.LimitReader(f, maxBudgetFileBytes+1))
	if err != nil {
		return doc, err
	}
	if int64(len(b)) > maxBudgetFileBytes {
		return budgetFileDocument{}, fmt.Errorf("media: Budget-Datei überschreitet das Größenlimit (%d Bytes)", maxBudgetFileBytes)
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return budgetFileDocument{}, fmt.Errorf("media: Budget-Datei lesen: %w", err)
	}
	if doc.Entries == nil {
		doc.Entries = map[string]MonthlyUsage{}
	}
	return doc, nil
}

func (s *FileBudgetStore) writeLocked(doc budgetFileDocument) error {
	if fi, err := os.Lstat(s.path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return errors.New("media: Budget-Datei darf kein Symlink sein")
		}
		if !fi.Mode().IsRegular() {
			return errors.New("media: Budget-Datei muss eine reguläre Datei sein")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc.Version = 1
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(s.dir, s.path, b)
}

func (s *FileBudgetStore) Load(ctx context.Context, month, providerID string) (MonthlyUsage, error) {
	if err := ctx.Err(); err != nil {
		return MonthlyUsage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.readLocked()
	if err != nil {
		return MonthlyUsage{}, err
	}
	u, ok := doc.Entries[budgetKey(month, providerID)]
	if !ok {
		return MonthlyUsage{Month: month, ProviderID: providerID, AssetsByKind: map[Capability]int{}}, nil
	}
	return cloneUsage(u), nil
}

func (s *FileBudgetStore) Save(ctx context.Context, usage MonthlyUsage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.readLocked()
	if err != nil {
		return err
	}
	doc.Entries[budgetKey(usage.Month, usage.ProviderID)] = cloneUsage(usage)
	return s.writeLocked(doc)
}

func (s *FileBudgetStore) ListMonth(ctx context.Context, month string) ([]MonthlyUsage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.readLocked()
	if err != nil {
		return nil, err
	}
	out := []MonthlyUsage{}
	for _, u := range doc.Entries {
		if u.Month == month {
			out = append(out, cloneUsage(u))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ProviderID < out[j].ProviderID })
	return out, nil
}

func (s *FileBudgetStore) Reset(ctx context.Context, month, providerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.readLocked()
	if err != nil {
		return err
	}
	delete(doc.Entries, budgetKey(month, providerID))
	return s.writeLocked(doc)
}

type pendingUsage struct {
	assets int
	cost   float64
}

// BudgetGuardOptions configures a BudgetGuard.
type BudgetGuardOptions struct {
	Store     BudgetStore
	Policies  map[string]ProviderBudgetConfig
	Logger    *slog.Logger
	Now       func() time.Time
	OnWarning func(ProviderBudgetStatus)
}

// BudgetGuard enforces configurable monthly cost and asset limits per media
// provider with warning alerts and automatic hard-stop protection against
// overruns (including race-safe in-flight reservation accounting).
type BudgetGuard struct {
	mu        sync.Mutex
	store     BudgetStore
	policies  map[string]ProviderBudgetConfig
	inFlight  map[string]pendingUsage
	log       *slog.Logger
	now       func() time.Time
	onWarning func(ProviderBudgetStatus)
}

// NewBudgetGuard constructs a BudgetGuard.
func NewBudgetGuard(opts BudgetGuardOptions) *BudgetGuard {
	st := opts.Store
	if st == nil {
		st = NewMemoryBudgetStore()
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	policies := cloneBudgetPolicies(opts.Policies)
	return &BudgetGuard{
		store:     st,
		policies:  policies,
		inFlight:  map[string]pendingUsage{},
		log:       log.With("component", "media.budget"),
		now:       now,
		onWarning: opts.OnWarning,
	}
}

// UpdatePolicies atomically replaces the configured per-provider budget limits.
func (g *BudgetGuard) UpdatePolicies(policies map[string]ProviderBudgetConfig) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.policies = cloneBudgetPolicies(policies)
	g.mu.Unlock()
}

// Policy returns the configured budget policy for providerID (zero value if unset).
func (g *BudgetGuard) Policy(providerID string) ProviderBudgetConfig {
	if g == nil {
		return ProviderBudgetConfig{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return cloneBudgetPolicy(g.policies[providerID])
}

// CurrentMonth returns the active UTC month formatted as "YYYY-MM".
func (g *BudgetGuard) CurrentMonth() string {
	if g == nil || g.now == nil {
		return time.Now().UTC().Format(BudgetMonthLayout)
	}
	return g.now().UTC().Format(BudgetMonthLayout)
}

// BudgetReservation tracks an in-flight media generation call until it is
// either committed (on success) or released (on error).
type BudgetReservation struct {
	guard        *BudgetGuard
	month        string
	providerID   string
	cap          Capability
	reservedCost float64
	once         sync.Once
}

// Reserve checks the provider's monthly budget limits and reserves one in-flight
// asset slot + estimated USD cost. When hardStop is enabled and either limit
// would be exceeded, Reserve returns *BudgetExceededError wrapping ErrBudgetExceeded.
func (g *BudgetGuard) Reserve(ctx context.Context, providerID string, cap Capability, providerEstimatedCostUSD float64) (*BudgetReservation, ProviderBudgetStatus, error) {
	if g == nil {
		return &BudgetReservation{}, ProviderBudgetStatus{ProviderID: providerID, Status: BudgetHealthUnlimited}, nil
	}
	var (
		warnCallback func(ProviderBudgetStatus)
		warnStatus   *ProviderBudgetStatus
		resv         *BudgetReservation
		retStatus    ProviderBudgetStatus
		retErr       error
	)

	g.mu.Lock()
	month := g.now().UTC().Format(BudgetMonthLayout)
	policy := g.policies[providerID]
	usage, err := g.store.Load(ctx, month, providerID)
	if err != nil {
		g.mu.Unlock()
		return nil, ProviderBudgetStatus{}, err
	}

	key := budgetKey(month, providerID)
	pending := g.inFlight[key]
	estCost := policy.EstimateAssetCost(cap, providerEstimatedCostUSD)

	effectiveAssets := usage.AssetsGenerated + pending.assets
	effectiveCost := roundUSD(usage.EstimatedCostUSD + pending.cost)
	currentStatus := computeBudgetStatus(providerID, month, policy, MonthlyUsage{
		Month:            month,
		ProviderID:       providerID,
		AssetsGenerated:  effectiveAssets,
		AssetsByKind:     usage.AssetsByKind,
		EstimatedCostUSD: effectiveCost,
		UpdatedAt:        usage.UpdatedAt,
	})

	blocked := false
	if policy.EffectiveHardStop() {
		if policy.MonthlyAssetLimit > 0 && effectiveAssets+1 > policy.MonthlyAssetLimit {
			reason := fmt.Sprintf("Monatslimit für Provider „%s“ erreicht (%d/%d Assets in %s).",
				providerID, effectiveAssets, policy.MonthlyAssetLimit, month)
			currentStatus.Status = BudgetHealthExceeded
			currentStatus.Blocked = true
			currentStatus.Warning = reason
			g.log.Warn("media provider blocked by monthly asset budget",
				"provider", providerID, "month", month, "usedAssets", effectiveAssets, "limitAssets", policy.MonthlyAssetLimit)
			if g.onWarning != nil {
				stCopy := currentStatus
				warnCallback = g.onWarning
				warnStatus = &stCopy
			}
			retStatus = currentStatus
			retErr = &BudgetExceededError{
				ProviderID: providerID,
				Month:      month,
				Status:     currentStatus,
				Reason:     reason,
			}
			blocked = true
		} else if policy.MonthlyCostLimitUSD > 0 && (effectiveCost >= policy.MonthlyCostLimitUSD-1e-9 || effectiveCost+estCost > policy.MonthlyCostLimitUSD+1e-9) {
			reason := fmt.Sprintf("Monatsbudget für Provider „%s“ erreicht ($%.2f/$%.2f in %s).",
				providerID, effectiveCost, policy.MonthlyCostLimitUSD, month)
			currentStatus.Status = BudgetHealthExceeded
			currentStatus.Blocked = true
			currentStatus.Warning = reason
			g.log.Warn("media provider blocked by monthly cost budget",
				"provider", providerID, "month", month, "usedCostUsd", effectiveCost, "estimatedNextUsd", estCost, "limitCostUsd", policy.MonthlyCostLimitUSD)
			if g.onWarning != nil {
				stCopy := currentStatus
				warnCallback = g.onWarning
				warnStatus = &stCopy
			}
			retStatus = currentStatus
			retErr = &BudgetExceededError{
				ProviderID: providerID,
				Month:      month,
				Status:     currentStatus,
				Reason:     reason,
			}
			blocked = true
		}
	}

	if !blocked {
		pending.assets++
		pending.cost = roundUSD(pending.cost + estCost)
		g.inFlight[key] = pending

		projected := computeBudgetStatus(providerID, month, policy, MonthlyUsage{
			Month:            month,
			ProviderID:       providerID,
			AssetsGenerated:  usage.AssetsGenerated + pending.assets,
			AssetsByKind:     usage.AssetsByKind,
			EstimatedCostUSD: roundUSD(usage.EstimatedCostUSD + pending.cost),
			UpdatedAt:        usage.UpdatedAt,
		})
		if projected.Status == BudgetHealthWarning || projected.Status == BudgetHealthExceeded {
			g.log.Warn("media provider budget warning",
				"provider", providerID, "month", month, "utilizationPct", projected.UtilizationPct,
				"usedCostUsd", projected.UsedCostUSD, "limitCostUsd", projected.MonthlyCostLimitUSD,
				"usedAssets", projected.UsedAssets, "limitAssets", projected.MonthlyAssetLimit)
			if g.onWarning != nil {
				stCopy := projected
				warnCallback = g.onWarning
				warnStatus = &stCopy
			}
		}
		resv = &BudgetReservation{
			guard:        g,
			month:        month,
			providerID:   providerID,
			cap:          cap,
			reservedCost: estCost,
		}
		retStatus = projected
	}
	g.mu.Unlock()

	if warnCallback != nil && warnStatus != nil {
		warnCallback(*warnStatus)
	}
	return resv, retStatus, retErr
}

// Commit finalizes the reservation after successful generation and persists the
// actual generated asset count and USD cost.
func (r *BudgetReservation) Commit(ctx context.Context, assetCount int, actualCostUSD float64) (ProviderBudgetStatus, error) {
	if r == nil || r.guard == nil {
		return ProviderBudgetStatus{}, nil
	}
	var (
		status       ProviderBudgetStatus
		retErr       error
		warnCallback func(ProviderBudgetStatus)
		warnStatus   *ProviderBudgetStatus
	)
	r.once.Do(func() {
		g := r.guard
		g.mu.Lock()
		defer func() {
			g.mu.Unlock()
			if warnCallback != nil && warnStatus != nil {
				warnCallback(*warnStatus)
			}
		}()

		g.releaseInFlightLocked(r.month, r.providerID, r.reservedCost)
		if assetCount <= 0 {
			assetCount = 1
		}
		if !isFiniteNonNeg(actualCostUSD) {
			actualCostUSD = 0
		}
		policy := g.policies[r.providerID]
		var (
			cost        float64
			hasOverride bool
		)
		if policy.CostPerAssetUSD != nil {
			if override, ok := policy.CostPerAssetUSD[string(r.cap)]; ok && isFiniteNonNeg(override) {
				cost = override * float64(assetCount)
				hasOverride = true
			}
		}
		if !hasOverride {
			cost = actualCostUSD
			if cost <= 0 {
				cost = r.reservedCost * float64(assetCount)
			}
		}

		usage, err := g.store.Load(ctx, r.month, r.providerID)
		if err != nil {
			retErr = err
			return
		}
		if usage.AssetsByKind == nil {
			usage.AssetsByKind = map[Capability]int{}
		}
		usage.Month = r.month
		usage.ProviderID = r.providerID
		usage.AssetsGenerated += assetCount
		usage.AssetsByKind[r.cap] += assetCount
		usage.EstimatedCostUSD = roundUSD(usage.EstimatedCostUSD + cost)
		usage.UpdatedAt = g.now().UTC()

		if err := g.store.Save(ctx, usage); err != nil {
			retErr = err
			return
		}
		status = computeBudgetStatus(r.providerID, r.month, policy, usage)
		if status.Status == BudgetHealthWarning || status.Status == BudgetHealthExceeded {
			g.log.Warn("media provider monthly budget threshold reached",
				"provider", r.providerID, "month", r.month, "status", status.Status,
				"utilizationPct", status.UtilizationPct, "usedCostUsd", status.UsedCostUSD, "usedAssets", status.UsedAssets)
			if g.onWarning != nil {
				stCopy := status
				warnCallback = g.onWarning
				warnStatus = &stCopy
			}
		}
	})
	return status, retErr
}

// Release cancels the in-flight reservation when generation failed.
func (r *BudgetReservation) Release() {
	if r == nil || r.guard == nil {
		return
	}
	r.once.Do(func() {
		g := r.guard
		g.mu.Lock()
		defer g.mu.Unlock()
		g.releaseInFlightLocked(r.month, r.providerID, r.reservedCost)
	})
}

func (g *BudgetGuard) releaseInFlightLocked(month, providerID string, cost float64) {
	key := budgetKey(month, providerID)
	p := g.inFlight[key]
	p.assets--
	p.cost = roundUSD(p.cost - cost)
	if p.assets <= 0 {
		delete(g.inFlight, key)
		return
	}
	if p.cost < 0 {
		p.cost = 0
	}
	g.inFlight[key] = p
}

// Status returns the budget status for providerID in month (defaults to current UTC month).
func (g *BudgetGuard) Status(ctx context.Context, providerID, month string) (ProviderBudgetStatus, error) {
	if g == nil {
		return ProviderBudgetStatus{ProviderID: providerID, Status: BudgetHealthUnlimited, AssetsByKind: map[Capability]int{}}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.TrimSpace(month) == "" {
		month = g.now().UTC().Format(BudgetMonthLayout)
	}
	usage, err := g.store.Load(ctx, month, providerID)
	if err != nil {
		return ProviderBudgetStatus{}, err
	}
	return computeBudgetStatus(providerID, month, g.policies[providerID], usage), nil
}

// AllStatuses returns budget statuses for every provider ID in providerIDs plus
// any providers that have configured policies or recorded usage in month.
func (g *BudgetGuard) AllStatuses(ctx context.Context, providerIDs []string, month string) ([]ProviderBudgetStatus, error) {
	if g == nil {
		return []ProviderBudgetStatus{}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.TrimSpace(month) == "" {
		month = g.now().UTC().Format(BudgetMonthLayout)
	}
	listed, err := g.store.ListMonth(ctx, month)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]MonthlyUsage, len(listed))
	ids := map[string]struct{}{}
	for _, u := range listed {
		byID[u.ProviderID] = u
		ids[u.ProviderID] = struct{}{}
	}
	for _, id := range providerIDs {
		if strings.TrimSpace(id) != "" {
			ids[strings.TrimSpace(id)] = struct{}{}
		}
	}
	for id := range g.policies {
		ids[id] = struct{}{}
	}
	sortedIDs := make([]string, 0, len(ids))
	for id := range ids {
		sortedIDs = append(sortedIDs, id)
	}
	sort.Strings(sortedIDs)

	out := make([]ProviderBudgetStatus, 0, len(sortedIDs))
	for _, id := range sortedIDs {
		usage, ok := byID[id]
		if !ok {
			usage = MonthlyUsage{Month: month, ProviderID: id, AssetsByKind: map[Capability]int{}}
		}
		out = append(out, computeBudgetStatus(id, month, g.policies[id], usage))
	}
	return out, nil
}

// ResetMonth resets the recorded monthly usage for providerID and returns the
// refreshed status.
func (g *BudgetGuard) ResetMonth(ctx context.Context, providerID, month string) (ProviderBudgetStatus, error) {
	if g == nil {
		return ProviderBudgetStatus{ProviderID: providerID, Status: BudgetHealthUnlimited, AssetsByKind: map[Capability]int{}}, nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if strings.TrimSpace(month) == "" {
		month = g.now().UTC().Format(BudgetMonthLayout)
	}
	if err := g.store.Reset(ctx, month, providerID); err != nil {
		return ProviderBudgetStatus{}, err
	}
	return computeBudgetStatus(providerID, month, g.policies[providerID], MonthlyUsage{
		Month:        month,
		ProviderID:   providerID,
		AssetsByKind: map[Capability]int{},
	}), nil
}

func computeBudgetStatus(providerID, month string, policy ProviderBudgetConfig, usage MonthlyUsage) ProviderBudgetStatus {
	assetsByKind := map[Capability]int{}
	for k, v := range usage.AssetsByKind {
		assetsByKind[k] = v
	}
	var costOverride map[string]float64
	if len(policy.CostPerAssetUSD) > 0 {
		costOverride = make(map[string]float64, len(policy.CostPerAssetUSD))
		for k, v := range policy.CostPerAssetUSD {
			costOverride[k] = v
		}
	}
	st := ProviderBudgetStatus{
		ProviderID:          providerID,
		Month:               month,
		MonthlyCostLimitUSD: roundUSD(policy.MonthlyCostLimitUSD),
		MonthlyAssetLimit:   policy.MonthlyAssetLimit,
		WarnThresholdPct:    policy.EffectiveWarnThreshold(),
		HardStop:            policy.EffectiveHardStop(),
		CostPerAssetUSD:     costOverride,
		UsedCostUSD:         roundUSD(usage.EstimatedCostUSD),
		UsedAssets:          usage.AssetsGenerated,
		AssetsByKind:        assetsByKind,
		Status:              BudgetHealthUnlimited,
	}
	if !usage.UpdatedAt.IsZero() {
		t := usage.UpdatedAt.UTC()
		st.UpdatedAt = &t
	}
	if !policy.HasLimits() {
		return st
	}

	costExceeded := false
	assetExceeded := false
	if policy.MonthlyCostLimitUSD > 0 {
		st.CostUtilizationPct = roundPct((usage.EstimatedCostUSD / policy.MonthlyCostLimitUSD) * 100)
		if usage.EstimatedCostUSD >= policy.MonthlyCostLimitUSD-1e-9 {
			costExceeded = true
		}
	}
	if policy.MonthlyAssetLimit > 0 {
		st.AssetUtilizationPct = roundPct((float64(usage.AssetsGenerated) / float64(policy.MonthlyAssetLimit)) * 100)
		if usage.AssetsGenerated >= policy.MonthlyAssetLimit {
			assetExceeded = true
		}
	}
	st.UtilizationPct = math.Max(st.CostUtilizationPct, st.AssetUtilizationPct)

	switch {
	case costExceeded || assetExceeded:
		st.Status = BudgetHealthExceeded
		st.Blocked = st.HardStop
		if costExceeded {
			st.Warning = fmt.Sprintf("Monatsbudget überschritten ($%.2f / $%.2f).", st.UsedCostUSD, st.MonthlyCostLimitUSD)
		} else {
			st.Warning = fmt.Sprintf("Monatliches Asset-Limit erreicht (%d / %d Assets).", st.UsedAssets, st.MonthlyAssetLimit)
		}
	case st.UtilizationPct >= float64(st.WarnThresholdPct):
		st.Status = BudgetHealthWarning
		st.Warning = fmt.Sprintf("Budget-Auslastung bei %.0f%% (Warnschwelle %d%%).", st.UtilizationPct, st.WarnThresholdPct)
	default:
		st.Status = BudgetHealthOK
	}
	return st
}

func cloneBudgetPolicies(in map[string]ProviderBudgetConfig) map[string]ProviderBudgetConfig {
	out := make(map[string]ProviderBudgetConfig, len(in))
	for id, p := range in {
		out[id] = cloneBudgetPolicy(p)
	}
	return out
}

func cloneBudgetPolicy(p ProviderBudgetConfig) ProviderBudgetConfig {
	cp := p
	if p.HardStop != nil {
		b := *p.HardStop
		cp.HardStop = &b
	}
	if len(p.CostPerAssetUSD) > 0 {
		cp.CostPerAssetUSD = make(map[string]float64, len(p.CostPerAssetUSD))
		for k, v := range p.CostPerAssetUSD {
			cp.CostPerAssetUSD[k] = v
		}
	}
	return cp
}

func isFiniteNonNeg(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

func isFinitePos(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0
}

func roundUSD(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}

func roundPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10) / 10
}
