package store_test

import (
	"errors"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestFlowPromptsAndMediaInboxRoundtrip(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)

	camp := &domain.Campaign{Slug: "summer-flow", Name: "Summer Flow", Active: true}
	must(t, s.CreateCampaign(c, camp))

	fp := &domain.FlowPrompt{
		CampaignID:        &camp.ID,
		Title:             "Gameserver Launch Reel",
		TargetPlatform:    "tiktok",
		AspectRatio:       "9:16",
		DurationSec:       8,
		Scene:             "Futuristic server rack powering up in a dark studio",
		CameraMovement:    "Smooth dolly-in on a 35mm lens",
		Lighting:          "Cyan rim light with warm LED accents",
		Style:             "Photorealistic 4K tech cinematography",
		FullPrompt:        "Vertical 9:16 video, 8 seconds. Futuristic server rack powering up...",
		SuggestedHashtags: []string{"ZenitHosting", "Gameserver"},
		CreatedBy:         "editor",
	}
	must(t, s.CreateFlowPrompt(c, fp))
	gotFP, err := s.GetFlowPrompt(c, fp.ID)
	must(t, err)
	if gotFP.Title != fp.Title || gotFP.AspectRatio != "9:16" || len(gotFP.SuggestedHashtags) != 2 {
		t.Fatalf("unexpected flow prompt: %+v", gotFP)
	}
	listFP, err := s.ListFlowPrompts(c, store.FlowPromptFilter{CampaignID: &camp.ID, AspectRatio: "9:16"})
	must(t, err)
	if len(listFP) != 1 || listFP[0].ID != fp.ID {
		t.Fatalf("unexpected flow prompt list: %+v", listFP)
	}

	item := &domain.MediaInboxItem{
		Filename:     "flow_clip.mp4",
		OriginalName: "flow_clip.mp4",
		MimeType:     "video/mp4",
		MediaKind:    domain.MediaKindVideo,
		SizeBytes:    2048,
		SHA256Hash:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		StoragePath:  "/tmp/flow_clip.mp4",
		Width:        1080,
		Height:       1920,
		DurationSec:  8.0,
		AspectRatio:  "9:16",
		Source:       domain.MediaSourceUpload,
		Status:       domain.MediaInboxReady,
		CampaignID:   &camp.ID,
		FlowPromptID: &fp.ID,
		Options:      domain.MediaInboxOptions{AutoMatch: true, AutoCaptions: true},
		CreatedBy:    "editor",
	}
	must(t, s.CreateMediaInboxItem(c, item))

	dup := *item
	dup.ID = [16]byte{}
	if err := s.CreateMediaInboxItem(c, &dup); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected conflict on duplicate sha256, got %v", err)
	}

	byHash, err := s.GetMediaInboxItemBySHA256(c, item.SHA256Hash)
	must(t, err)
	if byHash.ID != item.ID || byHash.Width != 1080 {
		t.Fatalf("unexpected byHash: %+v", byHash)
	}

	item.Status = domain.MediaInboxQueued
	item.StatusMessage = "In Review-Queue übergeben"
	item.Triggers.ReviewQueue = &domain.MediaTriggerState{Status: "QUEUED"}
	must(t, s.UpdateMediaInboxItem(c, item))

	counts, err := s.CountMediaInboxByStatus(c)
	must(t, err)
	if counts[domain.MediaInboxQueued] != 1 {
		t.Fatalf("unexpected counts: %+v", counts)
	}

	must(t, s.DeleteMediaInboxItem(c, item.ID))
	must(t, s.DeleteFlowPrompt(c, fp.ID))
}
