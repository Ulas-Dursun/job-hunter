package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

type jobScorer interface {
	Analyze(context.Context, string, string, string, string) (*analyzer.ScoreResult, error)
}

type jobRepository interface {
	AlreadyScored(context.Context, store.JobRecord) (bool, error)
	HasLowScoreTwin(context.Context, store.JobRecord) (bool, error)
	Upsert(context.Context, store.JobRecord) error
	GetNotifiedAt(context.Context, string, string) (*time.Time, error)
	MarkNotified(context.Context, string, string) error
}

// isTransientDBError veritabanı hatasının geçici (yeniden denenebilir) olup olmadığını sınıflandırır.
// Kalıcı SQL hataları (22xxx, 23xxx, 42xxx vb.) ve context.Canceled false döner.
func isTransientDBError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code := pgErr.Code
		if strings.HasPrefix(code, "08") || strings.HasPrefix(code, "53") {
			return true
		}
		switch code {
		case "40001", "40P01", "57P01", "57P02", "57P03":
			return true
		}
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "closed network connection")
}

// Yalnızca geçici DB hatalarında işlemi tekrarla. Model çağrısı bu döngünün dışında kalır.
func retryDB(ctx context.Context, op func() error) error {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := op()
		if err == nil || err == store.ErrRevisionSkipped || !isTransientDBError(err) || attempt >= maxDBRetries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 2 * time.Second):
		}
	}
}

func (p *JobProcessor) dbFailure(ctx context.Context, msg redis.XMessage, stage string, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	p.clearAttempts(msg.ID)
	transient := isTransientDBError(err)
	if transient {
		slog.Error("db retries exhausted", "stage", stage, "id", msg.ID, "attempts", maxDBRetries, "transient", true, "error", err)
	} else {
		slog.Error("permanent db failure, skipping retries", "stage", stage, "id", msg.ID, "transient", false, "error", err)
	}
	return p.ToFailed(ctx, msg, transient)
}

// JobProcessor coordinates filtering, AI scoring, database persistence, and notifications for a job message.
type JobProcessor struct {
	client        *redis.Client
	analyzer      jobScorer
	jobStore      jobRepository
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
	if filter.DeadlinePassed(description, time.Now()) {
		p.clearAttempts(msg.ID)
		return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
	}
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
	var exists, twin bool
	err := retryDB(ctx, func() error {
		var err error
		exists, err = p.jobStore.AlreadyScored(ctx, rec)
		if err != nil || exists {
			return err
		}
		twin, err = p.jobStore.HasLowScoreTwin(ctx, rec)
		return err
	})
	if err != nil {
		return p.dbFailure(ctx, msg, "dedup", err)
	}
	if exists || twin {
		p.clearAttempts(msg.ID)
		if twin && p.metrics != nil {
			p.metrics.JobsCheapFiltered.Inc()
		}
		return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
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
	if err := retryDB(ctx, func() error { return p.jobStore.Upsert(ctx, rec) }); err != nil {
		if err == store.ErrRevisionSkipped {
			return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
		}
		return p.dbFailure(ctx, msg, "upsert", err)
	}

	// ── Telegram bildirimi ────────────────────────────────────────────────────
	threshold := p.scoring.TelegramThresholdPrimary
	if result.RoleFamily == "secondary" {
		threshold = p.scoring.TelegramThresholdSecondary
	}

	if !p.notifyEnabled || result.Action != "apply" || result.MatchScore < threshold || filter.DeadlinePassed(description, time.Now()) {
		return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
	}
	notifiedAt, err := p.jobStore.GetNotifiedAt(ctx, source, externalID)
	if errors.Is(err, pgx.ErrNoRows) {
		// Kayıt kapanmış, silinmiş veya takibe alınmış olabilir.
		return p.Ack(ctx, p.cfg.StreamFiltered, msg.ID)
	}
	if err != nil {
		slog.Warn("db get notified_at failed",
			"source", source, "external_id", externalID, "error", err)
	} else if notifiedAt == nil {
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
