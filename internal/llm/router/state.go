package router

import (
	"context"
	"encoding/json"
	"errors"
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
	Until  time.Time `json:"until"`
	Reason string    `json:"reason,omitempty"`
}

// Pause stores a pause that expires at until. A time in the past is a no-op.
func (s *RedisState) Pause(ctx context.Context, adapter string, until time.Time, reason string) error {
	ttl := time.Until(until)
	if ttl <= 0 {
		return nil
	}
	b, _ := json.Marshal(pauseValue{Until: until.UTC(), Reason: reason})
	return s.rdb.Set(ctx, s.keys.Paused(adapter), b, ttl).Err()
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
	if err := json.Unmarshal(b, &v); err != nil || !v.Until.After(time.Now()) {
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
