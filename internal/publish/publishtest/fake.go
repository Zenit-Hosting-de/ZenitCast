// Package publishtest provides a scriptable fake connector for tests of
// packages that publish (scheduler, API).
package publishtest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Call records one Publish invocation.
type Call struct {
	Account        publish.Account
	Content        publish.PostContent
	IdempotencyKey string
	// Attempt is the publish.Attempt attached to the context, if any.
	Attempt publish.Attempt
}

// Fake is an in-memory connector. Configure the exported fields before use;
// all methods are safe for concurrent use.
type Fake struct {
	PlatformID string
	Caps       publish.Capabilities
	// Errors are returned by successive Publish calls (nil entries succeed);
	// after the slice is exhausted Publish succeeds.
	Errors []error
	// Metrics returned by FetchMetrics (nil = unsupported).
	Metrics *publish.Metrics
	// MetricsErr is returned by FetchMetrics when set.
	MetricsErr error
	// SaveStates are saved by successive Publish calls via
	// publish.Attempt.SaveState (nil entries save nothing).
	SaveStates []json.RawMessage

	mu    sync.Mutex
	calls []Call
	seq   int
	// published maps idempotency keys to results, emulating platform-side
	// idempotency.
	published map[string]publish.PublishResult
}

var _ publish.Connector = (*Fake)(nil)

// New returns a fake for platform with a 500 character limit.
func New(platform string) *Fake {
	return &Fake{PlatformID: platform, Caps: publish.Capabilities{DisplayName: platform, MaxLength: 500, Auth: publish.AuthWebhook}}
}

func (f *Fake) Platform() string                   { return f.PlatformID }
func (f *Fake) Capabilities() publish.Capabilities { return f.Caps }

func (f *Fake) Validate(c publish.PostContent) []publish.Issue {
	return publish.ValidateLength(c.Render(), f.Caps)
}

func (f *Fake) Publish(ctx context.Context, acc publish.Account, c publish.PostContent, key string) (publish.PublishResult, error) {
	at, _ := publish.AttemptFrom(ctx)
	f.mu.Lock()
	f.calls = append(f.calls, Call{Account: acc, Content: c, IdempotencyKey: key, Attempt: at})
	var st json.RawMessage
	if len(f.SaveStates) > 0 {
		st = f.SaveStates[0]
		f.SaveStates = f.SaveStates[1:]
	}
	f.mu.Unlock()

	if st != nil && at.SaveState != nil {
		if err := at.SaveState(ctx, st); err != nil {
			return publish.PublishResult{}, err
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Errors) > 0 {
		err := f.Errors[0]
		f.Errors = f.Errors[1:]
		if err != nil {
			return publish.PublishResult{}, err
		}
	}
	if f.published == nil {
		f.published = map[string]publish.PublishResult{}
	}
	if key != "" {
		if r, ok := f.published[key]; ok {
			return r, nil
		}
	}
	f.seq++
	r := publish.PublishResult{ExternalID: fmt.Sprintf("%s-%d", f.PlatformID, f.seq), URL: fmt.Sprintf("https://example.invalid/%s/%d", f.PlatformID, f.seq)}
	if key != "" {
		f.published[key] = r
	}
	return r, nil
}

func (f *Fake) FetchMetrics(context.Context, publish.Account, string) (*publish.Metrics, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Metrics, f.MetricsErr
}

// Calls returns a copy of all Publish calls so far.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}

// Published returns the number of distinct posts created.
func (f *Fake) Published() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.published)
}
