package meta

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestWaitForContainerContextCancelAndTimeout(t *testing.T) {
	t.Run("pre-canceled ctx makes no HTTP calls", func(t *testing.T) {
		f, srv := newFake(t)
		c := newConn(srv)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		s := session{settings: Settings{Target: TargetInstagram, PageID: pageID, InstagramUserID: igID}, token: pageToken}
		_, err := c.waitForContainer(ctx, s, "900", false)
		if publish.ErrorCode(err) != publish.CodeNetwork || !publish.IsTransient(err) {
			t.Fatalf("got %v, want transient CodeNetwork", err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected wrapped context.Canceled, got %v", err)
		}
		if f.count() != 0 {
			t.Fatalf("expected 0 HTTP calls, got %d", f.count())
		}
	})

	t.Run("ctx canceled during sleep", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /900", jsonReply(`{"status_code":"IN_PROGRESS"}`))
		ctx, cancel := context.WithCancel(context.Background())
		c := newConn(srv, func(o *Options) {
			o.ContainerPollAttempts = 5
			o.ContainerPollInterval = time.Second
			o.Sleep = func(sleepCtx context.Context, _ time.Duration) error {
				cancel()
				return sleepCtx.Err()
			}
		})
		s := session{settings: Settings{Target: TargetInstagram, PageID: pageID, InstagramUserID: igID}, token: pageToken}
		_, err := c.waitForContainer(ctx, s, "900", false)
		if publish.ErrorCode(err) != publish.CodeNetwork || !publish.IsTransient(err) {
			t.Fatalf("got %v, want transient CodeNetwork", err)
		}
		if f.count() != 1 {
			t.Fatalf("expected 1 poll call, got %d", f.count())
		}
	})

	t.Run("custom sleep ignoring cancel still stops on next iteration", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /900", jsonReply(`{"status_code":"IN_PROGRESS"}`))
		ctx, cancel := context.WithCancel(context.Background())
		c := newConn(srv, func(o *Options) {
			o.ContainerPollAttempts = 5
			o.Sleep = func(_ context.Context, _ time.Duration) error {
				cancel()
				return nil
			}
		})
		s := session{settings: Settings{Target: TargetInstagram, PageID: pageID, InstagramUserID: igID}, token: pageToken}
		_, err := c.waitForContainer(ctx, s, "900", false)
		if publish.ErrorCode(err) != publish.CodeNetwork || !publish.IsTransient(err) {
			t.Fatalf("got %v, want transient CodeNetwork", err)
		}
		if f.count() != 1 {
			t.Fatalf("expected 1 poll call, got %d", f.count())
		}
	})

	t.Run("poll timeout during sleep returns transient CodeServer", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /900", jsonReply(`{"status_code":"IN_PROGRESS"}`))
		c := newConn(srv, func(o *Options) {
			o.ContainerPollAttempts = 10
			o.ContainerPollInterval = 500 * time.Millisecond
			o.ContainerPollTimeout = 30 * time.Millisecond
		})
		s := session{settings: Settings{Target: TargetInstagram, PageID: pageID, InstagramUserID: igID}, token: pageToken}
		_, err := c.waitForContainer(context.Background(), s, "900", true)
		if publish.ErrorCode(err) != publish.CodeServer || !publish.IsTransient(err) {
			t.Fatalf("got %v, want transient CodeServer", err)
		}
		if !strings.Contains(err.Error(), "das Video") || !strings.Contains(err.Error(), "Wartezeit") {
			t.Fatalf("unexpected German timeout message: %q", err.Error())
		}
	})

	t.Run("poll timeout during slow HTTP call returns transient CodeServer", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /900", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(500 * time.Millisecond):
				jsonReply(`{"status_code":"IN_PROGRESS"}`)(w, r)
			}
		})
		c := newConn(srv, func(o *Options) {
			o.ContainerPollAttempts = 5
			o.ContainerPollInterval = time.Millisecond
			o.ContainerPollTimeout = 30 * time.Millisecond
		})
		s := session{settings: Settings{Target: TargetInstagram, PageID: pageID, InstagramUserID: igID}, token: pageToken}
		_, err := c.waitForContainer(context.Background(), s, "900", false)
		if publish.ErrorCode(err) != publish.CodeServer || !publish.IsTransient(err) {
			t.Fatalf("got %v, want transient CodeServer", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected wrapped DeadlineExceeded, got %v", err)
		}
	})

	t.Run("sleepCtx respects pre-canceled context with zero duration", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := sleepCtx(ctx, 0); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
		if err := sleepCtx(context.Background(), 0); err != nil {
			t.Fatalf("got %v, want nil", err)
		}
	})
}

func TestWaitForContainerStatusMessagesAndRedaction(t *testing.T) {
	eaaToken := "EAAGm0PX4ZCpsBAFakeTokenValue1234567890"
	proof := appSecretProof(appSecret, pageToken)

	t.Run("video error redacts secrets and truncates long status", func(t *testing.T) {
		f, srv := newFake(t)
		longTail := strings.Repeat("x", 350)
		f.on("GET /900", jsonReply(`{"status_code":"ERROR","status":"  fail `+pageToken+` `+appSecret+` `+proof+` `+eaaToken+`\n`+longTail+`."}`))
		c := newConn(srv)
		s := session{
			settings:  Settings{Target: TargetInstagram, PageID: pageID, InstagramUserID: igID},
			token:     pageToken,
			proof:     proof,
			appSecret: appSecret,
		}
		_, err := c.waitForContainer(context.Background(), s, "900", true)
		if publish.ErrorCode(err) != publish.CodeRejected || publish.IsTransient(err) {
			t.Fatalf("got %v, want permanent CodeRejected", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "das Video") {
			t.Fatalf("expected video label in %q", msg)
		}
		for _, secret := range []string{pageToken, appSecret, proof, eaaToken} {
			if strings.Contains(msg, secret) {
				t.Fatalf("secret leaked in container error: %q", msg)
			}
		}
		if !strings.Contains(msg, publish.Redacted) || !strings.Contains(msg, "…") {
			t.Fatalf("expected redacted and truncated message, got %q", msg)
		}
	})

	t.Run("expired container has clear German message", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /900", jsonReply(`{"status_code":"EXPIRED"}`))
		c := newConn(srv)
		s := session{settings: Settings{Target: TargetInstagram, PageID: pageID, InstagramUserID: igID}, token: pageToken}
		_, err := c.waitForContainer(context.Background(), s, "900", false)
		if publish.ErrorCode(err) != publish.CodeRejected || publish.IsTransient(err) {
			t.Fatalf("got %v, want permanent CodeRejected", err)
		}
		if !strings.Contains(err.Error(), "abgelaufen") {
			t.Fatalf("expected expired German wording, got %q", err.Error())
		}
	})
}

func TestGermanMediaValidationEdgeCases(t *testing.T) {
	f, srv := newFake(t)
	c := newConn(srv)
	ctx := context.Background()
	fbAcc := account(Settings{Target: TargetPage})
	igAcc := igAccount("https://img.example/brand.jpg")

	t.Run("facebook empty media attachment", func(t *testing.T) {
		pc := publish.PostContent{Text: "Hi", Media: []publish.MediaAttachment{{Kind: "image"}}}
		issues := c.ValidateFor(ctx, fbAcc, pc)
		if len(issues) != 1 || issues[0].Code != IssueMediaInvalid || !strings.Contains(issues[0].Message, "weder Dateidaten") {
			t.Fatalf("ValidateFor = %+v", issues)
		}
		if _, err := c.Publish(ctx, fbAcc, pc, ""); publish.ErrorCode(err) != publish.CodeInvalidContent || f.count() != 0 {
			t.Fatalf("Publish err=%v calls=%d", err, f.count())
		}
	})

	t.Run("instagram empty media attachment", func(t *testing.T) {
		pc := publish.PostContent{Text: "Hi", Media: []publish.MediaAttachment{{Kind: "image"}}}
		issues := c.ValidateFor(ctx, igAcc, pc)
		if len(issues) != 1 || issues[0].Code != IssueMediaInvalid || !strings.Contains(issues[0].Message, "https-URL") {
			t.Fatalf("ValidateFor = %+v", issues)
		}
	})

	t.Run("instagram http media URL", func(t *testing.T) {
		pc := publish.PostContent{Text: "Hi", Media: []publish.MediaAttachment{{Kind: "image", Path: "http://cdn.example.com/a.jpg"}}}
		issues := c.ValidateFor(ctx, igAcc, pc)
		if len(issues) != 1 || issues[0].Code != IssueMediaInvalid || !strings.Contains(issues[0].Message, "http") || !strings.Contains(issues[0].Message, "https-URL") {
			t.Fatalf("ValidateFor = %+v", issues)
		}
	})

	t.Run("instagram local file path", func(t *testing.T) {
		pc := publish.PostContent{Text: "Hi", Media: []publish.MediaAttachment{{Kind: "video", Path: "/tmp/video.mp4"}}}
		issues := c.ValidateFor(ctx, igAcc, pc)
		if len(issues) != 1 || issues[0].Code != IssueMediaInvalid || !strings.Contains(issues[0].Message, "lokalen") || !strings.Contains(issues[0].Message, "https-URL") {
			t.Fatalf("ValidateFor = %+v", issues)
		}
	})

	t.Run("instagram missing fallback ImageURL mentions Reel and https-URL", func(t *testing.T) {
		issues := c.ValidateFor(ctx, igAccount(""), publish.PostContent{Text: "Hi"})
		if len(issues) != 1 || issues[0].Code != IssueMediaRequired || !strings.Contains(issues[0].Message, "Reel") || !strings.Contains(issues[0].Message, "https-URL") {
			t.Fatalf("ValidateFor = %+v", issues)
		}
	})
}

func TestFetchMetricsResilience(t *testing.T) {
	t.Run("missing summary and shares count stay nil", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /1111_2222", jsonReply(`{"id":"1111_2222","shares":{},"reactions":{"data":[]},"comments":{"summary":{}}}`))
		f.on("GET /1111_2222/insights", jsonReply(`{"data":[
			{"name":"post_media_view","total_value":{"value":null},"values":[{"value":55},{"value":null}]},
			{"name":"post_total_media_view_unique","values":[{"value":20},{"value":{"breakdown":1}}]},
			{"name":"","values":[{"value":99}]}
		]}`))
		m, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
		if err != nil {
			t.Fatal(err)
		}
		if m.Shares != nil || m.Likes != nil || m.Comments != nil {
			t.Fatalf("expected nil for missing counts, got shares=%v likes=%v comments=%v", m.Shares, m.Likes, m.Comments)
		}
		if m.Impressions == nil || *m.Impressions != 55 {
			t.Fatalf("impressions=%v, want 55", m.Impressions)
		}
		if m.Reach == nil || *m.Reach != 20 {
			t.Fatalf("reach=%v, want 20", m.Reach)
		}
	})

	t.Run("insights 404 keeps base metrics for page and instagram", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /1111_2222", jsonReply(`{"id":"1111_2222","reactions":{"summary":{"total_count":7}},"comments":{"summary":{"total_count":0}}}`))
		f.on("GET /1111_2222/insights", graphErr(http.StatusNotFound, `{"error":{"message":"Not found","code":100,"error_subcode":33}}`, nil))
		m, err := newConn(srv).FetchMetrics(context.Background(), account(Settings{}), "1111_2222")
		if err != nil {
			t.Fatal(err)
		}
		if m.Likes == nil || *m.Likes != 7 || m.Comments == nil || *m.Comments != 0 || m.Shares == nil || *m.Shares != 0 || m.Impressions != nil {
			t.Fatalf("page metrics=%+v", m)
		}

		f.on("GET /901", jsonReply(`{"id":"901","like_count":11}`))
		f.on("GET /901/insights", graphErr(http.StatusNotFound, `{}`, nil))
		m, err = newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
		if err != nil {
			t.Fatal(err)
		}
		if m.Likes == nil || *m.Likes != 11 || m.Comments != nil || m.Impressions != nil {
			t.Fatalf("ig metrics=%+v", m)
		}
	})

	t.Run("instagram media 404 returns CodeNotFound", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /901", graphErr(http.StatusNotFound, `{"error":{"message":"missing","code":100,"error_subcode":33}}`, nil))
		_, err := newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
		if publish.ErrorCode(err) != publish.CodeNotFound || publish.IsTransient(err) {
			t.Fatalf("got %v, want permanent CodeNotFound", err)
		}
	})

	t.Run("invalid insights JSON and blank metric names are tolerated", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("GET /901", jsonReply(`{"id":"901","like_count":3}`))
		f.on("GET /901/insights", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{not-json`))
		})
		m, err := newConn(srv).FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
		if err != nil || m.Likes == nil || *m.Likes != 3 {
			t.Fatalf("invalid json: m=%+v err=%v", m, err)
		}

		callsBefore := f.count()
		c := newConn(srv, func(o *Options) { o.InstagramMetrics = []string{"", "   "} })
		m, err = c.FetchMetrics(context.Background(), igAccount("https://img.example/a.jpg"), "901")
		if err != nil || m.Likes == nil || *m.Likes != 3 || f.count() != callsBefore+1 {
			t.Fatalf("blank metrics: m=%+v err=%v calls=%d", m, err, f.count()-callsBefore)
		}
	})
}

func TestSecretRedactionAndGraphHardening(t *testing.T) {
	eaaToken := "EAAGm0PX4ZCpsBAFakeTokenValue9876543210"

	t.Run("graph and non-graph error bodies redact JSON secrets and EAA tokens", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("POST /"+pageID+"/feed", graphErr(400,
			`{"error":{"message":"bad {\"access_token\":\"tok-in-json\",\"client_secret\":\"sec-in-json\"} `+eaaToken+` `+appSecret+`","code":100}}`, nil))
		_, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "hi"}, "")
		if err == nil {
			t.Fatal("expected error")
		}
		for _, secret := range []string{"tok-in-json", "sec-in-json", eaaToken, appSecret, pageToken} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("secret %q leaked in %q", secret, err.Error())
			}
		}

		f.on("POST /"+pageID+"/feed", graphErr(500,
			`proxy error {"pageAccessToken":"pg-secret-xyz"} `+eaaToken, nil))
		_, err = newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "hi"}, "")
		if err == nil {
			t.Fatal("expected error")
		}
		for _, secret := range []string{"pg-secret-xyz", eaaToken} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("secret %q leaked in %q", secret, err.Error())
			}
		}
	})

	t.Run("Pages redacts ClientSecret, stops on repeated cursor, omits proof without secret", func(t *testing.T) {
		f, srv := newFake(t)
		var calls atomic.Int32
		f.on("GET /me/accounts", func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if _, ok := r.Form["appsecret_proof"]; ok {
				t.Errorf("unexpected appsecret_proof without client secret")
			}
			jsonReply(`{"data":[{"id":"1","name":"A","access_token":"tok-a"}],"paging":{"cursors":{"after":"same"},"next":"https://graph.example/next"}}`)(w, r)
		})
		pages, err := newConn(srv).Pages(context.Background(), ClientConfig{ClientID: "id"}, "user-tok")
		if err != nil || len(pages) != 2 || calls.Load() != 2 {
			t.Fatalf("pages=%d calls=%d err=%v", len(pages), calls.Load(), err)
		}

		f.on("GET /me/accounts", graphErr(500, `{"error":{"message":"echo `+appSecret+`","code":2}}`, nil))
		_, err = newConn(srv).Pages(context.Background(), ClientConfig{ClientID: "id", ClientSecret: appSecret}, "user-tok")
		if err == nil || strings.Contains(err.Error(), appSecret) {
			t.Fatalf("ClientSecret leaked in Pages error: %v", err)
		}
	})

	t.Run("usageRetryAfter rejects NaN, Inf, and out-of-range values", func(t *testing.T) {
		for _, v := range []string{
			`{"estimated_time_to_regain_access": -5}`,
			`{"estimated_time_to_regain_access": 2000}`,
			`{"estimated_time_to_regain_access": 1e308}`,
			`{"estimated_time_to_regain_access": "bad"}`,
		} {
			h := http.Header{}
			h.Set("X-App-Usage", v)
			if d := usageRetryAfter(h); d != 0 {
				t.Fatalf("usage %s -> %v, want 0", v, d)
			}
		}
	})

	t.Run("doMultipart escapes quotes and newlines in filename and content type", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("POST /"+pageID+"/photos", func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Errorf("parse multipart: %v", err)
			}
			fh := r.MultipartForm.File["source"]
			if len(fh) != 1 {
				t.Errorf("expected 1 uploaded file, got %d", len(fh))
			} else {
				if ct := fh[0].Header.Get("Content-Type"); strings.ContainsAny(ct, "\r\n") || strings.Contains(ct, "X-Injected") && !strings.HasPrefix(ct, "image/pngX-Injected") {
					t.Errorf("unexpected Content-Type header: %q", ct)
				}
				if _, injected := fh[0].Header["X-Injected"]; injected {
					t.Errorf("CRLF header injection succeeded in multipart part: %v", fh[0].Header)
				}
			}
			jsonReply(`{"id":"1111_99"}`)(w, r)
		})
		res, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{
			Text: "pic",
			Media: []publish.MediaAttachment{{
				Kind:     "image",
				MIMEType: "image/png\r\nX-Injected: boom",
				Path:     "bad\"name\r\n.png",
				Data:     []byte("PNG"),
			}},
		}, "")
		if err != nil || res.ExternalID != "1111_99" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})
}

type staticTransport func(*http.Request) (*http.Response, error)

func (f staticTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type failingReadCloser struct{ data []byte }

func (f *failingReadCloser) Read(p []byte) (int, error) {
	n := copy(p, f.data)
	f.data = f.data[n:]
	return n, errors.New("stream reset")
}
func (f *failingReadCloser) Close() error { return nil }

func TestGraphTransportAndResponseEdgeCases(t *testing.T) {
	req, _ := http.NewRequest(http.MethodPost, "https://graph.example/v24.0/1/feed", nil)

	t.Run("nil response and nil body do not panic", func(t *testing.T) {
		gt := graphTransport{base: staticTransport(func(*http.Request) (*http.Response, error) { return nil, nil })}
		if resp, err := gt.RoundTrip(req); resp != nil || err != nil {
			t.Fatalf("got (%v, %v), want (nil, nil)", resp, err)
		}
		gt = graphTransport{base: staticTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}}, nil
		})}
		if resp, err := gt.RoundTrip(req); err != nil || resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("got (%v, %v), want 502", resp, err)
		}
	})

	t.Run("read error drops partial error body", func(t *testing.T) {
		gt := graphTransport{base: staticTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Header:     http.Header{"Content-Length": {"99"}},
				Body:       &failingReadCloser{data: []byte(`{"access_token":"partial-secret-leak`)},
			}, nil
		})}
		resp, err := gt.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		if len(b) != 0 {
			t.Fatalf("expected dropped body on read error, got %q", string(b))
		}
	})

	t.Run("truncated JSON secret is redacted", func(t *testing.T) {
		gt := graphTransport{base: staticTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"boom","access_token":"trunc-secret-val`)),
			}, nil
		})}
		resp, err := gt.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(b), "trunc-secret-val") || !strings.Contains(string(b), publish.Redacted) {
			t.Fatalf("truncated JSON secret not redacted: %q", string(b))
		}
	})

	t.Run("empty 429 with usage header sets Retry-After", func(t *testing.T) {
		f, srv := newFake(t)
		f.on("POST /"+pageID+"/feed", graphErr(http.StatusTooManyRequests, "", map[string]string{
			"X-App-Usage": `{"estimated_time_to_regain_access": 3}`,
		}))
		_, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "hi"}, "")
		if publish.ErrorCode(err) != publish.CodeRateLimit || !publish.IsTransient(err) {
			t.Fatalf("err=%v, want transient CodeRateLimit", err)
		}
		if d, ok := publish.RetryAfter(err); !ok || d != 3*time.Minute {
			t.Fatalf("RetryAfter=(%v, %v), want 3m", d, ok)
		}
	})

	t.Run("empty 200, truncated JSON 200, HTML 502/503, and encoded secrets", func(t *testing.T) {
		cases := []struct {
			name      string
			status    int
			hdr       map[string]string
			body      string
			wantCode  string
			transient bool
			wantWait  time.Duration
		}{
			{"empty 200", 200, nil, "", publish.CodeInvalidResponse, false, 0},
			{"truncated JSON 200", 200, nil, `{"id":"1111_22`, publish.CodeInvalidResponse, false, 0},
			{"HTML 502", 502, nil, `<html><body>Bad Gateway ` + pageToken + `</body></html>`, publish.CodeServer, true, 0},
			{"HTML 503 Retry-After", 503, map[string]string{"Retry-After": "11"}, `<html><body>Unavailable ` + pageToken + `</body></html>`, publish.CodeServer, true, 11 * time.Second},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f, srv := newFake(t)
				f.on("POST /"+pageID+"/feed", graphErr(tc.status, tc.body, tc.hdr))
				_, err := newConn(srv).Publish(context.Background(), account(Settings{}), publish.PostContent{Text: "hi"}, "")
				if publish.ErrorCode(err) != tc.wantCode || publish.IsTransient(err) != tc.transient {
					t.Fatalf("err=%v code=%s transient=%v, want code=%s transient=%v",
						err, publish.ErrorCode(err), publish.IsTransient(err), tc.wantCode, tc.transient)
				}
				if strings.Contains(err.Error(), pageToken) || strings.Contains(err.Error(), "<html>") {
					t.Fatalf("leaked sensitive or HTML content: %v", err)
				}
				if tc.wantWait > 0 {
					if d, ok := publish.RetryAfter(err); !ok || d != tc.wantWait {
						t.Fatalf("RetryAfter=(%v, %v), want %v", d, ok, tc.wantWait)
					}
				}
			})
		}

		specialSecret := "meta-sec-a+b/c=d"
		encSecret := url.QueryEscape(specialSecret)
		specialCode := "meta-code-x+y/z=1"
		encCode := url.QueryEscape(specialCode)
		f, srv := newFake(t)
		f.on("POST /oauth/access_token", graphErr(400, `{"error":{"message":"`+specialSecret+` `+encSecret+` `+specialCode+` `+encCode+`","code":100}}`, nil))
		_, err := newConn(srv).ExchangeCode(context.Background(), ClientConfig{ClientID: "cid", ClientSecret: specialSecret}, "https://zc.example/cb", specialCode)
		if err == nil {
			t.Fatal("expected error")
		}
		for _, s := range []string{specialSecret, encSecret, specialCode, encCode} {
			if strings.Contains(err.Error(), s) {
				t.Fatalf("secret %q leaked in ExchangeCode error: %v", s, err)
			}
		}
	})
}
