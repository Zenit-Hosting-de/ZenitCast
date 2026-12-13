package meta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestInstagramCapabilitiesAndMediaValidation(t *testing.T) {
	_, srv := newFake(t)
	c := newConn(srv)
	ctx := context.Background()

	caps := c.CapabilitiesFor(ctx, igAccount(""))
	if !caps.Media || caps.MaxMedia != 10 {
		t.Fatalf("instagram caps = %+v, want Media=true MaxMedia=10", caps)
	}

	// Valid single Reel video with cover URL (no Settings.ImageURL needed)
	reel := publish.PostContent{
		Text: "Neues Reel",
		Media: []publish.MediaItem{{
			Kind:     publish.MediaVideo,
			URL:      "https://cdn.example/reel.mp4",
			CoverURL: "https://cdn.example/cover.jpg",
		}},
	}
	if is := c.ValidateFor(ctx, igAccount(""), reel); len(is) != 0 {
		t.Fatalf("valid reel issues = %+v", is)
	}

	// Invalid cover URL (http)
	badCover := publish.PostContent{
		Text: "Bad Cover",
		Media: []publish.MediaItem{{
			Kind:     publish.MediaVideo,
			URL:      "https://cdn.example/reel.mp4",
			CoverURL: "http://cdn.example/cover.jpg",
		}},
	}
	if is := c.ValidateFor(ctx, igAccount(""), badCover); len(is) == 0 || is[0].Code != IssueMediaInvalid {
		t.Fatalf("bad cover issues = %+v", is)
	}

	// Audio unsupported
	audio := publish.PostContent{
		Text:  "Audio",
		Media: []publish.MediaItem{{Kind: publish.MediaAudio, URL: "https://cdn.example/a.mp3"}},
	}
	if is := c.ValidateFor(ctx, igAccount(""), audio); len(is) == 0 || is[0].Code != IssueMediaInvalid {
		t.Fatalf("audio issues = %+v", is)
	}

	// 11 carousel items rejected
	items11 := make([]publish.MediaItem, 11)
	for i := range items11 {
		items11[i] = publish.MediaItem{Kind: publish.MediaImage, URL: "https://cdn.example/img.jpg"}
	}
	if is := c.ValidateFor(ctx, igAccount(""), publish.PostContent{Text: "Carousel", Media: items11}); len(is) == 0 || is[0].Code != IssueMediaInvalid {
		t.Fatalf("11 items issues = %+v", is)
	}
}

func TestPublishInstagramReelAndVideoPolling(t *testing.T) {
	f, srv := newFake(t)
	var createForm url.Values
	polls := 0
	f.on("POST /"+igID+"/media", func(w http.ResponseWriter, r *http.Request) {
		createForm = r.PostForm
		jsonReply(`{"id":"700"}`)(w, r)
	})
	f.on("GET /700", func(w http.ResponseWriter, r *http.Request) {
		polls++
		if polls < 3 {
			jsonReply(`{"status_code":"IN_PROGRESS"}`)(w, r)
			return
		}
		jsonReply(`{"status_code":"FINISHED"}`)(w, r)
	})
	f.on("POST /"+igID+"/media_publish", func(w http.ResponseWriter, r *http.Request) {
		if r.PostForm.Get("creation_id") != "700" {
			t.Errorf("creation_id = %q", r.PostForm.Get("creation_id"))
		}
		jsonReply(`{"id":"701"}`)(w, r)
	})
	f.on("GET /701", jsonReply(`{"permalink":"https://www.instagram.com/reel/xyz/","id":"701"}`))

	var slept []time.Duration
	c := newConn(srv, func(o *Options) {
		o.VideoContainerPollInterval = 9 * time.Second
		o.VideoContainerPollAttempts = 5
		o.Sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	})

	var saved json.RawMessage
	at := publish.Attempt{Number: 1, SaveState: func(_ context.Context, st json.RawMessage) error {
		saved = append([]byte(nil), st...)
		return nil
	}}
	res, err := c.Publish(publish.WithAttempt(context.Background(), at), igAccount(""), publish.PostContent{
		Text: "Unser neues Reel",
		Media: []publish.MediaItem{{
			Kind:     publish.MediaVideo,
			URL:      "https://cdn.example/reel.mp4",
			CoverURL: "https://cdn.example/thumb.jpg",
		}},
	}, "")
	if err != nil {
		t.Fatalf("Publish reel: %v", err)
	}
	if res.ExternalID != "701" || res.URL != "https://www.instagram.com/reel/xyz/" {
		t.Fatalf("res = %+v", res)
	}
	if createForm.Get("media_type") != "REELS" || createForm.Get("video_url") != "https://cdn.example/reel.mp4" ||
		createForm.Get("share_to_feed") != "true" || createForm.Get("cover_url") != "https://cdn.example/thumb.jpg" {
		t.Fatalf("reel form = %v", createForm)
	}
	if polls != 3 || len(slept) != 2 || slept[0] != 9*time.Second {
		t.Fatalf("video polling polls=%d slept=%v", polls, slept)
	}
	var st igAttemptState
	_ = json.Unmarshal(saved, &st)
	if st.ContainerID != "700" || !st.IsVideo {
		t.Fatalf("saved state = %+v", st)
	}
}

func TestPublishInstagramReelResumeUsesVideoPolling(t *testing.T) {
	f, srv := newFake(t)
	polls := 0
	f.on("GET /700", func(w http.ResponseWriter, r *http.Request) {
		polls++
		if polls <= 2 {
			jsonReply(`{"status_code":"IN_PROGRESS"}`)(w, r)
			return
		}
		jsonReply(`{"status_code":"FINISHED"}`)(w, r)
	})
	f.on("POST /"+igID+"/media_publish", jsonReply(`{"id":"701"}`))
	f.on("GET /701", jsonReply(`{"id":"701"}`))

	var slept []time.Duration
	c := newConn(srv, func(o *Options) {
		o.ContainerPollInterval = 1 * time.Second
		o.ContainerPollAttempts = 1
		o.VideoContainerPollInterval = 6 * time.Second
		o.VideoContainerPollAttempts = 4
		o.Sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	})

	at := publish.Attempt{Number: 2, State: json.RawMessage(`{"containerId":"700","isVideo":true}`)}
	res, err := c.Publish(publish.WithAttempt(context.Background(), at), igAccount(""), publish.PostContent{
		Text:  "Reel",
		Media: []publish.MediaItem{{Kind: publish.MediaVideo, URL: "https://cdn.example/reel.mp4"}},
	}, "")
	if err != nil || res.ExternalID != "701" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(slept) == 0 || slept[0] != 6*time.Second {
		t.Fatalf("expected video poll interval on resume, slept=%v", slept)
	}
}

func TestPublishInstagramCarouselMixedMedia(t *testing.T) {
	f, srv := newFake(t)
	var forms []url.Values
	nextID := 100
	videoChildPolls := 0

	f.on("POST /"+igID+"/media", func(w http.ResponseWriter, r *http.Request) {
		cp := url.Values{}
		for k, v := range r.PostForm {
			cp[k] = append([]string(nil), v...)
		}
		forms = append(forms, cp)
		nextID++
		id := map[int]string{101: "101", 102: "102", 103: "103"}[nextID]
		jsonReply(`{"id":"` + id + `"}`)(w, r)
	})
	// Video child 102 must be polled to FINISHED
	f.on("GET /102", func(w http.ResponseWriter, r *http.Request) {
		videoChildPolls++
		if videoChildPolls == 1 {
			jsonReply(`{"status_code":"IN_PROGRESS"}`)(w, r)
			return
		}
		jsonReply(`{"status_code":"FINISHED"}`)(w, r)
	})
	// Parent carousel container 103
	f.on("GET /103", jsonReply(`{"status_code":"FINISHED"}`))
	f.on("POST /"+igID+"/media_publish", func(w http.ResponseWriter, r *http.Request) {
		if r.PostForm.Get("creation_id") != "103" {
			t.Errorf("creation_id = %q", r.PostForm.Get("creation_id"))
		}
		jsonReply(`{"id":"200"}`)(w, r)
	})
	f.on("GET /200", jsonReply(`{"permalink":"https://www.instagram.com/p/carousel/","id":"200"}`))

	c := newConn(srv, func(o *Options) {
		o.VideoContainerPollInterval = time.Millisecond
		o.VideoContainerPollAttempts = 4
		o.Sleep = func(context.Context, time.Duration) error { return nil }
	})

	var saved json.RawMessage
	at := publish.Attempt{Number: 1, SaveState: func(_ context.Context, st json.RawMessage) error {
		saved = append([]byte(nil), st...)
		return nil
	}}
	res, err := c.Publish(publish.WithAttempt(context.Background(), at), igAccount(""), publish.PostContent{
		Text: "Karussell-Post",
		Media: []publish.MediaItem{
			{Kind: publish.MediaImage, URL: "https://cdn.example/1.jpg"},
			{Kind: publish.MediaVideo, URL: "https://cdn.example/2.mp4"},
		},
	}, "")
	if err != nil {
		t.Fatalf("Publish carousel: %v", err)
	}
	if res.ExternalID != "200" || res.URL != "https://www.instagram.com/p/carousel/" {
		t.Fatalf("res = %+v", res)
	}
	if len(forms) != 3 {
		t.Fatalf("expected 3 media calls (2 children + 1 parent), got %d", len(forms))
	}
	if forms[0].Get("is_carousel_item") != "true" || forms[0].Get("image_url") != "https://cdn.example/1.jpg" {
		t.Fatalf("child 0 = %v", forms[0])
	}
	if forms[1].Get("is_carousel_item") != "true" || forms[1].Get("media_type") != "VIDEO" || forms[1].Get("video_url") != "https://cdn.example/2.mp4" {
		t.Fatalf("child 1 = %v", forms[1])
	}
	if forms[2].Get("media_type") != "CAROUSEL" || forms[2].Get("children") != "101,102" || forms[2].Get("caption") != "Karussell-Post" {
		t.Fatalf("parent = %v", forms[2])
	}
	if videoChildPolls != 2 {
		t.Fatalf("expected 2 video child polls, got %d", videoChildPolls)
	}
	var st igAttemptState
	_ = json.Unmarshal(saved, &st)
	if st.ContainerID != "103" || len(st.ChildIDs) != 2 || !st.IsVideo {
		t.Fatalf("saved carousel state = %+v", st)
	}
}

func TestLongLivedTokenAutoRefreshAndExplicitRefresh(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	f, srv := newFake(t)

	exchangeCalls := 0
	f.on("GET /oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		exchangeCalls++
		q := r.URL.Query()
		if q.Get("grant_type") != "fb_exchange_token" || q.Get("fb_exchange_token") != "old-user-token" {
			t.Errorf("unexpected exchange query %v", q)
		}
		jsonReply(`{"access_token":"new-user-token","token_type":"bearer","expires_in":5184000}`)(w, r)
	})
	f.on("GET /me/accounts", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer new-user-token" {
			t.Errorf("accounts auth = %q", r.Header.Get("Authorization"))
		}
		jsonReply(`{"data":[{"id":"1111","name":"Zenit","access_token":"new-page-token"}]}`)(w, r)
	})
	f.on("GET /"+pageID, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer new-page-token" {
			graphErr(401, `{"error":{"message":"Session expired","code":190}}`, nil)(w, r)
			return
		}
		jsonReply(`{"id":"1111","name":"Zenit"}`)(w, r)
	})

	var persisted []publish.OAuthResult
	c := newConn(srv, func(o *Options) {
		o.Now = func() time.Time { return now }
		o.OnRefresh = func(_ context.Context, _ publish.Account, res publish.OAuthResult) error {
			persisted = append(persisted, res)
			return nil
		}
	})

	makeAcc := func(exp *time.Time) publish.Account {
		sj, _ := json.Marshal(Settings{PageID: pageID})
		cj, _ := json.Marshal(Credentials{
			PageAccessToken:    pageToken,
			UserAccessToken:    "old-user-token",
			UserTokenExpiresAt: exp,
		})
		return publish.Account{ID: uuid.New(), Platform: "meta", DisplayName: "Zenit", Settings: sj, Credentials: cj}
	}

	// 1. Proactive refresh when UserTokenExpiresAt is within refreshLeeway (2 days left)
	soon := now.Add(2 * 24 * time.Hour)
	vr, err := c.VerifyConnection(context.Background(), makeAcc(&soon))
	if err != nil || !vr.OK || vr.Status != publish.StatusConnected || !vr.CanRefresh || vr.NeedsRefresh {
		t.Fatalf("proactive verify = %+v err=%v", vr, err)
	}
	if len(persisted) != 1 || exchangeCalls != 1 {
		t.Fatalf("persisted=%d exchangeCalls=%d", len(persisted), exchangeCalls)
	}

	// 2. Reactive refresh when token is far from expiry but Graph returns 190
	far := now.Add(40 * 24 * time.Hour)
	vr2, err := c.VerifyConnection(context.Background(), makeAcc(&far))
	if err != nil || !vr2.OK {
		t.Fatalf("reactive verify = %+v err=%v", vr2, err)
	}
	if len(persisted) != 2 || exchangeCalls != 2 {
		t.Fatalf("persisted=%d exchangeCalls=%d", len(persisted), exchangeCalls)
	}

	// 3. Explicit RefreshToken
	res, err := c.RefreshToken(context.Background(), makeAcc(&far))
	if err != nil {
		t.Fatalf("RefreshToken: %v", err)
	}
	var nc Credentials
	_ = json.Unmarshal(res.Credentials, &nc)
	if nc.PageAccessToken != "new-page-token" || nc.UserAccessToken != "new-user-token" || res.ExpiresAt == nil {
		t.Fatalf("refreshed creds = %+v res=%+v", nc, res)
	}

	// 4. Legacy account with only PageAccessToken: RefreshToken fails cleanly with CodeAuth
	legacy := account(Settings{PageID: pageID})
	if _, err := c.RefreshToken(context.Background(), legacy); publish.ErrorCode(err) != publish.CodeAuth {
		t.Fatalf("legacy RefreshToken err = %v", err)
	}
}
