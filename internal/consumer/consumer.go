package consumer

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/filter"
	"github.com/ulasdursun/job-hunter/internal/metrics"
)

const (
	defaultMinErrBackoff = 1 * time.Second
	defaultMaxErrBackoff = 30 * time.Second
)

// Consumer, jobs:raw stream'ini okur, cheap filter uygular,
// geçen ilanları jobs:filtered stream'ine yazar.
type Consumer struct {
	sampleMu      sync.Mutex
	samples       []string
	client        *redis.Client
	filter        *filter.CheapFilter
	metrics       *metrics.Metrics
	cfg           *config.RedisConfig
	hasPending    bool
	errBackoff    time.Duration
	minErrBackoff time.Duration
	maxErrBackoff time.Duration
}

func New(
	client *redis.Client,
	f *filter.CheapFilter,
	m *metrics.Metrics,
	cfg *config.RedisConfig,
) *Consumer {
	return &Consumer{
		client:        client,
		filter:        f,
		metrics:       m,
		cfg:           cfg,
		hasPending:    true,
		errBackoff:    defaultMinErrBackoff,
		minErrBackoff: defaultMinErrBackoff,
		maxErrBackoff: defaultMaxErrBackoff,
	}
}

// Serbest metin, profil anahtar kelimesi veya şirket bilgisi tutulmaz.
func (c *Consumer) recordRejection(source, reason string) {
	switch source {
	case "greenhouse", "lever", "smartrecruiters", "ashby", "indeed", "linkedin", "eurocontrol", "arbeitnow", "techcareer", "coderspace", "kariyer_net":
	default:
		source = "Diğer"
	}
	code, _, _ := strings.Cut(reason, ":")
	label := map[string]string{"empty_company": "Şirket eksik", "non_tech_role": "Teknik olmayan rol", "title_blacklist": "Başlık filtresi", "desc_stack": "Teknoloji şartı", "language_barrier": "Dil şartı", "non_english_posting": "İlan dili", "exp_req_years": "Deneyim şartı", "education_barrier": "Eğitim şartı", "hedef dışı remote bölge": "Bölge"}[code]
	if label == "" {
		label = "Diğer"
	}
	c.sampleMu.Lock()
	defer c.sampleMu.Unlock()
	c.samples = append([]string{source + " · " + label}, c.samples...)
	if len(c.samples) > 5 {
		c.samples = c.samples[:5]
	}
}

func (c *Consumer) RecentRejections() []string {
	c.sampleMu.Lock()
	defer c.sampleMu.Unlock()
	return append([]string{}, c.samples...)
}

func (c *Consumer) nextErrorBackoff() time.Duration {
	minB := c.minErrBackoff
	if minB <= 0 {
		minB = defaultMinErrBackoff
	}
	maxB := c.maxErrBackoff
	if maxB <= 0 {
		maxB = defaultMaxErrBackoff
	}
	cur := c.errBackoff
	if cur <= 0 {
		cur = minB
	}
	next := cur * 2
	if next > maxB {
		next = maxB
	}
	c.errBackoff = next
	return cur
}

func (c *Consumer) resetErrorBackoff() {
	minB := c.minErrBackoff
	if minB <= 0 {
		minB = defaultMinErrBackoff
	}
	c.errBackoff = minB
}

// Run, context iptal edilene kadar jobs:raw'ı dinler.
// Graceful shutdown: ctx.Done() sinyali gelince mevcut batch biter, çıkılır.
func (c *Consumer) Run(ctx context.Context) {
	slog.Info("consumer started",
		"stream", c.cfg.StreamRaw,
		"group", c.cfg.ConsumerGroup,
		"consumer", c.cfg.ConsumerName,
	)

	for {
		select {
		case <-ctx.Done():
			slog.Info("consumer shutting down")
			return
		default:
			c.processBatch(ctx)
		}
	}
}

// processBatch, stream'den en fazla 10 mesaj okur ve işler.
// Önce çökme/yeniden başlatma sonrası bekleyen (pending) mesajları kurtarır,
// ardından yeni mesajları bekler.
func (c *Consumer) processBatch(ctx context.Context) {
	var streams []redis.XStream
	var err error

	// 1. Yalnızca pending mesaj olma ihtimali varken bekleyen (pending) mesajları kontrol et (ID: "0")
	if c.hasPending {
		streams, err = c.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    c.cfg.ConsumerGroup,
			Consumer: c.cfg.ConsumerName,
			Streams:  []string{c.cfg.StreamRaw, "0"},
			Count:    10,
		}).Result()

		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			if !errors.Is(err, redis.Nil) {
				c.hasPending = true
				wait := c.nextErrorBackoff()
				if isTimeoutError(err) {
					slog.Warn("xreadgroup pending transient error", "error", err, "backoff", wait.String())
				} else {
					slog.Error("xreadgroup pending error", "error", err, "backoff", wait.String())
				}
				c.sleepWithContext(ctx, wait)
				return
			}
		}

		if len(streams) == 0 || len(streams[0].Messages) == 0 {
			c.hasPending = false
		} else {
			c.resetErrorBackoff()
		}
	}

	// 2. Eğer pending mesaj yoksa veya boşsa, yeni mesajları bekle (ID: ">", Block: 2s)
	if len(streams) == 0 || len(streams[0].Messages) == 0 {
		streams, err = c.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group:    c.cfg.ConsumerGroup,
			Consumer: c.cfg.ConsumerName,
			Streams:  []string{c.cfg.StreamRaw, ">"},
			Count:    10,
			Block:    2 * time.Second,
		}).Result()

		if err != nil {
			// Context iptal edildi — normal shutdown
			if errors.Is(err, context.Canceled) {
				return
			}
			// Mesaj yok (timeout) — normal durum, bağlantı sağlıklı
			if errors.Is(err, redis.Nil) {
				c.resetErrorBackoff()
				return
			}
			c.hasPending = true
			wait := c.nextErrorBackoff()
			if isTimeoutError(err) {
				slog.Warn("xreadgroup transient error", "error", err, "backoff", wait.String())
			} else {
				slog.Error("xreadgroup error", "error", err, "backoff", wait.String())
			}
			c.sleepWithContext(ctx, wait)
			return
		}
		c.resetErrorBackoff()
	}

	for _, stream := range streams {
		for _, msg := range stream.Messages {
			if !c.processMessage(ctx, msg) {
				c.hasPending = true
			}
		}
	}
}

func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "timeout")
}

// processMessage, tek bir Redis stream mesajını işler.
// Cheap filter → geçti: jobs:filtered'a yaz → ACK
// Cheap filter → reddetti: sadece ACK (discard)
// Mesaj başarıyla ACK edilirse true, PEL'de kaldıysa (XAdd/XAck hatası) false döndürür.
func (c *Consumer) processMessage(ctx context.Context, msg redis.XMessage) bool {
	title := stringField(msg.Values, "title")
	company := stringField(msg.Values, "company")
	location := stringField(msg.Values, "location")
	source := stringField(msg.Values, "source")
	description := stringField(msg.Values, "description")

	// Cheap filter kontrolü
	result := c.filter.Check(title, company, description, source, location)

	if result.Rejected {
		c.recordRejection(source, result.Reason)
		if c.metrics != nil {
			c.metrics.JobsCheapFiltered.Inc()
		}
		return c.ack(ctx, msg.ID)
	}

	// jobs:filtered stream'ine yaz
	// Tüm original field'ları koru — downstream consumer'lar bunlara ihtiyaç duyar
	_, err := c.client.XAdd(ctx, &redis.XAddArgs{
		Stream: c.cfg.StreamFiltered,
		MaxLen: 5000,
		Approx: true,
		Values: msg.Values,
	}).Result()

	if err != nil {
		c.hasPending = true
		wait := c.nextErrorBackoff()
		slog.Error("failed to forward to filtered stream",
			"msg_id", msg.ID,
			"backoff", wait.String(),
			"error", err,
		)
		// ACK etme — retry için pending listede kalsın, spin-loop önlemek için backoff ile bekle
		c.sleepWithContext(ctx, wait)
		return false
	}

	c.resetErrorBackoff()
	if c.metrics != nil {
		c.metrics.JobsIngested.With(map[string]string{"source": source}).Inc()
	}

	slog.Info("forwarded to filtered",
		"title", title,
		"company", company,
		"source", source,
	)

	return c.ack(ctx, msg.ID)
}

// ack, işlenen mesajı consumer group'tan siler.
// Graceful shutdown sırasında iptal edilmiş ctx yüzünden ACK kaybını önlemek için
// bağımsız 5 saniye timeout'lu context kullanır.
// Başarılı olursa true, hata durumunda hasPending=true işaretleyip false döndürür.
func (c *Consumer) ack(_ context.Context, msgID string) bool {
	ackCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.client.XAck(ackCtx, c.cfg.StreamRaw, c.cfg.ConsumerGroup, msgID).Err(); err != nil {
		c.hasPending = true
		slog.Error("xack failed", "msg_id", msgID, "error", err)
		return false
	}
	return true
}

func (c *Consumer) sleepWithContext(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// stringField, Redis message values'dan güvenli string okur.
func stringField(values map[string]any, key string) string {
	val, ok := values[key]
	if !ok {
		return ""
	}
	s, ok := val.(string)
	if !ok {
		return ""
	}
	return s
}
