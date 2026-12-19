package linkedin

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// TestPublishDuplicateRetryDecision covers when a 422 "duplicate" on a retry
// is taken as the post of the earlier attempt.
func TestPublishDuplicateRetryDecision(t *testing.T) {
	first := testNow.Add(-time.Hour)
	created := func(ms string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"createdAt":` + ms + `}`)) }
	}
	ms := func(t time.Time) string { return strconv.FormatInt(t.UnixMilli(), 10) }
	tests := []struct {
		name     string
		message  string
		lookup   http.HandlerFunc
		attempt  *publish.Attempt
		wantOK   bool
		wantGets int
	}{
		{name: "within skew", lookup: created(ms(first.Add(-59 * time.Second))),
			attempt: &publish.Attempt{Number: 2, FirstAttemptAt: first}, wantOK: true, wantGets: 1},
		{name: "just before skew", lookup: created(ms(first.Add(-61 * time.Second))),
			attempt: &publish.Attempt{Number: 2, FirstAttemptAt: first}, wantGets: 1},
		{name: "no first attempt time skips lookup",
			attempt: &publish.Attempt{Number: 3}, wantOK: true},
		{name: "lookup fails fails closed", lookup: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
			attempt: &publish.Attempt{Number: 2, FirstAttemptAt: first}, wantGets: 1},
		{name: "createdAt missing fails closed", lookup: created("0"),
			attempt: &publish.Attempt{Number: 2, FirstAttemptAt: first}, wantGets: 1},
		{name: "duplicate without urn", message: "Content is a duplicate",
			attempt: &publish.Attempt{Number: 2, FirstAttemptAt: first}},
		{name: "first attempt never resolves", lookup: created(ms(first)),
			attempt: &publish.Attempt{Number: 1, FirstAttemptAt: first}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := tt.message
			if msg == "" {
				msg = "Content is a duplicate of urn:li:share:123456"
			}
			var gets atomic.Int32
			f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/rest/posts":
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"message":"` + msg + `","status":422}`))
				case r.Method == http.MethodGet && r.URL.EscapedPath() == "/rest/posts/urn%3Ali%3Ashare%3A123456" && tt.lookup != nil:
					gets.Add(1)
					tt.lookup(w, r)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
					w.WriteHeader(404)
				}
			})
			ctx := publish.WithAttempt(context.Background(), *tt.attempt)
			res, err := f.c.Publish(ctx, account(t, validCreds()), publish.PostContent{Text: "x"}, "k")
			if int(gets.Load()) != tt.wantGets {
				t.Fatalf("lookups %d, want %d", gets.Load(), tt.wantGets)
			}
			if tt.wantOK {
				if err != nil || res.ExternalID != "urn:li:share:123456" {
					t.Fatalf("res %+v err %v", res, err)
				}
				return
			}
			if publish.ErrorCode(err) != publish.CodeRejected || publish.IsTransient(err) {
				t.Fatalf("err %v, want permanent rejection", err)
			}
		})
	}
}
