package worker

import (
	"context"
	"fmt"
	"log/slog"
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

// maxDBRetries, bir mesajın DB'ye yazılamadığında jobs:failed'e taşınmadan önceki deneme sınırıdır.
const maxDBRetries = 5

// maxAITransientRetries, geçici AI kota hatalarında (429/503) jobs:failed'e taşımadan önceki deneme sınırıdır.
const maxAITransientRetries = 8

// maxFailedCycleRetries, geçici altyapı/kota hatası nedeniyle jobs:failed'e düşen bir ilanın
// dedup anahtarları silinerek yeniden scrape/kuyruk döngüsüne girmesine izin verilen azami döngü sayısıdır.
const maxFailedCycleRetries = 2

// retryCountKeyPrefix, geçici hata döngü sayacının Redis anahtar önekidir.
const retryCountKeyPrefix = "job:retry_count:"

// JobProcessor coordinates filtering, AI scoring, database persistence, and notifications for a job message.
type JobProcessor struct {
	client        *redis.Client
	analyzer      *analyzer.GeminiAnalyzer
	jobStore      *store.JobStore
	metrics       *metrics.Metrics
	cfg           *config.RedisConfig
	scoring       *config.ScoringConfig
	notifier      *notifier.Telegram
	notifyEnabled bool
	preFilter     *filter.CheapFilter

	attemptsMu sync.Mutex
	attempts   map[string]int
}

func NewJobProcessor(
	client *redis.Client,
	a *analyzer.GeminiAnalyzer,
	js *store.JobStore,
	m *metrics.Metrics,
	cfg *config.RedisConfig,
	scoring *config.ScoringConfig,
	n *notifier.Telegram,
	notifyEnabled bool,
) *JobProcessor {
	return &JobProcessor{
		client:        client,
		analyzer:      a,
		jobStore:      js,
		metrics:       m,
		cfg:           cfg,
		scoring:       scoring,
		notifier:      n,
		notifyEnabled: notifyEnabled,
		attempts:      make(map[string]int),
	}
}

func (p *JobProcessor) SetPreFilter(f *filter.CheapFilter) {
	p.preFilter = f
}

func (p *JobProcessor) bumpAttempts(id string) int {
	p.attemptsMu.Lock()
	defer p.attemptsMu.Unlock()
	p.attempts[id]++
	return p.attempts[id]
}

func (p *JobProcessor) clearAttempts(id string) {
	p.attemptsMu.Lock()
	delete(p.attempts, id)
	p.attemptsMu.Unlock()
}

// Process handles a single redis stream message:
// Poison-pill check -> Prefilter -> Dedup check -> AI Scoring -> DB Upsert -> Telegram Notify -> ACK.
// Returns true if the message was successfully ACKed, or false if it remains pending in PEL for retry.
func (p *JobProcessor) Process(ctx context.Context, msg redis.XMessage, workerID int) bool {
	title := field(msg.Values, "title")
	company := field(msg.Values, "company")
	location := field(msg.Values, "location")
	description := field(msg.Values, "description")
	source := field(msg.Values, "source")
	externalID := field(msg.Values, "external_id")
	url := field(msg.Values, "url")
	postedAt := field(msg.Values, "posted_at")

	// ── Poison Pill (Bozuk Payload) Koruması ──────────────────────────────────
	if title == "" || company == "" || source == "" || externalID == "" || url == "" {
		slog.Warn("worker dropping malformed poison-pill message",
			"id", msg.ID, "source", source, "external_id", externalID, "title", title, "company", company)
		return p.ToFailed(ctx, msg, false)
	}

	// ── Ön filtre (kuyrukta bekleyen eski ilanlar için) ───────────────────────
	if p.preFilter != nil {
		if fr := p.preFilter.Check(title, company, description, source, location); fr.Rejected {
			slog.Debug("worker prefilter rejected", "title", title, "reason", fr.Reason)
			if p.metrics != nil {
				p.metrics.JobsCheapFiltered.Inc()
			}
			return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
		}
	}

	rec := store.JobRecord{
		Source:      source,
		ExternalID:  externalID,
		URL:         url,
		Title:       title,
		Company:     company,
		Location:    location,
		Description: description,
		PostedAt:    postedAt,
		ScrapedAt:   field(msg.Values, "scraped_at"),
		ContentHash: field(msg.Values, "content_hash"),
	}

	// Aynı ilan DB'de zaten puanlandıysa LLM kotası harcama.
	if p.jobStore != nil {
		exists, err := p.jobStore.AlreadyScored(ctx, rec)
		if err != nil {
			slog.Warn("db already-scored check failed",
				"source", source, "external_id", externalID, "title", title, "error", err)
		} else if exists {
			slog.Debug("worker skipped already-scored job in db", "title", title, "company", company)
			return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
		}

		// Aynı içerikli düşük puanlı ilanı tekrar değerlendirme.
		twin, err := p.jobStore.HasLowScoreTwin(ctx, rec)
		if err != nil {
			slog.Warn("db low-score twin check failed",
				"company", company, "title", title, "location", location, "error", err)
		} else if twin {
			slog.Debug("worker skipped low-score twin", "title", title, "company", company, "location", location)
			if p.metrics != nil {
				p.metrics.JobsCheapFiltered.Inc()
			}
			return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
		}
	}

	// ── Gemini analizi ────────────────────────────────────────────────────────
	start := time.Now()
	result, err := p.analyzer.Analyze(ctx, title, company, location, description)
	elapsed := time.Since(start).Seconds()

	if p.metrics != nil {
		p.metrics.GeminiLatencySeconds.Observe(elapsed)
	}

	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		if p.metrics != nil {
			p.metrics.GeminiRequests.With(map[string]string{"status": "error"}).Inc()
		}

		isTransientErr := analyzer.IsTransient(err)
		if isTransientErr {
			attempts := p.bumpAttempts(msg.ID)
			if attempts < maxAITransientRetries {
				wait := time.Duration(attempts) * 20 * time.Second
				if wait > 2*time.Minute {
					wait = 2 * time.Minute
				}
				slog.Warn("gemini transient failure, will retry",
					"title", title, "attempt", attempts, "wait", wait.String())
				select {
				case <-time.After(wait):
				case <-ctx.Done():
				}
				return false
			}
			p.clearAttempts(msg.ID)
		}

		slog.Error("gemini failed",
			"title", title,
			"company", company,
			"transient", isTransientErr,
			"error", err,
		)
		return p.ToFailed(ctx, msg, isTransientErr)
	}
	p.clearAttempts(msg.ID)

	// Analyze, uygunluk kontrollerinden sonra nihai eylemi belirledi.

	if p.metrics != nil {
		p.metrics.GeminiRequests.With(map[string]string{"status": "success"}).Inc()
		p.metrics.MatchScores.Observe(result.MatchScore)
		p.metrics.JobsScored.With(map[string]string{"outcome": result.Action}).Inc()
	}

	slog.Info("scored",
		"title", title,
		"company", company,
		"score", result.MatchScore,
		"action", result.Action,
		"latency_s", fmt.Sprintf("%.2f", elapsed),
	)

	// ── PostgreSQL'e yaz ──────────────────────────────────────────────────────
	rec.Score = result
	if err := p.jobStore.Upsert(ctx, rec); err != nil {
		if err == store.ErrRevisionSkipped {
			p.clearAttempts(msg.ID)
			return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
		}
		slog.Error("db upsert failed", "title", title, "error", err)

		attempts := p.bumpAttempts(msg.ID)
		if attempts >= maxDBRetries {
			slog.Error("db upsert retries exhausted, moving to failed stream", "id", msg.ID, "attempts", attempts)
			p.clearAttempts(msg.ID)
			return p.ToFailed(ctx, msg, true)
		}
		select {
		case <-time.After(time.Duration(attempts) * 2 * time.Second):
		case <-ctx.Done():
		}
		return false
	}
	p.clearAttempts(msg.ID)

	// ── Telegram bildirimi ────────────────────────────────────────────────────
	threshold := p.scoring.TelegramThresholdPrimary
	if result.RoleFamily == "secondary" {
		threshold = p.scoring.TelegramThresholdSecondary
	}

	alreadyNotified := false
	notifiedAt, err := p.jobStore.GetNotifiedAt(ctx, source, externalID)
	if err != nil {
		slog.Warn("db get notified_at failed",
			"source", source, "external_id", externalID, "error", err)
	} else if notifiedAt != nil {
		alreadyNotified = true
	}

	if p.notifyEnabled && !alreadyNotified && result.Action == "apply" && result.MatchScore >= threshold {
		if err := p.notifier.Notify(ctx, title, company, location, url, source, result); err != nil {
			slog.Warn("telegram notification failed", "error", err)
			if p.metrics != nil {
				p.metrics.TelegramFailed.Inc()
			}
		} else {
			if p.metrics != nil {
				p.metrics.TelegramSent.Inc()
			}
			// Bildirim gönderildikten sonra shutdown sırasında ctx iptal edilse bile DB kaydını tamamla.
			markCtx, markCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := p.jobStore.MarkNotified(markCtx, source, externalID); err != nil {
				slog.Error("mark notified failed", "error", err)
			}
			markCancel()
		}
	}

	return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
}

// ToFailed moves a failed message to jobs:failed (DLQ).
//   - If XAdd fails, it logs an error and does NOT ACK so the message remains safely in PEL (returns false).
//   - For permanent failures (transient == false, e.g. malformed payload or JSON parse error),
//     dedup keys are preserved so the broken job is not re-scraped endlessly.
//   - For transient failures that exhausted retries (transient == true), a Redis counter
//     job:retry_count:<id> allows up to maxFailedCycleRetries (2) full re-queue cycles;
//     after the 2nd failed cycle, dedup keys are kept permanently.
func (p *JobProcessor) ToFailed(ctx context.Context, msg redis.XMessage, transient ...bool) bool {
	isTransient := len(transient) > 0 && transient[0]

	if _, err := p.client.XAdd(ctx, &redis.XAddArgs{
		Stream: p.cfg.StreamFailed,
		MaxLen: 1000,
		Approx: true,
		Values: msg.Values,
	}).Result(); err != nil {
		slog.Error("failed to write message to failed stream (keeping in PEL, not ACKing)",
			"id", msg.ID, "stream", p.cfg.StreamFailed, "error", err)
		return false
	}

	if isTransient && p.cfg.DedupSetKey != "" {
		retryID := retryIdentifier(msg)
		retryKey := retryCountKeyPrefix + retryID
		cycleCount, err := p.client.Incr(ctx, retryKey).Result()
		if err == nil {
			_ = p.client.Expire(ctx, retryKey, 7*24*time.Hour).Err()
		}
		if err == nil && cycleCount <= maxFailedCycleRetries {
			dedupHash := field(msg.Values, "dedup_hash")
			contentHash := field(msg.Values, "content_hash")
			if dedupHash != "" {
				_ = p.client.SRem(ctx, p.cfg.DedupSetKey, dedupHash).Err()
				_ = p.client.Del(ctx, p.cfg.DedupSetKey+":"+dedupHash).Err()
			}
			if contentHash != "" {
				_ = p.client.Del(ctx, p.cfg.DedupSetKey+":c:"+contentHash).Err()
			}
			slog.Info("transient failure moved to DLQ; dedup cleared for retry cycle",
				"id", msg.ID, "retry_id", retryID, "cycle", cycleCount, "max_cycles", maxFailedCycleRetries)
		} else {
			slog.Warn("transient failure exhausted max retry cycles; keeping dedup keys permanently",
				"id", msg.ID, "retry_id", retryID, "cycle", cycleCount)
		}
	}

	return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
}

func retryIdentifier(msg redis.XMessage) string {
	if h := field(msg.Values, "dedup_hash"); h != "" {
		return h
	}
	src := field(msg.Values, "source")
	ext := field(msg.Values, "external_id")
	if src != "" && ext != "" {
		return src + ":" + ext
	}
	return msg.ID
}

// Ack acknowledges a processed stream message and returns true on success.
func (p *JobProcessor) Ack(_ context.Context, stream, id string) bool {
	ackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.client.XAck(ackCtx, stream, p.cfg.ConsumerGroup, id).Err(); err != nil {
		slog.Error("xack failed", "id", id, "error", err)
		return false
	}
	return true
}

func field(values map[string]any, key string) string {
	v, ok := values[key]
	if !ok {
		return ""
	}
	s, _ := v.(string)
	return s
}

// DeriveAction determines action deterministically based on match_score.
func DeriveAction(score float64) string {
	switch {
	case score >= 7.0:
		return "apply"
	case score >= 5.0:
		return "watch"
	default:
		return "skip"
	}
}
