package community

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/discordbot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type fakeSettings struct {
	community settings.CommunityConfig
	brandCfg  brand.Config
}

func (f *fakeSettings) Community() settings.CommunityConfig { return f.community }
func (f *fakeSettings) Brand() brand.Config                 { return f.brandCfg }

type fakeStore struct {
	mu sync.Mutex

	vouchers       map[uuid.UUID]domain.CommunityVoucher
	claims         []domain.CommunityVoucherClaim
	faqs           map[uuid.UUID]domain.CommunityFAQ
	logs           []domain.CommunityInteractionLog
	sourceContexts []domain.SourceContext

	claimErr error
	hitCalls map[uuid.UUID]int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		vouchers: make(map[uuid.UUID]domain.CommunityVoucher),
		faqs:     make(map[uuid.UUID]domain.CommunityFAQ),
		hitCalls: make(map[uuid.UUID]int),
	}
}

func (f *fakeStore) CreateVoucher(_ context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v.ID == uuid.Nil {
		v.ID = uuid.New()
	}
	if v.CodeMode == "" {
		v.CodeMode = domain.VoucherModeShared
	}
	f.vouchers[v.ID] = v
	return v, nil
}

func (f *fakeStore) GetVoucher(_ context.Context, id uuid.UUID) (domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.vouchers[id]
	if !ok {
		return domain.CommunityVoucher{}, store.ErrNotFound
	}
	return v, nil
}

func (f *fakeStore) GetVoucherBySlug(_ context.Context, slug string) (domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.vouchers {
		if v.Slug == slug {
			return v, nil
		}
	}
	return domain.CommunityVoucher{}, store.ErrNotFound
}

func (f *fakeStore) ListVouchers(_ context.Context, activeOnly bool) ([]domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.CommunityVoucher, 0, len(f.vouchers))
	for _, v := range f.vouchers {
		if activeOnly && !v.Active {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

func (f *fakeStore) UpdateVoucher(_ context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.vouchers[v.ID]; !ok {
		return domain.CommunityVoucher{}, store.ErrNotFound
	}
	f.vouchers[v.ID] = v
	return v, nil
}

func (f *fakeStore) DeleteVoucher(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.vouchers[id]; !ok {
		return store.ErrNotFound
	}
	delete(f.vouchers, id)
	return nil
}

func (f *fakeStore) ClaimVoucher(_ context.Context, in store.ClaimVoucherInput) (domain.CommunityVoucher, domain.CommunityVoucherClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.claimErr != nil {
		return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, f.claimErr
	}
	for id, v := range f.vouchers {
		if v.Slug != in.Slug {
			continue
		}
		if !v.Active ||
			(v.StartsAt != nil && in.Now.Before(*v.StartsAt)) ||
			(v.EndsAt != nil && !in.Now.Before(*v.EndsAt)) {
			return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, store.ErrVoucherInactive
		}
		userClaims := 0
		var lastClaim time.Time
		for _, cl := range f.claims {
			if cl.VoucherID == v.ID && cl.ExternalUserID == in.ExternalUserID {
				userClaims++
				if cl.CreatedAt.After(lastClaim) {
					lastClaim = cl.CreatedAt
				}
			}
		}
		if v.PerUserLimit > 0 && userClaims >= v.PerUserLimit {
			return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, store.ErrVoucherUserLimit
		}
		if v.CooldownSeconds > 0 && !lastClaim.IsZero() && in.Now.Before(lastClaim.Add(time.Duration(v.CooldownSeconds)*time.Second)) {
			return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, store.ErrVoucherCooldown
		}
		var code string
		if v.CodeMode == domain.VoucherModeUniquePool {
			if len(v.CodePool) == 0 {
				return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, store.ErrVoucherExhausted
			}
			code = v.CodePool[0]
			v.CodePool = append([]string(nil), v.CodePool[1:]...)
		} else {
			if v.MaxClaims > 0 && v.ClaimedCount >= v.MaxClaims {
				return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, store.ErrVoucherExhausted
			}
			code = v.SharedCode
		}
		v.ClaimedCount++
		f.vouchers[id] = v
		cl := domain.CommunityVoucherClaim{
			ID:             uuid.New(),
			VoucherID:      v.ID,
			VoucherSlug:    v.Slug,
			Platform:       in.Platform,
			ExternalUserID: in.ExternalUserID,
			Username:       in.Username,
			CodeIssued:     code,
			CreatedAt:      in.Now,
		}
		f.claims = append(f.claims, cl)
		return v, cl, nil
	}
	return domain.CommunityVoucher{}, domain.CommunityVoucherClaim{}, store.ErrNotFound
}

func (f *fakeStore) UpsertExternalVoucher(_ context.Context, v domain.CommunityVoucher) (domain.CommunityVoucher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, existing := range f.vouchers {
		if existing.Slug == v.Slug {
			v.ID = id
			v.ClaimedCount = existing.ClaimedCount
			v.CreatedAt = existing.CreatedAt
			v.UpdatedAt = time.Now().UTC()
			f.vouchers[id] = v
			return v, nil
		}
	}
	if v.ID == uuid.Nil {
		v.ID = uuid.New()
	}
	now := time.Now().UTC()
	v.CreatedAt = now
	v.UpdatedAt = now
	f.vouchers[v.ID] = v
	return v, nil
}

func (f *fakeStore) DeactivateMissingExternalVouchers(_ context.Context, keepSlugs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	keep := make(map[string]struct{}, len(keepSlugs))
	for _, s := range keepSlugs {
		keep[s] = struct{}{}
	}
	for id, v := range f.vouchers {
		if v.CodeMode != domain.VoucherModeExternal && v.ExternalSource == "" {
			continue
		}
		if _, ok := keep[v.Slug]; !ok {
			v.Active = false
			f.vouchers[id] = v
		}
	}
	return nil
}

func (f *fakeStore) RecordExternalVoucherClaim(_ context.Context, voucherID uuid.UUID, slug, platform, externalUserID, username string, dmSent, dmFallback bool) (domain.CommunityVoucherClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.vouchers[voucherID]; ok {
		v.ClaimedCount++
		f.vouchers[voucherID] = v
	}
	cl := domain.CommunityVoucherClaim{
		ID:             uuid.New(),
		VoucherID:      voucherID,
		VoucherSlug:    slug,
		Platform:       platform,
		ExternalUserID: externalUserID,
		Username:       username,
		CodeIssued:     "[EXTERNAL]",
		DMSent:         dmSent,
		DMFallback:     dmFallback,
		CreatedAt:      time.Now().UTC(),
	}
	f.claims = append(f.claims, cl)
	return cl, nil
}

func (f *fakeStore) UpdateVoucherClaimDM(_ context.Context, claimID uuid.UUID, dmSent, dmFallback bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.claims {
		if f.claims[i].ID == claimID {
			f.claims[i].DMSent = dmSent
			f.claims[i].DMFallback = dmFallback
			return nil
		}
	}
	return store.ErrNotFound
}

func (f *fakeStore) ListVoucherClaims(_ context.Context, voucherID uuid.UUID, limit int) ([]domain.CommunityVoucherClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.CommunityVoucherClaim
	for _, cl := range f.claims {
		if voucherID != uuid.Nil && cl.VoucherID != voucherID {
			continue
		}
		out = append(out, cl)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeStore) CreateFAQ(_ context.Context, faq domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if faq.ID == uuid.Nil {
		faq.ID = uuid.New()
	}
	f.faqs[faq.ID] = faq
	return faq, nil
}

func (f *fakeStore) GetFAQ(_ context.Context, id uuid.UUID) (domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	faq, ok := f.faqs[id]
	if !ok {
		return domain.CommunityFAQ{}, store.ErrNotFound
	}
	return faq, nil
}

func (f *fakeStore) GetFAQBySlug(_ context.Context, slug string) (domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, faq := range f.faqs {
		if faq.Slug == slug {
			return faq, nil
		}
	}
	return domain.CommunityFAQ{}, store.ErrNotFound
}

func (f *fakeStore) ListFAQs(_ context.Context, activeOnly bool) ([]domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]domain.CommunityFAQ, 0, len(f.faqs))
	for _, faq := range f.faqs {
		if activeOnly && !faq.Active {
			continue
		}
		out = append(out, faq)
	}
	return out, nil
}

func (f *fakeStore) UpdateFAQ(_ context.Context, faq domain.CommunityFAQ) (domain.CommunityFAQ, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.faqs[faq.ID]; !ok {
		return domain.CommunityFAQ{}, store.ErrNotFound
	}
	f.faqs[faq.ID] = faq
	return faq, nil
}

func (f *fakeStore) DeleteFAQ(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.faqs[id]; !ok {
		return store.ErrNotFound
	}
	delete(f.faqs, id)
	return nil
}

func (f *fakeStore) IncrementFAQHit(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	faq, ok := f.faqs[id]
	if !ok {
		return store.ErrNotFound
	}
	faq.HitCount++
	f.faqs[id] = faq
	f.hitCalls[id]++
	return nil
}

func (f *fakeStore) CreateInteractionLog(_ context.Context, entry domain.CommunityInteractionLog) (domain.CommunityInteractionLog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if entry.ID == uuid.Nil {
		entry.ID = uuid.New()
	}
	f.logs = append(f.logs, entry)
	return entry, nil
}

func (f *fakeStore) ListInteractionLogs(_ context.Context, platform, kind string, limit int) ([]domain.CommunityInteractionLog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.CommunityInteractionLog
	for _, l := range f.logs {
		if platform != "" && l.Platform != platform {
			continue
		}
		if kind != "" && l.Kind != kind {
			continue
		}
		out = append(out, l)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeStore) CommunityStats(_ context.Context, _ time.Time) (domain.CommunityOverview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	activeV := 0
	for _, v := range f.vouchers {
		if v.Active {
			activeV++
		}
	}
	activeF := 0
	for _, faq := range f.faqs {
		if faq.Active {
			activeF++
		}
	}
	return domain.CommunityOverview{
		VouchersTotal:  len(f.vouchers),
		VouchersActive: activeV,
		TotalClaims:    len(f.claims),
		FAQsActive:     activeF,
		RecentActivity: append([]domain.CommunityInteractionLog(nil), f.logs...),
	}, nil
}

func (f *fakeStore) ListSourceContexts(_ context.Context, _ bool) ([]domain.SourceContext, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.SourceContext(nil), f.sourceContexts...), nil
}

type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	u := *req.URL
	u.Scheme = rt.target.Scheme
	u.Host = rt.target.Host
	clone.URL = &u
	clone.Host = rt.target.Host
	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func newTestHTTPClient(t *testing.T, handler http.HandlerFunc) (*http.Client, *httptest.Server) {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatalf("parse httptest url: %v", err)
	}
	return &http.Client{
		Transport: rewriteTransport{target: u, base: ts.Client().Transport},
		Timeout:   5 * time.Second,
	}, ts
}

func testActor() discordbot.CommunityActor {
	return discordbot.CommunityActor{
		UserID:      "111222333444555666",
		Username:    "maxmuster",
		DisplayName: "Max",
		GuildID:     "222333444555666777",
		ChannelID:   "333444555666777888",
	}
}

func newTestService(st *fakeStore, cfg settings.CommunityConfig, bc brand.Config, client *http.Client, nowFn func() time.Time, logBuf *bytes.Buffer) *Service {
	var logger *slog.Logger
	if logBuf != nil {
		logger = slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return NewService(Options{
		Store:    st,
		Settings: &fakeSettings{community: cfg, brandCfg: bc},
		BotConfig: func(_ context.Context) (string, string, string, error) {
			return "super-secret-bot-token", "999888777666555444", "#00BFA5", nil
		},
		HTTPClient: client,
		Logger:     logger,
		Now:        nowFn,
	})
}

func TestIsCommunityPublic(t *testing.T) {
	st := newFakeStore()
	cases := []struct {
		name     string
		enabled  bool
		dEnabled bool
		public   bool
		want     bool
	}{
		{"all_on", true, true, true, true},
		{"global_off", false, true, true, false},
		{"discord_off", true, false, true, false},
		{"public_off", true, true, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := settings.OptimalCommunityConfig()
			cfg.Enabled = tc.enabled
			cfg.Discord.Enabled = tc.dEnabled
			cfg.Discord.PublicCommandsEnabled = tc.public
			svc := newTestService(st, cfg, brand.Config{}, nil, time.Now, nil)
			if got := svc.IsCommunityPublic(context.Background()); got != tc.want {
				t.Fatalf("IsCommunityPublic() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHandleHelpMatchesFAQAndActiveLiveContext(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	st := newFakeStore()
	faqID1 := uuid.New()
	faqID2 := uuid.New()
	st.faqs[faqID1] = domain.CommunityFAQ{
		ID:          faqID1,
		Slug:        "gameserver-backup",
		Topic:       "gameserver",
		Question:    "Wie funktionieren Backups?",
		Answer:      "Automatische Backups laufen täglich.",
		Keywords:    []string{"backup", "sicherung"},
		ActionLabel: "Backup-Doku",
		ActionURL:   "https://zenit-hosting.de/docs/backups",
		Priority:    10,
		Active:      true,
	}
	st.faqs[faqID2] = domain.CommunityFAQ{
		ID:       faqID2,
		Slug:     "billing-invoices",
		Topic:    "billing",
		Question: "Wo finde ich Rechnungen?",
		Answer:   "Im Kundenportal.",
		Keywords: []string{"rechnung"},
		Priority: 50,
		Active:   true,
	}

	expired := now.Add(-1 * time.Hour)
	future := now.Add(2 * time.Hour)
	st.sourceContexts = []domain.SourceContext{
		{
			SourceID:   uuid.New(),
			SourceName: "Status",
			Entries: []domain.ContextEntry{
				{ID: "exp", Title: "Alte Wartung", Text: "Vorbei", ValidUntil: &expired},
				{ID: "act", Title: "Aktuelle Aktion", Text: "Node DE2 upgraded", URL: "https://status.zenit-hosting.de", ValidUntil: &future},
			},
		},
	}

	cfg := settings.OptimalCommunityConfig()
	cfg.Support.IncludeLiveContext = true
	svc := newTestService(st, cfg, brand.Config{}, nil, func() time.Time { return now }, nil)

	reply, err := svc.HandleHelp(context.Background(), testActor(), "backup")
	if err != nil {
		t.Fatalf("HandleHelp error: %v", err)
	}
	if !reply.Ephemeral {
		t.Fatalf("expected ephemeral help reply")
	}
	if len(reply.Fields) != 2 {
		t.Fatalf("expected 1 matched FAQ + 1 live context field, got %d: %+v", len(reply.Fields), reply.Fields)
	}
	if reply.Fields[0].Name != "Wie funktionieren Backups?" {
		t.Fatalf("unexpected FAQ match: %q", reply.Fields[0].Name)
	}
	if !strings.Contains(reply.Fields[1].Value, "Aktuelle Aktion") || strings.Contains(reply.Fields[1].Value, "Alte Wartung") {
		t.Fatalf("live context filtering wrong: %q", reply.Fields[1].Value)
	}
	if st.hitCalls[faqID1] != 1 {
		t.Fatalf("expected hit increment for matched FAQ, got %d", st.hitCalls[faqID1])
	}
	if st.hitCalls[faqID2] != 0 {
		t.Fatalf("did not expect hit increment for unmatched FAQ, got %d", st.hitCalls[faqID2])
	}

	var hasDMFAQ, hasTariffs, hasFeedback bool
	for _, b := range reply.Buttons {
		if b.CustomID == "zc_community:dm_faq:gameserver-backup" {
			hasDMFAQ = true
		}
		if b.CustomID == "zc_community:tariffs:view" {
			hasTariffs = true
		}
		if b.CustomID == "zc_community:feedback:help" {
			hasFeedback = true
		}
	}
	if !hasDMFAQ || !hasTariffs || hasFeedback {
		t.Fatalf("expected marketing buttons (dm_faq + tariffs, no feedback), got %+v", reply.Buttons)
	}

	if len(st.logs) != 1 || st.logs[0].Outcome != "ok" {
		t.Fatalf("unexpected interaction logs: %+v", st.logs)
	}
}

func TestHandleHelpCooldownAndBoundedEviction(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	st := newFakeStore()
	cfg := settings.OptimalCommunityConfig()
	cfg.Discord.PerUserCooldownSeconds = 15

	svc := newTestService(st, cfg, brand.Config{}, nil, func() time.Time { return now }, nil)
	actor := testActor()

	if _, err := svc.HandleHelp(context.Background(), actor, ""); err != nil {
		t.Fatalf("first HandleHelp failed: %v", err)
	}
	reply, err := svc.HandleHelp(context.Background(), actor, "")
	if err != nil {
		t.Fatalf("second HandleHelp failed: %v", err)
	}
	if !strings.Contains(reply.Content, "warte noch") {
		t.Fatalf("expected cooldown reply, got %+v", reply)
	}

	now = now.Add(16 * time.Second)
	reply, err = svc.HandleHelp(context.Background(), actor, "")
	if err != nil {
		t.Fatalf("third HandleHelp failed: %v", err)
	}
	if reply.Title != "Hilfe & FAQ" {
		t.Fatalf("expected normal reply after cooldown, got %+v", reply)
	}

	// Verify bounded map cap at maxCooldownEntries.
	for i := 0; i < maxCooldownEntries+100; i++ {
		svc.checkCooldown("help", fmt.Sprintf("user-%d", i), 60, now)
	}
	svc.cooldownMu.Lock()
	count := len(svc.cooldowns)
	svc.cooldownMu.Unlock()
	if count > maxCooldownEntries {
		t.Fatalf("cooldown map exceeded max entries: %d > %d", count, maxCooldownEntries)
	}
}

func TestHandleVoucherDMSuccessAndNoCodeInLogs(t *testing.T) {
	const secretCode = "ZENIT-SECRET-999"
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	st := newFakeStore()
	vID := uuid.New()
	st.vouchers[vID] = domain.CommunityVoucher{
		ID:            vID,
		Slug:          "winter20",
		Title:         "Winter-Deal",
		CodeMode:      domain.VoucherModeShared,
		SharedCode:    secretCode,
		DiscountLabel: "20% Rabatt",
		RedeemURL:     "https://zenit-hosting.de/redeem",
		MaxClaims:     10,
		PerUserLimit:  1,
		Active:        true,
	}

	var sentPayload discord.MessagePayload
	var dmCalled bool
	httpClient, _ := newTestHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v10/users/@me/channels":
			_ = json.NewEncoder(w).Encode(discord.DMChannel{ID: "888777666555444333"})
		case "POST /api/v10/channels/888777666555444333/messages":
			dmCalled = true
			if err := json.NewDecoder(r.Body).Decode(&sentPayload); err != nil {
				t.Errorf("decode DM payload: %v", err)
			}
			_ = json.NewEncoder(w).Encode(discord.Message{ID: "777666555444333222", ChannelID: "888777666555444333"})
		default:
			t.Errorf("unexpected discord request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})

	var logBuf bytes.Buffer
	cfg := settings.OptimalCommunityConfig()
	cfg.Backend.AllowLocalVouchers = true
	svc := newTestService(st, cfg, brand.Config{}, httpClient, func() time.Time { return now }, &logBuf)

	// Empty slug resolves to first active available voucher.
	reply, err := svc.HandleVoucher(context.Background(), testActor(), "")
	if err != nil {
		t.Fatalf("HandleVoucher error: %v", err)
	}
	if !dmCalled {
		t.Fatalf("expected DM to be sent")
	}
	if !reply.Ephemeral || !strings.Contains(reply.Description, "Privatnachricht") {
		t.Fatalf("unexpected reply: %+v", reply)
	}
	if strings.Contains(reply.Description, secretCode) {
		t.Fatalf("voucher code should not be echoed in ephemeral confirmation when DM succeeded")
	}
	if len(sentPayload.Embeds) != 1 || !strings.Contains(sentPayload.Embeds[0].Description, secretCode) {
		t.Fatalf("expected rendered code inside DM embed: %+v", sentPayload)
	}
	if len(st.claims) != 1 || !st.claims[0].DMSent || st.claims[0].DMFallback {
		t.Fatalf("unexpected claim DM flags: %+v", st.claims)
	}
	assertNoSecrets(t, logBuf.String(), st.logs, secretCode, "super-secret-bot-token")
}

func TestHandleVoucherDMBlocked50007FallbackAndStrictMode(t *testing.T) {
	const secretCode = "FALLBACK-CODE-777"
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)

	t.Run("ephemeral_fallback_enabled", func(t *testing.T) {
		st := newFakeStore()
		vID := uuid.New()
		st.vouchers[vID] = domain.CommunityVoucher{
			ID:            vID,
			Slug:          "welcome",
			Title:         "Willkommen",
			CodeMode:      domain.VoucherModeShared,
			SharedCode:    secretCode,
			DiscountLabel: "10% Rabatt",
			RedeemURL:     "https://zenit-hosting.de/redeem",
			PerUserLimit:  1,
			Active:        true,
		}
		httpClient, _ := newTestHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v10/users/@me/channels" {
				_ = json.NewEncoder(w).Encode(discord.DMChannel{ID: "888777666555444333"})
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Cannot send messages to this user","code":50007,"echo":"` + secretCode + `"}`))
		})
		var logBuf bytes.Buffer
		cfg := settings.OptimalCommunityConfig()
		cfg.Backend.AllowLocalVouchers = true
		cfg.Discord.DefaultVoucherSlug = "welcome"
		cfg.Discord.DMFallbackEphemeral = true
		svc := newTestService(st, cfg, brand.Config{}, httpClient, func() time.Time { return now }, &logBuf)

		reply, err := svc.HandleVoucher(context.Background(), testActor(), "")
		if err != nil {
			t.Fatalf("HandleVoucher error: %v", err)
		}
		if !reply.Ephemeral {
			t.Fatalf("fallback reply MUST be ephemeral")
		}
		if !strings.Contains(reply.Description, secretCode) {
			t.Fatalf("expected code in ephemeral fallback reply: %q", reply.Description)
		}
		if len(st.claims) != 1 || st.claims[0].DMSent || !st.claims[0].DMFallback {
			t.Fatalf("unexpected claim flags: %+v", st.claims)
		}
		assertNoSecrets(t, logBuf.String(), st.logs, secretCode, "super-secret-bot-token")
	})

	t.Run("ephemeral_fallback_disabled", func(t *testing.T) {
		st := newFakeStore()
		vID := uuid.New()
		st.vouchers[vID] = domain.CommunityVoucher{
			ID:            vID,
			Slug:          "welcome",
			Title:         "Willkommen",
			CodeMode:      domain.VoucherModeShared,
			SharedCode:    secretCode,
			DiscountLabel: "10% Rabatt",
			PerUserLimit:  1,
			Active:        true,
		}
		httpClient, _ := newTestHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v10/users/@me/channels" {
				_ = json.NewEncoder(w).Encode(discord.DMChannel{ID: "888777666555444333"})
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Cannot send messages to this user","code":50007}`))
		})
		var logBuf bytes.Buffer
		cfg := settings.OptimalCommunityConfig()
		cfg.Backend.AllowLocalVouchers = true
		cfg.Discord.DMFallbackEphemeral = false
		svc := newTestService(st, cfg, brand.Config{}, httpClient, func() time.Time { return now }, &logBuf)

		reply, err := svc.HandleVoucher(context.Background(), testActor(), "welcome")
		if err != nil {
			t.Fatalf("HandleVoucher error: %v", err)
		}
		if strings.Contains(reply.Content, secretCode) || strings.Contains(reply.Description, secretCode) {
			t.Fatalf("code must NOT be returned when DMFallbackEphemeral is false")
		}
		if len(st.claims) != 1 || st.claims[0].DMSent || st.claims[0].DMFallback {
			t.Fatalf("unexpected claim flags: %+v", st.claims)
		}
		assertNoSecrets(t, logBuf.String(), st.logs, secretCode, "super-secret-bot-token")
	})
}

func TestHandleVoucherErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{store.ErrVoucherInactive, "nicht aktiv"},
		{store.ErrVoucherExhausted, "vergriffen"},
		{store.ErrVoucherUserLimit, "Einlöse-Limit"},
		{store.ErrVoucherCooldown, "warte noch"},
		{store.ErrNotFound, "nicht gefunden"},
	}
	for _, tc := range cases {
		t.Run(tc.err.Error(), func(t *testing.T) {
			st := newFakeStore()
			st.claimErr = tc.err
			cfg := settings.OptimalCommunityConfig()
			cfg.Backend.AllowLocalVouchers = true
			svc := newTestService(st, cfg, brand.Config{}, nil, time.Now, nil)
			reply, err := svc.HandleVoucher(context.Background(), testActor(), "promo")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			text := reply.Content + " " + reply.Description
			if !reply.Ephemeral || !strings.Contains(text, tc.want) {
				t.Fatalf("expected ephemeral message containing %q, got %+v", tc.want, reply)
			}
			if errors.Is(tc.err, store.ErrVoucherUserLimit) {
				if reply.Title != "Gutschein bereits erhalten" || len(reply.Buttons) == 0 {
					t.Fatalf("expected polished embed reply for user_limit, got %+v", reply)
				}
			}
		})
	}
}

func TestHandleTariffs(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	st := newFakeStore()
	vID := uuid.New()
	st.vouchers[vID] = domain.CommunityVoucher{
		ID:         vID,
		Slug:       "start10",
		Title:      "Start",
		CodeMode:   domain.VoucherModeShared,
		SharedCode: "START10",
		Active:     true,
	}
	cfg := settings.OptimalCommunityConfig()
	cfg.Support.IncludeBrandProducts = true
	bc := brand.Config{
		Name: "Zenit-Hosting",
		Products: []brand.Product{
			{Name: "Gameserver Pro", Description: "NVMe + DDoS-Schutz", URL: "https://zenit-hosting.de/gameserver"},
			{Name: "VServer Cloud", Description: "Flexibel skalierbar"},
		},
	}
	svc := newTestService(st, cfg, bc, nil, func() time.Time { return now }, nil)

	reply, err := svc.HandleTariffs(context.Background(), testActor())
	if err != nil {
		t.Fatalf("HandleTariffs error: %v", err)
	}
	if len(reply.Fields) != 2 || reply.Fields[0].Name != "Gameserver Pro" {
		t.Fatalf("unexpected tariff fields: %+v", reply.Fields)
	}
	var hasVoucherBtn, hasSupportURL bool
	for _, b := range reply.Buttons {
		if b.CustomID == "zc_community:voucher:start10" {
			hasVoucherBtn = true
		}
		if b.URL == cfg.Support.SupportURL {
			hasSupportURL = true
		}
	}
	if !hasVoucherBtn || hasSupportURL {
		t.Fatalf("expected voucher button and no support URL when support disabled, got: %+v", reply.Buttons)
	}
}

func TestHandleFAQDMSuccessAndFallback(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	st := newFakeStore()
	faqID := uuid.New()
	st.faqs[faqID] = domain.CommunityFAQ{
		ID:        faqID,
		Slug:      "ddos",
		Topic:     "security",
		Question:  "Habt ihr DDoS-Schutz?",
		Answer:    "Ja, permanenter Layer-4/7-Schutz ist inklusive.",
		ActionURL: "https://zenit-hosting.de/ddos",
		Active:    true,
	}

	var dmText string
	blockDM := false
	httpClient, _ := newTestHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v10/users/@me/channels" {
			_ = json.NewEncoder(w).Encode(discord.DMChannel{ID: "888777666555444333"})
			return
		}
		if blockDM {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"Cannot send messages to this user","code":50007}`))
			return
		}
		var payload discord.MessagePayload
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if len(payload.Embeds) > 0 {
			dmText = payload.Embeds[0].Description
		}
		_ = json.NewEncoder(w).Encode(discord.Message{ID: "123", ChannelID: "888777666555444333"})
	})

	cfg := settings.OptimalCommunityConfig()
	cfg.Discord.PerUserCooldownSeconds = 0
	svc := newTestService(st, cfg, brand.Config{}, httpClient, func() time.Time { return now }, nil)

	reply, err := svc.HandleFAQDM(context.Background(), testActor(), "ddos")
	if err != nil {
		t.Fatalf("HandleFAQDM error: %v", err)
	}
	if !strings.Contains(reply.Content, "Privatnachricht") {
		t.Fatalf("unexpected success reply: %+v", reply)
	}
	if !strings.Contains(dmText, "Layer-4/7") {
		t.Fatalf("expected FAQ answer inside DM, got %q", dmText)
	}
	if st.hitCalls[faqID] != 1 {
		t.Fatalf("expected hit count increment, got %d", st.hitCalls[faqID])
	}

	blockDM = true
	reply, err = svc.HandleFAQDM(context.Background(), testActor(), "ddos")
	if err != nil {
		t.Fatalf("HandleFAQDM fallback error: %v", err)
	}
	if !reply.Ephemeral || !strings.Contains(reply.Description, "Layer-4/7") {
		t.Fatalf("expected ephemeral FAQ fallback, got %+v", reply)
	}
}

func TestHandleSupportSubmitEscalationAndConfirmationDM(t *testing.T) {
	now := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	st := newFakeStore()
	var channelPosted, dmPosted bool
	var postedChannelID string
	var ticketEmbed discord.Embed

	var ticketPayload discord.MessagePayload

	httpClient, _ := newTestHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v10/users/@me/channels":
			_ = json.NewEncoder(w).Encode(discord.DMChannel{ID: "888777666555444333"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v10/channels/888777666555444333/messages":
			dmPosted = true
			_ = json.NewEncoder(w).Encode(discord.Message{ID: "200", ChannelID: "888777666555444333"})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v10/channels/"):
			channelPosted = true
			postedChannelID = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v10/channels/"), "/messages")
			var payload discord.MessagePayload
			_ = json.NewDecoder(r.Body).Decode(&payload)
			ticketPayload = payload
			if len(payload.Embeds) > 0 {
				ticketEmbed = payload.Embeds[0]
			}
			_ = json.NewEncoder(w).Encode(discord.Message{ID: "201", ChannelID: postedChannelID})
		default:
			http.NotFound(w, r)
		}
	})

	cfg := settings.OptimalCommunityConfig()
	cfg.Support.Enabled = true
	cfg.Support.TicketPrefix = "SUP"
	cfg.Support.EscalationChannelID = "" // fall back to reviewChannelID from BotConfig
	svc := newTestService(st, cfg, brand.Config{}, httpClient, func() time.Time { return now }, nil)

	const secretPII = "kunde@example.com meine-adresse-123"
	reply, err := svc.HandleSupportSubmit(context.Background(), testActor(), "help", "Server startet nicht", secretPII)
	if err != nil {
		t.Fatalf("HandleSupportSubmit error: %v", err)
	}
	if !channelPosted || postedChannelID != "999888777666555444" {
		t.Fatalf("expected ticket escalation to fallback review channel, posted=%v ch=%q", channelPosted, postedChannelID)
	}
	if !dmPosted {
		t.Fatalf("expected confirmation DM to be sent")
	}
	if !strings.Contains(ticketEmbed.Title, "SUP-261220-") {
		t.Fatalf("unexpected ticket embed title: %q", ticketEmbed.Title)
	}
	var hasOpenStatus bool
	for _, f := range ticketEmbed.Fields {
		if f.Name == "Status" && f.Value == "Offen" {
			hasOpenStatus = true
		}
	}
	if !hasOpenStatus {
		t.Fatalf("expected Status=Offen field in ticket embed, got %+v", ticketEmbed.Fields)
	}
	if len(ticketPayload.Components) != 1 || len(ticketPayload.Components[0].Components) < 2 {
		t.Fatalf("expected interactive claim/resolve buttons on ticket card, got %+v", ticketPayload.Components)
	}
	btns := ticketPayload.Components[0].Components
	if !strings.HasPrefix(btns[0].CustomID, "zc_community:ticket:claim:") || !strings.HasPrefix(btns[1].CustomID, "zc_community:ticket:resolve:") {
		t.Fatalf("unexpected ticket button custom IDs: %+v", btns)
	}
	if !reply.Ephemeral || !strings.Contains(reply.Description, "SUP-261220-") || !strings.Contains(reply.Description, cfg.Support.ResponseSLA) {
		t.Fatalf("unexpected support reply: %+v", reply)
	}
	svc.RecordTicketAction(context.Background(), testActor(), "SUP-261220-TEST", "claim")
	if st.logs[len(st.logs)-1].Action != "claim" || st.logs[len(st.logs)-1].Outcome != "ok" {
		t.Fatalf("expected ticket claim interaction log, got %+v", st.logs[len(st.logs)-1])
	}
	assertNoSecrets(t, "", st.logs, secretPII, "super-secret-bot-token")
}

func TestHandleHelpGeneralTopicAndFocusedSlug(t *testing.T) {
	now := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	st := newFakeStore()
	f1 := uuid.New()
	f2 := uuid.New()
	st.faqs[f1] = domain.CommunityFAQ{
		ID: f1, Slug: "ddos-schutz", Topic: "Sicherheit", Question: "Wie funktioniert DDoS-Schutz?", Answer: "L3-L7 Filter.", Priority: 10, Active: true,
	}
	st.faqs[f2] = domain.CommunityFAQ{
		ID: f2, Slug: "server-start", Topic: "Gameserver", Question: "Wie schnell startet der Server?", Answer: "In 60 Sekunden.", Priority: 20, Active: true,
	}
	svc := newTestService(st, settings.OptimalCommunityConfig(), brand.Config{}, nil, func() time.Time { return now }, nil)

	overviewReply, err := svc.HandleHelp(context.Background(), testActor(), "general")
	if err != nil {
		t.Fatalf("HandleHelp(general) error: %v", err)
	}
	if overviewReply.Title != "Hilfe & FAQ" {
		t.Fatalf("expected clean title 'Hilfe & FAQ', got %q", overviewReply.Title)
	}
	if strings.Contains(overviewReply.Description, "keinen exakten Treffer") {
		t.Fatalf("unexpected no-match message on general help: %q", overviewReply.Description)
	}
	if overviewReply.SelectMenu == nil || len(overviewReply.SelectMenu.Options) != 2 {
		t.Fatalf("expected SelectMenu with 2 FAQs, got %+v", overviewReply.SelectMenu)
	}
	if st.logs[0].Outcome != "ok" {
		t.Fatalf("expected outcome ok for general help, got %q", st.logs[0].Outcome)
	}

	actor2 := testActor()
	actor2.UserID = "999888777"
	slugReply, err := svc.HandleHelp(context.Background(), actor2, "ddos-schutz")
	if err != nil {
		t.Fatalf("HandleHelp(slug) error: %v", err)
	}
	if len(slugReply.Fields) != 1 || slugReply.Fields[0].Name != "Wie funktioniert DDoS-Schutz?" {
		t.Fatalf("expected single focused FAQ field, got %+v", slugReply.Fields)
	}
	var hasAllFAQs bool
	for _, b := range slugReply.Buttons {
		if b.CustomID == "zc_community:help:general" && b.Label == "Alle FAQs" {
			hasAllFAQs = true
		}
	}
	if !hasAllFAQs {
		t.Fatalf("expected 'Alle FAQs' button on focused view, got %+v", slugReply.Buttons)
	}
	var hasDefault bool
	for _, opt := range slugReply.SelectMenu.Options {
		if opt.Value == "ddos-schutz" && opt.Default {
			hasDefault = true
		}
	}
	if !hasDefault {
		t.Fatalf("expected ddos-schutz option marked Default=true: %+v", slugReply.SelectMenu.Options)
	}
}

func TestAdminMethodsReactionsAndDefaults(t *testing.T) {
	st := newFakeStore()
	var addedEmojis []string
	httpClient, _ := newTestHTTPClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v10/users/@me/channels":
			_ = json.NewEncoder(w).Encode(discord.DMChannel{ID: "888777666555444333"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v10/channels/888777666555444333/messages":
			_ = json.NewEncoder(w).Encode(discord.Message{ID: "300", ChannelID: "888777666555444333"})
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/reactions/"):
			parts := strings.Split(r.URL.Path, "/reactions/")
			emoji := strings.TrimSuffix(parts[1], "/@me")
			addedEmojis = append(addedEmojis, emoji)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})

	cfg := settings.OptimalCommunityConfig()
	cfg.Discord.AutoReactionsDefault = []string{"🔥", "🚀"}
	cfg.Discord.DefaultVoucherSlug = "vip"
	cfg.Discord.AutoThreadDefault = true
	svc := newTestService(st, cfg, brand.Config{}, httpClient, time.Now, nil)

	ctx := context.Background()
	v, err := svc.CreateVoucher(ctx, domain.CommunityVoucher{Slug: " VIP ", Title: "VIP", SharedCode: "VIP1", Active: true})
	if err != nil || v.Slug != "vip" {
		t.Fatalf("CreateVoucher failed: v=%+v err=%v", v, err)
	}
	v.Title = "VIP Updated"
	if _, err := svc.UpdateVoucher(ctx, v); err != nil {
		t.Fatalf("UpdateVoucher failed: %v", err)
	}
	if list, err := svc.ListVouchers(ctx, true); err != nil || len(list) != 1 {
		t.Fatalf("ListVouchers failed: len=%d err=%v", len(list), err)
	}
	if err := svc.SendTestDM(ctx, "111222333444555666", "Hallo Test"); err != nil {
		t.Fatalf("SendTestDM failed: %v", err)
	}
	applied, err := svc.SendTestReactions(ctx, "111222333444555666", "222333444555666777", []string{"🔥", "🔥", " 🚀 ", "❤️"})
	if err != nil {
		t.Fatalf("SendTestReactions failed: %v", err)
	}
	if len(applied) != 3 || len(addedEmojis) != 3 {
		t.Fatalf("expected 3 deduped reactions, applied=%v added=%v", applied, addedEmojis)
	}
	opts := svc.DefaultDiscordPostOptions(ctx)
	if !opts.AutoThread || opts.VoucherSlug != "vip" || len(opts.AutoReactions) != 2 || !opts.ShowHelpButton || opts.ShowFeedbackButton {
		t.Fatalf("unexpected DefaultDiscordPostOptions: %+v", opts)
	}
	if err := svc.DeleteVoucher(ctx, v.ID); err != nil {
		t.Fatalf("DeleteVoucher failed: %v", err)
	}
	if _, err := svc.Overview(ctx); err != nil {
		t.Fatalf("Overview failed: %v", err)
	}
	if _, err := svc.ListActivity(ctx, domain.PlatformDiscord, "", 10); err != nil {
		t.Fatalf("ListActivity failed: %v", err)
	}
}

func TestSupportDisabledInPureMarketingMode(t *testing.T) {
	st := newFakeStore()
	cfg := settings.OptimalCommunityConfig()
	svc := newTestService(st, cfg, brand.Config{}, nil, time.Now, nil)

	if svc.IsSupportEnabled(context.Background()) {
		t.Fatalf("expected IsSupportEnabled() == false by default")
	}
	reply, err := svc.HandleSupportSubmit(context.Background(), testActor(), "post", "Frage", "Details")
	if err != nil {
		t.Fatalf("HandleSupportSubmit error: %v", err)
	}
	if !reply.Ephemeral || !strings.Contains(reply.Content, "Kundenportal") {
		t.Fatalf("expected Kundenportal notice when support disabled, got %+v", reply)
	}
	if len(st.logs) != 1 || st.logs[0].Outcome != "disabled" || st.logs[0].Detail != "support_disabled" {
		t.Fatalf("expected disabled/support_disabled interaction log, got %+v", st.logs)
	}
	if svc.DefaultDiscordPostOptions(context.Background()).ShowFeedbackButton {
		t.Fatalf("expected ShowFeedbackButton false when support disabled")
	}
}

func TestRenderTemplate(t *testing.T) {
	got := renderTemplate("Hi {{user}}! {{title}}: {{discount}} Code={{code}} Link={{url}} — {{footer}}", map[string]string{
		"user":     "Lena",
		"title":    "Launch",
		"discount": "25%",
		"code":     "ZC25",
		"url":      "https://zenit-hosting.de",
		"footer":   "ZenitCast",
	})
	want := "Hi Lena! Launch: 25% Code=ZC25 Link=https://zenit-hosting.de — ZenitCast"
	if got != want {
		t.Fatalf("renderTemplate() = %q, want %q", got, want)
	}
}

func TestSendTestReactionsMissingToken(t *testing.T) {
	svc := NewService(Options{
		Store:    newFakeStore(),
		Settings: &fakeSettings{community: settings.OptimalCommunityConfig()},
		BotConfig: func(_ context.Context) (string, string, string, error) {
			return "", "", "", errors.New("not configured")
		},
	})
	if _, err := svc.SendTestReactions(context.Background(), "123", "456", []string{"🔥"}); err == nil {
		t.Fatalf("expected error when bot token missing")
	}
}

func assertNoSecrets(t *testing.T, logText string, logs []domain.CommunityInteractionLog, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if strings.Contains(logText, s) {
			t.Fatalf("secret %q leaked into slog output: %s", s, logText)
		}
		for _, entry := range logs {
			if strings.Contains(entry.Detail, s) || strings.Contains(entry.RefID, s) {
				t.Fatalf("secret %q leaked into interaction log: %+v", s, entry)
			}
		}
	}
}
