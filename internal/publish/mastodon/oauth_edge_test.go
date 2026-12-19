package mastodon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// TestCompleteOAuthErrors covers the failure paths of the code exchange:
// only a rejection of the client credentials may drop the cached app, and
// it must only drop the app the pending state refers to.
func TestCompleteOAuthErrors(t *testing.T) {
	const redirect = "https://zc.example/cb"
	tests := []struct {
		name      string
		token     func(w http.ResponseWriter)
		verify    func(w http.ResponseWriter)
		settings  func(base string) json.RawMessage
		pending   json.RawMessage
		cached    string // client id cached before CompleteOAuth
		wantCode  string
		transient bool
		wantKept  bool // cached app must survive
	}{
		{name: "token endpoint down keeps app", cached: "cid",
			token:    func(w http.ResponseWriter) { w.WriteHeader(502) },
			wantCode: publish.CodeServer, transient: true, wantKept: true},
		{name: "bad code keeps app", cached: "cid",
			token: func(w http.ResponseWriter) {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			},
			wantCode: publish.CodeRejected, wantKept: true},
		{name: "rejected client drops only matching app", cached: "cid-newer",
			token: func(w http.ResponseWriter) {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			},
			wantCode: publish.CodeAuth, wantKept: true},
		{name: "rejected client drops app", cached: "cid",
			token: func(w http.ResponseWriter) {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
			},
			wantCode: publish.CodeAuth},
		{name: "empty access token", cached: "cid",
			token:    func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"token_type":"Bearer"}`)) },
			wantCode: publish.CodeInvalidResponse, wantKept: true},
		{name: "verify rejects new token", cached: "cid",
			verify:   func(w http.ResponseWriter) { w.WriteHeader(401) },
			wantCode: publish.CodeAuth, wantKept: true},
		{name: "verify without account id", cached: "cid",
			verify:   func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"username":"u"}`)) },
			wantCode: publish.CodeInvalidResponse, wantKept: true},
		{name: "malformed pending", pending: json.RawMessage(`{"clientId":`), wantCode: publish.CodeInvalidAccount},
		{name: "malformed settings", settings: func(string) json.RawMessage { return json.RawMessage(`[`) },
			wantCode: publish.CodeInvalidAccount},
		{name: "instance URL not allowed", settings: func(string) json.RawMessage {
			return json.RawMessage(`{"instanceUrl":"ftp://evil.example"}`)
		}, wantCode: publish.CodeInvalidAccount},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oauth/token":
					if tt.token != nil {
						tt.token(w)
						return
					}
					_, _ = w.Write([]byte(`{"access_token":"tok"}`))
				case "/api/v1/accounts/verify_credentials":
					if tt.verify != nil {
						tt.verify(w)
						return
					}
					_, _ = w.Write([]byte(`{"id":"1","username":"u"}`))
				default:
					t.Errorf("unexpected %s", r.URL.Path)
					w.WriteHeader(404)
				}
			})
			store := NewMemoryAppStore()
			ctx := context.Background()
			if tt.cached != "" {
				_ = store.PutApp(ctx, base, redirect, App{ClientID: tt.cached, ClientSecret: "csecret", Scopes: DefaultScopes})
			}
			c := New(Options{AllowInsecureHTTP: true, Apps: store})
			settings, _ := json.Marshal(Settings{InstanceURL: base})
			if tt.settings != nil {
				settings = tt.settings(base)
			}
			pending := tt.pending
			if pending == nil {
				pending, _ = json.Marshal(App{ClientID: "cid", ClientSecret: "csecret", Scopes: DefaultScopes})
			}
			_, err := c.CompleteOAuth(ctx, settings, pending, redirect, "code-SECRET-1")
			if publish.ErrorCode(err) != tt.wantCode || publish.IsTransient(err) != tt.transient {
				t.Fatalf("err %v, want %s transient %v", err, tt.wantCode, tt.transient)
			}
			if strings.Contains(err.Error(), "code-SECRET-1") || strings.Contains(err.Error(), "csecret") {
				t.Fatalf("secret leaked: %v", err)
			}
			if tt.cached == "" {
				return
			}
			app, ok, _ := store.GetApp(ctx, base, redirect)
			if ok != tt.wantKept || (ok && app.ClientID != tt.cached) {
				t.Fatalf("cached %+v ok=%v, want kept=%v", app, ok, tt.wantKept)
			}
		})
	}
}

// TestBeginOAuthAppCache covers when a cached app is reused and when the
// instance is asked to register a new one.
func TestBeginOAuthAppCache(t *testing.T) {
	const redirect = "https://zc.example/cb"
	tests := []struct {
		name      string
		cached    *App
		register  string // body of POST /api/v1/apps
		wantID    string
		wantRegs  int
		wantCode  string
		wantStore string // client id stored afterwards, "" for none
	}{
		{name: "complete cached app reused", cached: &App{ClientID: "old", ClientSecret: "s", Scopes: DefaultScopes},
			wantID: "old", wantStore: "old"},
		{name: "cached app without secret re-registered", cached: &App{ClientID: "old", Scopes: DefaultScopes},
			register: `{"client_id":"new","client_secret":"s2"}`, wantID: "new", wantRegs: 1, wantStore: "new"},
		{name: "cached app with other scopes re-registered", cached: &App{ClientID: "old", ClientSecret: "s", Scopes: "read"},
			register: `{"client_id":"new","client_secret":"s2"}`, wantID: "new", wantRegs: 1, wantStore: "new"},
		{name: "registration without secret fails", register: `{"client_id":"new"}`, wantRegs: 1,
			wantCode: publish.CodeInvalidResponse},
		{name: "registration without client id fails", register: `{"client_secret":"s2"}`, wantRegs: 1,
			wantCode: publish.CodeInvalidResponse},
		{name: "registration not JSON fails", register: `<html>`, wantRegs: 1, wantCode: publish.CodeInvalidResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var regs atomic.Int32
			base := instanceServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/apps" {
					t.Errorf("unexpected %s", r.URL.Path)
					return
				}
				regs.Add(1)
				_, _ = w.Write([]byte(tt.register))
			})
			ctx := context.Background()
			store := NewMemoryAppStore()
			if tt.cached != nil {
				_ = store.PutApp(ctx, base, redirect, *tt.cached)
			}
			c := New(Options{AllowInsecureHTTP: true, Apps: store})
			settings, _ := json.Marshal(Settings{InstanceURL: base + "/"})
			begin, err := c.BeginOAuth(ctx, settings, redirect, "st")
			if int(regs.Load()) != tt.wantRegs {
				t.Fatalf("registrations %d, want %d", regs.Load(), tt.wantRegs)
			}
			if tt.wantCode != "" {
				if publish.ErrorCode(err) != tt.wantCode {
					t.Fatalf("err %v, want %s", err, tt.wantCode)
				}
				if _, ok, _ := store.GetApp(ctx, base, redirect); ok {
					t.Fatal("failed registration cached")
				}
				return
			}
			if err != nil || clientID(t, begin) != tt.wantID {
				t.Fatalf("err %v id %s", err, clientID(t, begin))
			}
			var st Settings
			if json.Unmarshal(begin.Settings, &st) != nil || st.InstanceURL != base {
				t.Fatalf("settings %s not normalized", begin.Settings)
			}
			if app, ok, _ := store.GetApp(ctx, base, redirect); !ok || app.ClientID != tt.wantStore {
				t.Fatalf("store %+v %v", app, ok)
			}
		})
	}
}
