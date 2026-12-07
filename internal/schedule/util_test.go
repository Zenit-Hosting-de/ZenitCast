package schedule_test

import (
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

func storeUpdate() store.DraftStatusUpdate { return store.DraftStatusUpdate{By: "test"} }

func contentOf(d *domain.PlatformDraft, text string) store.DraftContent {
	return store.DraftContent{Text: text, Hashtags: d.Hashtags, LinkURL: d.LinkURL, AccountID: d.AccountID}
}

func redisZ(member string, score float64) redis.Z { return redis.Z{Score: score, Member: member} }
