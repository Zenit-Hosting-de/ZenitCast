package llm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func TestRunnerCorrectsOnce(t *testing.T) {
	dir := t.TempDir()
	promptFile := filepath.Join(dir, "prompts")
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE":        "correct",
		"FAKECLI_STATE":       filepath.Join(dir, "state"),
		"FAKECLI_PROMPT_FILE": promptFile,
		"FAKECLI_OUTPUT":      `{"title":"Korrigiert"}`,
	})
	req := mustSchema(t)
	req.Attempt = 2
	res, recs := Runner{}.Run(context.Background(), a, req)
	if res.Status != StatusSuccess || string(res.JSON) != `{"title":"Korrigiert"}` {
		t.Fatalf("status %s json %s err=%v", res.Status, res.JSON, res.Err)
	}
	if len(recs) != 2 {
		t.Fatalf("%d records", len(recs))
	}
	if recs[0].IsCorrection || !recs[1].IsCorrection {
		t.Fatal("correction flags")
	}
	if recs[0].Status != StatusInvalidOutput || recs[1].Status != StatusSuccess {
		t.Fatalf("statuses %s %s", recs[0].Status, recs[1].Status)
	}
	for _, r := range recs {
		if r.Adapter != "fake" || r.Attempt != 2 || r.Task != domain.TaskIdeas || r.Duration <= 0 || r.StartedAt.IsZero() {
			t.Fatalf("record %+v", r)
		}
	}
	if !strings.Contains(recs[0].Raw, "kaputt") || recs[0].Error == "" {
		t.Fatalf("first record %+v", recs[0])
	}
	if string(recs[1].Parsed) != `{"title":"Korrigiert"}` {
		t.Fatalf("parsed %s", recs[1].Parsed)
	}
	b, _ := os.ReadFile(promptFile)
	prompts := strings.Split(string(b), "<<<END>>>\n")
	if len(prompts) != 3 { // two prompts + trailing empty
		t.Fatalf("prompts: %q", b)
	}
	corr := prompts[1]
	if !strings.HasPrefix(corr, req.Prompt) || !strings.Contains(corr, "kaputt") || !strings.Contains(corr, "Fehler:") {
		t.Fatalf("correction prompt %q", corr)
	}
	call := recs[1].ToDomain(uuid.New())
	if call.Status != domain.CallSuccess || !call.IsCorrection || call.DurationMs < 0 || call.Attempt != 2 {
		t.Fatalf("domain call %+v", call)
	}
}

func TestRunnerGivesUpAfterOneCorrection(t *testing.T) {
	a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{
		"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": "kein JSON hier",
	})
	res, recs := Runner{}.Run(context.Background(), a, Request{Prompt: "x", ExpectJSON: true})
	if res.Status != StatusInvalidOutput || len(recs) != 2 {
		t.Fatalf("status %s, %d records", res.Status, len(recs))
	}
	if recs[0].Attempt != 1 {
		t.Fatalf("attempt default %d", recs[0].Attempt)
	}
}

func TestRunnerNoCorrectionForOtherStatuses(t *testing.T) {
	for _, mode := range []string{"auth", "limit", "fail"} {
		a, _ := newFakeAdapter(t, fakePreset(ParserPlainText, PromptViaStdin), map[string]string{"FAKECLI_MODE": mode})
		res, recs := Runner{}.Run(context.Background(), a, Request{Prompt: "x", ExpectJSON: true})
		if len(recs) != 1 || res.Status == StatusSuccess {
			t.Fatalf("%s: status %s, %d records", mode, res.Status, len(recs))
		}
	}
}

func TestCallRecordLimits(t *testing.T) {
	res := Result{
		Status:     StatusFailed,
		Raw:        []byte(strings.Repeat("a", MaxRawRecord+10) + "\xff"),
		StderrTail: strings.Repeat("e", MaxStderrExcerpt+10),
	}
	rec := NewCallRecord("x", Request{}, res, timeNow(), false)
	if len(rec.Raw) != MaxRawRecord || len(rec.StderrExcerpt) != MaxStderrExcerpt {
		t.Fatalf("raw %d stderr %d", len(rec.Raw), len(rec.StderrExcerpt))
	}
}
