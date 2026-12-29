package worker

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/ulasdursun/job-hunter/internal/config"
)

func TestDeriveAction(t *testing.T) {
	tests := []struct {
		score    float64
		expected string
	}{
		{9.5, "apply"},
		{7.0, "apply"},
		{6.9, "watch"},
		{5.0, "watch"},
		{4.9, "skip"},
		{2.0, "skip"},
		{0.0, "skip"},
	}

	for _, tt := range tests {
		got := DeriveAction(tt.score)
		if got != tt.expected {
			t.Errorf("DeriveAction(%v) = %q; want %q", tt.score, got, tt.expected)
		}
	}
}

func TestField(t *testing.T) {
	vals := map[string]any{
		"title":   "Software Engineer",
		"company": "Acme",
		"count":   123, // not string
	}

	if field(vals, "title") != "Software Engineer" {
		t.Errorf("expected Software Engineer")
	}
	if field(vals, "company") != "Acme" {
		t.Errorf("expected Acme")
	}
	if field(vals, "non_existent") != "" {
		t.Errorf("expected empty string")
	}
	if field(vals, "count") != "" {
		t.Errorf("expected empty string for non-string value")
	}
}

func TestRetryIdentifier(t *testing.T) {
	msgWithHash := redis.XMessage{
		ID:     "1-0",
		Values: map[string]any{"dedup_hash": "abc123hash", "source": "linkedin", "external_id": "99"},
	}
	if got := retryIdentifier(msgWithHash); got != "abc123hash" {
		t.Errorf("expected dedup_hash 'abc123hash', got %q", got)
	}

	msgWithSrcExt := redis.XMessage{
		ID:     "2-0",
		Values: map[string]any{"source": "indeed", "external_id": "42"},
	}
	if got := retryIdentifier(msgWithSrcExt); got != "indeed:42" {
		t.Errorf("expected 'indeed:42', got %q", got)
	}

	msgFallback := redis.XMessage{
		ID:     "3-0",
		Values: map[string]any{},
	}
	if got := retryIdentifier(msgFallback); got != "3-0" {
		t.Errorf("expected fallback msg ID '3-0', got %q", got)
	}
}

func TestProcessorAttemptsLifecycle(t *testing.T) {
	p := NewJobProcessor(nil, nil, nil, nil, &config.RedisConfig{ConsumerName: "worker"}, nil, nil, false)
	if n := p.bumpAttempts("msg-1"); n != 1 {
		t.Fatalf("expected attempt 1, got %d", n)
	}
	if n := p.bumpAttempts("msg-1"); n != 2 {
		t.Fatalf("expected attempt 2, got %d", n)
	}
	p.clearAttempts("msg-1")
	if n := p.bumpAttempts("msg-1"); n != 1 {
		t.Fatalf("expected attempt reset to 1 after clearAttempts, got %d", n)
	}
}

func TestPoolConsumerNameFor(t *testing.T) {
	pool := New(3, nil, nil, nil, nil, &config.RedisConfig{ConsumerName: "worker"}, nil, nil, false)
	if got := pool.consumerNameFor(0); got != "worker" {
		t.Errorf("expected 'worker' for workerID 0, got %q", got)
	}
	if got := pool.consumerNameFor(2); got != "worker-2" {
		t.Errorf("expected 'worker-2' for workerID 2, got %q", got)
	}
}

func TestPoolInFlightLocking(t *testing.T) {
	pool := New(2, nil, nil, nil, nil, &config.RedisConfig{ConsumerName: "worker"}, nil, nil, false)

	msgID := "test-msg-123"
	// Simüle et: 1 numaralı worker bu mesajı işlemeye başladı
	pool.inFlight.Store(msgID, 1)

	// Başka bir worker (ör. 2 numaralı worker veya XAUTOCLAIM) aynı mesajı almaya çalışırsa skip etmeli
	if _, loaded := pool.inFlight.LoadOrStore(msgID, 2); !loaded {
		t.Fatalf("expected message %s to be recognized as already in-flight", msgID)
	}

	// 1 numaralı worker bitirdiğinde kilit serbest kalmalı
	pool.inFlight.Delete(msgID)

	if _, loaded := pool.inFlight.LoadOrStore(msgID, 2); loaded {
		t.Fatalf("expected message %s to be free for processing after deletion", msgID)
	}
	pool.inFlight.Delete(msgID)
}

type stubWorkerRedisHook struct {
	handler func(ctx context.Context, cmd redis.Cmder) error
}

func (h stubWorkerRedisHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("unexpected network dial in unit test")
	}
}

func (h stubWorkerRedisHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		return h.handler(ctx, cmd)
	}
}

func (h stubWorkerRedisHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func newStubWorkerRedisClient(handler func(ctx context.Context, cmd redis.Cmder) error) *redis.Client {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	client.AddHook(stubWorkerRedisHook{handler: handler})
	return client
}

func TestWorkerErrorBackoffProgressionAndReset(t *testing.T) {
	b := newErrorBackoff(1*time.Second, 30*time.Second)

	want := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	for i, w := range want {
		if got := b.Next(); got != w {
			t.Fatalf("step %d: Next() = %v, want %v", i, got, w)
		}
	}

	b.Reset()
	if got := b.Next(); got != 1*time.Second {
		t.Fatalf("after Reset(): Next() = %v, want 1s", got)
	}
}

func TestPoolProcessNextSetsHasPendingWhenAckSkipped(t *testing.T) {
	var readIDs []string
	client := newStubWorkerRedisClient(func(ctx context.Context, cmd redis.Cmder) error {
		if strings.ToLower(cmd.Name()) == "xreadgroup" {
			args := cmd.Args()
			readIDs = append(readIDs, args[len(args)-1].(string))
			cmd.(*redis.XStreamSliceCmd).SetVal([]redis.XStream{
				{
					Stream: "jobs:filtered",
					Messages: []redis.XMessage{
						{ID: "100-0", Values: map[string]any{"title": "Go Engineer"}},
					},
				},
			})
		}
		return nil
	})
	defer client.Close()

	cfg := &config.RedisConfig{
		StreamFiltered: "jobs:filtered",
		ConsumerGroup:  "orchestrator",
		ConsumerName:   "worker",
	}
	pool := New(1, client, nil, nil, nil, cfg, nil, nil, false)
	attempts := 0
	pool.processFunc = func(ctx context.Context, msg redis.XMessage, workerID int) bool {
		attempts++
		// İlk denemede geçici AI/DB hatası simülasyonu: ACK atlandı (false).
		return attempts >= 2
	}

	hasPending := false
	backoff := newErrorBackoff(1*time.Millisecond, 10*time.Millisecond)

	// 1. çağrı: hasPending=false -> ">" ile yeni mesaj okur, Process false dönünce hasPending=true olmalı.
	pool.processNext(context.Background(), 0, &hasPending, backoff)
	if !hasPending {
		t.Fatal("expected hasPending=true when Process skips ACK")
	}
	if len(readIDs) != 1 || readIDs[0] != ">" {
		t.Fatalf("expected first read ID '>', got %v", readIDs)
	}

	// 2. çağrı: hasPending=true -> hemen "0" (PEL) ile aynı mesajı tekrar çekip ACK eder.
	pool.processNext(context.Background(), 0, &hasPending, backoff)
	if len(readIDs) != 2 || readIDs[1] != "0" {
		t.Fatalf("expected second read ID '0' (PEL retry), got %v", readIDs)
	}
}

func TestPoolProcessNextBackoffOnRedisErrorsAndReset(t *testing.T) {
	calls := 0
	client := newStubWorkerRedisClient(func(ctx context.Context, cmd redis.Cmder) error {
		calls++
		if calls <= 2 {
			err := errors.New("connection refused")
			cmd.SetErr(err)
			return err
		}
		cmd.SetErr(redis.Nil)
		return redis.Nil
	})
	defer client.Close()

	cfg := &config.RedisConfig{
		StreamFiltered: "jobs:filtered",
		ConsumerGroup:  "orchestrator",
		ConsumerName:   "worker",
	}
	pool := New(1, client, nil, nil, nil, cfg, nil, nil, false)

	hasPending := false
	backoff := newErrorBackoff(1*time.Millisecond, 8*time.Millisecond)

	pool.processNext(context.Background(), 0, &hasPending, backoff)
	if !hasPending || backoff.current != 2*time.Millisecond {
		t.Fatalf("after 1st error: hasPending=%v backoff=%v", hasPending, backoff.current)
	}

	pool.processNext(context.Background(), 0, &hasPending, backoff)
	if !hasPending || backoff.current != 4*time.Millisecond {
		t.Fatalf("after 2nd error: hasPending=%v backoff=%v", hasPending, backoff.current)
	}

	// 3. turda PEL redis.Nil -> hasPending=false, ardından ">" redis.Nil -> backoff 1ms'e resetlenir.
	pool.processNext(context.Background(), 0, &hasPending, backoff)
	if hasPending {
		t.Fatal("expected hasPending=false after empty PEL")
	}
	if backoff.current != 1*time.Millisecond {
		t.Fatalf("expected backoff reset to 1ms, got %v", backoff.current)
	}
}

func TestProcessorAckAndToFailedReturnAckStatus(t *testing.T) {
	xaddFail := true
	xackFail := false
	client := newStubWorkerRedisClient(func(ctx context.Context, cmd redis.Cmder) error {
		switch strings.ToLower(cmd.Name()) {
		case "xadd":
			if xaddFail {
				err := errors.New("redis down")
				cmd.SetErr(err)
				return err
			}
			cmd.(*redis.StringCmd).SetVal("9-0")
			return nil
		case "xack":
			if xackFail {
				err := errors.New("xack failed")
				cmd.SetErr(err)
				return err
			}
			cmd.(*redis.IntCmd).SetVal(1)
			return nil
		default:
			return nil
		}
	})
	defer client.Close()

	cfg := &config.RedisConfig{
		StreamFiltered: "jobs:filtered",
		StreamFailed:   "jobs:failed",
		ConsumerGroup:  "orchestrator",
		ConsumerName:   "worker",
	}
	proc := NewJobProcessor(client, nil, nil, nil, cfg, nil, nil, false)

	// Poison-pill mesajında XAdd başarısız -> Process false dönmeli (PEL'de kalır)
	poison := redis.XMessage{ID: "5-0", Values: map[string]any{"title": ""}}
	if acked := proc.Process(context.Background(), poison, 0); acked {
		t.Fatal("expected Process to return false when ToFailed XAdd fails")
	}

	// XAdd başarılı ama XAck başarısız -> Process false dönmeli (PEL'de kalır)
	xaddFail = false
	xackFail = true
	if acked := proc.Process(context.Background(), poison, 0); acked {
		t.Fatal("expected Process to return false when XAck fails")
	}

	// Her ikisi de başarılı -> Process true dönmeli
	xackFail = false
	if acked := proc.Process(context.Background(), poison, 0); !acked {
		t.Fatal("expected Process to return true when ToFailed and XAck succeed")
	}
}

func TestTransientRetryClearsOnlyCurrentRevisionAndContent(t *testing.T) {
	deleted := map[string]int{}
	client := newStubWorkerRedisClient(func(_ context.Context, cmd redis.Cmder) error {
		switch strings.ToLower(cmd.Name()) {
		case "xadd":
			cmd.(*redis.StringCmd).SetVal("9-0")
		case "incr", "xack":
			cmd.(*redis.IntCmd).SetVal(1)
		case "del":
			for _, key := range cmd.Args()[1:] {
				deleted[key.(string)]++
			}
		}
		return nil
	})
	defer client.Close()
	cfg := &config.RedisConfig{StreamFiltered: "jobs:filtered", StreamFailed: "jobs:failed", ConsumerGroup: "orchestrator", DedupSetKey: "jobs:seen"}
	proc := NewJobProcessor(client, nil, nil, nil, cfg, nil, nil, false)
	msg := redis.XMessage{ID: "5-0", Values: map[string]any{"dedup_hash": "urlhash:revision2", "content_hash": "revision2"}}
	if !proc.ToFailed(context.Background(), msg, true) {
		t.Fatal("expected successful retry handoff")
	}
	if len(deleted) != 2 || deleted["jobs:seen:urlhash:revision2"] != 1 || deleted["jobs:seen:c:revision2"] != 1 {
		t.Fatalf("unexpected retry keys: %v", deleted)
	}
}
