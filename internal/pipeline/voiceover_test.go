package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
)

type mockVoiceoverLLM struct {
	mu       sync.Mutex
	specs    []jobs.Spec
	enqErr   error
	getErr   error
	status   domain.LLMJobStatus
	result   json.RawMessage
	jobStore map[uuid.UUID]*domain.LLMJob
}

func (m *mockVoiceoverLLM) EnqueueSpec(_ context.Context, s jobs.Spec) (*domain.LLMJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.specs = append(m.specs, s)
	if m.enqErr != nil {
		return nil, m.enqErr
	}
	id := uuid.New()
	status := m.status
	if status == "" {
		status = domain.JobDone
	}
	job := &domain.LLMJob{
		ID:     id,
		Task:   s.Task,
		Status: status,
		Result: m.result,
	}
	if m.jobStore == nil {
		m.jobStore = map[uuid.UUID]*domain.LLMJob{}
	}
	m.jobStore[id] = job
	return job, nil
}

func (m *mockVoiceoverLLM) GetLLMJob(_ context.Context, id uuid.UUID) (*domain.LLMJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return nil, m.getErr
	}
	if job, ok := m.jobStore[id]; ok {
		cp := *job
		return &cp, nil
	}
	return nil, errors.New("job not found")
}

func assertCleanGermanSpeech(t *testing.T, script string) {
	t.Helper()
	if strings.TrimSpace(script) == "" {
		t.Fatal("expected non-empty voiceover script")
	}
	for _, forbidden := range []string{"#", "http://", "https://", "www.", "🚀", "🔥", "✨", "(Musik)", "[Pause]", "```", "**"} {
		if strings.Contains(script, forbidden) {
			t.Errorf("voiceover script must not contain %q; got: %q", forbidden, script)
		}
	}
	if words := len(strings.Fields(script)); words > maxVoiceoverWordBudget {
		t.Errorf("voiceover script exceeded %d-word budget: got %d words: %q", maxVoiceoverWordBudget, words, script)
	}
}

func TestSuggestVoiceoverForCardWithMockLLM(t *testing.T) {
	t.Run("sanitizes LLM output and enforces word budget and duration bounds", func(t *testing.T) {
		payload, err := json.Marshal(jobs.StoredResult{
			JSON: json.RawMessage(`{
				"voiceoverScript": "(Musik) 🚀 Starte deinen #Minecraft Server bei @zenit.hosting ab 1,98 € mit 16 GB RAM, NVMe-SSD und DDoS-Schutz! [Pause] Mehr unter https://zenit-hosting.de/flex #gaming #hosting",
				"durationSeconds": 13,
				"altText": "Voiceover zu Minecraft Servern bei @zenit.hosting ab 1,98 € https://zenit-hosting.de/flex #hosting"
			}`),
		})
		if err != nil {
			t.Fatal(err)
		}
		mock := &mockVoiceoverLLM{status: domain.JobDone, result: payload}
		svc := &Service{opts: Options{
			Jobs:    mock,
			Config:  testConfig(),
			Prompts: &PromptBuilder{Registry: testRegistry()},
		}}
		draft := domain.PlatformDraft{
			ID:       uuid.New(),
			Platform: "instagram",
			Text:     "Minecraft Server ab 1,98 € mit NVMe und DDoS-Schutz. https://zenit-hosting.de/flex #hosting",
		}
		spec := &card.Spec{
			Template:       card.TemplatePricing,
			Headline:       "Minecraft Server.",
			HeadlineAccent: "Sofort spielbereit.",
			Subline:        "Flexibel starten ohne Vertragsbindung.",
			Price:          "1,98 €",
			PricePrefix:    "ab",
			CTA:            "Link in der Bio",
		}

		script, altText, dur := svc.suggestVoiceoverForCard(context.Background(), mock, draft, spec, 12)
		assertCleanGermanSpeech(t, script)
		assertCleanGermanSpeech(t, altText)

		if dur != 13 {
			t.Fatalf("duration = %d, want 13", dur)
		}
		for _, want := range []string{"Zenit Hosting", "1 Komma 98 Euro", "16 Gigabyte Ram", "N V M E", "D-Dos-Schutz"} {
			if !strings.Contains(script, want) {
				t.Errorf("sanitized script missing %q: %q", want, script)
			}
		}
		if len(mock.specs) != 1 {
			t.Fatalf("expected 1 enqueued LLM spec, got %d", len(mock.specs))
		}
		if strings.Contains(mock.specs[0].Prompt, "{{targetDurationSeconds}}") || strings.Contains(mock.specs[0].Prompt, "{{platformName}}") {
			t.Fatalf("unrendered template variable in voiceover prompt:\n%s", mock.specs[0].Prompt)
		}
		if !strings.Contains(mock.specs[0].Prompt, "12 Sekunden") {
			t.Errorf("expected target duration 12 in rendered prompt:\n%s", mock.specs[0].Prompt)
		}
	})

	t.Run("trims verbose LLM script to 38-word budget and clamps duration", func(t *testing.T) {
		longScript := "Dein Server startet bei Zenit Hosting in wenigen Sekunden mit voller Leistung. " +
			"Du bekommst moderne Prozessoren, schnelle NVMe Speicher und zuverlässigen Schutz vor Angriffen rund um die Uhr. " +
			"Du zahlst nur das, was du wirklich nutzt, ohne versteckte Gebühren oder lange Laufzeiten. " +
			"Schau dir jetzt alle Tarife direkt über den Link in der Bio an und leg direkt los."
		payload, _ := json.Marshal(jobs.StoredResult{
			JSON: json.RawMessage(`{"voiceoverScript":` + mustJSONQuote(t, longScript) + `,"durationSeconds":45,"altText":""}`),
		})
		mock := &mockVoiceoverLLM{status: domain.JobDone, result: payload}
		svc := &Service{opts: Options{
			Jobs:    mock,
			Config:  testConfig(),
			Prompts: &PromptBuilder{Registry: testRegistry()},
		}}

		script, altText, dur := svc.suggestVoiceoverForCard(context.Background(), mock, domain.PlatformDraft{
			ID:       uuid.New(),
			Platform: "instagram",
			Text:     "Zenit Flex",
		}, nil, 0)
		assertCleanGermanSpeech(t, script)
		if altText == "" {
			t.Fatal("expected fallback altText when LLM returned empty altText")
		}
		if dur != maxVoiceoverDurationSecs {
			t.Fatalf("duration = %d, want clamped %d", dur, maxVoiceoverDurationSecs)
		}
	})
}

func TestSuggestVoiceoverForCardDeterministicFallback(t *testing.T) {
	spec := &card.Spec{
		Template:       card.TemplateHardware,
		Headline:       "Dedizierte Leistung.",
		HeadlineAccent: "Standort Deutschland.",
		Subline:        "Konstante Taktraten für flüssige Gameserver.",
		Specs: []card.SpecItem{
			{Label: "Uplink", Value: "10 Gbit/s"},
			{Label: "Speicher", Value: "NVMe SSD", Featured: true},
		},
		Highlights: []string{"DDoS-Schutz inklusive", "24/7 Betrieb"},
		Entries: []card.ChangelogEntry{
			{Category: "Neu", Text: "Stündliche Backups aktiviert"},
		},
		CTA: "Mehr im Link in der Bio https://zenit-hosting.de/hardware",
	}
	draft := domain.PlatformDraft{
		ID:       uuid.New(),
		Platform: "instagram",
		Text:     "🚀 Neue Hardware online! https://zenit-hosting.de/hardware #zenithosting #gaming",
	}

	t.Run("LLM ErrNoAdapters falls back to card.Spec", func(t *testing.T) {
		mock := &mockVoiceoverLLM{enqErr: jobs.ErrNoAdapters}
		svc := &Service{opts: Options{
			Jobs:    mock,
			Config:  testConfig(),
			Prompts: &PromptBuilder{Registry: testRegistry()},
		}}
		script, altText, dur := svc.suggestVoiceoverForCard(context.Background(), mock, draft, spec, 12)
		assertCleanGermanSpeech(t, script)
		assertCleanGermanSpeech(t, altText)
		if dur != 12 {
			t.Fatalf("duration = %d, want 12", dur)
		}
		if !strings.Contains(script, "Dedizierte Leistung.") || !strings.Contains(script, "Standort Deutschland.") {
			t.Errorf("expected card headline/accent in fallback script, got: %q", script)
		}
		if !strings.Contains(script, "N V M E") {
			t.Errorf("expected featured NVMe spec expanded in fallback script, got: %q", script)
		}
	})

	t.Run("LLM job failed falls back to card.Spec", func(t *testing.T) {
		mock := &mockVoiceoverLLM{status: domain.JobFailed}
		svc := &Service{opts: Options{
			Jobs:    mock,
			Config:  testConfig(),
			Prompts: &PromptBuilder{Registry: testRegistry()},
		}}
		script, altText, dur := svc.suggestVoiceoverForCard(context.Background(), mock, draft, spec, 5)
		assertCleanGermanSpeech(t, script)
		assertCleanGermanSpeech(t, altText)
		if dur != minVoiceoverDurationSecs {
			t.Fatalf("duration = %d, want clamped min %d", dur, minVoiceoverDurationSecs)
		}
		if !strings.Contains(script, "Dedizierte Leistung.") {
			t.Errorf("expected card.Spec headline in fallback, got: %q", script)
		}
	})

	t.Run("LLM returning only emojis/hashtags/URLs falls back to card.Spec", func(t *testing.T) {
		payload, _ := json.Marshal(jobs.StoredResult{
			JSON: json.RawMessage(`{"voiceoverScript":"🚀 (Musik) https://zenit-hosting.de/flex #hosting #gaming","durationSeconds":12}`),
		})
		mock := &mockVoiceoverLLM{status: domain.JobDone, result: payload}
		svc := &Service{opts: Options{
			Jobs:    mock,
			Config:  testConfig(),
			Prompts: &PromptBuilder{Registry: testRegistry()},
		}}
		script, _, dur := svc.suggestVoiceoverForCard(context.Background(), mock, draft, spec, 15)
		assertCleanGermanSpeech(t, script)
		if dur != 15 {
			t.Fatalf("duration = %d, want 15", dur)
		}
		if !strings.Contains(script, "Dedizierte Leistung.") {
			t.Errorf("expected fallback to card.Spec when LLM text normalizes to empty, got: %q", script)
		}
	})

	t.Run("nil service and nil spec fall back cleanly to sanitized draft text", func(t *testing.T) {
		var nilSvc *Service
		noisyDraft := domain.PlatformDraft{
			Platform: "instagram",
			Text:     "🔥 Zenit Flex startet ab 0,038 € pro Stunde mit 1 Gbit/s Uplink und 24/7 Schutz! Details unter https://zenit-hosting.de/flex #zenit #hosting #gameserver",
		}
		script, altText, dur := nilSvc.SuggestVoiceoverForCard(context.Background(), noisyDraft, nil, 0)
		assertCleanGermanSpeech(t, script)
		assertCleanGermanSpeech(t, altText)
		if dur != defaultVoiceoverDurationSecs {
			t.Fatalf("duration = %d, want default %d", dur, defaultVoiceoverDurationSecs)
		}
		for _, want := range []string{"0 Komma 038 Euro", "1 Gigabit pro Sekunde", "rund um die Uhr"} {
			if !strings.Contains(script, want) {
				t.Errorf("fallback draft script missing %q: %q", want, script)
			}
		}
	})

	t.Run("changelog entries included when no subline or specs exist", func(t *testing.T) {
		var nilSvc *Service
		clSpec := &card.Spec{
			Template:       card.TemplateChangelog,
			Headline:       "Panel Update.",
			HeadlineAccent: "Jetzt live.",
			Entries: []card.ChangelogEntry{
				{Category: "Neu", Text: "Automatische Backups laufen stündlich"},
				{Category: "Verbessert", Text: "Konsole lädt in unter 200 ms"},
			},
			CTA: "Changelog im Link in der Bio",
		}
		script, _, _ := nilSvc.SuggestVoiceoverForCard(context.Background(), draft, clSpec, 12)
		assertCleanGermanSpeech(t, script)
		if !strings.Contains(script, "Automatische Backups laufen stündlich") {
			t.Errorf("expected changelog entry in fallback script, got: %q", script)
		}
		if !strings.Contains(script, "200 Millisekunden") {
			t.Errorf("expected normalized ms unit in fallback script, got: %q", script)
		}
	})
}

func mustJSONQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
