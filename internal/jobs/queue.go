package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Consumer group names.
const (
	WorkerGroup = "worker"
	AppGroup    = "app"
)

// payloadField is the stream entry field that holds the JSON payload.
const payloadField = "p"

// Keys builds the Redis key names below a prefix (e.g. "zc:").
type Keys struct{ Prefix string }

func (k Keys) Jobs() string                 { return k.Prefix + "llm:jobs" }
func (k Keys) Results() string              { return k.Prefix + "llm:results" }
func (k Keys) Delayed() string              { return k.Prefix + "llm:delayed" }
func (k Keys) Paused(adapter string) string { return k.Prefix + "llm:paused:" + adapter }
func (k Keys) Health(adapter string) string { return k.Prefix + "llm:health:" + adapter }
func (k Keys) RoundRobin(task string) string {
	return k.Prefix + "llm:rr:" + task
}
func (k Keys) Control() string               { return k.Prefix + "worker:control" }
func (k Keys) WorkerAlive() string           { return k.Prefix + "worker:alive" }
func (k Keys) Session(id string) string      { return k.Prefix + "session:" + id }
func (k Keys) SessionMeta(id string) string  { return k.Prefix + "session:" + id + ":meta" }
func (k Keys) Reply(commandID string) string { return k.Prefix + "reply:" + commandID }

// Delivery is one job read from the stream.
type Delivery struct {
	StreamID string
	Job      Job
	// Err is set when the payload could not be decoded; Job.ID may still
	// be set if it could be recovered.
	Err error
}

// Queue wraps the Redis streams used by app and worker. Safe for
// concurrent use.
type Queue struct {
	rdb  redis.UniversalClient
	keys Keys
	// ResultsMaxLen trims the results stream approximately (default 10000).
	ResultsMaxLen int64
}

// NewQueue returns a Queue for the given key prefix.
func NewQueue(rdb redis.UniversalClient, prefix string) *Queue {
	return &Queue{rdb: rdb, keys: Keys{Prefix: prefix}, ResultsMaxLen: 10000}
}

// Keys returns the key builder.
func (q *Queue) Keys() Keys { return q.keys }

// Redis returns the client.
func (q *Queue) Redis() redis.UniversalClient { return q.rdb }

// EnsureGroups creates the consumer groups (idempotent): "worker" on the
// jobs and control streams, "app" on the results stream.
func (q *Queue) EnsureGroups(ctx context.Context) error {
	for _, g := range [][2]string{{q.keys.Jobs(), WorkerGroup}, {q.keys.Control(), WorkerGroup}, {q.keys.Results(), AppGroup}} {
		if err := ensureGroup(ctx, q.rdb, g[0], g[1]); err != nil {
			return err
		}
	}
	return nil
}

func ensureGroup(ctx context.Context, rdb redis.UniversalClient, stream, group string) error {
	err := rdb.XGroupCreateMkStream(ctx, stream, group, "0").Err()
	if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return fmt.Errorf("jobs: create group %s on %s: %w", group, stream, err)
	}
	return nil
}

// Publish appends a job to the jobs stream.
func (q *Queue) Publish(ctx context.Context, job Job) error {
	b, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return q.rdb.XAdd(ctx, &redis.XAddArgs{Stream: q.keys.Jobs(), Values: []any{payloadField, b}}).Err()
}

// PublishDelayed stores a job in the delayed set; the mover appends it to
// the jobs stream at the given time.
func (q *Queue) PublishDelayed(ctx context.Context, job Job, at time.Time) error {
	b, err := json.Marshal(job)
	if err != nil {
		return err
	}
	return q.rdb.ZAdd(ctx, q.keys.Delayed(), redis.Z{Score: float64(at.UnixMilli()), Member: b}).Err()
}

// moveScript atomically moves due members of the delayed ZSET to the jobs
// stream. KEYS: delayed, jobs. ARGV: now (ms), limit, field.
var moveScript = redis.NewScript(`
local due = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', ARGV[1], 'LIMIT', 0, tonumber(ARGV[2]))
for _, m in ipairs(due) do
  redis.call('XADD', KEYS[2], '*', ARGV[3], m)
  redis.call('ZREM', KEYS[1], m)
end
return #due`)

// MoveDue moves delayed jobs that are due at now into the jobs stream and
// returns how many were moved.
func (q *Queue) MoveDue(ctx context.Context, now time.Time) (int, error) {
	total := 0
	for {
		n, err := moveScript.Run(ctx, q.rdb, []string{q.keys.Delayed(), q.keys.Jobs()},
			now.UnixMilli(), 100, payloadField).Int()
		if err != nil {
			return total, err
		}
		total += n
		if n < 100 {
			return total, nil
		}
	}
}

// RunMover calls MoveDue every interval (default 1s) until ctx ends.
func (q *Queue) RunMover(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		_, _ = q.MoveDue(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Consume reads up to count new jobs for the consumer, blocking up to
// block. It returns no deliveries (and no error) on timeout.
func (q *Queue) Consume(ctx context.Context, consumer string, count int64, block time.Duration) ([]Delivery, error) {
	res, err := q.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: WorkerGroup, Consumer: consumer, Streams: []string{q.keys.Jobs(), ">"},
		Count: count, Block: block,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Delivery
	for _, s := range res {
		for _, m := range s.Messages {
			out = append(out, decodeJob(m))
		}
	}
	return out, nil
}

func decodeJob(m redis.XMessage) Delivery {
	d := Delivery{StreamID: m.ID}
	raw, ok := m.Values[payloadField].(string)
	if !ok {
		d.Err = errors.New("jobs: stream entry without payload")
		return d
	}
	if err := json.Unmarshal([]byte(raw), &d.Job); err != nil {
		d.Err = fmt.Errorf("jobs: decode job: %w", err)
	}
	return d
}

// Reclaimed is a job taken over from a dead consumer.
type Reclaimed struct {
	Delivery
	// Deliveries is how often the entry was delivered (including this one).
	Deliveries int64
}

// Reclaim takes over jobs that have been pending longer than minIdle
// (XAUTOCLAIM) and returns them with their delivery counts.
func (q *Queue) Reclaim(ctx context.Context, consumer string, minIdle time.Duration, count int64) ([]Reclaimed, error) {
	if count <= 0 {
		return nil, nil
	}
	var out []Reclaimed
	start := "0-0"
	for {
		remaining := count - int64(len(out))
		if remaining <= 0 {
			return out, nil
		}
		msgs, next, err := q.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
			Stream: q.keys.Jobs(), Group: WorkerGroup, Consumer: consumer,
			MinIdle: minIdle, Start: start, Count: remaining,
		}).Result()
		if err != nil {
			return out, err
		}
		for _, m := range msgs {
			r := Reclaimed{Delivery: decodeJob(m), Deliveries: 1}
			p, err := q.rdb.XPendingExt(ctx, &redis.XPendingExtArgs{
				Stream: q.keys.Jobs(), Group: WorkerGroup, Start: m.ID, End: m.ID, Count: 1,
			}).Result()
			if err == nil && len(p) == 1 {
				r.Deliveries = p[0].RetryCount
			}
			out = append(out, r)
		}
		if next == "0-0" || next == "" || int64(len(out)) >= count {
			return out, nil
		}
		start = next
	}
}

// Touch resets the idle time of a pending job so it is not reclaimed while
// it is still running (heartbeat).
func (q *Queue) Touch(ctx context.Context, consumer, streamID string) error {
	return q.rdb.XClaimJustID(ctx, &redis.XClaimArgs{
		Stream: q.keys.Jobs(), Group: WorkerGroup, Consumer: consumer, MinIdle: 0, Messages: []string{streamID},
	}).Err()
}

// Ack acknowledges and deletes a job entry (deleting removes injected
// secrets from Redis).
func (q *Queue) Ack(ctx context.Context, streamID string) error {
	_, err := q.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.XAck(ctx, q.keys.Jobs(), WorkerGroup, streamID)
		p.XDel(ctx, q.keys.Jobs(), streamID)
		return nil
	})
	return err
}

// PublishMessage appends a message to the results stream.
func (q *Queue) PublishMessage(ctx context.Context, m Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return q.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: q.keys.Results(), MaxLen: q.ResultsMaxLen, Approx: true, Values: []any{payloadField, b},
	}).Err()
}

// MessageDelivery is one results-stream entry.
type MessageDelivery struct {
	StreamID string
	Message  Message
	Err      error
}

func decodeMessage(m redis.XMessage) MessageDelivery {
	d := MessageDelivery{StreamID: m.ID}
	raw, ok := m.Values[payloadField].(string)
	if !ok {
		d.Err = errors.New("jobs: stream entry without payload")
		return d
	}
	if err := json.Unmarshal([]byte(raw), &d.Message); err != nil {
		d.Err = fmt.Errorf("jobs: decode message: %w", err)
	}
	return d
}

// ConsumeMessages reads results-stream entries for the "app" group.
func (q *Queue) ConsumeMessages(ctx context.Context, consumer string, count int64, block time.Duration) ([]MessageDelivery, error) {
	res, err := q.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: AppGroup, Consumer: consumer, Streams: []string{q.keys.Results(), ">"},
		Count: count, Block: block,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []MessageDelivery
	for _, s := range res {
		for _, m := range s.Messages {
			out = append(out, decodeMessage(m))
		}
	}
	return out, nil
}

// ReclaimMessages takes over results entries pending longer than minIdle.
func (q *Queue) ReclaimMessages(ctx context.Context, consumer string, minIdle time.Duration, count int64) ([]MessageDelivery, error) {
	ds, _, err := q.ReclaimMessagesFrom(ctx, consumer, minIdle, "0-0", count)
	return ds, err
}

// ReclaimMessagesFrom takes over results entries pending longer than minIdle
// starting at cursor start and returns the messages with the next cursor.
func (q *Queue) ReclaimMessagesFrom(ctx context.Context, consumer string, minIdle time.Duration, start string, count int64) ([]MessageDelivery, string, error) {
	if start == "" {
		start = "0-0"
	}
	msgs, next, err := q.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream: q.keys.Results(), Group: AppGroup, Consumer: consumer, MinIdle: minIdle, Start: start, Count: count,
	}).Result()
	if err != nil {
		return nil, start, err
	}
	out := make([]MessageDelivery, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, decodeMessage(m))
	}
	return out, next, nil
}

// MessageDeliveries returns the delivery count of a pending results entry.
func (q *Queue) MessageDeliveries(ctx context.Context, streamID string) (int64, error) {
	p, err := q.rdb.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: q.keys.Results(), Group: AppGroup, Start: streamID, End: streamID, Count: 1,
	}).Result()
	if err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	return p[0].RetryCount, nil
}

// AckMessage acknowledges and deletes a results entry.
func (q *Queue) AckMessage(ctx context.Context, streamID string) error {
	_, err := q.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.XAck(ctx, q.keys.Results(), AppGroup, streamID)
		p.XDel(ctx, q.keys.Results(), streamID)
		return nil
	})
	return err
}

// SendCommand appends a command to the worker control stream.
func (q *Queue) SendCommand(ctx context.Context, c Command) error {
	if c.SentAt.IsZero() {
		c.SentAt = time.Now().UTC()
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return q.rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: q.keys.Control(), MaxLen: 10000, Approx: true, Values: []any{payloadField, b},
	}).Err()
}

// CommandDelivery is one control-stream entry.
type CommandDelivery struct {
	StreamID string
	Command  Command
	Err      error
}

// ConsumeCommands reads control commands for the "worker" group. Commands
// are acknowledged and deleted right away (sessions do not survive a
// worker restart, so there is nothing to redeliver).
func (q *Queue) ConsumeCommands(ctx context.Context, consumer string, block time.Duration) ([]CommandDelivery, error) {
	res, err := q.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: WorkerGroup, Consumer: consumer, Streams: []string{q.keys.Control(), ">"},
		Count: 32, Block: block,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []CommandDelivery
	var ids []string
	for _, s := range res {
		for _, m := range s.Messages {
			d := CommandDelivery{StreamID: m.ID}
			raw, _ := m.Values[payloadField].(string)
			if err := json.Unmarshal([]byte(raw), &d.Command); err != nil {
				d.Err = fmt.Errorf("jobs: decode command: %w", err)
			}
			out = append(out, d)
			ids = append(ids, m.ID)
		}
	}
	if len(ids) > 0 {
		ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := q.rdb.TxPipelined(ackCtx, func(p redis.Pipeliner) error {
			p.XAck(ackCtx, q.keys.Control(), WorkerGroup, ids...)
			p.XDel(ackCtx, q.keys.Control(), ids...)
			return nil
		}); err != nil {
			return out, fmt.Errorf("jobs: ack commands: %w", err)
		}
	}
	return out, nil
}

// Reply sends the answer of a command (BLPOP-able list, expires after 5
// minutes).
func (q *Queue) Reply(ctx context.Context, commandID string, r Reply) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	key := q.keys.Reply(commandID)
	_, err = q.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.RPush(ctx, key, b)
		p.Expire(ctx, key, 5*time.Minute)
		return nil
	})
	return err
}

// ErrReplyTimeout means no reply arrived in time (worker down or busy).
var ErrReplyTimeout = errors.New("jobs: no reply from worker")

// WaitReply waits up to timeout for the reply to a command.
func (q *Queue) WaitReply(ctx context.Context, commandID string, timeout time.Duration) (Reply, error) {
	res, err := q.rdb.BLPop(ctx, timeout, q.keys.Reply(commandID)).Result()
	if errors.Is(err, redis.Nil) {
		return Reply{}, ErrReplyTimeout
	}
	if err != nil {
		return Reply{}, err
	}
	var r Reply
	if len(res) != 2 {
		return Reply{}, errors.New("jobs: malformed reply")
	}
	if err := json.Unmarshal([]byte(res[1]), &r); err != nil {
		return Reply{}, err
	}
	return r, nil
}

// SetWorkerAlive marks the worker as alive for ttl (heartbeat).
func (q *Queue) SetWorkerAlive(ctx context.Context, id string, ttl time.Duration) error {
	return q.rdb.Set(ctx, q.keys.WorkerAlive(), id, ttl).Err()
}

// clearWorkerAliveScript deletes the worker heartbeat key only when it still
// holds this worker's identity. KEYS: workerAlive. ARGV: workerID.
var clearWorkerAliveScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0`)

// ClearWorkerAlive deletes the worker heartbeat key only if it still equals id.
func (q *Queue) ClearWorkerAlive(ctx context.Context, id string) error {
	return clearWorkerAliveScript.Run(ctx, q.rdb, []string{q.keys.WorkerAlive()}, id).Err()
}

// WorkerAlive reports whether a worker heartbeat is present.
func (q *Queue) WorkerAlive(ctx context.Context) (bool, error) {
	n, err := q.rdb.Exists(ctx, q.keys.WorkerAlive()).Result()
	return n > 0, err
}

// InFlightJobIDs returns the ids of every job that is still in Redis: in
// the jobs stream (waiting or delivered and not yet acknowledged) or in the
// delayed set. Entries that cannot be decoded are skipped.
func (q *Queue) InFlightJobIDs(ctx context.Context) (map[uuid.UUID]struct{}, error) {
	out := map[uuid.UUID]struct{}{}
	add := func(raw string) {
		var j struct {
			ID uuid.UUID `json:"id"`
		}
		if json.Unmarshal([]byte(raw), &j) == nil && j.ID != uuid.Nil {
			out[j.ID] = struct{}{}
		}
	}
	const page = 500
	start := "-"
	for {
		msgs, err := q.rdb.XRangeN(ctx, q.keys.Jobs(), start, "+", page).Result()
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			raw, _ := m.Values[payloadField].(string)
			add(raw)
		}
		if len(msgs) < page {
			break
		}
		start = "(" + msgs[len(msgs)-1].ID
	}
	var cursor uint64
	for {
		vals, next, err := q.rdb.ZScan(ctx, q.keys.Delayed(), cursor, "", page).Result()
		if err != nil {
			return nil, err
		}
		// ZScan returns alternating member and score entries.
		for i := 0; i+1 < len(vals); i += 2 {
			add(vals[i])
		}
		if next == 0 {
			break
		}
		cursor = next
	}
	return out, nil
}

// ClaimResubmit marks a job as resubmitted for ttl and reports whether the
// caller got the claim (SET NX), so concurrent app instances resubmit a lost
// job only once.
func (q *Queue) ClaimResubmit(ctx context.Context, id uuid.UUID, ttl time.Duration) (bool, error) {
	return q.rdb.SetNX(ctx, q.keys.Prefix+"llm:resubmit:"+id.String(), "1", ttl).Result()
}

// ReleaseResubmit deletes the resubmit claim key for id.
func (q *Queue) ReleaseResubmit(ctx context.Context, id uuid.UUID) error {
	return q.rdb.Del(ctx, q.keys.Prefix+"llm:resubmit:"+id.String()).Err()
}

// WorkerID returns the identity of the live worker ("<consumer>/<pid>/<start>",
// changes with every worker restart) or "" when no heartbeat is present.
func (q *Queue) WorkerID(ctx context.Context) (string, error) {
	id, err := q.rdb.Get(ctx, q.keys.WorkerAlive()).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return id, err
}

// QueueStats is a snapshot of the queue sizes.
type QueueStats struct {
	Waiting int64 `json:"waiting"` // entries in the jobs stream (incl. pending)
	Pending int64 `json:"pending"` // delivered, not yet acknowledged
	Delayed int64 `json:"delayed"`
}

// Stats returns queue sizes, e.g. for metrics and the health endpoint.
func (q *Queue) Stats(ctx context.Context) (QueueStats, error) {
	var st QueueStats
	var err error
	if st.Waiting, err = q.rdb.XLen(ctx, q.keys.Jobs()).Result(); err != nil {
		return st, err
	}
	if st.Delayed, err = q.rdb.ZCard(ctx, q.keys.Delayed()).Result(); err != nil {
		return st, err
	}
	p, err := q.rdb.XPending(ctx, q.keys.Jobs(), WorkerGroup).Result()
	if err == nil {
		st.Pending = p.Count
	} else if !strings.Contains(err.Error(), "NOGROUP") {
		return st, err
	}
	return st, nil
}

// SessionTTL is how long session output and metadata are kept.
const SessionTTL = time.Hour

// SessionMaxLen bounds a session output stream (approximate).
const SessionMaxLen = 5000

// AppendSessionEvent appends an event to a session's output stream and
// refreshes its expiry.
func (q *Queue) AppendSessionEvent(ctx context.Context, sessionID string, ev SessionEvent) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	key := q.keys.Session(sessionID)
	_, err = q.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.XAdd(ctx, &redis.XAddArgs{Stream: key, MaxLen: SessionMaxLen, Approx: true, Values: []any{payloadField, b}})
		p.Expire(ctx, key, SessionTTL)
		return nil
	})
	return err
}

// ReadSessionEvents returns the events after lastID ("0" = from the start),
// blocking up to block when there are none. It returns the id of the last
// event read (lastID when none).
func (q *Queue) ReadSessionEvents(ctx context.Context, sessionID, lastID string, block time.Duration) ([]SessionEvent, string, error) {
	if lastID == "" {
		lastID = "0"
	}
	res, err := q.rdb.XRead(ctx, &redis.XReadArgs{
		Streams: []string{q.keys.Session(sessionID), lastID}, Count: 500, Block: block,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, lastID, nil
	}
	if err != nil {
		return nil, lastID, err
	}
	var out []SessionEvent
	for _, s := range res {
		for _, m := range s.Messages {
			lastID = m.ID
			raw, _ := m.Values[payloadField].(string)
			var ev SessionEvent
			if json.Unmarshal([]byte(raw), &ev) == nil {
				out = append(out, ev)
			}
		}
	}
	return out, lastID, nil
}

// SaveSessionMeta stores session metadata (expires with SessionTTL).
func (q *Queue) SaveSessionMeta(ctx context.Context, m SessionMeta) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return q.rdb.Set(ctx, q.keys.SessionMeta(m.ID), b, SessionTTL).Err()
}

// AddRunningSession records that the worker runs a session.
func (q *Queue) AddRunningSession(ctx context.Context, id string) error {
	return q.rdb.SAdd(ctx, q.keys.Prefix+"worker:sessions", id).Err()
}

// RemoveRunningSession removes a session recorded by AddRunningSession.
func (q *Queue) RemoveRunningSession(ctx context.Context, id string) error {
	return q.rdb.SRem(ctx, q.keys.Prefix+"worker:sessions", id).Err()
}

// RunningSessions returns the sessions recorded by AddRunningSession.
func (q *Queue) RunningSessions(ctx context.Context) ([]string, error) {
	return q.rdb.SMembers(ctx, q.keys.Prefix+"worker:sessions").Result()
}

// ErrUnknownSession means the session does not exist (or expired).
var ErrUnknownSession = errors.New("jobs: unknown session")

// SessionMeta loads session metadata.
func (q *Queue) SessionMeta(ctx context.Context, id string) (SessionMeta, error) {
	b, err := q.rdb.Get(ctx, q.keys.SessionMeta(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return SessionMeta{}, ErrUnknownSession
	}
	if err != nil {
		return SessionMeta{}, err
	}
	var m SessionMeta
	err = json.Unmarshal(b, &m)
	return m, err
}
