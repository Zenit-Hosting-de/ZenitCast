package pipeline

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
)

func TestBuildVoiceoverCardPromptTextIncludesComment(t *testing.T) {
	svc := &Service{}
	draft := domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: "instagram",
		Text:     "Zenit Flex: Gameserver stundenweise mit Monatsdeckel.",
	}
	spec := &card.Spec{
		Template: card.TemplatePricing,
		Headline: "Zenit Flex",
	}
	prompt, err := svc.buildVoiceoverCardPromptText(draft, spec, 12, "Dynamischer Ton, mehr Fokus auf Backups.")
	if err != nil {
		t.Fatalf("buildVoiceoverCardPromptText: %v", err)
	}
	if !strings.Contains(prompt, "Dynamischer Ton, mehr Fokus auf Backups.") {
		t.Fatalf("expected user comment in voiceover prompt, got:\n%s", prompt)
	}
	if !strings.Contains(prompt, "ohne erfundene Fakten") {
		t.Fatalf("expected anti-hallucination note in voiceover prompt")
	}

	// Ensure overly long comments are safely truncated.
	longComment := strings.Repeat("a", 3000)
	longPrompt, err := svc.buildVoiceoverCardPromptText(draft, spec, 12, longComment)
	if err != nil {
		t.Fatalf("buildVoiceoverCardPromptText long: %v", err)
	}
	if strings.Contains(longPrompt, strings.Repeat("a", 2500)) {
		t.Fatalf("expected long comment to be truncated below 2500 chars")
	}
}

func TestSuggestVoiceoverForCardWithCommentFallback(t *testing.T) {
	svc := &Service{}
	draft := domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: "instagram",
		Text:     "Silvester 2026: Danke an alle Server-Admins für ein starkes Jahr.",
	}
	script, alt, dur := svc.SuggestVoiceoverForCardWithComment(context.Background(), draft, nil, 12, "Feierlicher Ton")
	if script == "" || alt == "" || dur != 12 {
		t.Fatalf("unexpected fallback output: script=%q alt=%q dur=%d", script, alt, dur)
	}
}
