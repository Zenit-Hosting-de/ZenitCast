package schedule

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func marshal(v any) (json.RawMessage, error) { return json.Marshal(v) }

func score(t time.Time) float64 { return float64(t.UnixMilli()) }

// indexAdd adds planned entries to the Redis index. Failures are logged:
// the index is only an accelerator.
func (s *Service) indexAdd(ctx context.Context, entries ...domain.ScheduleEntry) {
	if len(entries) == 0 {
		return
	}
	zs := make([]redis.Z, 0, len(entries))
	for _, e := range entries {
		zs = append(zs, redis.Z{Score: score(e.PlannedAt), Member: e.ID.String()})
	}
	if err := s.cfg.Redis.ZAdd(context.WithoutCancel(ctx), s.IndexKey(), zs...).Err(); err != nil {
		s.log.Warn("schedule index add failed", "err", err)
	}
}

func (s *Service) indexRemove(ctx context.Context, ids ...uuid.UUID) {
	if len(ids) == 0 {
		return
	}
	members := make([]any, len(ids))
	for i, id := range ids {
		members[i] = id.String()
	}
	if err := s.cfg.Redis.ZRem(context.WithoutCancel(ctx), s.IndexKey(), members...).Err(); err != nil {
		s.log.Warn("schedule index remove failed", "err", err)
	}
}

// RebuildIndex replaces the Redis index with the PLANNED entries of
// SCHEDULED drafts within the horizon (plus one day).
func (s *Service) RebuildIndex(ctx context.Context) error {
	entries, err := s.st.ListPlannedEntries(ctx, s.now().Add(s.cfg.Horizon+24*time.Hour))
	if err != nil {
		return err
	}
	key := s.IndexKey()
	if len(entries) == 0 {
		return s.cfg.Redis.Del(ctx, key).Err()
	}
	tmp := key + ":rebuild:" + uuid.NewString()
	_, err = s.cfg.Redis.TxPipelined(ctx, func(p redis.Pipeliner) error {
		const chunk = 500
		for i := 0; i < len(entries); i += chunk {
			end := min(i+chunk, len(entries))
			zs := make([]redis.Z, 0, end-i)
			for _, e := range entries[i:end] {
				zs = append(zs, redis.Z{Score: score(e.PlannedAt), Member: e.ID.String()})
			}
			p.ZAdd(ctx, tmp, zs...)
		}
		p.Expire(ctx, tmp, 5*time.Minute)
		p.Rename(ctx, tmp, key)
		p.Persist(ctx, key)
		return nil
	})
	return err
}

// indexHasDue reports whether the index holds an entry due at now. ok is
// false when Redis could not be asked.
func (s *Service) indexHasDue(ctx context.Context, now time.Time) (due, ok bool) {
	ids, err := s.cfg.Redis.ZRangeByScore(ctx, s.IndexKey(), &redis.ZRangeBy{
		Min: "-inf", Max: strconv.FormatInt(now.UnixMilli(), 10), Count: 1,
	}).Result()
	if err != nil {
		s.log.Warn("schedule index query failed", "err", err)
		return false, false
	}
	return len(ids) > 0, true
}

var unlockScript = redis.NewScript(`if redis.call("get", KEYS[1]) == ARGV[1] then return redis.call("del", KEYS[1]) else return 0 end`)

// lockDraft takes the per-draft publishing lock. It returns a release
// function, or ok=false when another worker holds the lock.
func (s *Service) lockDraft(ctx context.Context, draftID uuid.UUID) (release func(), ok bool, err error) {
	token := uuid.NewString()
	key := s.lockKey(draftID)
	ok, err = s.cfg.Redis.SetNX(ctx, key, token, s.cfg.LockTTL).Result()
	if err != nil || !ok {
		return func() {}, false, err
	}
	return func() {
		if err := unlockScript.Run(context.WithoutCancel(ctx), s.cfg.Redis, []string{key}, token).Err(); err != nil {
			s.log.Warn("schedule unlock failed", "draft", draftID, "err", err)
		}
	}, true, nil
}
