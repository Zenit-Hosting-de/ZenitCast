package store_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestVoucherErrorSentinelsDistinct(t *testing.T) {
	sentinels := []error{
		store.ErrVoucherInactive,
		store.ErrVoucherExhausted,
		store.ErrVoucherUserLimit,
		store.ErrVoucherCooldown,
	}
	for i, a := range sentinels {
		if a == nil || a.Error() == "" {
			t.Fatalf("sentinel %d is empty", i)
		}
		for j, b := range sentinels {
			if i != j && errors.Is(a, b) {
				t.Fatalf("sentinel %d (%v) unexpectedly matches %d (%v)", i, a, j, b)
			}
		}
	}
}

func TestDraftOptionsRoundTrip(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	d := newDraft(t, s, domain.PlatformDiscord, domain.DraftDraft, nil)
	if len(d.Options) != 0 {
		t.Fatalf("expected empty initial options, got %s", d.Options)
	}

	opts := json.RawMessage(`{"ctaLabel":"Claim","voucherSlug":"summer-2026"}`)
	updated, err := s.UpdateDraftContent(c, d.ID, d.Version, store.DraftContent{
		Text:     "Updated text",
		Hashtags: []string{"promo"},
		Options:  opts,
	}, "tester")
	must(t, err)
	if string(updated.Options) == "" {
		t.Fatalf("expected options to persist, got empty")
	}

	var gotMap, wantMap map[string]any
	must(t, json.Unmarshal(updated.Options, &gotMap))
	must(t, json.Unmarshal(opts, &wantMap))
	if !reflect.DeepEqual(gotMap, wantMap) {
		t.Fatalf("options mismatch: got %#v, want %#v", gotMap, wantMap)
	}

	// Clearing options stores NULL.
	cleared, err := s.UpdateDraftContent(c, d.ID, updated.Version, store.DraftContent{
		Text:    "Cleared options",
		Options: json.RawMessage("null"),
	}, "tester")
	must(t, err)
	if cleared.Options != nil {
		t.Fatalf("expected nil options after clearing, got %s", cleared.Options)
	}
}

func TestCommunityVouchersClaimAndStats(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	// Shared voucher with limit & cooldown.
	shared, err := s.CreateVoucher(c, domain.CommunityVoucher{
		Slug:            "summer-shared",
		Title:           "Summer Promo",
		CodeMode:        domain.VoucherModeShared,
		SharedCode:      "SUMMER20",
		DiscountLabel:   "20% off",
		MaxClaims:       2,
		PerUserLimit:    2,
		CooldownSeconds: 300,
		StartsAt:        &past,
		EndsAt:          &future,
		Active:          true,
	})
	must(t, err)

	// Duplicate slug returns ErrConflict.
	if _, err := s.CreateVoucher(c, domain.CommunityVoucher{
		Slug:     "summer-shared",
		Title:    "Dup",
		CodeMode: domain.VoucherModeShared,
		Active:   true,
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate voucher slug: got %v, want ErrConflict", err)
	}

	// Missing voucher returns ErrNotFound.
	if _, err := s.GetVoucher(c, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing voucher: got %v, want ErrNotFound", err)
	}

	// First claim succeeds.
	v1, cl1, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "summer-shared",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u1",
		Username:       "alice",
		Now:            now,
	})
	must(t, err)
	if v1.ClaimedCount != 1 || cl1.CodeIssued != "SUMMER20" {
		t.Fatalf("unexpected first claim: voucher=%+v claim=%+v", v1, cl1)
	}

	// Immediate second claim by same user triggers cooldown.
	if _, _, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "summer-shared",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u1",
		Username:       "alice",
		Now:            now.Add(30 * time.Second),
	}); !errors.Is(err, store.ErrVoucherCooldown) {
		t.Fatalf("cooldown claim: got %v, want ErrVoucherCooldown", err)
	}

	// After cooldown, second claim succeeds and exhausts max_claims=2.
	v2, cl2, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "summer-shared",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u1",
		Username:       "alice",
		Now:            now.Add(6 * time.Minute),
	})
	must(t, err)
	if v2.ClaimedCount != 2 || cl2.CodeIssued != "SUMMER20" {
		t.Fatalf("unexpected second claim: voucher=%+v claim=%+v", v2, cl2)
	}

	// Third claim by same user hits per_user_limit.
	if _, _, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "summer-shared",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u1",
		Username:       "alice",
		Now:            now.Add(15 * time.Minute),
	}); !errors.Is(err, store.ErrVoucherUserLimit) {
		t.Fatalf("user limit claim: got %v, want ErrVoucherUserLimit", err)
	}

	// Claim by different user hits ErrVoucherExhausted (max_claims=2).
	if _, _, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "summer-shared",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u2",
		Username:       "bob",
		Now:            now.Add(15 * time.Minute),
	}); !errors.Is(err, store.ErrVoucherExhausted) {
		t.Fatalf("exhausted shared claim: got %v, want ErrVoucherExhausted", err)
	}

	// Record DM outcomes.
	must(t, s.UpdateVoucherClaimDM(c, cl1.ID, true, false))
	must(t, s.UpdateVoucherClaimDM(c, cl2.ID, false, true))

	claims, err := s.ListVoucherClaims(c, shared.ID, 10)
	must(t, err)
	if len(claims) != 2 {
		t.Fatalf("ListVoucherClaims = %d, want 2", len(claims))
	}

	// Unique pool voucher pops atomically.
	poolV, err := s.CreateVoucher(c, domain.CommunityVoucher{
		Slug:         "unique-drop",
		Title:        "Unique Drop",
		CodeMode:     domain.VoucherModeUniquePool,
		CodePool:     []string{"U-1", "U-2"},
		PerUserLimit: 1,
		Active:       true,
	})
	must(t, err)
	pv1, pcl1, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "unique-drop",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u1",
		Now:            now,
	})
	must(t, err)
	if pcl1.CodeIssued != "U-1" || !reflect.DeepEqual(pv1.CodePool, []string{"U-2"}) || pv1.ClaimedCount != 1 {
		t.Fatalf("unexpected pool claim 1: voucher=%+v claim=%+v", pv1, pcl1)
	}
	pv2, pcl2, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "unique-drop",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u2",
		Now:            now,
	})
	must(t, err)
	if pcl2.CodeIssued != "U-2" || len(pv2.CodePool) != 0 || pv2.ClaimedCount != 2 {
		t.Fatalf("unexpected pool claim 2: voucher=%+v claim=%+v", pv2, pcl2)
	}
	if _, _, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "unique-drop",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u3",
		Now:            now,
	}); !errors.Is(err, store.ErrVoucherExhausted) {
		t.Fatalf("empty pool claim: got %v, want ErrVoucherExhausted", err)
	}

	// Inactive voucher returns ErrVoucherInactive.
	_, err = s.CreateVoucher(c, domain.CommunityVoucher{
		Slug:       "inactive-v",
		Title:      "Inactive",
		CodeMode:   domain.VoucherModeShared,
		SharedCode: "NOPE",
		Active:     false,
	})
	must(t, err)
	if _, _, err := s.ClaimVoucher(c, store.ClaimVoucherInput{
		Slug:           "inactive-v",
		Platform:       domain.PlatformDiscord,
		ExternalUserID: "u1",
		Now:            now,
	}); !errors.Is(err, store.ErrVoucherInactive) {
		t.Fatalf("inactive claim: got %v, want ErrVoucherInactive", err)
	}

	// FAQ CRUD & hit increment.
	faq, err := s.CreateFAQ(c, domain.CommunityFAQ{
		Slug:     "billing-help",
		Topic:    "billing",
		Question: "How do I pay?",
		Answer:   "Card or SEPA.",
		Keywords: []string{"invoice", "pay"},
		Priority: 10,
		Active:   true,
	})
	must(t, err)
	if _, err := s.CreateFAQ(c, domain.CommunityFAQ{
		Slug:     "billing-help",
		Question: "Dup",
		Answer:   "Dup",
	}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate faq slug: got %v, want ErrConflict", err)
	}
	must(t, s.IncrementFAQHit(c, faq.ID))
	gotFAQ, err := s.GetFAQBySlug(c, "billing-help")
	must(t, err)
	if gotFAQ.HitCount != 1 {
		t.Fatalf("faq hit count = %d, want 1", gotFAQ.HitCount)
	}
	faqs, err := s.ListFAQs(c, true)
	must(t, err)
	if len(faqs) != 1 || faqs[0].ID != faq.ID {
		t.Fatalf("ListFAQs(true) = %+v", faqs)
	}

	// Interaction log & overview stats.
	_, err = s.CreateInteractionLog(c, domain.CommunityInteractionLog{
		Platform:       domain.PlatformDiscord,
		Kind:           "voucher_claim",
		Action:         "claim",
		ExternalUserID: "u1",
		Outcome:        "ok",
		LatencyMs:      42,
		CreatedAt:      now,
	})
	must(t, err)
	logs, err := s.ListInteractionLogs(c, domain.PlatformDiscord, "voucher_claim", 10)
	must(t, err)
	if len(logs) != 1 {
		t.Fatalf("ListInteractionLogs = %d, want 1", len(logs))
	}

	ov, err := s.CommunityStats(c, now)
	must(t, err)
	if ov.VouchersTotal != 3 || ov.VouchersActive != 2 || ov.TotalClaims != 4 || ov.Claims24h != 4 {
		t.Fatalf("unexpected voucher stats: %+v", ov)
	}
	if ov.FAQsActive != 1 || ov.Interactions24h != 1 || ov.DMSuccessRate != 0.5 || len(ov.RecentActivity) != 1 {
		t.Fatalf("unexpected overview stats: %+v", ov)
	}

	// Update/delete smoke checks.
	poolV.Title = "Unique Drop Updated"
	updV, err := s.UpdateVoucher(c, poolV)
	must(t, err)
	if updV.Title != "Unique Drop Updated" || updV.ClaimedCount != 2 {
		t.Fatalf("UpdateVoucher = %+v", updV)
	}
	must(t, s.DeleteVoucher(c, poolV.ID))
	must(t, s.DeleteFAQ(c, faq.ID))
}
