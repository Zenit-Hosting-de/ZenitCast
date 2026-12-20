package bluesky

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

const (
	testDID      = "did:plc:abc123"
	testHandle   = "zenit.bsky.social"
	appPassword  = "abcd-efgh-ijkl-SECRET"
	postURI      = "at://did:plc:abc123/app.bsky.feed.post/3kabc"
	errExpired   = `{"error":"ExpiredToken","message":"Token has expired"}`
	refreshStart = "refresh-0-SECRET"
)

var now = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

// jwt returns an unsigned token with the given expiry.
func jwt(id string, exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	payload, _ := json.Marshal(map[string]any{"exp": exp.Unix(), "jti": id})
	return enc([]byte(`{"alg":"ES256K"}`)) + "." + enc(payload) + ".sig"
}

// fakePDS emulates the XRPC endpoints used by the connector.
type fakePDS struct {
	t  *testing.T
	mu sync.Mutex

	access, refresh string
	sessions        int // createSession calls
	refreshes       int
	records         []map[string]any
	calls           map[string]int
	createStatus    []int // statuses returned by successive createRecord calls (0 = success)
	createdBody     createRecordInput
	blobs           int
	override        map[string]http.HandlerFunc
}

func newFakePDS(t *testing.T) *fakePDS {
	return &fakePDS{t: t, access: jwt("a0", now.Add(2*time.Hour)), refresh: refreshStart, calls: map[string]int{}, override: map[string]http.HandlerFunc{}}
}

func (f *fakePDS) issue(w http.ResponseWriter) {
	f.access = jwt(fmt.Sprintf("a%d", f.sessions+f.refreshes), now.Add(2*time.Hour))
	f.refresh = fmt.Sprintf("refresh-%d-SECRET", f.sessions+f.refreshes)
	writeJSON(w, map[string]any{"accessJwt": f.access, "refreshJwt": f.refresh, "handle": testHandle, "did": testDID, "active": true})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func xrpcError(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (f *fakePDS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	nsid := strings.TrimPrefix(r.URL.Path, "/xrpc/")
	f.calls[nsid]++
	if h, ok := f.override[nsid]; ok {
		h(w, r)
		return
	}
	auth := r.Header.Get("Authorization")
	switch nsid {
	case "com.atproto.server.createSession":
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["identifier"] != testHandle || in["password"] != appPassword {
			xrpcError(w, 401, `{"error":"AuthenticationRequired","message":"Invalid identifier or password"}`)
			return
		}
		f.sessions++
		f.issue(w)
		return
	case "com.atproto.server.refreshSession":
		if auth != "Bearer "+f.refresh {
			xrpcError(w, 400, `{"error":"ExpiredToken","message":"Token has been revoked"}`)
			return
		}
		f.refreshes++
		f.issue(w)
		return
	}
	if auth != "Bearer "+f.access {
		xrpcError(w, 400, errExpired)
		return
	}
	switch nsid {
	case "com.atproto.repo.createRecord":
		if len(f.createStatus) > 0 {
			st := f.createStatus[0]
			f.createStatus = f.createStatus[1:]
			if st != 0 {
				w.Header().Set("Retry-After", "7")
				xrpcError(w, st, `{"error":"InternalServerError"}`)
				return
			}
		}
		var in createRecordInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.t.Errorf("decode createRecord: %v", err)
		}
		f.createdBody = in
		uri := fmt.Sprintf("at://%s/app.bsky.feed.post/3k%d", in.Repo, len(f.records))
		f.records = append([]map[string]any{{"uri": uri, "cid": "bafy", "value": in.Record}}, f.records...)
		writeJSON(w, map[string]string{"uri": uri, "cid": "bafy"})
	case "com.atproto.repo.listRecords":
		if r.URL.Query().Get("repo") != testDID || r.URL.Query().Get("collection") != PostCollection {
			f.t.Errorf("listRecords query %v", r.URL.Query())
		}
		writeJSON(w, map[string]any{"records": f.records})
	case "com.atproto.repo.uploadBlob":
		f.blobs++
		if r.Header.Get("Content-Type") != "image/png" {
			f.t.Errorf("blob content type %q", r.Header.Get("Content-Type"))
		}
		writeJSON(w, map[string]any{"blob": map[string]any{"$type": "blob", "ref": map[string]string{"$link": "bafkblob"}, "mimeType": "image/png", "size": 4}})
	case "app.bsky.feed.getPosts":
		if r.URL.Query().Get("uris") != postURI {
			writeJSON(w, map[string]any{"posts": []any{}})
			return
		}
		writeJSON(w, map[string]any{"posts": []any{map[string]any{"uri": postURI, "likeCount": 5, "repostCount": 2, "replyCount": 1, "quoteCount": 3}}})
	case "com.atproto.server.getSession":
		writeJSON(w, map[string]any{"handle": testHandle, "did": testDID})
	default:
		xrpcError(w, 501, `{"error":"MethodNotImplemented"}`)
	}
}

type setupOpts struct {
	creds    *Credentials
	settings *Settings
	opts     Options
}

func setup(t *testing.T, so setupOpts) (*Connector, publish.Account, *fakePDS, string) {
	t.Helper()
	pds := newFakePDS(t)
	srv := httptest.NewServer(pds)
	t.Cleanup(srv.Close)
	st := Settings{Languages: []string{"de"}}
	if so.settings != nil {
		st = *so.settings
	}
	st.ServiceURL = srv.URL + "/"
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: pds.access, RefreshJwt: pds.refresh, DID: testDID, Handle: testHandle}
	if so.creds != nil {
		creds = *so.creds
	}
	stJSON, _ := json.Marshal(st)
	credJSON, _ := json.Marshal(creds)
	o := so.opts
	o.AllowInsecureHTTP = true
	if o.Now == nil {
		o.Now = func() time.Time { return now }
	}
	acc := publish.Account{ID: uuid.New(), Platform: "bluesky", Settings: stJSON, Credentials: credJSON}
	return New(o), acc, pds, srv.URL
}

func noLeak(t *testing.T, err error, secrets ...string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, s := range append(secrets, appPassword, refreshStart) {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("secret leaked in %q", err)
		}
	}
}

func TestPublishSuccess(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	pc := publish.PostContent{Text: "Neuer Artikel 🚀", LinkURL: "https://example.com/blog/2026/12/a-long-article?utm_source=zc", Hashtags: []string{"news", "go"}}
	res, err := c.Publish(context.Background(), acc, pc, "pub-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.ExternalID != "at://did:plc:abc123/app.bsky.feed.post/3k0" || res.URL != "https://bsky.app/profile/zenit.bsky.social/post/3k0" {
		t.Fatalf("res %+v", res)
	}
	in := pds.createdBody
	rec := in.Record
	if in.Repo != testDID || in.Collection != PostCollection || rec.Type != PostCollection {
		t.Fatalf("input %+v", in)
	}
	wantText := "Neuer Artikel 🚀\n\nexample.com/blog/2026/12/a-...\n\n#news #go"
	if rec.Text != wantText || rec.CreatedAt != "2026-12-07T10:00:00.000Z" || len(rec.Langs) != 1 || rec.Langs[0] != "de" {
		t.Fatalf("record %+v", rec)
	}
	if len(rec.Facets) != 3 || rec.Facets[0].Features[0].URI != pc.LinkURL || rec.Text[rec.Facets[0].Index.ByteStart:rec.Facets[0].Index.ByteEnd] != "example.com/blog/2026/12/a-..." {
		t.Fatalf("facets %+v", rec.Facets)
	}
	if rec.Facets[1].Features[0].Tag != "news" || rec.Facets[2].Features[0].Tag != "go" {
		t.Fatalf("tags %+v", rec.Facets)
	}
	if rec.Embed == nil || rec.Embed.Type != "app.bsky.embed.external" || rec.Embed.External.URI != pc.LinkURL || rec.Embed.External.Title != "example.com" {
		t.Fatalf("embed %+v", rec.Embed)
	}
	if pds.sessions != 0 || pds.refreshes != 0 {
		t.Fatalf("unexpected login: sessions=%d refreshes=%d", pds.sessions, pds.refreshes)
	}
	if c.Render(pc) != wantText {
		t.Fatalf("render %q", c.Render(pc))
	}
}

type fakePreviewer struct{ card LinkCard }

func (p fakePreviewer) Preview(context.Context, string) (LinkCard, error) { return p.card, nil }

func TestPublishLinkCardWithPreviewAndThumb(t *testing.T) {
	prev := fakePreviewer{LinkCard{Title: "Titel", Description: "Beschreibung", Thumb: []byte("\x89PNG"), ThumbMIME: "image/png"}}
	c, acc, pds, _ := setup(t, setupOpts{opts: Options{Previewer: prev}})
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Lies https://ex.com/a jetzt"}, ""); err != nil {
		t.Fatal(err)
	}
	ext := pds.createdBody.Record.Embed.External
	if ext.URI != "https://ex.com/a" || ext.Title != "Titel" || ext.Description != "Beschreibung" || !strings.Contains(string(ext.Thumb), "bafkblob") || pds.blobs != 1 {
		t.Fatalf("external %+v blobs=%d", ext, pds.blobs)
	}
}

func TestPublishWithoutLinkHasNoEmbed(t *testing.T) {
	off := false
	c, acc, pds, _ := setup(t, setupOpts{})
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "Hallo #welt"}, ""); err != nil {
		t.Fatal(err)
	}
	if pds.createdBody.Record.Embed != nil || len(pds.createdBody.Record.Facets) != 1 {
		t.Fatalf("record %+v", pds.createdBody.Record)
	}
	// Disabled link cards and shortening.
	c, acc, pds, _ = setup(t, setupOpts{settings: &Settings{LinkCard: &off, ShortenLinks: &off}})
	long := "https://example.com/" + strings.Repeat("x", 40)
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "a", LinkURL: long}, ""); err != nil {
		t.Fatal(err)
	}
	if rec := pds.createdBody.Record; rec.Embed != nil || rec.Text != "a\n\n"+long {
		t.Fatalf("record %+v", rec)
	}
}

func TestPublishErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		header    map[string]string
		body      string
		transient bool
		code      string
		retry     time.Duration
	}{
		{"400 invalid record", 400, nil, `{"error":"InvalidRequest","message":"Invalid app.bsky.feed.post record"}`, false, publish.CodeRejected, 0},
		{"403", 403, nil, `{"error":"AccountTakedown"}`, false, publish.CodeAuth, 0},
		{"413", 413, nil, `{"error":"PayloadTooLarge"}`, false, publish.CodeRejected, 0},
		{"429 Retry-After", 429, map[string]string{"Retry-After": "30"}, `{"error":"RateLimitExceeded"}`, true, publish.CodeRateLimit, 30 * time.Second},
		{"429 RateLimit-Reset", 429, map[string]string{"RateLimit-Reset": strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)}, `{"error":"RateLimitExceeded"}`, true, publish.CodeRateLimit, time.Hour},
		{"500", 500, nil, `{"error":"InternalServerError"}`, true, publish.CodeServer, 0},
		{"502", 502, nil, `<html>bad gateway</html>`, true, publish.CodeServer, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, acc, pds, _ := setup(t, setupOpts{})
			pds.mu.Lock()
			pds.override["com.atproto.repo.createRecord"] = func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				xrpcError(w, tt.status, tt.body)
			}
			access := pds.access
			pds.mu.Unlock()
			_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "k")
			if err == nil || publish.IsTransient(err) != tt.transient || publish.ErrorCode(err) != tt.code {
				t.Fatalf("got %v transient=%v code=%s", err, publish.IsTransient(err), publish.ErrorCode(err))
			}
			if tt.retry > 0 {
				d, ok := publish.RetryAfter(err)
				if !ok || d < tt.retry-5*time.Second || d > tt.retry {
					t.Fatalf("retry after %v", d)
				}
			}
			noLeak(t, err, access)
		})
	}
}

func TestPublishRefreshesExpiredToken(t *testing.T) {
	var persisted []Credentials
	var mu sync.Mutex
	opts := Options{OnSessionUpdate: func(_ context.Context, _ uuid.UUID, blob json.RawMessage) {
		var cr Credentials
		_ = json.Unmarshal(blob, &cr)
		mu.Lock()
		persisted = append(persisted, cr)
		mu.Unlock()
	}}
	c, acc, pds, _ := setup(t, setupOpts{opts: opts})
	pds.mu.Lock()
	pds.access = jwt("rotated-on-server", now.Add(time.Hour)) // stored token now rejected with ExpiredToken
	pds.mu.Unlock()
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "k1"); err != nil {
		t.Fatal(err)
	}
	pds.mu.Lock()
	refreshes, sessions, createCalls, access, refresh := pds.refreshes, pds.sessions, pds.calls["com.atproto.repo.createRecord"], pds.access, pds.refresh
	pds.mu.Unlock()
	if refreshes != 1 || sessions != 0 || createCalls != 2 {
		t.Fatalf("refreshes=%d sessions=%d createCalls=%d", refreshes, sessions, createCalls)
	}
	mu.Lock()
	gotPersisted := append([]Credentials(nil), persisted...)
	mu.Unlock()
	if len(gotPersisted) != 1 || gotPersisted[0].AccessJwt != access || gotPersisted[0].RefreshJwt != refresh || gotPersisted[0].AppPassword != appPassword {
		t.Fatalf("persisted %+v", gotPersisted)
	}
	// The cached session is reused for the next call without another refresh.
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "y"}, "k2"); err != nil {
		t.Fatal(err)
	}
	pds.mu.Lock()
	refreshes = pds.refreshes
	pds.mu.Unlock()
	if refreshes != 1 {
		t.Fatalf("refreshes=%d", refreshes)
	}
}

func TestProactiveRefreshOfExpiringToken(t *testing.T) {
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: jwt("old", now.Add(30*time.Second)), RefreshJwt: refreshStart, DID: testDID}
	c, acc, pds, _ := setup(t, setupOpts{creds: &creds})
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, ""); err != nil {
		t.Fatal(err)
	}
	if pds.refreshes != 1 || pds.calls["com.atproto.repo.createRecord"] != 1 {
		t.Fatalf("refreshes=%d calls=%v", pds.refreshes, pds.calls)
	}
}

func TestRefreshFailureFallsBackToLogin(t *testing.T) {
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword, AccessJwt: "stale", RefreshJwt: "revoked-refresh", DID: testDID}
	c, acc, pds, _ := setup(t, setupOpts{creds: &creds})
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, ""); err != nil {
		t.Fatal(err)
	}
	if pds.refreshes != 0 || pds.sessions != 1 || pds.calls["com.atproto.server.refreshSession"] != 1 {
		t.Fatalf("refreshes=%d sessions=%d calls=%v", pds.refreshes, pds.sessions, pds.calls)
	}
}

func TestLoginOnlyCredentials(t *testing.T) {
	creds := Credentials{Identifier: testHandle, AppPassword: appPassword}
	c, acc, pds, _ := setup(t, setupOpts{creds: &creds})
	res, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if pds.sessions != 1 || pds.createdBody.Repo != testDID || !strings.Contains(res.URL, "/profile/"+testHandle+"/") {
		t.Fatalf("sessions=%d res=%+v", pds.sessions, res)
	}
}

func TestExpiredSessionWithoutPassword(t *testing.T) {
	creds := Credentials{AccessJwt: "stale", RefreshJwt: "revoked", DID: testDID}
	c, acc, _, _ := setup(t, setupOpts{creds: &creds})
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "")
	if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
}

func TestWrongAppPassword(t *testing.T) {
	creds := Credentials{Identifier: testHandle, AppPassword: "wrong-password-SECRET"}
	c, acc, _, _ := setup(t, setupOpts{creds: &creds})
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "")
	if publish.ErrorCode(err) != publish.CodeAuth || publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
	noLeak(t, err, "wrong-password-SECRET")
}

func TestOAuthAuthTypeNotYetSupported(t *testing.T) {
	creds := Credentials{AuthType: AuthTypeOAuth, RefreshJwt: "x"}
	c, acc, _, _ := setup(t, setupOpts{creds: &creds})
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "x"}, "")
	if publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("got %v", err)
	}
}

func TestIdempotentRetryAfterLostResponse(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	// The first attempt creates the record, but the client sees a 502.
	pds.mu.Lock()
	pds.override["com.atproto.repo.createRecord"] = func(w http.ResponseWriter, r *http.Request) {
		var in createRecordInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		pds.records = append(pds.records, map[string]any{"uri": postURI, "cid": "bafy", "value": in.Record})
		xrpcError(w, 502, "")
	}
	pds.mu.Unlock()
	pc := publish.PostContent{Text: "einmalig"}
	if _, err := c.Publish(context.Background(), acc, pc, "same"); !publish.IsTransient(err) {
		t.Fatalf("first attempt: %v", err)
	}
	pds.mu.Lock()
	delete(pds.override, "com.atproto.repo.createRecord")
	pds.mu.Unlock()
	res, err := c.Publish(context.Background(), acc, pc, "same")
	if err != nil {
		t.Fatal(err)
	}
	pds.mu.Lock()
	recLen, listCalls := len(pds.records), pds.calls["com.atproto.repo.listRecords"]
	pds.mu.Unlock()
	if res.ExternalID != postURI || recLen != 1 || listCalls != 1 {
		t.Fatalf("res=%+v records=%d listCalls=%d", res, recLen, listCalls)
	}
	// A transient failure before the record existed: the retry posts once.
	pds.mu.Lock()
	pds.createStatus = []int{503}
	pds.mu.Unlock()
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "zwei"}, "other"); !publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "zwei"}, "other"); err != nil {
		t.Fatal(err)
	}
	pds.mu.Lock()
	recLen = len(pds.records)
	pds.mu.Unlock()
	if recLen != 2 {
		t.Fatalf("records=%d", recLen)
	}
}

// A retry after backoff whose earlier attempt created nothing must not
// reuse the earlier createdAt: the post would appear backdated.
func TestRetryWithoutRecordUsesFreshCreatedAt(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	clock := now
	c.now = func() time.Time { return clock }
	pds.createStatus = []int{429}
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "später"}, "k"); !publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
	clock = now.Add(time.Hour)
	if _, err := c.Publish(context.Background(), acc, publish.PostContent{Text: "später"}, "k"); err != nil {
		t.Fatal(err)
	}
	pds.mu.Lock()
	gotCreatedAt := pds.createdBody.Record.CreatedAt
	recLen := len(pds.records)
	pds.mu.Unlock()
	if got, want := gotCreatedAt, "2026-12-07T11:00:00.000Z"; got != want || recLen != 1 {
		t.Fatalf("createdAt %s, want %s (records %d)", got, want, recLen)
	}
}

// An account that disables link shortening posts links in full, so
// validation for that account must count them in full too.
func TestValidateForShortenLinksOff(t *testing.T) {
	c := New(Options{})
	pc := publish.PostContent{Text: strings.Repeat("a", 260), LinkURL: "https://example.com/" + strings.Repeat("x", 200)}
	off := false
	settings, _ := json.Marshal(Settings{ShortenLinks: &off})
	acc := publish.Account{Platform: c.Platform(), Settings: settings}
	is := publish.ValidateFor(context.Background(), c, &acc, pc)
	if len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("issues %v", is)
	}
	if is := publish.ValidateFor(context.Background(), c, &publish.Account{Platform: c.Platform()}, pc); len(is) != 0 {
		t.Fatalf("default issues %v", is)
	}
}

func TestValidate(t *testing.T) {
	c := New(Options{})
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("a", 300)}); len(is) != 0 {
		t.Fatalf("issues %v", is)
	}
	is := c.Validate(publish.PostContent{Text: strings.Repeat("a", 301)})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong || !strings.Contains(is[0].Message, "um 1 Zeichen") {
		t.Fatalf("issues %v", is)
	}
	// 300 emoji family sequences are 300 graphemes even though they are many runes.
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("👍🏽", 300)}); len(is) != 0 {
		t.Fatalf("emoji issues %v", is)
	}
	// Grapheme-short but over 3000 bytes.
	is = c.Validate(publish.PostContent{Text: strings.Repeat("👨‍👩‍👧‍👦", 150)})
	if len(is) != 1 || is[0].Code != publish.IssueTooLong {
		t.Fatalf("byte issues %v", is)
	}
	// Long links count shortened: 260 + 2 + 30 ≤ 300.
	if is := c.Validate(publish.PostContent{Text: strings.Repeat("a", 260), LinkURL: "https://example.com/" + strings.Repeat("x", 200)}); len(is) != 0 {
		t.Fatalf("link issues %v", is)
	}
	is = c.Validate(publish.PostContent{Text: "a", LinkURL: "javascript:alert(1)"})
	if len(is) != 1 || is[0].Code != publish.IssueLink {
		t.Fatalf("issues %v", is)
	}
	if is := c.Validate(publish.PostContent{Text: "  "}); len(is) != 1 || is[0].Code != publish.IssueEmpty {
		t.Fatalf("issues %v", is)
	}
}

func TestPublishTooLongIsRejectedLocally(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	_, err := c.Publish(context.Background(), acc, publish.PostContent{Text: strings.Repeat("ä", 301)}, "k")
	if publish.ErrorCode(err) != publish.CodeInvalidContent || len(pds.calls) != 0 {
		t.Fatalf("err=%v calls=%v", err, pds.calls)
	}
}

func TestFetchMetrics(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	m, err := c.FetchMetrics(context.Background(), acc, postURI)
	if err != nil {
		t.Fatal(err)
	}
	if *m.Likes != 5 || *m.Shares != 5 || *m.Comments != 1 || m.Impressions != nil {
		t.Fatalf("metrics %+v", m)
	}
	var raw map[string]int64
	_ = json.Unmarshal(m.Raw, &raw)
	if raw["quoteCount"] != 3 || raw["repostCount"] != 2 || raw["likeCount"] != 5 || raw["replyCount"] != 1 {
		t.Fatalf("raw %s", m.Raw)
	}
	if _, err := c.FetchMetrics(context.Background(), acc, "at://did:plc:abc123/app.bsky.feed.post/gone"); publish.ErrorCode(err) != publish.CodeNotFound {
		t.Fatalf("got %v", err)
	}
	for _, bad := range []string{"", "3kabc", "at://did/app.bsky.feed.like/x", "at://did/app.bsky.feed.post/x?y"} {
		if _, err := c.FetchMetrics(context.Background(), acc, bad); publish.ErrorCode(err) != publish.CodeNotFound {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if pds.calls["app.bsky.feed.getPosts"] != 2 {
		t.Fatalf("calls %v", pds.calls)
	}
}

func TestFetchMetricsRefreshAndErrors(t *testing.T) {
	c, acc, pds, _ := setup(t, setupOpts{})
	pds.mu.Lock()
	pds.access = jwt("rotated", now.Add(time.Hour))
	pds.mu.Unlock()
	_, err := c.FetchMetrics(context.Background(), acc, postURI)
	pds.mu.Lock()
	refreshes := pds.refreshes
	pds.mu.Unlock()
	if err != nil || refreshes != 1 {
		t.Fatalf("err=%v refreshes=%d", err, refreshes)
	}
	pds.mu.Lock()
	pds.override["app.bsky.feed.getPosts"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "12")
		xrpcError(w, 429, `{"error":"RateLimitExceeded"}`)
	}
	pds.mu.Unlock()
	_, err = c.FetchMetrics(context.Background(), acc, postURI)
	if d, ok := publish.RetryAfter(err); !ok || d != 12*time.Second || publish.ErrorCode(err) != publish.CodeRateLimit {
		t.Fatalf("got %v", err)
	}
}

func TestFetchMetricsFromPublicAppView(t *testing.T) {
	var gotAuth atomic.Value
	gotAuth.Store("")
	appView := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store(r.Header.Get("Authorization"))
		if r.URL.Path != "/xrpc/app.bsky.feed.getPosts" {
			t.Errorf("path %s", r.URL.Path)
		}
		writeJSON(w, map[string]any{"posts": []any{map[string]any{"uri": postURI, "likeCount": 9}}})
	}))
	defer appView.Close()
	c, acc, pds, _ := setup(t, setupOpts{settings: &Settings{AppViewURL: appView.URL}})
	m, err := c.FetchMetrics(context.Background(), acc, postURI)
	pds.mu.Lock()
	callCount := len(pds.calls)
	pds.mu.Unlock()
	if err != nil || *m.Likes != 9 || gotAuth.Load() != "" || callCount != 0 {
		t.Fatalf("m=%+v err=%v auth=%q calls=%d", m, err, gotAuth.Load(), callCount)
	}
}

func TestConnectAndTestConnection(t *testing.T) {
	c, _, pds, base := setup(t, setupOpts{})
	settings, _ := json.Marshal(Settings{ServiceURL: base, Languages: []string{"de", "en"}})
	res, err := c.Connect(context.Background(), settings, " @"+testHandle+" ", appPassword)
	if err != nil {
		t.Fatal(err)
	}
	var creds Credentials
	_ = json.Unmarshal(res.Credentials, &creds)
	var st Settings
	_ = json.Unmarshal(res.Settings, &st)
	if creds.AuthType != AuthTypeAppPassword || creds.Identifier != testHandle || creds.AccessJwt != pds.access || creds.RefreshJwt != pds.refresh || creds.DID != testDID {
		t.Fatalf("creds %+v", creds)
	}
	if st.ServiceURL != base || st.DID != testDID || st.Handle != testHandle || len(st.Languages) != 2 || res.DisplayName != "@"+testHandle || res.ExpiresAt != nil {
		t.Fatalf("res %+v st %+v", res, st)
	}
	if strings.Contains(string(res.Settings), appPassword) {
		t.Fatal("app password in settings")
	}
	acc := publish.Account{ID: uuid.New(), Settings: res.Settings, Credentials: res.Credentials}
	msg, err := c.TestConnection(context.Background(), acc)
	if err != nil || msg != "Verbunden als @"+testHandle {
		t.Fatalf("msg=%q err=%v", msg, err)
	}

	_, err = c.Connect(context.Background(), settings, testHandle, "wrong-SECRET")
	if publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("got %v", err)
	}
	noLeak(t, err, "wrong-SECRET")
	if _, err := c.Connect(context.Background(), settings, "", ""); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("got %v", err)
	}
}

func TestConnectTwoFactorAndInactive(t *testing.T) {
	c, _, pds, base := setup(t, setupOpts{})
	settings, _ := json.Marshal(Settings{ServiceURL: base})
	pds.mu.Lock()
	pds.override["com.atproto.server.createSession"] = func(w http.ResponseWriter, r *http.Request) {
		xrpcError(w, 401, `{"error":"AuthFactorTokenRequired","message":"A sign in code has been sent to your email address"}`)
	}
	pds.mu.Unlock()
	_, err := c.Connect(context.Background(), settings, testHandle, "main-password")
	if publish.ErrorCode(err) != publish.CodeAuth || !strings.Contains(err.Error(), "App-Passwort") {
		t.Fatalf("got %v", err)
	}
	pds.mu.Lock()
	pds.override["com.atproto.server.createSession"] = func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"accessJwt": "a", "refreshJwt": "r", "did": testDID, "handle": testHandle, "active": false, "status": "suspended"})
	}
	pds.mu.Unlock()
	_, err = c.Connect(context.Background(), settings, testHandle, appPassword)
	if publish.ErrorCode(err) != publish.CodeAuth || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("got %v", err)
	}
}

func TestNormalizeServiceURL(t *testing.T) {
	tests := map[string]string{
		"":                              DefaultService,
		"bsky.social":                   "https://bsky.social",
		"https://PDS.Example/":          "https://pds.example",
		"https://pds.example:8443/xrpc": "https://pds.example:8443",
	}
	for in, want := range tests {
		got, err := NormalizeServiceURL(in, DefaultService, false)
		if err != nil || got != want {
			t.Errorf("%q: got %q %v", in, got, err)
		}
	}
	for _, in := range []string{"http://pds.example", "ftp://x", "https://u:p@host", "https://h/?q=1", "https://h/#frag"} {
		if _, err := NormalizeServiceURL(in, DefaultService, false); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestParseURIAndJWT(t *testing.T) {
	repo, coll, rkey, ok := ParseURI(postURI)
	if !ok || repo != testDID || coll != PostCollection || rkey != "3kabc" {
		t.Fatalf("%v %v %v %v", repo, coll, rkey, ok)
	}
	exp, ok := jwtExpiry(jwt("x", now))
	if !ok || !exp.Equal(now) {
		t.Fatalf("exp %v %v", exp, ok)
	}
	if _, ok := jwtExpiry("not-a-jwt"); ok {
		t.Fatal("parsed garbage")
	}
}

func TestCapabilities(t *testing.T) {
	c := New(Options{})
	caps := c.Capabilities()
	if c.Platform() != "bluesky" || caps.MaxLength != 300 || !caps.Metrics || caps.OAuth || caps.Auth != AuthAppPassword {
		t.Fatalf("caps %+v", caps)
	}
}

// attemptStore emulates the publication row's attempt state.
type attemptStore struct {
	state json.RawMessage
	saves int
}

func (s *attemptStore) ctx(number int) context.Context {
	return publish.WithAttempt(context.Background(), publish.Attempt{Number: number, State: s.state,
		SaveState: func(_ context.Context, st json.RawMessage) error {
			s.state, s.saves = append(json.RawMessage(nil), st...), s.saves+1
			return nil
		}})
}

// The createdAt of an attempt is persisted through publish.Attempt, so a
// retry on another instance (or after a restart) still finds the record a
// lost response created instead of posting it twice.
func TestRetryOnAnotherInstanceFindsRecord(t *testing.T) {
	c1, acc, pds, _ := setup(t, setupOpts{})
	pds.mu.Lock()
	pds.override["com.atproto.repo.createRecord"] = func(w http.ResponseWriter, r *http.Request) {
		var in createRecordInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		pds.records = append(pds.records, map[string]any{"uri": postURI, "cid": "bafy", "value": in.Record})
		xrpcError(w, 502, "")
	}
	pds.mu.Unlock()
	var st attemptStore
	pc := publish.PostContent{Text: "einmalig"}
	if _, err := c1.Publish(st.ctx(1), acc, pc, "same"); !publish.IsTransient(err) {
		t.Fatalf("first attempt: %v", err)
	}
	if st.saves != 1 {
		t.Fatalf("attempt state saved %d times", st.saves)
	}
	pds.mu.Lock()
	delete(pds.override, "com.atproto.repo.createRecord")
	pds.mu.Unlock()

	c2 := New(Options{AllowInsecureHTTP: true, Now: func() time.Time { return now.Add(time.Hour) }})
	res, err := c2.Publish(st.ctx(2), acc, pc, "same")
	if err != nil {
		t.Fatal(err)
	}
	pds.mu.Lock()
	recLen := len(pds.records)
	pds.mu.Unlock()
	if res.ExternalID != postURI || recLen != 1 {
		t.Fatalf("res=%+v records=%d", res, recLen)
	}
}

// A retry whose earlier attempt created nothing posts with a fresh
// createdAt and persists it for the next retry, on any instance.
func TestRetryPersistsFreshCreatedAt(t *testing.T) {
	c1, acc, pds, _ := setup(t, setupOpts{})
	var st attemptStore
	pc := publish.PostContent{Text: "später"}
	pds.mu.Lock()
	pds.createStatus = []int{429}
	pds.mu.Unlock()
	if _, err := c1.Publish(st.ctx(1), acc, pc, "k"); !publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
	// Second attempt on another instance: nothing found, a fresh createdAt
	// is saved before the record is created (the response is lost).
	c2 := New(Options{AllowInsecureHTTP: true, Now: func() time.Time { return now.Add(time.Hour) }})
	pds.mu.Lock()
	pds.override["com.atproto.repo.createRecord"] = func(w http.ResponseWriter, r *http.Request) {
		var in createRecordInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		pds.records = append(pds.records, map[string]any{"uri": postURI, "cid": "bafy", "value": in.Record})
		xrpcError(w, 502, "")
	}
	pds.mu.Unlock()
	if _, err := c2.Publish(st.ctx(2), acc, pc, "k"); !publish.IsTransient(err) {
		t.Fatalf("got %v", err)
	}
	pds.mu.Lock()
	delete(pds.override, "com.atproto.repo.createRecord")
	got := pds.records[0]["value"].(Post).CreatedAt
	pds.mu.Unlock()
	if got != "2026-12-07T11:00:00.000Z" {
		t.Fatalf("createdAt %s", got)
	}
	c3 := New(Options{AllowInsecureHTTP: true, Now: func() time.Time { return now.Add(2 * time.Hour) }})
	res, err := c3.Publish(st.ctx(3), acc, pc, "k")
	pds.mu.Lock()
	recLen := len(pds.records)
	pds.mu.Unlock()
	if err != nil || res.ExternalID != postURI || recLen != 1 {
		t.Fatalf("res=%+v err=%v records=%d", res, err, recLen)
	}
}

func TestResultEscapesPathAndConnectValidatesAppViewURL(t *testing.T) {
	c := New(Options{WebURL: "https://bsky.app"})
	st := &authState{creds: Credentials{Handle: "alice/evil?x=1", DID: testDID}}
	res := c.result(st, recordRef{URI: "at://did:plc:abc123/app.bsky.feed.post/rk?y=2"})
	// Note ParseURI rejects '?' in URI; test valid rkey with special actor and valid URI.
	if res.URL != "" {
		t.Fatalf("unexpected URL for invalid URI: %q", res.URL)
	}
	res = c.result(st, recordRef{URI: postURI})
	want := "https://bsky.app/profile/alice%2Fevil%3Fx=1/post/3kabc"
	if res.URL != want {
		t.Fatalf("res.URL = %q, want %q", res.URL, want)
	}

	// Connect rejects invalid non-empty AppViewURL.
	conn, _, _, base := setup(t, setupOpts{})
	badSettings, _ := json.Marshal(Settings{ServiceURL: base, AppViewURL: "ftp://invalid.example"})
	if _, err := conn.Connect(context.Background(), badSettings, testHandle, appPassword); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("expected CodeInvalidAccount for bad AppViewURL, got %v", err)
	}
}
