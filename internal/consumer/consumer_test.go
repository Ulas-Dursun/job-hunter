package consumer

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/filter"
)

type stubRedisHook struct {
	handler func(ctx context.Context, cmd redis.Cmder) error
}

func (h stubRedisHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("unexpected network dial in unit test")
	}
}

func (h stubRedisHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		return h.handler(ctx, cmd)
	}
}

func (h stubRedisHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func newStubRedisClient(handler func(ctx context.Context, cmd redis.Cmder) error) *redis.Client {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	client.AddHook(stubRedisHook{handler: handler})
	return client
}

func testFilter() *filter.CheapFilter {
	return filter.NewCheapFilter(&config.CandidateConfig{
		TargetRoles: config.TargetRoles{
			Primary: []string{"Software Engineer", "Backend Engineer"},
		},
	})
}

func testRedisCfg() *config.RedisConfig {
	return &config.RedisConfig{
		StreamRaw:      "jobs:raw",
		StreamFiltered: "jobs:filtered",
		StreamFailed:   "jobs:failed",
		ConsumerGroup:  "orchestrator",
		ConsumerName:   "consumer-1",
	}
}

func TestStringField(t *testing.T) {
	vals := map[string]any{
		"title":   "Backend Go Engineer",
		"company": "JobHunter Inc",
		"count":   100,
	}

	if stringField(vals, "title") != "Backend Go Engineer" {
		t.Errorf("expected Backend Go Engineer")
	}
	if stringField(vals, "company") != "JobHunter Inc" {
		t.Errorf("expected JobHunter Inc")
	}
	if stringField(vals, "non_existent") != "" {
		t.Errorf("expected empty string")
	}
	if stringField(vals, "count") != "" {
		t.Errorf("expected empty string for non-string value")
	}
}

func TestConsumerBackoffProgressionAndReset(t *testing.T) {
	c := New(nil, testFilter(), nil, testRedisCfg())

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
		if got := c.nextErrorBackoff(); got != w {
			t.Fatalf("step %d: nextErrorBackoff() = %v, want %v", i, got, w)
		}
	}

	c.resetErrorBackoff()
	if got := c.nextErrorBackoff(); got != 1*time.Second {
		t.Fatalf("after reset: nextErrorBackoff() = %v, want 1s", got)
	}
}

func TestConsumerHasPendingSetOnXAddFailure(t *testing.T) {
	var readIDs []string
	xaddCalls := 0
	xackCalls := 0

	client := newStubRedisClient(func(ctx context.Context, cmd redis.Cmder) error {
		switch strings.ToLower(cmd.Name()) {
		case "xreadgroup":
			args := cmd.Args()
			streamID := args[len(args)-1].(string)
			readIDs = append(readIDs, streamID)
			xCmd := cmd.(*redis.XStreamSliceCmd)
			xCmd.SetVal([]redis.XStream{
				{
					Stream: "jobs:raw",
					Messages: []redis.XMessage{
						{
							ID: "1-0",
							Values: map[string]any{
								"title":       "Backend Software Engineer",
								"company":     "Acme",
								"location":    "Amsterdam, Netherlands",
								"source":      "greenhouse",
								"description": "Go PostgreSQL Docker",
							},
						},
					},
				},
			})
			return nil
		case "xadd":
			xaddCalls++
			if xaddCalls == 1 {
				err := errors.New("redis OOM")
				cmd.SetErr(err)
				return err
			}
			cmd.(*redis.StringCmd).SetVal("2-0")
			return nil
		case "xack":
			xackCalls++
			cmd.(*redis.IntCmd).SetVal(1)
			return nil
		default:
			return nil
		}
	})
	defer client.Close()

	c := New(client, testFilter(), nil, testRedisCfg())
	c.hasPending = false
	c.minErrBackoff = 1 * time.Millisecond
	c.maxErrBackoff = 10 * time.Millisecond
	c.errBackoff = 1 * time.Millisecond

	// İlk batch: hasPending=false iken ">" ile okur, XAdd başarısız olunca hasPending=true olmalı.
	c.processBatch(context.Background())

	if !c.hasPending {
		t.Fatal("expected hasPending=true after XAdd failure")
	}
	if xackCalls != 0 {
		t.Fatalf("expected 0 XAck calls after XAdd failure, got %d", xackCalls)
	}
	if len(readIDs) != 1 || readIDs[0] != ">" {
		t.Fatalf("expected first XReadGroup ID '>', got %v", readIDs)
	}
	if c.errBackoff != 2*time.Millisecond {
		t.Fatalf("expected errBackoff to advance to 2ms, got %v", c.errBackoff)
	}

	// İkinci batch: hasPending=true olduğu için PEL'i ("0") okumalı ve başarıda backoff sıfırlanmalı.
	c.processBatch(context.Background())

	if len(readIDs) != 2 || readIDs[1] != "0" {
		t.Fatalf("expected second XReadGroup to read PEL '0', got %v", readIDs)
	}
	if xackCalls != 1 {
		t.Fatalf("expected 1 XAck call on retry success, got %d", xackCalls)
	}
	if c.errBackoff != 1*time.Millisecond {
		t.Fatalf("expected errBackoff reset to 1ms after recovery, got %v", c.errBackoff)
	}
}

func TestConsumerHasPendingSetOnXAckFailure(t *testing.T) {
	client := newStubRedisClient(func(ctx context.Context, cmd redis.Cmder) error {
		switch strings.ToLower(cmd.Name()) {
		case "xreadgroup":
			cmd.(*redis.XStreamSliceCmd).SetVal([]redis.XStream{
				{
					Stream: "jobs:raw",
					Messages: []redis.XMessage{
						{
							ID: "10-0",
							Values: map[string]any{
								"title":       "Senior Principal Architect", // cheap filter reddeder -> direkt XAck
								"company":     "Acme",
								"location":    "Amsterdam",
								"source":      "linkedin",
								"description": "10+ years",
							},
						},
					},
				},
			})
			return nil
		case "xack":
			err := errors.New("connection reset by peer")
			cmd.SetErr(err)
			return err
		default:
			return nil
		}
	})
	defer client.Close()

	c := New(client, testFilter(), nil, testRedisCfg())
	c.hasPending = false

	c.processBatch(context.Background())

	if !c.hasPending {
		t.Fatal("expected hasPending=true when XAck fails")
	}
}

func TestConsumerXReadGroupErrorBackoffAndRecovery(t *testing.T) {
	calls := 0
	client := newStubRedisClient(func(ctx context.Context, cmd redis.Cmder) error {
		calls++
		if calls <= 2 {
			err := errors.New("dial tcp 127.0.0.1:6379: connect: connection refused")
			cmd.SetErr(err)
			return err
		}
		cmd.SetErr(redis.Nil)
		return redis.Nil
	})
	defer client.Close()

	c := New(client, testFilter(), nil, testRedisCfg())
	c.hasPending = false
	c.minErrBackoff = 1 * time.Millisecond
	c.maxErrBackoff = 8 * time.Millisecond
	c.errBackoff = 1 * time.Millisecond

	c.processBatch(context.Background()) // 1. hata: 1ms uyur -> next 2ms
	if !c.hasPending || c.errBackoff != 2*time.Millisecond {
		t.Fatalf("after 1st error: hasPending=%v errBackoff=%v", c.hasPending, c.errBackoff)
	}

	c.processBatch(context.Background()) // 2. hata (PEL): 2ms uyur -> next 4ms
	if !c.hasPending || c.errBackoff != 4*time.Millisecond {
		t.Fatalf("after 2nd error: hasPending=%v errBackoff=%v", c.hasPending, c.errBackoff)
	}

	c.processBatch(context.Background()) // 3. çağrı: PEL redis.Nil -> hasPending=false, ardından ">" redis.Nil -> backoff reset
	if c.hasPending {
		t.Fatal("expected hasPending=false after empty PEL and redis.Nil")
	}
	if c.errBackoff != 1*time.Millisecond {
		t.Fatalf("expected errBackoff reset to 1ms after redis.Nil recovery, got %v", c.errBackoff)
	}
}

func TestSafeRecentRejections(t *testing.T) {
	c := &Consumer{}
	for i := 0; i < 7; i++ {
		c.recordRejection("private", "title_blacklist:private")
	}
	samples := c.RecentRejections()
	if len(samples) != 5 || samples[0] != "Diğer · Başlık filtresi" {
		t.Fatal(samples)
	}
	samples[0] = "changed"
	if c.RecentRejections()[0] == "changed" {
		t.Fatal("shared slice")
	}
}
