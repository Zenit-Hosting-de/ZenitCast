package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
)

// State is the shared adapter state the router consults and updates.
type State interface {
	// PausedUntil returns the end of an active pause (zero if not paused).
	PausedUntil(ctx context.Context, adapter string) (time.Time, error)
	Pause(ctx context.Context, adapter string, until time.Time, reason string) error
	Unpause(ctx context.Context, adapter string) error
	// Health returns the last known health ("" if unknown).
	Health(ctx context.Context, adapter string) (domain.AdapterHealth, error)
	SetHealth(ctx context.Context, adapter string, h domain.AdapterHealth) error
	// NextRoundRobin returns a monotonically increasing counter per task.
	NextRoundRobin(ctx context.Context, task string) (int64, error)
}

// HealthTTL is how long a stored health value stays valid.
const HealthTTL = 7 * 24 * time.Hour

// RedisState implements State with Redis keys below a prefix:
// <prefix>llm:paused:<adapter> (TTL until the reset time),
// <prefix>llm:health:<adapter> and <prefix>llm:rr:<task>.
type RedisState struct {
	rdb  redis.UniversalClient
	keys jobs.Keys
}

// NewRedisState returns a Redis-backed State.
func NewRedisState(rdb redis.UniversalClient, prefix string) *RedisState {
	return &RedisState{rdb: rdb, keys: jobs.Keys{Prefix: prefix}}
}

type pauseValue struct {
	Until   time.Time `json:"until"`
	UntilMs int64     `json:"untilMs,omitempty"`
	Reason  string    `json:"reason,omitempty"`
}

// pauseScript stores a pause only when no longer active pause exists.
// KEYS: pause key. ARGV: json payload, ttl (ms), until (Unix ms).
var pauseScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if cur then
  local ok, doc = pcall(cjson.decode, cur)
  if ok and type(doc) == 'table' then
    local newMs = tonumber(ARGV[3])
    if type(doc.untilMs) == 'number' then
      if doc.untilMs >= newMs then
        return 0
      end
    else
      local pttl = redis.call('PTTL', KEYS[1])
      if pttl > tonumber(ARGV[2]) then
        return 0
      end
    end
  end
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', tonumber(ARGV[2]))
return 1`)

// Pause stores a pause that expires at until. A time in the past is a no-op.
// A shorter pause never overwrites a longer active pause.
func (s *RedisState) Pause(ctx context.Context, adapter string, until time.Time, reason string) error {
	ttl := time.Until(until)
	if ttl <= 0 {
		return nil
	}
	ttlMs := ttl.Milliseconds()
	if ttlMs < 1 {
		ttlMs = 1
	}
	u := until.UTC()
	b, err := json.Marshal(pauseValue{Until: u, UntilMs: u.UnixMilli(), Reason: reason})
	if err != nil {
		return err
	}
	return pauseScript.Run(ctx, s.rdb, []string{s.keys.Paused(adapter)}, b, ttlMs, u.UnixMilli()).Err()
}

// PausedUntil implements State.
func (s *RedisState) PausedUntil(ctx context.Context, adapter string) (time.Time, error) {
	until, _, err := s.PauseInfo(ctx, adapter)
	return until, err
}

// PauseInfo returns the active pause and its reason (zero time if none).
func (s *RedisState) PauseInfo(ctx context.Context, adapter string) (time.Time, string, error) {
	b, err := s.rdb.Get(ctx, s.keys.Paused(adapter)).Bytes()
	if errors.Is(err, redis.Nil) {
		return time.Time{}, "", nil
	}
	if err != nil {
		return time.Time{}, "", err
	}
	var v pauseValue
	if err := json.Unmarshal(b, &v); err != nil {
		_ = s.rdb.Del(ctx, s.keys.Paused(adapter)).Err()
		return time.Time{}, "", fmt.Errorf("router: corrupt pause state for %q: %w", adapter, err)
	}
	if !v.Until.After(time.Now()) {
		return time.Time{}, "", nil
	}
	return v.Until, v.Reason, nil
}

// Unpause removes a pause.
func (s *RedisState) Unpause(ctx context.Context, adapter string) error {
	return s.rdb.Del(ctx, s.keys.Paused(adapter)).Err()
}

// Health implements State.
func (s *RedisState) Health(ctx context.Context, adapter string) (domain.AdapterHealth, error) {
	v, err := s.rdb.Get(ctx, s.keys.Health(adapter)).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return domain.AdapterHealth(v), err
}

// SetHealth implements State. PAUSED is not stored (the pause key carries
// it); an empty health deletes the value.
func (s *RedisState) SetHealth(ctx context.Context, adapter string, h domain.AdapterHealth) error {
	if h == "" {
		return s.rdb.Del(ctx, s.keys.Health(adapter)).Err()
	}
	if h == domain.HealthPaused {
		return nil
	}
	return s.rdb.Set(ctx, s.keys.Health(adapter), string(h), HealthTTL).Err()
}

// NextRoundRobin implements State.
func (s *RedisState) NextRoundRobin(ctx context.Context, task string) (int64, error) {
	return s.rdb.Incr(ctx, s.keys.RoundRobin(task)).Result()
}
