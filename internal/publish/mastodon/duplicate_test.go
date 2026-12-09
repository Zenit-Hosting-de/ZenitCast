package mastodon

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// dupServer answers verify_credentials, the account's statuses (one status
// created at created) and POST /api/v1/statuses, counting each.
type dupServer struct {
	created         time.Time
	content         string
	verify, list    atomic.Int32
	posts           atomic.Int32
	listStatus      int
	lastIdempotency atomic.Value
}

func (d *dupServer) handle(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/accounts/verify_credentials":
			d.verify.Add(1)
			_, _ = w.Write([]byte(`{"id":"42","username":"me"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/accounts/42/statuses":
			d.list.Add(1)
			q := r.URL.Query()
			if q.Get("limit") != "20" || q.Get("exclude_replies") != "true" || q.Get("exclude_reblogs") != "true" {
				t.Errorf("statuses query %s", r.URL.RawQuery)
			}
			if d.listStatus != 0 {
				w.WriteHeader(d.listStatus)
				return
			}
			_, _ = fmt.Fprintf(w, `[{"id":"7","url":"https://social.example/@me/7","created_at":%q,"content":%q},`+
				`{"id":"6","created_at":%q,"content":"<p>anderer Text</p>"}]`,
				d.created.Format(time.RFC3339Nano), d.content, d.created.Format(time.RFC3339Nano))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/statuses":
			d.posts.Add(1)
			d.lastIdempotency.Store(r.Header.Get("Idempotency-Key"))
			_, _ = w.Write([]byte(`{"id":"8","url":"https://social.example/@me/8"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

// The rendered text "Neu\n\nhttps://ex.com/a?b=1&c=2\n\n#news" as Mastodon
// returns it.
const matchingContent = `<p>Neu</p><p><a href="https://ex.com/a?b=1&amp;c=2" rel="nofollow noopener" target="_blank">` +
	`<span class="invisible">https://</span><span class="">ex.com/a?b=1&amp;c=2</span><span class="invisible"></span></a></p>` +
	`<p><a href="https://social.example/tags/news" class="mention hashtag" rel="tag">#<span>news</span></a></p>`

var dupContent = publish.PostContent{Text: "Neu", LinkURL: "https://ex.com/a?b=1&c=2", Hashtags: []string{"news"}}

func dupPublish(t *testing.T, d *dupServer, now, first time.Time) (publish.PublishResult, error) {
	t.Helper()
	c, acc, _ := setup(t, d.handle(t))
	c.now = func() time.Time { return now }
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
	return c.Publish(ctx, acc, dupContent, "pub-1")
}

func TestPublishRetryAfterWindowFindsEarlierStatus(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	d := &dupServer{created: first.Add(30 * time.Second), content: matchingContent}
	res, err := dupPublish(t, d, first.Add(2*time.Hour), first)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "7" || res.URL != "https://social.example/@me/7" {
		t.Fatalf("res %+v", res)
	}
	if d.posts.Load() != 0 || d.verify.Load() != 1 || d.list.Load() != 1 {
		t.Fatalf("posts %d verify %d list %d", d.posts.Load(), d.verify.Load(), d.list.Load())
	}
}

// A status with the same text from before the first attempt (an earlier
// repetition of a recurring draft) is not the one this publication posted.
func TestPublishRetryIgnoresOlderStatus(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	d := &dupServer{created: first.Add(-time.Hour), content: matchingContent}
	res, err := dupPublish(t, d, first.Add(2*time.Hour), first)
	if err != nil || res.ExternalID != "8" || d.posts.Load() != 1 {
		t.Fatalf("res %+v err %v posts %d", res, err, d.posts.Load())
	}
	if got := d.lastIdempotency.Load(); got != "pub-1" {
		t.Fatalf("Idempotency-Key %v", got)
	}
}

// Within the idempotency window the Idempotency-Key alone protects the
// retry: no lookup.
func TestPublishRetryWithinWindowOnlySendsKey(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	d := &dupServer{created: first.Add(30 * time.Second), content: matchingContent}
	res, err := dupPublish(t, d, first.Add(40*time.Minute), first)
	if err != nil || res.ExternalID != "8" || d.posts.Load() != 1 || d.verify.Load() != 0 || d.list.Load() != 0 {
		t.Fatalf("res %+v err %v posts %d verify %d list %d", res, err, d.posts.Load(), d.verify.Load(), d.list.Load())
	}
	if got := d.lastIdempotency.Load(); got != "pub-1" {
		t.Fatalf("Idempotency-Key %v", got)
	}
}

// A lookup that fails temporarily must not lead to a post (it could be a
// duplicate); one refused for good (missing scope) does.
func TestPublishRetryLookupFailure(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	d := &dupServer{created: first.Add(30 * time.Second), content: matchingContent, listStatus: http.StatusBadGateway}
	if _, err := dupPublish(t, d, first.Add(2*time.Hour), first); !publish.IsTransient(err) || d.posts.Load() != 0 {
		t.Fatalf("transient lookup failure: err %v posts %d", err, d.posts.Load())
	}
	d = &dupServer{created: first.Add(30 * time.Second), content: matchingContent, listStatus: http.StatusForbidden}
	if res, err := dupPublish(t, d, first.Add(2*time.Hour), first); err != nil || res.ExternalID != "8" || d.posts.Load() != 1 {
		t.Fatalf("permanent lookup failure: res %+v err %v posts %d", res, err, d.posts.Load())
	}
}

func TestStatusText(t *testing.T) {
	if got := normalizeText(statusText(matchingContent)); got != "Neu https://ex.com/a?b=1&c=2 #news" {
		t.Fatalf("got %q", got)
	}
	if got := normalizeText(statusText("<p>Zeile 1<br>Zeile&nbsp;2 &lt;3</p>")); got != "Zeile 1 Zeile 2 <3" {
		t.Fatalf("got %q", got)
	}
}
