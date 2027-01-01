//go:build integration

package consumer

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/filter"
)

// TCP kapalı, yalnızca testin kendi geçici soketi ve stream'leri kullanılır.
func TestIsolatedRedis(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "fixture.sock")
	cmd := exec.Command("redis-server", "--port", "0", "--unixsocket", sock, "--save", "", "--appendonly", "no", "--dir", dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	r := redis.NewClient(&redis.Options{Network: "unix", Addr: sock, MaxRetries: -1})
	defer r.Close()
	ctx := t.Context()
	for i := 0; i < 100 && r.Ping(ctx).Err() != nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	cfg := &config.RedisConfig{StreamRaw: "raw", StreamFiltered: "filtered", ConsumerName: "reader", ConsumerGroup: "fixture"}
	if err := r.XGroupCreateMkStream(ctx, "raw", "fixture", "0").Err(); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Junior Backend Developer", "Senior Backend Developer"} {
		if err := r.XAdd(ctx, &redis.XAddArgs{Stream: "raw", Values: map[string]any{"title": title, "company": "Demo", "source": "lever", "description": "Go software engineering"}}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.XReadGroup(ctx, &redis.XReadGroupArgs{Group: "fixture", Consumer: "reader", Streams: []string{"raw", ">"}, Count: 2, Block: -1}).Err(); err != nil {
		t.Fatal(err)
	}
	c := New(r, filter.NewCheapFilter(&config.CandidateConfig{BlacklistKeywords: []string{"Senior"}}), nil, cfg)
	c.processBatch(ctx)
	pending, err := r.XPending(ctx, "raw", "fixture").Result()
	if err != nil || pending.Count != 0 {
		t.Fatalf("pending %v %v", pending, err)
	}
	rows, err := r.XRange(ctx, "filtered", "-", "+").Result()
	if err != nil || len(rows) != 1 || rows[0].Values["title"] != "Junior Backend Developer" {
		t.Fatalf("forwarded %v %v", rows, err)
	}
}
