package brandstyle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// AccountResolver provides connected social accounts and their decrypted
// credentials to the brand style importer.
type AccountResolver interface {
	ListAccounts(ctx context.Context) ([]AccountRecord, error)
	ResolveAccount(ctx context.Context, id uuid.UUID) (AccountRecord, error)
}

// ImportRequest requests a brand style import from an existing account or,
// when AccountID is nil, from manual caption samples and style notes.
type ImportRequest struct {
	AccountID      *uuid.UUID
	Limit          int
	ManualCaptions []string
	StyleNotes     string
}

// Options configure a brand style Service.
type Options struct {
	Accounts     AccountResolver
	GraphBaseURL string
	HTTPClient   *http.Client // optional override for tests only
	Now          func() time.Time
}

// Service coordinates listing eligible accounts, fetching recent posts, and
// running the pure-Go brand style analyzer.
type Service struct {
	accounts AccountResolver
	fetcher  *fetcher
	now      func() time.Time
}

// NewService constructs a brand style import Service. When opts.HTTPClient is
// nil, a netguard-protected client blocking private and loopback hosts is used.
func NewService(opts Options) *Service {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Service{
		accounts: opts.Accounts,
		fetcher:  newFetcher(opts.HTTPClient, opts.GraphBaseURL),
		now:      nowFn,
	}
}

// ListEligibleAccounts returns connected accounts that support brand style
// import, marking Instagram accounts as recommended and sorting them first.
func (s *Service) ListEligibleAccounts(ctx context.Context) ([]domain.StyleImportAccount, error) {
	if s.accounts == nil {
		return []domain.StyleImportAccount{}, nil
	}
	records, err := s.accounts.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]domain.StyleImportAccount, 0, len(records))
	for _, rec := range records {
		item, ok := toStyleImportAccount(rec)
		if !ok {
			continue
		}
		out = append(out, item)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Recommended != out[j].Recommended {
			return out[i].Recommended
		}
		ai := isAccountActive(out[i].Status)
		aj := isAccountActive(out[j].Status)
		if ai != aj {
			return ai
		}
		pi := platformSortRank(out[i].Platform)
		pj := platformSortRank(out[j].Platform)
		if pi != pj {
			return pi < pj
		}
		return strings.ToLower(out[i].DisplayName) < strings.ToLower(out[j].DisplayName)
	})
	return out, nil
}

// ImportFromAccount analyzes posts fetched from req.AccountID or falls back to
// req.ManualCaptions / req.StyleNotes when req.AccountID is nil.
func (s *Service) ImportFromAccount(ctx context.Context, req ImportRequest) (domain.BrandStyleProfile, error) {
	if req.AccountID == nil {
		hasCaption := false
		for _, c := range req.ManualCaptions {
			if strings.TrimSpace(c) != "" {
				hasCaption = true
				break
			}
		}
		if !hasCaption && strings.TrimSpace(req.StyleNotes) == "" {
			return domain.BrandStyleProfile{}, errors.New("Bitte ein Konto auswählen oder mindestens einen Beispieltext bzw. Stilhinweis angeben")
		}
		return AnalyzeManual(req.ManualCaptions, req.StyleNotes, s.now()), nil
	}

	if s.accounts == nil {
		return domain.BrandStyleProfile{}, errors.New("Kein Konten-Resolver konfiguriert")
	}

	acc, err := s.accounts.ResolveAccount(ctx, *req.AccountID)
	if err != nil {
		return domain.BrandStyleProfile{}, err
	}

	posts, sourcePlatform, handle, err := s.fetcher.FetchPosts(ctx, acc, req.Limit)
	if err != nil {
		return domain.BrandStyleProfile{}, err
	}
	if len(posts) == 0 {
		return domain.BrandStyleProfile{}, errors.New("Es wurden keine Beiträge zum Analysieren gefunden")
	}

	profile := Analyze(posts, req.StyleNotes, s.now())
	idCopy := *req.AccountID
	profile.SourceAccountID = &idCopy
	profile.SourcePlatform = sourcePlatform
	profile.SourceHandle = handle
	return profile, nil
}

func toStyleImportAccount(rec AccountRecord) (domain.StyleImportAccount, bool) {
	platform := strings.ToLower(strings.TrimSpace(rec.Platform))
	item := domain.StyleImportAccount{
		ID:          rec.ID,
		Platform:    platform,
		DisplayName: strings.TrimSpace(rec.DisplayName),
		Status:      strings.TrimSpace(rec.Status),
	}

	switch platform {
	case "meta":
		var ms metaSettings
		_ = json.Unmarshal(rec.Settings, &ms)
		if strings.EqualFold(strings.TrimSpace(ms.Target), "instagram") {
			item.Target = "instagram"
			item.Recommended = true
			item.Handle = strings.TrimPrefix(strings.TrimSpace(ms.InstagramUsername), "@")
		} else {
			item.Target = "page"
			item.Handle = strings.TrimSpace(ms.PageName)
		}
		return item, true
	case "bluesky":
		var bs blueskySettings
		_ = json.Unmarshal(rec.Settings, &bs)
		item.Handle = strings.TrimPrefix(strings.TrimSpace(bs.Handle), "@")
		return item, true
	case "mastodon":
		var ms mastodonSettings
		_ = json.Unmarshal(rec.Settings, &ms)
		item.Handle = strings.TrimPrefix(strings.TrimSpace(ms.Username), "@")
		return item, true
	default:
		return domain.StyleImportAccount{}, false
	}
}

func isAccountActive(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "connected", "active", "ready":
		return true
	default:
		return false
	}
}

func platformSortRank(platform string) int {
	switch platform {
	case "meta":
		return 0
	case "bluesky":
		return 1
	case "mastodon":
		return 2
	default:
		return 9
	}
}
