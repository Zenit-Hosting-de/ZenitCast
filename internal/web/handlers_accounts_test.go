package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/bluesky"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// fakePDS answers com.atproto.server.createSession for one app password.
func fakePDS(t *testing.T) *httptest.Server {
	t.Helper()
	pds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/xrpc/com.atproto.server.createSession" {
			http.NotFound(w, r)
			return
		}
		var in struct{ Identifier, Password string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		if in.Identifier != "zenit.bsky.social" || in.Password != "abcd-efgh-ijkl-mnop" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"AuthenticationRequired","message":"Invalid identifier or password"}`))
			return
		}
		_, _ = w.Write([]byte(`{"accessJwt":"access-jwt-secret","refreshJwt":"refresh-jwt-secret",` +
			`"handle":"zenit.bsky.social","did":"did:plc:abc123"}`))
	}))
	t.Cleanup(pds.Close)
	return pds
}

func TestBlueskyAppPasswordAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	pds := fakePDS(t)
	if err := e.srv.opts.Registry.Register(bluesky.New(bluesky.Options{AllowInsecureHTTP: true})); err != nil {
		t.Fatal(err)
	}

	// The platform list reports the connection kind.
	var platforms []publish.PlatformInfo
	_, raw, _ := e.req("GET", "/api/platforms", nil, false)
	_ = json.Unmarshal(raw, &platforms)
	found := false
	for _, p := range platforms {
		if p.ID == domain.PlatformBluesky {
			found = p.Auth == publish.AuthAppPassword && p.Capabilities.Auth == publish.AuthAppPassword
		}
	}
	if !found {
		t.Fatalf("bluesky auth not reported: %s", raw)
	}

	create := func(body map[string]any) (int, []byte) {
		c, raw, _ := e.req("POST", "/api/accounts", body, true)
		return c, raw
	}
	// Missing app password.
	c, raw := create(map[string]any{"platform": "bluesky", "settings": map[string]string{"service": pds.URL},
		"credentials": map[string]string{"identifier": "zenit.bsky.social"}})
	if c != 422 || !bytes.Contains(raw, []byte("credentials.appPassword")) {
		t.Fatalf("missing password: %d %s", c, raw)
	}
	// Wrong app password: verified against the server, nothing stored.
	c, raw = create(map[string]any{"platform": "bluesky", "settings": map[string]string{"service": pds.URL},
		"credentials": map[string]string{"identifier": "@zenit.bsky.social", "appPassword": "wrong-pass-word-0000"}})
	if c != 422 || !bytes.Contains(raw, []byte("connect_failed")) || bytes.Contains(raw, []byte("wrong-pass")) {
		t.Fatalf("wrong password: %d %s", c, raw)
	}
	if list, _ := e.st.ListPlatformAccounts(ctx, "bluesky"); len(list) != 0 {
		t.Fatalf("account stored after failed login: %+v", list)
	}

	// Success: "service" is accepted as alias of serviceUrl, the display
	// name defaults to the handle, secrets are neither returned nor stored
	// in plaintext.
	c, raw = create(map[string]any{"platform": "bluesky", "settings": map[string]string{"service": pds.URL},
		"credentials": map[string]string{"identifier": "@zenit.bsky.social", "appPassword": "abcd-efgh-ijkl-mnop"}})
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	for _, secret := range []string{"abcd-efgh", "access-jwt-secret", "refresh-jwt-secret", "credentials"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("response leaks %q: %s", secret, raw)
		}
	}
	var acc domain.PlatformAccount
	_ = json.Unmarshal(raw, &acc)
	if acc.DisplayName != "@zenit.bsky.social" || acc.Status != AccountConnected {
		t.Fatalf("account: %+v", acc)
	}
	var st bluesky.Settings
	if err := json.Unmarshal(acc.Settings, &st); err != nil || st.ServiceURL != pds.URL || st.DID != "did:plc:abc123" {
		t.Fatalf("settings: %s", acc.Settings)
	}
	stored, err := e.st.GetPlatformAccount(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"abcd-efgh", "access-jwt-secret", "refresh-jwt-secret"} {
		if bytes.Contains(stored.CredentialsEnc, []byte(secret)) {
			t.Fatalf("%q stored in plaintext", secret)
		}
	}
	pa, err := e.vault.ResolveAccount(ctx, "bluesky", &acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	var creds bluesky.Credentials
	if err := json.Unmarshal(pa.Credentials, &creds); err != nil || creds.RefreshJwt != "refresh-jwt-secret" ||
		creds.AppPassword != "abcd-efgh-ijkl-mnop" || creds.Identifier != "zenit.bsky.social" {
		t.Fatalf("stored credentials: %+v", creds)
	}
	_, raw, _ = e.req("GET", "/api/accounts", nil, false)
	if bytes.Contains(raw, []byte("jwt")) || bytes.Contains(raw, []byte("abcd-efgh")) {
		t.Fatalf("account list leaks credentials: %s", raw)
	}
}

// perAccount takes its length limit from the account setting maxLength.
type perAccount struct{ *publishtest.Fake }

func (p perAccount) CapabilitiesFor(_ context.Context, acc publish.Account) publish.Capabilities {
	caps := p.Capabilities()
	var st struct {
		MaxLength int `json:"maxLength"`
	}
	if acc.DecodeSettings(&st) == nil && st.MaxLength > 0 {
		caps.MaxLength = st.MaxLength
	}
	return caps
}

func (p perAccount) ValidateFor(ctx context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	return publish.ValidateLength(pc.Render(), p.CapabilitiesFor(ctx, acc))
}

func TestPlatformsForAccount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conn := perAccount{publishtest.New("toot")}
	conn.Caps = publish.Capabilities{DisplayName: "Toot", MaxLength: 500, Auth: publish.AuthWebhook}
	if err := e.srv.opts.Registry.Register(conn); err != nil {
		t.Fatal(err)
	}
	acc := &domain.PlatformAccount{Platform: "toot", DisplayName: "Groß", Settings: json.RawMessage(`{"maxLength":5000}`)}
	if err := e.vault.CreateAccount(ctx, acc, json.RawMessage(`{"token":"x"}`)); err != nil {
		t.Fatal(err)
	}
	limit := func(query string) (int, int) {
		c, raw, _ := e.req("GET", "/api/platforms"+query, nil, false)
		var list []publish.PlatformInfo
		_ = json.Unmarshal(raw, &list)
		for _, p := range list {
			if p.ID == "toot" {
				return c, p.Capabilities.MaxLength
			}
		}
		return c, -1
	}
	if c, n := limit(""); c != 200 || n != 500 {
		t.Fatalf("static: %d %d", c, n)
	}
	if c, n := limit("?accountId=" + acc.ID.String()); c != 200 || n != 5000 {
		t.Fatalf("for account: %d %d", c, n)
	}
	if c, _ := limit("?accountId=nope"); c != 422 && c != 400 {
		t.Fatalf("invalid id: %d", c)
	}
	if c, _ := limit("?accountId=00000000-0000-0000-0000-000000000001"); c != 422 && c != 400 {
		t.Fatalf("unknown account: %d", c)
	}
}

// A scheduled post must never go out on another account of the platform:
// disconnecting its account is refused until it is unscheduled.
func TestDeleteAccountWithScheduledPosts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Kanal"}
	if err := e.vault.CreateAccount(ctx, acc, json.RawMessage(`{"webhookUrl":"https://hooks.example.org/x"}`)); err != nil {
		t.Fatal(err)
	}
	other := e.newDraft("hook") // scheduled drafts of other accounts do not count
	d := e.newDraft("hook")
	for _, x := range []struct {
		id  uuid.UUID
		acc *uuid.UUID
	}{{other.ID, nil}, {d.ID, &acc.ID}} {
		if _, err := e.st.UpdateDraftContent(ctx, x.id, 1, store.DraftContent{Text: "Hallo", AccountID: x.acc}, "t"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.UpdateDraftStatus(ctx, x.id, domain.DraftDraft, domain.DraftScheduled, store.DraftStatusUpdate{}); err != nil {
			t.Fatal(err)
		}
	}
	c, raw, _ := e.req("DELETE", "/api/accounts/"+acc.ID.String(), nil, true)
	if got, _ := code(t, raw); c != http.StatusConflict || got != "account_scheduled" {
		t.Fatalf("delete with scheduled post: %d %s", c, raw)
	}
	if _, err := e.st.GetPlatformAccount(ctx, acc.ID); err != nil {
		t.Fatalf("account deleted: %v", err)
	}
	if _, err := e.st.UpdateDraftStatus(ctx, d.ID, domain.DraftScheduled, domain.DraftApproved, store.DraftStatusUpdate{}); err != nil {
		t.Fatal(err)
	}
	if c, raw, _ := e.req("DELETE", "/api/accounts/"+acc.ID.String(), nil, true); c != http.StatusNoContent {
		t.Fatalf("delete after unscheduling: %d %s", c, raw)
	}
}

// The approval of a draft covers its account. When the account is
// disconnected, the draft's account becomes NULL ("any account of the
// platform"); the approval must go too, so the draft cannot be scheduled on
// another account without a new review.
func TestDeleteAccountWithdrawsApprovals(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Kanal"}
	if err := e.vault.CreateAccount(ctx, acc, json.RawMessage(`{"webhookUrl":"https://hooks.example.org/x"}`)); err != nil {
		t.Fatal(err)
	}
	approved, failed, open := e.newDraft("hook"), e.newDraft("hook"), e.newDraft("hook")
	for _, x := range []struct {
		id uuid.UUID
		to domain.DraftStatus
	}{{approved.ID, domain.DraftApproved}, {failed.ID, domain.DraftFailed}, {open.ID, domain.DraftInReview}} {
		if _, err := e.st.UpdateDraftContent(ctx, x.id, 1, store.DraftContent{Text: "Hallo", AccountID: &acc.ID}, "t"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.UpdateDraftStatus(ctx, x.id, domain.DraftDraft, x.to,
			store.DraftStatusUpdate{SetApprovedVersion: x.to != domain.DraftInReview}); err != nil {
			t.Fatal(err)
		}
	}
	if c, raw, _ := e.req("DELETE", "/api/accounts/"+acc.ID.String(), nil, true); c != http.StatusNoContent {
		t.Fatalf("delete: %d %s", c, raw)
	}
	for _, id := range []uuid.UUID{approved.ID, failed.ID} {
		d, err := e.st.GetDraft(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != domain.DraftInReview || d.ApprovedVersion != nil || d.AccountID != nil {
			t.Fatalf("draft after disconnect: status %s approved %v account %v", d.Status, d.ApprovedVersion, d.AccountID)
		}
	}
	d, err := e.st.GetDraft(ctx, open.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != domain.DraftInReview || d.AccountID != nil || d.Version != 2 {
		t.Fatalf("open draft: status %s account %v version %d", d.Status, d.AccountID, d.Version)
	}
}

// Published posts keep their account for the statistics (RESTRICT): the
// delete is refused with a clear code, and approved drafts of the account
// keep their approval because nothing is changed.
func TestDeleteAccountWithPublications(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	acc := &domain.PlatformAccount{Platform: "hook", DisplayName: "Kanal"}
	if err := e.vault.CreateAccount(ctx, acc, json.RawMessage(`{"webhookUrl":"https://hooks.example.org/x"}`)); err != nil {
		t.Fatal(err)
	}
	published, approved := e.newDraft("hook"), e.newDraft("hook")
	if _, err := e.st.UpdateDraftContent(ctx, approved.ID, 1, store.DraftContent{Text: "Hallo", AccountID: &acc.ID}, "t"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.UpdateDraftStatus(ctx, approved.ID, domain.DraftDraft, domain.DraftApproved,
		store.DraftStatusUpdate{SetApprovedVersion: true}); err != nil {
		t.Fatal(err)
	}
	entry := &domain.ScheduleEntry{DraftID: published.ID, PlannedAt: time.Now().Add(-time.Hour)}
	if err := e.st.CreateScheduleEntry(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if err := e.st.CreatePublication(ctx, &domain.Publication{ScheduleEntryID: entry.ID, DraftID: published.ID,
		Platform: "hook", AccountID: acc.ID, IdempotencyKey: "k-" + entry.ID.String(), Status: domain.PublicationPublished}); err != nil {
		t.Fatal(err)
	}

	c, raw, _ := e.req("DELETE", "/api/accounts/"+acc.ID.String(), nil, true)
	if got, _ := code(t, raw); c != http.StatusConflict || got != "account_has_publications" {
		t.Fatalf("delete with publications: %d %s", c, raw)
	}
	if !strings.Contains(string(raw), "Statistik") {
		t.Fatalf("message must explain why the account stays: %s", raw)
	}
	if _, err := e.st.GetPlatformAccount(ctx, acc.ID); err != nil {
		t.Fatalf("account deleted: %v", err)
	}
	d, err := e.st.GetDraft(ctx, approved.ID)
	if err != nil || d.Status != domain.DraftApproved || d.ApprovedVersion == nil || d.AccountID == nil {
		t.Fatalf("refused delete changed the draft: %v %+v", err, d)
	}
}

func TestDashboardSetupCounts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	get := func() map[string]any {
		t.Helper()
		c, raw, _ := e.req("GET", "/api/dashboard", nil, false)
		if c != 200 {
			t.Fatalf("dashboard: %d %s", c, raw)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	d := get()
	for _, k := range []string{"workerAlive", "runningJobs", "failedJobs", "failedEntries", "newIdeas", "accountsConnected", "sources"} {
		if _, ok := d[k]; !ok {
			t.Fatalf("dashboard misses %q: %v", k, d)
		}
	}
	if d["accountsConnected"] != float64(0) || d["sources"] != float64(0) || d["workerAlive"] != false {
		t.Fatalf("fresh dashboard: %v", d)
	}

	ok := &domain.PlatformAccount{Platform: "hook", DisplayName: "A"}
	expired := &domain.PlatformAccount{Platform: "hook", DisplayName: "B", Status: "expired"}
	for _, a := range []*domain.PlatformAccount{ok, expired} {
		if err := e.st.CreatePlatformAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.st.CreateSource(ctx, &domain.Source{Type: "manual", Name: "Notizen", PollInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	d = get()
	if d["accountsConnected"] != float64(1) || d["sources"] != float64(1) {
		t.Fatalf("dashboard counts: %v", d)
	}
}

func TestOAuthProviderMessage(t *testing.T) {
	const redirect = "https://zc.example.org/api/oauth/linkedin/callback"
	for _, tc := range []struct{ code, want string }{
		{"access_denied", "Du hast den Zugriff nicht erlaubt."},
		{"user_denied", "Du hast den Zugriff nicht erlaubt."},
		{"unauthorized_scope_error", "Deiner App fehlt eine Berechtigung bzw. ein Produkt (siehe Anleitung der Plattform)."},
		{"invalid_scope", "Deiner App fehlt eine Berechtigung bzw. ein Produkt (siehe Anleitung der Plattform)."},
		{"redirect_uri_mismatch", "Die Redirect-URL in deiner App stimmt nicht mit " + redirect + " überein."},
		{"server_error", "Die Plattform hat die Anmeldung abgelehnt."},
		{"<script>alert(1)</script>", "Die Plattform hat die Anmeldung abgelehnt."},
	} {
		if got := oauthProviderMessage(tc.code, redirect); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.code, got, tc.want)
		}
	}
	if got := truncateRunes("äöüäöü", 3); got != "äö…" {
		t.Errorf("truncate: %q", got)
	}
}

func TestOAuthCallbackProviderError(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct{ query, want string }{
		{"error=access_denied&error_description=The+user+denied", "Du hast den Zugriff nicht erlaubt."},
		{"error=redirect_uri_mismatch", "Die Redirect-URL in deiner App stimmt nicht mit " + e.ts.URL + "/api/oauth/fakeoauth/callback überein."},
		{"error=weird&error_description=Provider+says+secret-text", "Die Plattform hat die Anmeldung abgelehnt."},
	} {
		var start struct {
			AuthorizeURL string `json:"authorizeUrl"`
		}
		c, raw, _ := e.req("POST", "/api/accounts/oauth/fakeoauth/start", map[string]any{"displayName": ""}, true)
		if c != 200 {
			t.Fatalf("oauth start: %d %s", c, raw)
		}
		_ = json.Unmarshal(raw, &start)
		u, _ := url.Parse(start.AuthorizeURL)
		_, _, hdr := e.reqAs(e.cookie, "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(u.Query().Get("state"))+"&"+tc.query, nil, false)
		loc, err := url.Parse(hdr.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		if got := loc.Query().Get("error"); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.query, got, tc.want)
		}
		if strings.Contains(hdr.Get("Location"), "secret-text") || strings.Contains(hdr.Get("Location"), "denied+the") {
			t.Fatalf("provider text echoed: %s", hdr.Get("Location"))
		}
	}
}

func TestOAuthCallbackCrossSessionRejected(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	otherTok, _, _ := e.loginAs("admin2", domain.RoleAdmin)

	startFlow := func() string {
		t.Helper()
		var start struct {
			AuthorizeURL string `json:"authorizeUrl"`
		}
		c, raw, _ := e.req("POST", "/api/accounts/oauth/fakeoauth/start", map[string]any{"displayName": "Bind"}, true)
		if c != 200 || json.Unmarshal(raw, &start) != nil {
			t.Fatalf("oauth start: %d %s", c, raw)
		}
		u, err := url.Parse(start.AuthorizeURL)
		if err != nil {
			t.Fatal(err)
		}
		return u.Query().Get("state")
	}

	// Unauthenticated callback is rejected and creates no account.
	state := startFlow()
	c, _, hdr := e.reqAs("", "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(state)+"&code=good-code", nil, false)
	if c != http.StatusSeeOther || !strings.Contains(hdr.Get("Location"), "error=") {
		t.Fatalf("unauthenticated callback: %d %s", c, hdr.Get("Location"))
	}
	if list, _ := e.st.ListPlatformAccounts(ctx, "fakeoauth"); len(list) != 0 {
		t.Fatalf("account created for unauthenticated callback: %+v", list)
	}

	// Callback from a different admin session is rejected, creates no account, and does NOT consume state.
	state = startFlow()
	c, _, hdr = e.reqAs(otherTok, "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(state)+"&code=good-code", nil, false)
	if c != http.StatusSeeOther || !strings.Contains(hdr.Get("Location"), "error=") {
		t.Fatalf("cross-session callback: %d %s", c, hdr.Get("Location"))
	}
	if list, _ := e.st.ListPlatformAccounts(ctx, "fakeoauth"); len(list) != 0 {
		t.Fatalf("account created for cross-session callback: %+v", list)
	}
	if exists, err := e.srv.opts.Redis.Exists(ctx, e.srv.oauthKey(state)).Result(); err != nil || exists != 1 {
		t.Fatalf("expected state to remain after cross-session rejection, exists=%d err=%v", exists, err)
	}

	// Wrong-platform callback is rejected and does NOT consume state.
	c, _, hdr = e.reqAs(e.cookie, "", "GET", "/api/oauth/otherplatform/callback?state="+url.QueryEscape(state)+"&code=good-code", nil, false)
	if c != http.StatusSeeOther || !strings.Contains(hdr.Get("Location"), "error=") {
		t.Fatalf("wrong-platform callback: %d %s", c, hdr.Get("Location"))
	}
	if exists, err := e.srv.opts.Redis.Exists(ctx, e.srv.oauthKey(state)).Result(); err != nil || exists != 1 {
		t.Fatalf("expected state to remain after wrong-platform rejection, exists=%d err=%v", exists, err)
	}

	// Initiating admin session succeeds using the preserved state, and consumes it once.
	c, _, hdr = e.reqAs(e.cookie, "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(state)+"&code=good-code", nil, false)
	if c != http.StatusSeeOther || !strings.HasSuffix(hdr.Get("Location"), "/accounts?connected=fakeoauth") {
		t.Fatalf("same-session callback: %d %s", c, hdr.Get("Location"))
	}
	if list, _ := e.st.ListPlatformAccounts(ctx, "fakeoauth"); len(list) != 1 {
		t.Fatalf("expected 1 account, got %+v", list)
	}
	// Replay of the consumed state must fail.
	c, _, hdr = e.reqAs(e.cookie, "", "GET", "/api/oauth/fakeoauth/callback?state="+url.QueryEscape(state)+"&code=good-code", nil, false)
	if c != http.StatusSeeOther || !strings.Contains(hdr.Get("Location"), "error=") {
		t.Fatalf("replayed callback: %d %s", c, hdr.Get("Location"))
	}
}

func TestOAuthStartDisplayNameValidation(t *testing.T) {
	e := newEnv(t)
	for _, tc := range []struct {
		name        string
		displayName string
	}{
		{"too_long", strings.Repeat("a", 201)},
		{"control_char_nl", "bad\nname"},
		{"control_char_nul", "bad\x00name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, _ := e.req("POST", "/api/accounts/oauth/fakeoauth/start", map[string]any{"displayName": tc.displayName}, true)
			if c != http.StatusUnprocessableEntity || !strings.Contains(string(raw), `"displayName"`) {
				t.Fatalf("oauth start %s: got %d %s, want 422 displayName", tc.name, c, raw)
			}
		})
	}
}
