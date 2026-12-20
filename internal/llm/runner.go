package llm

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// MaxStderrExcerpt bounds CallRecord.StderrExcerpt.
const MaxStderrExcerpt = 4096

// MaxRawRecord bounds CallRecord.Raw.
const MaxRawRecord = 256 << 10

// CallRecord describes one adapter invocation for persistence (llm_call).
type CallRecord struct {
	Adapter       string          `json:"adapter"`
	Task          string          `json:"task"`
	Model         string          `json:"model,omitempty"`
	Prompt        string          `json:"prompt"`
	Raw           string          `json:"raw"`
	Text          string          `json:"text,omitempty"`
	Parsed        json.RawMessage `json:"parsed,omitempty"`
	StderrExcerpt string          `json:"stderrExcerpt,omitempty"`
	Status        Status          `json:"status"`
	Error         string          `json:"error,omitempty"`
	Duration      time.Duration   `json:"durationNs"`
	Attempt       int             `json:"attempt"`
	IsCorrection  bool            `json:"isCorrection"`
	StartedAt     time.Time       `json:"startedAt"`
	PausedUntil   time.Time       `json:"pausedUntil,omitzero"`
}

// ToDomain converts the record into a domain.LLMCall with a new id.
func (c CallRecord) ToDomain(jobID uuid.UUID) domain.LLMCall {
	return domain.LLMCall{
		ID:            uuid.New(),
		JobID:         jobID,
		Task:          c.Task,
		Adapter:       c.Adapter,
		Model:         c.Model,
		Attempt:       c.Attempt,
		IsCorrection:  c.IsCorrection,
		Prompt:        c.Prompt,
		ResponseRaw:   c.Raw,
		ResponseJSON:  c.Parsed,
		StderrExcerpt: c.StderrExcerpt,
		Status:        c.Status.CallStatus(),
		Error:         c.Error,
		DurationMs:    c.Duration.Milliseconds(),
		CreatedAt:     c.StartedAt,
	}
}

// NewCallRecord builds a record from a request and its result.
func NewCallRecord(adapterID string, req Request, res Result, started time.Time, isCorrection bool) CallRecord {
	raw := res.Raw
	if len(raw) > MaxRawRecord {
		raw = raw[:MaxRawRecord]
	}
	stderr := res.StderrTail
	if len(stderr) > MaxStderrExcerpt {
		stderr = stderr[len(stderr)-MaxStderrExcerpt:]
	}
	rec := CallRecord{
		Adapter:       adapterID,
		Task:          req.Task,
		Model:         req.Model,
		Prompt:        req.Prompt,
		Raw:           strings.ToValidUTF8(string(raw), "�"),
		Text:          res.Text,
		Parsed:        res.JSON,
		StderrExcerpt: strings.ToValidUTF8(stderr, "�"),
		Status:        res.Status,
		Duration:      res.Duration,
		Attempt:       req.Attempt,
		IsCorrection:  isCorrection,
		StartedAt:     started,
		PausedUntil:   res.PausedUntil,
	}
	if res.Err != nil {
		rec.Error = res.Err.Error()
	}
	return rec
}

// DefaultCorrectionTemplate is the correction prompt appended to the
// original prompt. Placeholders: {{error}}, {{previous}}.
const DefaultCorrectionTemplate = `

---
Deine vorige Antwort war ungültig und konnte nicht verarbeitet werden.

Fehler:
{{error}}

Vorige Antwort:
{{previous}}

Antworte jetzt ausschließlich mit einem korrigierten JSON-Objekt nach dem oben genannten Schema. Kein Text davor oder danach, keine Code-Blöcke. Nutze keine Werkzeuge, lies und schreibe keine Dateien.`

// BuildCorrectionPrompt returns prompt + correction template filled with the
// validation error and the previous answer (truncated to 8 KiB).
func BuildCorrectionPrompt(tmpl, prompt, errMsg, previous string) string {
	if tmpl == "" {
		tmpl = DefaultCorrectionTemplate
	}
	const maxPrev = 8 << 10
	if len(previous) > maxPrev {
		n := maxPrev
		for n > 0 && !utf8.RuneStart(previous[n]) {
			n--
		}
		previous = previous[:n] + "\n[…gekürzt]"
	}
	r := strings.NewReplacer("{{error}}", errMsg, "{{previous}}", previous)
	return prompt + r.Replace(tmpl)
}

// Runner calls an adapter and performs exactly one correction request on
// invalid output.
type Runner struct {
	// CorrectionTemplate overrides DefaultCorrectionTemplate.
	CorrectionTemplate string
}

// Run calls a.Generate(req). If the status is InvalidOutput it sends exactly
// one correction request (original prompt + error + previous answer) to the
// same adapter. The returned Result is the last one (still InvalidOutput if
// the correction failed too). Every invocation yields a CallRecord, in
// order; the caller persists them.
func (r Runner) Run(ctx context.Context, a Adapter, req Request) (Result, []CallRecord) {
	if req.Attempt == 0 {
		req.Attempt = 1
	}
	started := time.Now()
	res := a.Generate(ctx, req)
	records := []CallRecord{NewCallRecord(a.ID(), req, res, started, false)}
	if res.Status != StatusInvalidOutput || ctx.Err() != nil {
		return res, records
	}
	errMsg := "keine gültige Antwort"
	if res.Err != nil {
		errMsg = res.Err.Error()
	}
	previous := res.Text
	if previous == "" {
		previous = string(res.Raw)
	}
	creq := req
	creq.Prompt = BuildCorrectionPrompt(r.CorrectionTemplate, req.Prompt, errMsg, previous)
	if creq.Schema == nil {
		creq.ExpectJSON = true
	}
	started = time.Now()
	cres := a.Generate(ctx, creq)
	records = append(records, NewCallRecord(a.ID(), creq, cres, started, true))
	return cres, records
}
