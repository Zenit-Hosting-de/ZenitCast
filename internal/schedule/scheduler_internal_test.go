package schedule

import (
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestAlreadyPostedResult(t *testing.T) {
	t.Parallel()

	redisRes := publish.PublishResult{ExternalID: "redis-id", URL: "https://example.org/redis"}

	cases := []struct {
		name       string
		pub        *domain.Publication
		posted     publish.PublishResult
		havePosted bool
		wantOK     bool
		wantRes    publish.PublishResult
	}{
		{
			name:   "nil publication even with redis result",
			pub:    nil,
			posted: redisRes, havePosted: true,
			wantOK: false,
		},
		{
			name:   "pending publication without external id or redis result",
			pub:    &domain.Publication{Status: domain.PublicationPending},
			wantOK: false,
		},
		{
			name: "published publication uses stored fields",
			pub: &domain.Publication{
				Status:         domain.PublicationPublished,
				ExternalPostID: "db-id",
				ExternalURL:    "https://example.org/db",
			},
			posted: redisRes, havePosted: true,
			wantOK:  true,
			wantRes: publish.PublishResult{ExternalID: "db-id", URL: "https://example.org/db"},
		},
		{
			name: "pending publication with external id uses stored fields",
			pub: &domain.Publication{
				Status:         domain.PublicationPending,
				ExternalPostID: "db-id",
				ExternalURL:    "https://example.org/db",
			},
			posted: redisRes, havePosted: true,
			wantOK:  true,
			wantRes: publish.PublishResult{ExternalID: "db-id", URL: "https://example.org/db"},
		},
		{
			name:   "pending publication without external id reuses redis result",
			pub:    &domain.Publication{Status: domain.PublicationPending},
			posted: redisRes, havePosted: true,
			wantOK:  true,
			wantRes: redisRes,
		},
		{
			name:   "published publication without external id does not overwrite with redis result",
			pub:    &domain.Publication{Status: domain.PublicationPublished, ExternalURL: "https://example.org/db"},
			posted: redisRes, havePosted: true,
			wantOK:  true,
			wantRes: publish.PublishResult{URL: "https://example.org/db"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := alreadyPostedResult(tc.pub, tc.posted, tc.havePosted)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (res=%+v)", ok, tc.wantOK, got)
			}
			if got != tc.wantRes {
				t.Fatalf("res = %+v, want %+v", got, tc.wantRes)
			}
		})
	}
}
