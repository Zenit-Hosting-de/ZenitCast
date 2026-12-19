package analytics_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type mapResolver map[uuid.UUID]publish.Account

func (r mapResolver) ResolveAccount(_ context.Context, platform string, id *uuid.UUID) (publish.Account, error) {
	if id == nil {
		return publish.Account{Platform: platform}, nil
	}
	if acc, ok := r[*id]; ok {
		return acc, nil
	}
	return publish.Account{ID: *id, Platform: platform}, nil
}

func TestCollectMetricsDiscordBotAndWebhook(t *testing.T) {
	t.Parallel()

	const (
		botToken  = "discord-bot-analytics-secret"
		channelID = "123456789012345678"
		msgID     = "987654321098765432"
	)

	var botCalls atomic.Int32
	var webhookCalls atomic.Int32

	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/channels/"+channelID+"/messages/"+msgID {
			botCalls.Add(1)
			if r.Header.Get("Authorization") != "Bot "+botToken {
				t.Errorf("unexpected auth header %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id":"` + msgID + `",
				"channel_id":"` + channelID + `",
				"flags":1,
				"reactions":[{"count":4},{"count":9}],
				"thread":{"id":"555555555555555555","message_count":6}
			}`))
			return
		}
		webhookCalls.Add(1)
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(discordSrv.Close)

	st := storetest.New(t)
	ctx := context.Background()
	published := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	botAccRow := &domain.PlatformAccount{Platform: domain.PlatformDiscord, DisplayName: "Discord Bot"}
	if err := st.CreatePlatformAccount(ctx, botAccRow); err != nil {
		t.Fatal(err)
	}
	whAccRow := &domain.PlatformAccount{Platform: domain.PlatformDiscord, DisplayName: "Discord Webhook"}
	if err := st.CreatePlatformAccount(ctx, whAccRow); err != nil {
		t.Fatal(err)
	}

	botPub := newPublicationForAccount(t, st, domain.PlatformDiscord, botAccRow.ID, published)
	botPub.ExternalPostID = msgID
	if err := st.UpdatePublication(ctx, botPub); err != nil {
		t.Fatal(err)
	}

	whPub := newPublicationForAccount(t, st, domain.PlatformDiscord, whAccRow.ID, published)
	whPub.ExternalPostID = "111222333444555666"
	if err := st.UpdatePublication(ctx, whPub); err != nil {
		t.Fatal(err)
	}

	botCreds, _ := json.Marshal(discord.Credentials{
		Mode:     discord.ModeBot,
		BotToken: botToken,
	})
	botSettings, _ := json.Marshal(discord.Settings{
		ChannelID: channelID,
	})
	whCreds, _ := json.Marshal(discord.Credentials{
		Mode:       discord.ModeWebhook,
		WebhookURL: discordSrv.URL + "/api/webhooks/123/secret",
	})

	accounts := mapResolver{
		botAccRow.ID: {
			ID:          botAccRow.ID,
			Platform:    domain.PlatformDiscord,
			Credentials: botCreds,
			Settings:    botSettings,
		},
		whAccRow.ID: {
			ID:          whAccRow.ID,
			Platform:    domain.PlatformDiscord,
			Credentials: whCreds,
		},
	}

	conn := discord.New(discord.Options{
		AllowAnyHost: true,
		APIBaseURL:   discordSrv.URL,
	})
	clock := &fakeClock{t: published.Add(time.Hour)}
	collector, err := analytics.New(analytics.Config{
		Store:    st,
		Registry: publish.NewRegistry(conn),
		Accounts: accounts,
		Clock:    clock,
	})
	if err != nil {
		t.Fatal(err)
	}

	stored, err := collector.CollectMetrics(ctx)
	if err != nil {
		t.Fatalf("CollectMetrics returned error: %v", err)
	}
	if stored != 1 {
		t.Fatalf("stored = %d, want 1", stored)
	}
	if botCalls.Load() != 1 {
		t.Fatalf("botCalls = %d, want 1", botCalls.Load())
	}
	if webhookCalls.Load() != 0 {
		t.Fatalf("webhookCalls = %d, want 0", webhookCalls.Load())
	}

	botSnaps, err := st.ListMetricSnapshots(ctx, botPub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(botSnaps) != 1 {
		t.Fatalf("bot snapshots = %d, want 1", len(botSnaps))
	}
	if botSnaps[0].Likes == nil || *botSnaps[0].Likes != 13 {
		t.Fatalf("bot likes = %v, want 13", botSnaps[0].Likes)
	}
	if botSnaps[0].Comments == nil || *botSnaps[0].Comments != 6 {
		t.Fatalf("bot comments = %v, want 6", botSnaps[0].Comments)
	}
	var raw map[string]any
	if err := json.Unmarshal(botSnaps[0].Raw, &raw); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	if raw["crossposted"] != true || raw["reactions"] != float64(13) || raw["thread_messages"] != float64(6) {
		t.Fatalf("unexpected raw: %v", raw)
	}

	whSnaps, err := st.ListMetricSnapshots(ctx, whPub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(whSnaps) != 0 {
		t.Fatalf("webhook snapshots = %d, want 0", len(whSnaps))
	}
}
