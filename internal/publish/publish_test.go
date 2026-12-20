package publish

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeSettingsAndCredentialsTrimWhitespace(t *testing.T) {
	t.Run("DecodeSettings leaves target untouched for empty, whitespace, and null", func(t *testing.T) {
		for _, raw := range []json.RawMessage{
			nil,
			json.RawMessage(``),
			json.RawMessage("   \t\n\r  "),
			json.RawMessage(`null`),
			json.RawMessage("  null \n\t "),
		} {
			got := struct{ Name string }{Name: "preset"}
			if err := (Account{Settings: raw}).DecodeSettings(&got); err != nil {
				t.Fatalf("DecodeSettings(%q) unexpected error: %v", string(raw), err)
			}
			if got.Name != "preset" {
				t.Fatalf("DecodeSettings(%q) modified target to %q, want %q", string(raw), got.Name, "preset")
			}
		}
	})

	t.Run("DecodeSettings parses valid JSON with surrounding whitespace", func(t *testing.T) {
		var got struct {
			Name string `json:"name"`
		}
		if err := (Account{Settings: json.RawMessage(" \n {\"name\":\"ok\"} \t ")}).DecodeSettings(&got); err != nil {
			t.Fatalf("DecodeSettings unexpected error: %v", err)
		}
		if got.Name != "ok" {
			t.Fatalf("got %q, want %q", got.Name, "ok")
		}
	})

	t.Run("DecodeCredentials rejects empty, whitespace, and null", func(t *testing.T) {
		for _, raw := range []json.RawMessage{
			nil,
			json.RawMessage(``),
			json.RawMessage("   \t\n\r  "),
			json.RawMessage(`null`),
			json.RawMessage("  null \n\t "),
		} {
			var got struct{ Token string }
			err := (Account{Credentials: raw}).DecodeCredentials(&got)
			if err == nil || IsTransient(err) || ErrorCode(err) != CodeInvalidAccount {
				t.Fatalf("DecodeCredentials(%q) = %v, want permanent %s", string(raw), err, CodeInvalidAccount)
			}
		}
	})

	t.Run("DecodeCredentials parses valid JSON with surrounding whitespace and redacts invalid JSON", func(t *testing.T) {
		var got struct {
			Token string `json:"token"`
		}
		if err := (Account{Credentials: json.RawMessage(" \n {\"token\":\"secret\"} \t ")}).DecodeCredentials(&got); err != nil {
			t.Fatalf("DecodeCredentials unexpected error: %v", err)
		}
		if got.Token != "secret" {
			t.Fatalf("got %q, want %q", got.Token, "secret")
		}
		const secret = "super-secret-value"
		err := (Account{Credentials: json.RawMessage(`{"token":"` + secret)}).DecodeCredentials(&got)
		if err == nil || ErrorCode(err) != CodeInvalidAccount {
			t.Fatalf("expected permanent %s error, got %v", CodeInvalidAccount, err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("DecodeCredentials leaked secret in error: %v", err)
		}
	})
}
