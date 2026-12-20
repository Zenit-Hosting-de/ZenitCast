package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func TestProcessDropsPoisonResultAfterMaxDeliveries(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	ctx := context.Background()
	q := NewQueue(rdb, "zc:")
	if err := q.EnsureGroups(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.PublishMessage(ctx, Message{Kind: KindResult, JobID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	ds, err := q.ConsumeMessages(ctx, "c1", 1, time.Second)
	if err != nil || len(ds) != 1 {
		t.Fatalf("ConsumeMessages = %+v, %v", ds, err)
	}
	rc := NewResultConsumer(q, nil, nil)

	// Delivery 1: stays pending.
	rc.process(ctx, ds)
	p, err := rdb.XPending(ctx, q.Keys().Results(), AppGroup).Result()
	if err != nil || p.Count != 1 {
		t.Fatalf("after delivery 1 pending = %+v, %v; want 1", p, err)
	}

	// Reclaim to delivery 2: still pending.
	ds2, _, err := q.ReclaimMessagesFrom(ctx, "c2", 0, "0-0", 1)
	if err != nil || len(ds2) != 1 {
		t.Fatalf("reclaim 2 = %+v, %v", ds2, err)
	}
	rc.process(ctx, ds2)
	p, err = rdb.XPending(ctx, q.Keys().Results(), AppGroup).Result()
	if err != nil || p.Count != 1 {
		t.Fatalf("after delivery 2 pending = %+v, %v; want 1", p, err)
	}

	// Reclaim to delivery 3: dropped and acknowledged.
	ds3, _, err := q.ReclaimMessagesFrom(ctx, "c3", 0, "0-0", 1)
	if err != nil || len(ds3) != 1 {
		t.Fatalf("reclaim 3 = %+v, %v", ds3, err)
	}
	rc.process(ctx, ds3)
	p, err = rdb.XPending(ctx, q.Keys().Results(), AppGroup).Result()
	if err != nil || p.Count != 0 {
		t.Fatalf("after delivery 3 pending = %+v, %v; want 0", p, err)
	}
}
