package mastodon

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// idempotencyWindow is how long a retry relies on the Idempotency-Key alone.
// Stock Mastodon keeps keys for one hour; after this margin an earlier status
// is looked up instead.
const idempotencyWindow = 50 * time.Minute

// firstAttemptSkew tolerates clock differences between this server and the
// instance when comparing created_at with the first attempt.
const firstAttemptSkew = time.Minute

// recentStatus is the part of a status the duplicate lookup reads.
type recentStatus struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	URI       string    `json:"uri"`
	CreatedAt time.Time `json:"created_at"`
	Content   string    `json:"content"`
}

const (
	dupPageLimit = 40
	dupMaxPages  = 5
)

// findEarlier looks for a status an earlier attempt created: across up to
// dupMaxPages pages of dupPageLimit latest statuses (no replies, no reblogs),
// one created at or after firstAttempt (minus firstAttemptSkew) whose
// normalized text equals text. It returns ok=false when there is none. Errors
// of the lookup are returned as they are.
func (c *Connector) findEarlier(ctx context.Context, s session, text string, firstAttempt time.Time) (publish.PublishResult, bool, error) {
	want := normalizeText(text)
	if want == "" {
		return publish.PublishResult{}, false, nil
	}
	info, err := c.verify(ctx, s)
	if err != nil {
		return publish.PublishResult{}, false, redactError(err, s.token)
	}
	since := firstAttempt.Add(-firstAttemptSkew)
	basePath := "/api/v1/accounts/" + url.PathEscape(info.ID) + "/statuses?limit=40&exclude_replies=true&exclude_reblogs=true"
	maxID := ""
	for range dupMaxPages {
		path := basePath
		if maxID != "" {
			path += "&max_id=" + url.QueryEscape(maxID)
		}
		req, err := s.request(ctx, http.MethodGet, path, nil)
		if err != nil {
			return publish.PublishResult{}, false, err
		}
		var statuses []recentStatus
		if _, err := c.http.Do(req, &statuses, s.token); err != nil {
			return publish.PublishResult{}, false, redactError(err, s.token)
		}
		if len(statuses) == 0 {
			break
		}
		var oldest time.Time
		var lastID string
		for _, st := range statuses {
			id := strings.TrimSpace(st.ID)
			if id != "" {
				lastID = id
			}
			if !st.CreatedAt.IsZero() && (oldest.IsZero() || st.CreatedAt.Before(oldest)) {
				oldest = st.CreatedAt
			}
			if id == "" || st.CreatedAt.IsZero() || st.CreatedAt.Before(since) {
				continue
			}
			if normalizeText(statusText(st.Content)) == want {
				u := strings.TrimSpace(st.URL)
				if u == "" {
					u = strings.TrimSpace(st.URI)
				}
				return publish.PublishResult{ExternalID: id, URL: u}, true, nil
			}
		}
		if len(statuses) < dupPageLimit || lastID == "" || lastID == maxID || (!oldest.IsZero() && oldest.Before(since)) {
			break
		}
		maxID = lastID
	}
	return publish.PublishResult{}, false, nil
}

var (
	breakRe   = regexp.MustCompile(`(?i)<\s*(br\s*/?|/p)\s*>`)
	tagRe     = regexp.MustCompile(`(?s)<[^>]*>`)
	mentionRe = regexp.MustCompile(`(^|[^\p{L}\p{N}_/])(@[\p{L}\p{N}_]+)@[\p{L}\p{N}.-]*[\p{L}\p{N}]`)
)

// statusText converts the HTML content of a status to plain text: line and
// paragraph breaks become newlines, other tags are dropped (link texts,
// including the invisible parts of shortened URLs, are kept) and entities
// are decoded.
func statusText(content string) string {
	s := breakRe.ReplaceAllString(content, "\n")
	s = tagRe.ReplaceAllString(s, "")
	return html.UnescapeString(s)
}

// normalizeText collapses all whitespace and strips @host from remote
// mentions, so line breaks, paragraph breaks and rendered mention display
// text compare equal.
func normalizeText(s string) string {
	s = mentionRe.ReplaceAllString(s, "$1$2")
	return strings.Join(strings.Fields(s), " ")
}
