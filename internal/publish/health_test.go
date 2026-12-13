package publish_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
)

func TestParseMedia(t *testing.T) {
	if items := publish.ParseMedia(nil); items != nil {
		t.Fatalf("nil = %+v", items)
	}
	if items := publish.ParseMedia(json.RawMessage(`null`)); items != nil {
		t.Fatalf("null = %+v", items)
	}
	arr := json.RawMessage(`[{"kind":"video","url":"https://cdn.example/v.mp4","coverUrl":"https://cdn.example/c.jpg"}]`)
	items := publish.ParseMedia(arr)
	if len(items) != 1 || items[0].Kind != publish.MediaVideo || items[0].CoverURL != "https://cdn.example/c.jpg" {
		t.Fatalf("array = %+v", items)
	}
	objItems := json.RawMessage(`{"items":[{"kind":"image","url":"https://cdn.example/1.jpg"}]}`)
	items = publish.ParseMedia(objItems)
	if len(items) != 1 || items[0].Kind != publish.MediaImage {
		t.Fatalf("items obj = %+v", items)
	}
	objAssets := json.RawMessage(`{"assets":[{"kind":"audio","url":"https://cdn.example/a.mp3"}]}`)
	items = publish.ParseMedia(objAssets)
	if len(items) != 1 || items[0].Kind != publish.MediaAudio {
		t.Fatalf("assets obj = %+v", items)
	}
}

type testerOnly struct {
	*publishtest.Fake
	msg string
	err error
}

func (t testerOnly) TestConnection(context.Context, publish.Account) (string, error) {
	return t.msg, t.err
}

func TestVerifyAndRefreshFallbacks(t *testing.T) {
	ctx := context.Background()
	acc := publish.Account{Platform: "fake", DisplayName: "Demo"}

	// Plain connector without verifier/tester
	plain := publishtest.New("fake")
	vr, err := publish.VerifyConnection(ctx, plain, acc)
	if err != nil || !vr.OK || vr.Status != publish.StatusConnected || vr.CheckedAt.IsZero() {
		t.Fatalf("plain verify = %+v err=%v", vr, err)
	}
	if _, err := publish.RefreshToken(ctx, plain, acc); publish.ErrorCode(err) != publish.CodeRefreshUnsupported {
		t.Fatalf("plain refresh err = %v", err)
	}

	// ConnectionTester fallback (success & auth error)
	okTester := testerOnly{Fake: plain, msg: "Verbunden"}
	vr, err = publish.VerifyConnection(ctx, okTester, acc)
	if err != nil || !vr.OK || vr.Message != "Verbunden" {
		t.Fatalf("ok tester = %+v err=%v", vr, err)
	}
	errTester := testerOnly{Fake: plain, err: publish.Permanent(publish.CodeAuth, "Abgelaufen.", nil)}
	vr, err = publish.VerifyConnection(ctx, errTester, acc)
	if publish.ErrorCode(err) != publish.CodeAuth || vr.OK || vr.Status != publish.StatusExpired || vr.Message != "Abgelaufen." {
		t.Fatalf("err tester = %+v err=%v", vr, err)
	}

	// Unknown platform via Registry
	reg := publish.NewRegistry(plain)
	if vr, err := reg.VerifyConnection(ctx, publish.Account{Platform: "nope"}); err == nil || vr.OK || vr.Status != publish.StatusError {
		t.Fatalf("unknown registry verify = %+v err=%v", vr, err)
	}
	if _, err := reg.RefreshToken(ctx, publish.Account{Platform: "nope"}); publish.ErrorCode(err) != publish.CodeInvalidAccount {
		t.Fatalf("unknown registry refresh err = %v", err)
	}
	_ = time.Second
}
