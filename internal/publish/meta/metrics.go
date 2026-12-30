package meta

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// FetchMetrics reads engagement numbers. Plain numeric IDs on an Instagram
// account are fetched as Instagram media; all other IDs (including
// "{page-id}_{post-id}" and plain numeric Facebook media/video IDs on Page
// accounts) are fetched as Facebook Page posts. Insights that are not
// permitted (missing permission, metric not available for the post) are
// skipped; transient insight errors and 401 auth errors are returned so the
// caller retries or flags the account.
func (c *Connector) FetchMetrics(ctx context.Context, acc publish.Account, externalID string) (*publish.Metrics, error) {
	s, err := c.session(ctx, acc)
	if err != nil {
		return nil, err
	}
	externalID = strings.TrimSpace(externalID)
	if !postIDRe.MatchString(externalID) {
		return nil, publish.Permanent(publish.CodeNotFound, "Ungültige Beitrags-ID.", nil)
	}
	if s.settings.Target == TargetInstagram && !strings.Contains(externalID, "_") {
		return c.instagramMetrics(ctx, s, externalID)
	}
	return c.pageMetrics(ctx, s, externalID)
}

// Meta replaced impressions by views (Facebook post_impressions by
// post_media_view, Instagram impressions by views). Views also count
// repeated views and are not comparable with impressions, so every snapshot
// records in raw[ImpressionsMetricKey] which of the two Impressions holds.
// The campaign report shows the metrics of a platform when they differ.
const (
	ImpressionsMetricKey = "impressions_metric"
	ImpressionsViews     = "views"
	ImpressionsLegacy    = "impressions"
)

type summary struct {
	Summary *struct {
		TotalCount *int64 `json:"total_count"`
	} `json:"summary"`
}

func (c *Connector) pageMetrics(ctx context.Context, s session, id string) (*publish.Metrics, error) {
	var post struct {
		ID     string `json:"id"`
		Shares *struct {
			Count *int64 `json:"count"`
		} `json:"shares"`
		Reactions *summary `json:"reactions"`
		Comments  *summary `json:"comments"`
	}
	fields := "id,shares,reactions.summary(total_count).limit(0),comments.summary(total_count).limit(0)"
	if _, err := c.do(ctx, s.call(http.MethodGet, "/"+id, url.Values{"fields": {fields}}), &post); err != nil {
		return nil, err
	}
	raw := map[string]any{}
	m := &publish.Metrics{}
	// Facebook omits "shares" when a post was never shared.
	switch {
	case post.Shares == nil:
		shares := int64(0)
		m.Shares = &shares
		raw["shares"] = shares
	case post.Shares.Count != nil:
		shares := *post.Shares.Count
		m.Shares = &shares
		raw["shares"] = shares
	}
	if post.Reactions != nil && post.Reactions.Summary != nil && post.Reactions.Summary.TotalCount != nil {
		v := *post.Reactions.Summary.TotalCount
		m.Likes = &v
		raw["reactions"] = v
	}
	if post.Comments != nil && post.Comments.Summary != nil && post.Comments.Summary.TotalCount != nil {
		v := *post.Comments.Summary.TotalCount
		m.Comments = &v
		raw["comments"] = v
	}

	ins, err := c.insights(ctx, s, id, c.pageMet)
	if err != nil {
		return nil, err
	}
	for k, v := range ins {
		raw[k] = v
	}
	if v, ok := ins["post_media_view"]; ok {
		m.Impressions = ptr(v)
		raw[ImpressionsMetricKey] = ImpressionsViews
	} else if v, ok := ins["post_impressions"]; ok {
		m.Impressions = ptr(v)
		raw[ImpressionsMetricKey] = ImpressionsLegacy
	}
	if v, ok := ins["post_total_media_view_unique"]; ok {
		m.Reach = ptr(v)
	} else if v, ok := ins["post_impressions_unique"]; ok {
		m.Reach = ptr(v)
	}
	if v, ok := ins["post_clicks"]; ok {
		m.Clicks = ptr(v)
	}
	m.Raw, _ = json.Marshal(raw)
	return m, nil
}

func (c *Connector) instagramMetrics(ctx context.Context, s session, id string) (*publish.Metrics, error) {
	var media struct {
		ID            string `json:"id"`
		LikeCount     *int64 `json:"like_count"`
		CommentsCount *int64 `json:"comments_count"`
	}
	gc := s.call(http.MethodGet, "/"+id, url.Values{"fields": {"id,like_count,comments_count"}})
	if _, err := c.do(ctx, gc, &media); err != nil {
		return nil, err
	}
	raw := map[string]any{}
	m := &publish.Metrics{Likes: media.LikeCount, Comments: media.CommentsCount}
	if media.LikeCount != nil {
		raw["like_count"] = *media.LikeCount
	}
	if media.CommentsCount != nil {
		raw["comments_count"] = *media.CommentsCount
	}
	ins, err := c.insights(ctx, s, id, c.igMet)
	if err != nil {
		return nil, err
	}
	for k, v := range ins {
		if k == "saved" {
			if v >= 0 {
				raw["saved"] = v
			}
			continue
		}
		raw[k] = v
	}
	if v, ok := ins["views"]; ok {
		m.Impressions = ptr(v)
		raw[ImpressionsMetricKey] = ImpressionsViews
	} else if v, ok := ins["impressions"]; ok {
		m.Impressions = ptr(v)
		raw[ImpressionsMetricKey] = ImpressionsLegacy
	}
	if v, ok := ins["reach"]; ok {
		m.Reach = ptr(v)
	}
	if v, ok := ins["shares"]; ok {
		m.Shares = ptr(v)
	}
	m.Raw, _ = json.Marshal(raw)
	return m, nil
}

func isFatalInsightsError(err error) bool {
	var pe *publish.Error
	return publish.IsTransient(err) || (errors.As(err, &pe) && pe.Status == http.StatusUnauthorized)
}

func (c *Connector) fetchInsightsBatch(ctx context.Context, s session, id string, metrics []string) (map[string]int64, error) {
	var resp struct {
		Data []struct {
			Name   string `json:"name"`
			Values []struct {
				Value json.RawMessage `json:"value"`
			} `json:"values"`
			TotalValue *struct {
				Value json.RawMessage `json:"value"`
			} `json:"total_value"`
		} `json:"data"`
	}
	gc := s.call(http.MethodGet, "/"+id+"/insights", url.Values{"metric": {strings.Join(metrics, ",")}})
	if _, err := c.do(ctx, gc, &resp); err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(resp.Data))
	for _, d := range resp.Data {
		if d.Name == "" {
			continue
		}
		if d.TotalValue != nil {
			if n, ok := parseMetricInt(d.TotalValue.Value); ok {
				out[d.Name] = n
				continue
			}
		}
		for i := len(d.Values) - 1; i >= 0; i-- {
			if n, ok := parseMetricInt(d.Values[i].Value); ok {
				out[d.Name] = n
				break
			}
		}
	}
	return out, nil
}

// insights reads GET /{id}/insights?metric=…. Permanent errors (missing
// permission, unsupported metric) yield no values; transient ones and 401
// auth errors are returned. When a multi-metric batch fails with CodeRejected
// (HTTP 400), it retries once without "saved" (if present) and falls back to
// per-metric requests if the batch is still rejected.
func (c *Connector) insights(ctx context.Context, s session, id string, metrics []string) (map[string]int64, error) {
	out := map[string]int64{}
	filtered := make([]string, 0, len(metrics))
	for _, m := range metrics {
		if t := strings.TrimSpace(m); t != "" {
			filtered = append(filtered, t)
		}
	}
	if len(filtered) == 0 {
		return out, nil
	}
	res, err := c.fetchInsightsBatch(ctx, s, id, filtered)
	if err == nil {
		return res, nil
	}
	if isFatalInsightsError(err) {
		return nil, err
	}
	if publish.ErrorCode(err) != publish.CodeRejected || len(filtered) <= 1 {
		return out, nil
	}

	var skippedSingle string
	if slices.Contains(filtered, "saved") {
		withoutSaved := make([]string, 0, len(filtered)-1)
		for _, m := range filtered {
			if m != "saved" {
				withoutSaved = append(withoutSaved, m)
			}
		}
		if len(withoutSaved) > 0 {
			res, retryErr := c.fetchInsightsBatch(ctx, s, id, withoutSaved)
			if retryErr == nil {
				return res, nil
			}
			if isFatalInsightsError(retryErr) {
				return nil, retryErr
			}
			if publish.ErrorCode(retryErr) != publish.CodeRejected {
				return out, nil
			}
			if len(withoutSaved) == 1 {
				skippedSingle = withoutSaved[0]
			}
		}
	}

	for _, m := range filtered {
		if m == skippedSingle {
			continue
		}
		singleRes, singleErr := c.fetchInsightsBatch(ctx, s, id, []string{m})
		if singleErr != nil {
			if isFatalInsightsError(singleErr) {
				return nil, singleErr
			}
			continue
		}
		for k, v := range singleRes {
			out[k] = v
		}
	}
	return out, nil
}

func parseMetricInt(raw json.RawMessage) (int64, bool) {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return 0, false
	}
	var n int64
	if json.Unmarshal(b, &n) != nil {
		return 0, false
	}
	return n, true
}

func ptr(v int64) *int64 { return &v }
