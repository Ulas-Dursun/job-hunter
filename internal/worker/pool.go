package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/filter"
	"github.com/ulasdursun/job-hunter/internal/metrics"
	"github.com/ulasdursun/job-hunter/internal/notifier"
	"github.com/ulasdursun/job-hunter/internal/store"
)

// orphanedMinIdle is the minimum idle time in PEL before a pending message is reclaimed via XAUTOCLAIM.
// Set to 15 minutes to strictly exceed the maximum cumulative transient retry backoff (~9 minutes),
// ensuring an active worker in exponential backoff is never overtaken by another worker.
const orphanedMinIdle = 15 * time.Minute

// autoClaimInterval controls how often workers check for orphaned PEL messages from dead consumers.
const autoClaimInterval = 2 * time.Minute

const (
	defaultMinErrBackoff = 1 * time.Second
	defaultMaxErrBackoff = 30 * time.Second
)

// errorBackoff, Redis bağlantı/okuma hatalarında 1s → 30s arası üstel bekleme yönetir.
type errorBackoff struct {
	min     time.Duration
	max     time.Duration
	current time.Duration
}

func newErrorBackoff(minD, maxD time.Duration) *errorBackoff {
	if minD <= 0 {
		minD = defaultMinErrBackoff
	}
	if maxD <= 0 {
		maxD = defaultMaxErrBackoff
	}
	return &errorBackoff{min: minD, max: maxD, current: minD}
}

func (b *errorBackoff) Next() time.Duration {
	if b == nil {
		return defaultMinErrBackoff
	}
	d := b.current
	if d <= 0 {
		d = b.min
	}
	next := d * 2
	if next > b.max {
		next = b.max
	}
	b.current = next
	return d
}

func (b *errorBackoff) Reset() {
	if b == nil {
		return
	}
	b.current = b.min
}

// Pool coordinates worker goroutines consuming jobs:filtered stream via JobProcessor.
type Pool struct {
	size          int
	client        *redis.Client
	cfg           *config.RedisConfig
	processor     *JobProcessor
	inFlight      sync.Map // messageID (string) -> workerID (int), aktif işlenen mesajları takip eder
	minErrBackoff time.Duration
	maxErrBackoff time.Duration
	processFunc   func(ctx context.Context, msg redis.XMessage, workerID int) bool
}

// SetPreFilter configures pre-filtering before invoking AI models.
func (p *Pool) SetPreFilter(f *filter.CheapFilter) {
	if p.processor != nil {
		p.processor.SetPreFilter(f)
	}
}

// New creates and initializes worker pool and its underlying processor.
func New(
	size int,
	client *redis.Client,
	a *analyzer.GeminiAnalyzer,
	js *store.JobStore,
	m *metrics.Metrics,
	cfg *config.RedisConfig,
	scoring *config.ScoringConfig,
	n *notifier.Telegram,
	notifyEnabled bool,
) *Pool {
	return &Pool{
		size:   size,
		client: client,
		cfg:    cfg,
		processor: NewJobProcessor(
			client, a, js, m, cfg, scoring, n, notifyEnabled,
		),
	}
}

// Run starts worker goroutines and blocks until context cancellation and worker termination.
func (p *Pool) Run(ctx context.Context) {
	slog.Info("worker pool started",
		"size", p.size,
		"stream", p.cfg.StreamFiltered,
	)

	var wg sync.WaitGroup
	for i := range p.size {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			p.runWorker(ctx, id)
		}(i)
	}

	wg.Wait()
	slog.Info("worker pool stopped")
}

func (p *Pool) runWorker(ctx context.Context, id int) {
	slog.Info("worker started", "id", id)
	defer slog.Info("worker stopped", "id", id)

	// Başlangıçta yalnızca worker 0, 15 dakikadan uzun süredir PEL'de sahipsiz bekleyen mesajları XAUTOCLAIM ile kurtarır.
	hasPending := true
	if id == 0 {
		if p.reclaimOrphanedMessages(ctx, id) {
			hasPending = true
		}
	}
	lastAutoClaim := time.Now()
	backoff := newErrorBackoff(p.minErrBackoff, p.maxErrBackoff)

	for {
		select {
		case <-ctx.Done():
			return
		default:
			if id == 0 && time.Since(lastAutoClaim) >= autoClaimInterval {
				if p.reclaimOrphanedMessages(ctx, id) {
					hasPending = true
				}
				lastAutoClaim = time.Now()
			}
			p.processNext(ctx, id, &hasPending, backoff)
		}
	}
}

func (p *Pool) consumerNameFor(workerID int) string {
	if workerID > 0 {
		return fmt.Sprintf("%s-%d", p.cfg.ConsumerName, workerID)
	}
	return p.cfg.ConsumerName
}

// reclaimOrphanedMessages uses XAUTOCLAIM to take ownership of PEL entries idle for >= 15 minutes.
// Returns true if any reclaimed message was not ACKed and remains pending.
func (p *Pool) reclaimOrphanedMessages(ctx context.Context, workerID int) bool {
	if p.client == nil || p.cfg == nil {
		return false
	}
	consumerName := p.consumerNameFor(workerID)
	start := "0-0"
	hasUnacked := false
	for {
		if ctx.Err() != nil {
			return hasUnacked
		}
		msgs, nextStart, err := p.client.XAutoClaim(ctx, &redis.XAutoClaimArgs{
			Stream:   p.cfg.StreamFiltered,
			Group:    p.cfg.ConsumerGroup,
			Consumer: consumerName,
			MinIdle:  orphanedMinIdle,
			Start:    start,
			Count:    10,
		}).Result()
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, redis.Nil) {
				slog.Debug("worker xautoclaim skipped/error", "worker_id", workerID, "error", err)
			}
			return hasUnacked
		}
		if len(msgs) == 0 {
			return hasUnacked
		}
		slog.Info("worker reclaimed orphaned PEL messages via XAUTOCLAIM",
			"worker_id", workerID, "consumer", consumerName, "count", len(msgs))
		for _, msg := range msgs {
			processed, acked := p.processWithLock(ctx, msg, workerID)
			if !processed || !acked {
				hasUnacked = true
			}
		}
		if nextStart == "" || nextStart == "0-0" || nextStart == start {
			return hasUnacked
		}
		start = nextStart
	}
}

// processWithLock ensures that an in-flight message is never concurrently processed
// by another worker or reclaimed prematurely via XAUTOCLAIM during active processing/retries.
// Returns (processed=false, acked=false) if the message was already in-flight and skipped.
func (p *Pool) processWithLock(ctx context.Context, msg redis.XMessage, workerID int) (bool, bool) {
	if _, loaded := p.inFlight.LoadOrStore(msg.ID, workerID); loaded {
		slog.Warn("worker message already in-flight, skipping duplicate processing",
			"msg_id", msg.ID, "worker_id", workerID)
		return false, false
	}
	defer p.inFlight.Delete(msg.ID)

	if p.processFunc != nil {
		return true, p.processFunc(ctx, msg, workerID)
	}
	return true, p.processor.Process(ctx, msg, workerID)
}

func (p *Pool) processNext(ctx context.Context, workerID int, hasPending *bool, backoff *errorBackoff) {
	consumerName := p.consumerNameFor(workerID)
	var streams []redis.XStream
	var err error

	// 1. Yalnızca pending mesaj olma ihtimali varken bekleyen (pending) mesajları kontrol et (ID: "0")
	if hasPending != nil && *hasPending {
		streams, err = p.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    p.cfg.ConsumerGroup,
			Consumer: consumerName,
			Streams:  []string{p.cfg.StreamFiltered, "0"},
			Count:    1,
		}).Result()

		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			if !errors.Is(err, redis.Nil) {
				*hasPending = true
				wait := backoff.Next()
				if isTimeoutError(err) {
					slog.Warn("worker xreadgroup pending transient error", "worker_id", workerID, "backoff", wait.String(), "error", err)
				} else {
					slog.Error("worker xreadgroup pending error", "worker_id", workerID, "backoff", wait.String(), "error", err)
				}
				sleepWithContext(ctx, wait)
				return
			}
		}

		if len(streams) == 0 || len(streams[0].Messages) == 0 {
			*hasPending = false
		} else {
			backoff.Reset()
		}
	}

	// 2. Eğer pending mesaj yoksa veya boşsa, yeni mesajları bekle (ID: ">", Block: 2s)
	if len(streams) == 0 || len(streams[0].Messages) == 0 {
		streams, err = p.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    p.cfg.ConsumerGroup,
			Consumer: consumerName,
			Streams:  []string{p.cfg.StreamFiltered, ">"},
			Count:    1,
			Block:    2 * time.Second,
		}).Result()

		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			if errors.Is(err, redis.Nil) {
				backoff.Reset()
				return
			}
			if hasPending != nil {
				*hasPending = true
			}
			wait := backoff.Next()
			if isTimeoutError(err) {
				slog.Warn("worker xreadgroup transient error", "worker_id", workerID, "backoff", wait.String(), "error", err)
			} else {
				slog.Error("worker xreadgroup error", "worker_id", workerID, "backoff", wait.String(), "error", err)
			}
			sleepWithContext(ctx, wait)
			return
		}
		backoff.Reset()
	}

	skippedInFlight := false
	for _, stream := range streams {
		for _, msg := range stream.Messages {
			processed, acked := p.processWithLock(ctx, msg, workerID)
			if !processed {
				skippedInFlight = true
				if hasPending != nil {
					*hasPending = true
				}
			} else if !acked {
				// Geçici hata, DB hatası veya XAck hatasında mesaj PEL'de kaldı;
				// bir sonraki turda hemen "0" ile tekrar okunması için işaretle.
				if hasPending != nil {
					*hasPending = true
				}
			}
		}
	}
	if skippedInFlight {
		sleepWithContext(ctx, 500*time.Millisecond)
	}
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "timeout")
}

func sleepWithContext(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}
