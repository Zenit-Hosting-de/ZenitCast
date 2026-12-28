package brandstyle

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	UseVision      *bool
	AppSecret      string // optional Meta app secret for appsecret_proof
}

// ImportResult wraps an imported BrandStyleProfile with non-fatal warnings and
// an optional sanitized Vision-AI error message so failures remain visible.
type ImportResult struct {
	Profile     domain.BrandStyleProfile `json:"profile"`
	Warnings    []string                 `json:"warnings,omitempty"`
	VisionError string                   `json:"visionError,omitempty"`
}

// Options configure a brand style Service.
type Options struct {
	Accounts          AccountResolver
	GraphBaseURL      string
	HTTPClient        *http.Client // optional override for tests only
	WebsiteHTTPClient *http.Client // optional override for website token tests only
	Now               func() time.Time
	Vision            VisionAnalyzer
	Logger            *slog.Logger
}

// Service coordinates listing eligible accounts, fetching recent posts, and
// running the pure-Go brand style analyzer.
type Service struct {
	accounts      AccountResolver
	fetcher       *fetcher
	websiteClient *http.Client
	vision        VisionAnalyzer
	log           *slog.Logger
	now           func() time.Time
}

// NewService constructs a brand style import Service. When opts.HTTPClient is
// nil, a netguard-protected client blocking private and loopback hosts is used.
func NewService(opts Options) *Service {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		accounts:      opts.Accounts,
		fetcher:       newFetcher(opts.HTTPClient, opts.GraphBaseURL),
		websiteClient: opts.WebsiteHTTPClient,
		vision:        opts.Vision,
		log:           log,
		now:           nowFn,
	}
}

// VisionStatus reports whether an optional Vision analyzer is configured and
// ready to enrich brand style imports.
func (s *Service) VisionStatus(ctx context.Context) (ready bool, provider string) {
	if s == nil || s.vision == nil {
		return false, ""
	}
	return s.vision.Status(ctx)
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

const (
	maxManualCaptions     = 50
	maxManualCaptionRunes = 4000
	maxStyleNotesRunes    = 2000
)

func sanitizeManualCaptions(in []string) []string {
	if len(in) > maxManualCaptions {
		in = in[:maxManualCaptions]
	}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if utf8.RuneCountInString(trimmed) > maxManualCaptionRunes {
			trimmed = string([]rune(trimmed)[:maxManualCaptionRunes])
		}
		out = append(out, trimmed)
	}
	return out
}

func sanitizeStyleNotes(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if utf8.RuneCountInString(cleaned) > maxStyleNotesRunes {
		cleaned = string([]rune(cleaned)[:maxStyleNotesRunes])
	}
	return cleaned
}

// ImportFromAccount analyzes posts fetched from req.AccountID or falls back to
// req.ManualCaptions / req.StyleNotes when req.AccountID is nil.
func (s *Service) ImportFromAccount(ctx context.Context, req ImportRequest) (domain.BrandStyleProfile, error) {
	res, err := s.ImportFromAccountDetailed(ctx, req)
	if err != nil {
		return domain.BrandStyleProfile{}, err
	}
	return res.Profile, nil
}

// ImportFromAccountDetailed performs the same analysis as ImportFromAccount and
// also returns non-fatal warnings and any Vision-AI error message.
func (s *Service) ImportFromAccountDetailed(ctx context.Context, req ImportRequest) (ImportResult, error) {
	styleNotes := sanitizeStyleNotes(req.StyleNotes)
	if req.AccountID == nil {
		captions := sanitizeManualCaptions(req.ManualCaptions)
		if len(captions) == 0 && styleNotes == "" {
			return ImportResult{}, errors.New("bitte ein Konto auswählen oder mindestens einen Beispieltext bzw. Stilhinweis angeben")
		}
		return ImportResult{
			Profile: AnalyzeManual(captions, styleNotes, s.now()),
		}, nil
	}

	if s.accounts == nil {
		return ImportResult{}, errors.New("kein Konten-Resolver konfiguriert")
	}

	acc, err := s.accounts.ResolveAccount(ctx, *req.AccountID)
	if err != nil {
		return ImportResult{}, err
	}
	if strings.TrimSpace(req.AppSecret) != "" && strings.TrimSpace(acc.AppSecret) == "" {
		acc.AppSecret = strings.TrimSpace(req.AppSecret)
	}

	posts, sourcePlatform, handle, profileBio, fetchWarnings, err := s.fetcher.FetchPostsDetailed(ctx, acc, req.Limit)
	if err != nil {
		return ImportResult{}, err
	}
	if len(posts) == 0 {
		return ImportResult{}, errors.New("es wurden keine Beiträge zum Analysieren gefunden")
	}

	warnings := append([]string(nil), fetchWarnings...)
	var visionErrMsg string

	profile := Analyze(posts, styleNotes, s.now())
	useVision := req.UseVision == nil || *req.UseVision
	if useVision && s.vision != nil && hasDownloadedImages(posts) {
		if ready, _ := s.vision.Status(ctx); ready {
			vr, verr := s.vision.Analyze(ctx, VisionRequest{
				Posts:          posts,
				Palette:        profile.ColorPalette,
				StyleNotes:     styleNotes,
				SourcePlatform: sourcePlatform,
				SourceHandle:   handle,
				ProfileBio:     profileBio,
			})
			if verr == nil {
				profile = MergeVision(profile, vr, styleNotes)
			} else {
				visionErrMsg = sanitizeErrorForLog(verr)
				warnings = append(warnings, "Vision-KI-Analyse fehlgeschlagen: "+truncateRunes(visionErrMsg, 220))
				log := s.log
				if log == nil {
					log = slog.Default()
				}
				log.Warn("brand style vision analysis failed; falling back to local profile",
					"platform", sourcePlatform,
					"error", visionErrMsg,
				)
			}
		} else {
			warnings = append(warnings, "Vision-KI ist derzeit nicht konfiguriert; es wurde nur die lokale Analyse verwendet.")
		}
	}
	idCopy := *req.AccountID
	profile.SourceAccountID = &idCopy
	profile.SourcePlatform = sourcePlatform
	profile.SourceHandle = handle
	return ImportResult{
		Profile:     profile,
		Warnings:    warnings,
		VisionError: visionErrMsg,
	}, nil
}

func hasDownloadedImages(posts []FetchedPost) bool {
	for _, p := range posts {
		if len(p.ImageBytes) > 0 {
			return true
		}
		for _, extra := range p.ExtraImages {
			if len(extra) > 0 {
				return true
			}
		}
	}
	return false
}

var secretTokenRe = regexp.MustCompile(`(?i)(bearer\s+\S+|(?:sk|pk|AIza)[A-Za-z0-9_\-]{8,}|(?:api[_-]?key|token|secret)\s*[:=]\s*[^\s&"',;]+)`)

func sanitizeErrorForLog(err error) string {
	if err == nil {
		return ""
	}
	return secretTokenRe.ReplaceAllString(err.Error(), "[redacted]")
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
		if len(strings.TrimSpace(string(rec.Settings))) > 0 {
			if err := json.Unmarshal(rec.Settings, &ms); err != nil {
				return domain.StyleImportAccount{}, false
			}
		}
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
		if len(strings.TrimSpace(string(rec.Settings))) > 0 {
			if err := json.Unmarshal(rec.Settings, &bs); err != nil {
				return domain.StyleImportAccount{}, false
			}
		}
		item.Handle = strings.TrimPrefix(strings.TrimSpace(bs.Handle), "@")
		return item, true
	case "mastodon":
		var ms mastodonSettings
		if len(strings.TrimSpace(string(rec.Settings))) > 0 {
			if err := json.Unmarshal(rec.Settings, &ms); err != nil {
				return domain.StyleImportAccount{}, false
			}
		}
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
