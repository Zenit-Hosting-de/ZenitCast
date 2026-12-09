package web

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
)

// auditRows returns the audit entries with action, oldest first.
func (e *testEnv) auditRows(action string) []domain.AuditEntry {
	e.t.Helper()
	all, err := e.st.ListAudit(context.Background(), 500, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	var out []domain.AuditEntry
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Action == action {
			out = append(out, all[i])
		}
	}
	return out
}

// oneAudit asserts exactly one entry with action, actor, target, and
// returns its details.
func (e *testEnv) oneAudit(action, actor, targetType, targetID string) map[string]any {
	e.t.Helper()
	rows := e.auditRows(action)
	if len(rows) != 1 {
		e.t.Fatalf("%s: %d audit rows, want 1: %+v", action, len(rows), rows)
	}
	r := rows[0]
	if r.Actor != actor || r.TargetType != targetType || (targetID != "" && r.TargetID != targetID) {
		e.t.Fatalf("%s: audit row %+v, want actor %s target %s/%s", action, r, actor, targetType, targetID)
	}
	d := map[string]any{}
	if len(r.Details) > 0 && string(r.Details) != "null" {
		if err := json.Unmarshal(r.Details, &d); err != nil {
			e.t.Fatal(err)
		}
	}
	return d
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestAuditActionValuesStayStable(t *testing.T) {
	// Stored rows are filtered by these strings; renaming one hides history.
	want := map[string]string{
		audit.ActionOAuthClientUpdate: "oauth.client.update",
		audit.ActionAdapterUnpause:    "llm.unpause",
		audit.ActionSourceCreate:      "source.create",
		audit.ActionSourceUpdate:      "source.update",
		audit.ActionSourceDelete:      "source.delete",
		audit.ActionSourceItemIdeas:   "source.item.ideas",
		audit.TargetPlatform:          "platform",
		audit.TargetSource:            "source",
		audit.TargetSourceItem:        "source_item",
	}
	for got, w := range want {
		if got != w {
			t.Errorf("constant is %q, stored rows use %q", got, w)
		}
	}
}

func TestAuditSlots(t *testing.T) {
	e := newEnv(t)
	c, raw, _ := e.req("POST", "/api/slots", map[string]any{"platform": "hook", "weekday": 1, "localTime": "09:30",
		"timezone": "Europe/Berlin"}, true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var slot domain.TimeSlot
	_ = json.Unmarshal(raw, &slot)
	d := e.oneAudit(audit.ActionSlotCreate, "admin", audit.TargetSlot, slot.ID.String())
	if d["platform"] != "hook" || d["localTime"] != "09:30" || d["weekday"] != float64(1) || d["active"] != true {
		t.Fatalf("create details: %v", d)
	}

	if c, raw, _ := e.req("PATCH", "/api/slots/"+slot.ID.String(), map[string]any{"localTime": "18:00", "active": false}, true); c != 200 {
		t.Fatalf("update: %d %s", c, raw)
	}
	d = e.oneAudit(audit.ActionSlotUpdate, "admin", audit.TargetSlot, slot.ID.String())
	if k := keysOf(d); len(k) != 2 || d["localTime"] != "18:00" || d["active"] != false {
		t.Fatalf("update details should hold only the changed fields: %v", d)
	}

	// A refused change is not logged.
	if c, _, _ := e.req("PATCH", "/api/slots/"+slot.ID.String(), map[string]any{"weekday": 9}, true); c != 422 {
		t.Fatalf("invalid update: %d", c)
	}
	if n := len(e.auditRows(audit.ActionSlotUpdate)); n != 1 {
		t.Fatalf("refused update logged: %d rows", n)
	}

	if c, raw, _ := e.req("DELETE", "/api/slots/"+slot.ID.String(), nil, true); c != 204 {
		t.Fatalf("delete: %d %s", c, raw)
	}
	e.oneAudit(audit.ActionSlotDelete, "admin", audit.TargetSlot, slot.ID.String())
}

func TestAuditCampaigns(t *testing.T) {
	e := newEnv(t)
	tok, csrf, _ := e.loginAs("eddie", domain.RoleEditor)
	c, raw, _ := e.reqAs(tok, csrf, "POST", "/api/campaigns", map[string]any{"slug": "winter", "name": "Winter"}, true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var camp domain.Campaign
	_ = json.Unmarshal(raw, &camp)
	d := e.oneAudit(audit.ActionCampaignCreate, "eddie", audit.TargetCampaign, camp.ID.String())
	if d["slug"] != "winter" || d["name"] != "Winter" {
		t.Fatalf("create details: %v", d)
	}

	if c, raw, _ := e.reqAs(tok, csrf, "PATCH", "/api/campaigns/"+camp.ID.String(),
		map[string]any{"name": "Winter 26", "description": "lang"}, true); c != 200 {
		t.Fatalf("update: %d %s", c, raw)
	}
	d = e.oneAudit(audit.ActionCampaignUpdate, "eddie", audit.TargetCampaign, camp.ID.String())
	if k := keysOf(d); len(k) != 2 || d["name"] != "Winter 26" || d["description"] != "changed" {
		t.Fatalf("update details: %v", d)
	}

	if c, raw, _ := e.reqAs(tok, csrf, "DELETE", "/api/campaigns/"+camp.ID.String(), nil, true); c != 204 {
		t.Fatalf("delete: %d %s", c, raw)
	}
	e.oneAudit(audit.ActionCampaignDelete, "eddie", audit.TargetCampaign, camp.ID.String())
}

func TestAuditOAuthClientAndAccountTest(t *testing.T) {
	e := newEnv(t)
	if c, raw, _ := e.req("PUT", "/api/platforms/fakeoauth/oauth-client", map[string]any{"clientId": "cid", "clientSecret": "geheim"}, true); c != 200 {
		t.Fatalf("oauth client: %d %s", c, raw)
	}
	d := e.oneAudit(audit.ActionOAuthClientUpdate, "admin", audit.TargetPlatform, "fakeoauth")
	if d["secretChanged"] != true {
		t.Fatalf("oauth client details: %v", d)
	}
	for _, r := range e.auditRows(audit.ActionOAuthClientUpdate) {
		if strings.Contains(string(r.Details), "geheim") {
			t.Fatal("client secret in the audit log")
		}
	}

	var acc domain.PlatformAccount
	c, raw, _ := e.req("POST", "/api/accounts", map[string]any{"platform": "hook", "displayName": "Hook",
		"credentials": map[string]string{"webhookUrl": "https://hooks.example.org/x"}}, true)
	if c != 201 {
		t.Fatalf("create account: %d %s", c, raw)
	}
	_ = json.Unmarshal(raw, &acc)
	if c, raw, _ := e.req("POST", "/api/accounts/"+acc.ID.String()+"/test", nil, true); c != 200 {
		t.Fatalf("account test: %d %s", c, raw)
	}
	d = e.oneAudit(audit.ActionAccountTest, "admin", audit.TargetAccount, acc.ID.String())
	if d["platform"] != "hook" || d["ok"] != true {
		t.Fatalf("account test details: %v", d)
	}
}

func TestAuditSources(t *testing.T) {
	e := newEnv(t)
	c, raw, _ := e.req("POST", "/api/sources", map[string]any{"type": "rss", "name": "Blog",
		"config": map[string]any{"url": "https://blog.example.org/feed"}}, true)
	if c != 201 {
		t.Fatalf("create: %d %s", c, raw)
	}
	var src struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &src)
	d := e.oneAudit(audit.ActionSourceCreate, "admin", audit.TargetSource, src.ID)
	if d["type"] != "rss" || d["name"] != "Blog" {
		t.Fatalf("create details: %v", d)
	}
	if c, raw, _ := e.req("PATCH", "/api/sources/"+src.ID, map[string]any{"name": "Blog 2"}, true); c != 200 {
		t.Fatalf("update: %d %s", c, raw)
	}
	e.oneAudit(audit.ActionSourceUpdate, "admin", audit.TargetSource, src.ID)
	if c, raw, _ := e.req("DELETE", "/api/sources/"+src.ID, nil, true); c != 204 {
		t.Fatalf("delete: %d %s", c, raw)
	}
	e.oneAudit(audit.ActionSourceDelete, "admin", audit.TargetSource, src.ID)
}

func TestAuditAdapterUnpauseProbeAndJobRetry(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cfg := e.srv.opts.Settings.LLM()
	var adapter string
	for id := range cfg.Adapters {
		if adapter == "" || id < adapter {
			adapter = id
		}
	}
	if adapter == "" {
		t.Fatal("seeded configuration has no adapters")
	}

	// A fake worker that answers every probe with UP.
	q := jobs.NewQueue(e.srv.opts.Redis, e.srv.opts.Prefix)
	if err := q.EnsureGroups(ctx); err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for wctx.Err() == nil {
			cmds, err := q.ConsumeCommands(wctx, "test", 100*time.Millisecond)
			if err != nil {
				continue
			}
			for _, c := range cmds {
				_ = q.Reply(wctx, c.Command.ID, jobs.Reply{OK: true,
					State: &jobs.AdapterStateUpdate{Adapter: c.Command.Adapter, Health: domain.HealthUp}})
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
	e.srv.opts.Sessions = sessions.New(sessions.Options{Queue: q, SkipWorkerCheck: true, ReplyTimeout: 10 * time.Second})

	if c, raw, _ := e.req("POST", "/api/llm/adapters/"+adapter+"/probe", nil, true); c != 200 {
		t.Fatalf("probe: %d %s", c, raw)
	}
	d := e.oneAudit(audit.ActionAdapterProbe, "admin", audit.TargetAdapter, adapter)
	if d["health"] != string(domain.HealthUp) {
		t.Fatalf("probe details: %v", d)
	}

	if err := e.st.UpsertAdapterState(ctx, &domain.AdapterState{Adapter: adapter, Health: domain.HealthPaused}); err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Sessions = nil
	if c, raw, _ := e.req("POST", "/api/llm/adapters/"+adapter+"/unpause", nil, true); c != 204 {
		t.Fatalf("unpause: %d %s", c, raw)
	}
	e.oneAudit(audit.ActionAdapterUnpause, "admin", audit.TargetAdapter, adapter)

	client, err := jobs.NewClient(jobs.ClientOptions{Queue: q, Store: e.st, Config: e.srv.opts.Settings.LLM})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Jobs = client
	job := &domain.LLMJob{Task: "ideas", Status: domain.JobFailed, Request: json.RawMessage(`{"prompt":"p"}`)}
	if err := e.st.CreateLLMJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	tok, csrf, _ := e.loginAs("eddie", domain.RoleEditor)
	if c, raw, _ := e.reqAs(tok, csrf, "POST", "/api/llm/jobs/"+job.ID.String()+"/retry", nil, true); c != 200 {
		t.Fatalf("retry: %d %s", c, raw)
	}
	d = e.oneAudit(audit.ActionJobRetry, "eddie", audit.TargetJob, job.ID.String())
	if d["task"] != "ideas" {
		t.Fatalf("retry details: %v", d)
	}
}
