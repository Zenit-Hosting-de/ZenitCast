package mastodon

import (
	"context"
	"fmt"
	"net/http"
	"strings"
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
			if q.Get("limit") != "40" || q.Get("exclude_replies") != "true" || q.Get("exclude_reblogs") != "true" {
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
	// Remote mention @host is stripped on both plain text and rendered Mastodon HTML.
	want := "Hallo @alice und @bob"
	if got := normalizeText("Hallo @alice@other.example und @bob"); got != want {
		t.Fatalf("plain text mentions got %q, want %q", got, want)
	}
	htmlMentions := `<p>Hallo <span class="h-card"><a href="https://other.example/@alice" class="u-url mention">@<span>alice</span></a></span> und <span class="h-card"><a href="https://remote.example/@bob" class="u-url mention">@<span>bob@remote.example</span></a></span></p>`
	if got := normalizeText(statusText(htmlMentions)); got != want {
		t.Fatalf("html mentions got %q, want %q", got, want)
	}
}

func TestFindEarlierMatchesRemoteMention(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	d := &dupServer{
		created: first.Add(30 * time.Second),
		content: `<p>Hallo <span class="h-card"><a href="https://other.example/@alice" class="u-url mention">@<span>alice</span></a></span>!</p>`,
	}
	c, acc, _ := setup(t, d.handle(t))
	c.now = func() time.Time { return first.Add(2 * time.Hour) }
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
	res, err := c.Publish(ctx, acc, publish.PostContent{Text: "Hallo @alice@other.example!"}, "pub-mention")
	if err != nil || res.ExternalID != "7" || d.posts.Load() != 0 {
		t.Fatalf("res=%+v err=%v posts=%d", res, err, d.posts.Load())
	}
}

func TestFindEarlierPaginatesWithMaxID(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	makePage := func(startID int, created time.Time, matchID int) string {
		var b strings.Builder
		b.WriteByte('[')
		for i := 0; i < dupPageLimit; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			id := startID - i
			content := "<p>anderer Text</p>"
			if id == matchID {
				content = matchingContent
			}
			fmt.Fprintf(&b, `{"id":"%d","url":"https://social.example/@me/%d","created_at":%q,"content":%q}`,
				id, id, created.Format(time.RFC3339Nano), content)
		}
		b.WriteByte(']')
		return b.String()
	}

	t.Run("finds match on second page", func(t *testing.T) {
		var pages atomic.Int32
		var posts atomic.Int32
		c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/accounts/verify_credentials":
				_, _ = w.Write([]byte(`{"id":"42","username":"me"}`))
			case "/api/v1/accounts/42/statuses":
				q := r.URL.Query()
				if q.Get("limit") != "40" {
					t.Errorf("limit=%q, want 40", q.Get("limit"))
				}
				p := pages.Add(1)
				if p == 1 {
					if q.Get("max_id") != "" {
						t.Errorf("unexpected max_id on page 1: %q", q.Get("max_id"))
					}
					_, _ = w.Write([]byte(makePage(200, first.Add(2*time.Minute), -1)))
					return
				}
				if got := q.Get("max_id"); got != "161" {
					t.Errorf("page 2 max_id=%q, want 161", got)
				}
				_, _ = w.Write([]byte(makePage(160, first.Add(time.Minute), 145)))
			case "/api/v1/statuses":
				posts.Add(1)
				w.WriteHeader(http.StatusInternalServerError)
			}
		})
		c.now = func() time.Time { return first.Add(2 * time.Hour) }
		ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
		res, err := c.Publish(ctx, acc, dupContent, "pub-p2")
		if err != nil || res.ExternalID != "145" || pages.Load() != 2 || posts.Load() != 0 {
			t.Fatalf("res=%+v err=%v pages=%d posts=%d", res, err, pages.Load(), posts.Load())
		}
	})

	t.Run("stops after 5 pages", func(t *testing.T) {
		var pages atomic.Int32
		var posts atomic.Int32
		c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/accounts/verify_credentials":
				_, _ = w.Write([]byte(`{"id":"42","username":"me"}`))
			case "/api/v1/accounts/42/statuses":
				p := int(pages.Add(1))
				_, _ = w.Write([]byte(makePage(1000-p*40, first.Add(time.Minute), -1)))
			case "/api/v1/statuses":
				posts.Add(1)
				_, _ = w.Write([]byte(`{"id":"9999","url":"https://social.example/@me/9999"}`))
			}
		})
		c.now = func() time.Time { return first.Add(2 * time.Hour) }
		ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
		res, err := c.Publish(ctx, acc, dupContent, "pub-cap")
		if err != nil || res.ExternalID != "9999" || pages.Load() != 5 || posts.Load() != 1 {
			t.Fatalf("res=%+v err=%v pages=%d posts=%d", res, err, pages.Load(), posts.Load())
		}
	})

	t.Run("stops when oldest item is before since", func(t *testing.T) {
		var pages atomic.Int32
		var posts atomic.Int32
		c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/accounts/verify_credentials":
				_, _ = w.Write([]byte(`{"id":"42","username":"me"}`))
			case "/api/v1/accounts/42/statuses":
				pages.Add(1)
				_, _ = w.Write([]byte(makePage(500, first.Add(-2*time.Minute), -1)))
			case "/api/v1/statuses":
				posts.Add(1)
				_, _ = w.Write([]byte(`{"id":"9998","url":"https://social.example/@me/9998"}`))
			}
		})
		c.now = func() time.Time { return first.Add(2 * time.Hour) }
		ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
		res, err := c.Publish(ctx, acc, dupContent, "pub-stop")
		if err != nil || res.ExternalID != "9998" || pages.Load() != 1 || posts.Load() != 1 {
			t.Fatalf("res=%+v err=%v pages=%d posts=%d", res, err, pages.Load(), posts.Load())
		}
	})
}

func TestPublishRetryLookupFailureDoesNotFallThroughOn401OrInvalidResponse(t *testing.T) {
	first := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

	// 401 must return CodeAuth and not post.
	d := &dupServer{created: first.Add(30 * time.Second), content: matchingContent, listStatus: http.StatusUnauthorized}
	if _, err := dupPublish(t, d, first.Add(2*time.Hour), first); publish.ErrorCode(err) != publish.CodeAuth || d.posts.Load() != 0 {
		t.Fatalf("401 lookup failure: err=%v posts=%d", err, d.posts.Load())
	}

	// CodeInvalidResponse must be returned and not post.
	var posts atomic.Int32
	c, acc, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/accounts/verify_credentials":
			_, _ = w.Write([]byte(`{"id":"42","username":"me"}`))
		case "/api/v1/accounts/42/statuses":
			_, _ = w.Write([]byte(`{not-json`))
		case "/api/v1/statuses":
			posts.Add(1)
			_, _ = w.Write([]byte(`{"id":"8"}`))
		}
	})
	c.now = func() time.Time { return first.Add(2 * time.Hour) }
	ctx := publish.WithAttempt(context.Background(), publish.Attempt{Number: 2, FirstAttemptAt: first})
	if _, err := c.Publish(ctx, acc, dupContent, "pub-inv"); publish.ErrorCode(err) != publish.CodeInvalidResponse || posts.Load() != 0 {
		t.Fatalf("invalid response lookup failure: err=%v posts=%d", err, posts.Load())
	}
}
