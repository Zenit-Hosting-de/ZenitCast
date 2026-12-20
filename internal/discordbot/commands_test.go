package discordbot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

type fakeCommandRegistrar struct {
	mu           sync.Mutex
	globalCalled bool
	guildCalled  bool
	appID        string
	guildID      string
	commands     any
	resp         []json.RawMessage
	err          error
}

func (f *fakeCommandRegistrar) PutGlobalCommands(_ context.Context, appID string, commands any) ([]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.globalCalled = true
	f.appID = appID
	f.commands = commands
	return f.resp, f.err
}

func (f *fakeCommandRegistrar) PutGuildCommands(_ context.Context, appID, guildID string, commands any) ([]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.guildCalled = true
	f.appID = appID
	f.guildID = guildID
	f.commands = commands
	return f.resp, f.err
}

func TestDefaultCommands(t *testing.T) {
	cmds := DefaultCommands()
	if len(cmds) != 1 {
		t.Fatalf("expected 1 root command, got %d", len(cmds))
	}
	root := cmds[0]
	if root.Name != "zenitcast" {
		t.Fatalf("expected root command 'zenitcast', got %q", root.Name)
	}
	if len(root.Options) != 9 {
		t.Fatalf("expected 9 subcommands, got %d", len(root.Options))
	}

	byName := map[string]CommandOption{}
	for _, opt := range root.Options {
		if opt.Type != CommandOptionTypeSubCommand {
			t.Fatalf("expected subcommand type %d for %q, got %d", CommandOptionTypeSubCommand, opt.Name, opt.Type)
		}
		if len([]rune(opt.Description)) == 0 || len([]rune(opt.Description)) > 100 {
			t.Fatalf("subcommand %q description length out of Discord bounds: %d", opt.Name, len([]rune(opt.Description)))
		}
		byName[opt.Name] = opt
	}

	for _, name := range []string{"status", "queue", "next", "idea", "help", "hilfe", "gutschein", "tarife", "support"} {
		if _, ok := byName[name]; !ok {
			t.Fatalf("missing subcommand %q", name)
		}
	}
	idea := byName["idea"]
	if len(idea.Options) != 1 || idea.Options[0].Name != "thema" || !idea.Options[0].Required || idea.Options[0].MaxLength != maxIdeaTitleRunes || idea.Options[0].Type != CommandOptionTypeString {
		t.Fatalf("unexpected idea options: %+v", idea.Options)
	}
	if !strings.Contains(idea.Options[0].Description, "200 Zeichen") {
		t.Fatalf("expected thema description to mention max length, got %q", idea.Options[0].Description)
	}
	hilfe := byName["hilfe"]
	if len(hilfe.Options) != 1 || hilfe.Options[0].Name != "thema" || hilfe.Options[0].Required || hilfe.Options[0].Type != CommandOptionTypeString {
		t.Fatalf("unexpected hilfe options: %+v", hilfe.Options)
	}
	gutschein := byName["gutschein"]
	if len(gutschein.Options) != 1 || gutschein.Options[0].Name != "aktion" || gutschein.Options[0].Required || gutschein.Options[0].Type != CommandOptionTypeString {
		t.Fatalf("unexpected gutschein options: %+v", gutschein.Options)
	}
	if len(byName["tarife"].Options) != 0 {
		t.Fatalf("expected tarife to have no options, got %+v", byName["tarife"].Options)
	}
	if len(byName["support"].Options) != 0 {
		t.Fatalf("expected support to have no options, got %+v", byName["support"].Options)
	}
}

func TestSyncCommands_GlobalAndGuild(t *testing.T) {
	t.Run("global scope when guildID empty", func(t *testing.T) {
		reg := &fakeCommandRegistrar{resp: []json.RawMessage{json.RawMessage(`{"id":"1"}`)}}
		scope, count, err := SyncCommands(context.Background(), reg, " 12345 ", "  ")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if scope != "global" || count != 1 {
			t.Fatalf("expected (global, 1), got (%q, %d)", scope, count)
		}
		if !reg.globalCalled || reg.guildCalled {
			t.Fatalf("expected PutGlobalCommands only")
		}
		if reg.appID != "12345" {
			t.Fatalf("expected trimmed appID, got %q", reg.appID)
		}
		cmds, ok := reg.commands.([]ApplicationCommand)
		if !ok || len(cmds) != 1 || cmds[0].Name != "zenitcast" {
			t.Fatalf("unexpected commands payload: %#v", reg.commands)
		}
	})

	t.Run("guild scope when guildID set", func(t *testing.T) {
		reg := &fakeCommandRegistrar{resp: []json.RawMessage{json.RawMessage(`{"id":"1"}`), json.RawMessage(`{"id":"2"}`)}}
		scope, count, err := SyncCommands(context.Background(), reg, "12345", " 98765 ")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if scope != "guild" || count != 2 {
			t.Fatalf("expected (guild, 2), got (%q, %d)", scope, count)
		}
		if !reg.guildCalled || reg.globalCalled {
			t.Fatalf("expected PutGuildCommands only")
		}
		if reg.guildID != "98765" {
			t.Fatalf("expected trimmed guildID, got %q", reg.guildID)
		}
	})

	t.Run("registrar error propagated", func(t *testing.T) {
		wantErr := errors.New("boom")
		reg := &fakeCommandRegistrar{err: wantErr}
		scope, count, err := SyncCommands(context.Background(), reg, "12345", "98765")
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected error %v, got %v", wantErr, err)
		}
		if scope != "guild" || count != 0 {
			t.Fatalf("expected (guild, 0), got (%q, %d)", scope, count)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		if _, _, err := SyncCommands(context.Background(), nil, "12345", ""); err == nil {
			t.Fatalf("expected error for nil registrar")
		}
		if _, _, err := SyncCommands(context.Background(), &fakeCommandRegistrar{}, "   ", ""); err == nil {
			t.Fatalf("expected error for empty appID")
		}
	})
}
