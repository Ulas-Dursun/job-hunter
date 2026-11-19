package intelligence

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/notifier"
)

const (
	queueLagAlertThreshold = 200
	failedDeltaThreshold   = 5
	failedScanLimit        = 100
	healthCheckInterval    = 10 * time.Minute
	healthMaxErrorBackoff  = 60 * time.Minute
	healthAlertCooldown    = 4 * time.Hour
)

// QueueHealthMonitor checks Redis stream lag and error accumulation.
type QueueHealthMonitor struct {
	redis    *redis.Client
	redisCfg *config.RedisConfig
	notifier *notifier.Telegram
}

func NewQueueHealthMonitor(
	client *redis.Client,
	cfg *config.RedisConfig,
	n *notifier.Telegram,
) *QueueHealthMonitor {
	return &QueueHealthMonitor{
		redis:    client,
		redisCfg: cfg,
		notifier: n,
	}
}

// Run monitors the stream health periodically until context is cancelled.
// jobs:failed stream'i MaxLen: 1000 sınırına ulaştığında XLen sabit kaldığı için
// yeni hatalar son görülen stream entry ID'si üzerinden takip edilir.
// Redis erişilemediğinde log fırtınasını önlemek için üstel backoff (10m → 60m) uygular.
func (m *QueueHealthMonitor) Run(ctx context.Context) {
	if m.redis == nil || m.redisCfg == nil {
		return
	}

	// Başlangıçtaki son entry ID'sini baz al (eski hatalar için açılışta alarm çalma).
	lastFailedID, err := m.latestStreamID(ctx, m.redisCfg.StreamFailed)
	failedInitialized := err == nil
	if err != nil && ctx.Err() == nil {
		slog.Warn("health monitor initial failed stream check failed", "stream", m.redisCfg.StreamFailed, "error", err)
	}

	var lastLagAlert time.Time
	currentInterval := healthCheckInterval
	timer := time.NewTimer(currentInterval)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			hadRedisErr := m.runCheck(ctx, &lastFailedID, &failedInitialized, &lastLagAlert)
			if hadRedisErr {
				currentInterval *= 2
				if currentInterval > healthMaxErrorBackoff {
					currentInterval = healthMaxErrorBackoff
				}
			} else {
				currentInterval = healthCheckInterval
			}
			timer.Reset(currentInterval)
		}
	}
}

func (m *QueueHealthMonitor) runCheck(
	ctx context.Context,
	lastFailedID *string,
	failedInitialized *bool,
	lastLagAlert *time.Time,
) bool {
	if m.notifier == nil || !m.notifier.IsConfigured() {
		return false
	}

	rawLag, err := m.streamLag(ctx, m.redisCfg.StreamRaw)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("health monitor xinfogroups failed", "stream", m.redisCfg.StreamRaw, "error", err)
		}
		return true
	}

	filteredLag, err := m.streamLag(ctx, m.redisCfg.StreamFiltered)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("health monitor xinfogroups failed", "stream", m.redisCfg.StreamFiltered, "error", err)
		}
		return true
	}

	var newFailures int64
	var latestFailedID string
	var failedTotal int64

	if !*failedInitialized {
		id, err := m.latestStreamID(ctx, m.redisCfg.StreamFailed)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("health monitor failed stream init failed", "stream", m.redisCfg.StreamFailed, "error", err)
			}
			return true
		}
		*lastFailedID = id
		*failedInitialized = true
	} else {
		count, latestID, err := m.countNewFailuresSince(ctx, m.redisCfg.StreamFailed, *lastFailedID)
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("health monitor failed stream xrange failed", "stream", m.redisCfg.StreamFailed, "error", err)
			}
			return true
		}
		newFailures = count
		latestFailedID = latestID
	}

	cooldownElapsed := lastLagAlert.IsZero() || time.Now().Round(0).Sub(lastLagAlert.Round(0)) >= healthAlertCooldown
	needRawLagAlert := rawLag >= queueLagAlertThreshold && cooldownElapsed
	needFilteredLagAlert := filteredLag >= queueLagAlertThreshold && cooldownElapsed
	needLagAlert := needRawLagAlert || needFilteredLagAlert
	needFailAlert := newFailures >= failedDeltaThreshold

	if !needLagAlert && !needFailAlert {
		return false
	}

	if needFailAlert {
		if total, err := m.redis.XLen(ctx, m.redisCfg.StreamFailed).Result(); err == nil {
			failedTotal = total
		}
	}

	var sb strings.Builder
	sb.WriteString("⚠️ <b>SİSTEM SAĞLIK UYARISI (Job Hunter)</b>\n\n")
	if needRawLagAlert {
		sb.WriteString(fmt.Sprintf("• <b>Kuyruk Birikmesi (%s):</b> <code>%d</code> ilan bekliyor (eşik: %d)\n", m.redisCfg.StreamRaw, rawLag, queueLagAlertThreshold))
	}
	if needFilteredLagAlert {
		sb.WriteString(fmt.Sprintf("• <b>Kuyruk Birikmesi (%s):</b> <code>%d</code> ilan bekliyor (eşik: %d)\n", m.redisCfg.StreamFiltered, filteredLag, queueLagAlertThreshold))
	}
	if needFailAlert {
		countPrefix := fmt.Sprintf("+%d", newFailures)
		if newFailures >= failedScanLimit {
			countPrefix = fmt.Sprintf("+%d+", failedScanLimit)
		}
		sb.WriteString(fmt.Sprintf("• <b>Yeni Hatalı İlan (jobs:failed):</b> <code>%s</code> yeni hata (stream toplam: <code>%d</code>)\n", countPrefix, failedTotal))
	}
	sb.WriteString("\n<i>Not: AI anahtar kotaları dolmuş veya worker yavaşlamış olabilir.</i>")

	if err := m.notifier.SendRaw(ctx, sb.String()); err != nil {
		slog.Warn("health monitor telegram send failed", "error", err)
		return false
	}
	if needLagAlert {
		*lastLagAlert = time.Now().Round(0)
	}
	if needFailAlert && latestFailedID != "" {
		*lastFailedID = latestFailedID
	}
	slog.Info("queue health alert sent",
		"raw_lag", rawLag,
		"filtered_lag", filteredLag,
		"new_failures", newFailures,
		"failed_total", failedTotal,
	)
	return false
}

func (m *QueueHealthMonitor) latestStreamID(ctx context.Context, stream string) (string, error) {
	if stream == "" {
		return "0-0", nil
	}
	entries, err := m.redis.XRevRangeN(ctx, stream, "+", "-", 1).Result()
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "0-0", nil
	}
	return entries[0].ID, nil
}

// countNewFailuresSince, lastID'den kesin olarak daha yeni olan stream kayıtlarını sayar ve en son ID'yi döndürür.
// Inclusive XRangeN + ilk kayıt kontrolü tüm Redis sürümlerinde çalışır ve MaxLen trim doygunluğundan etkilenmez.
func (m *QueueHealthMonitor) countNewFailuresSince(ctx context.Context, stream, lastID string) (int64, string, error) {
	if stream == "" {
		return 0, lastID, nil
	}
	start := "-"
	if lastID != "" && lastID != "0-0" {
		start = lastID
	}
	entries, err := m.redis.XRangeN(ctx, stream, start, "+", failedScanLimit+1).Result()
	if err != nil {
		return 0, "", err
	}
	if len(entries) > 0 && entries[0].ID == lastID {
		entries = entries[1:]
	}
	if len(entries) == 0 {
		return 0, lastID, nil
	}
	latestID := entries[len(entries)-1].ID
	if len(entries) > failedScanLimit {
		entries = entries[:failedScanLimit]
		if tailID, err := m.latestStreamID(ctx, stream); err == nil && tailID != "" {
			latestID = tailID
		}
	}
	return int64(len(entries)), latestID, nil
}

func (m *QueueHealthMonitor) streamLag(ctx context.Context, stream string) (int64, error) {
	if stream == "" {
		return 0, nil
	}
	groups, err := m.redis.XInfoGroups(ctx, stream).Result()
	if err != nil {
		return 0, err
	}
	for _, g := range groups {
		if g.Name == m.redisCfg.ConsumerGroup {
			return g.Lag + g.Pending, nil
		}
	}
	return 0, nil
}
