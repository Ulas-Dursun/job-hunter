package store

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	pgPoolMaxConns          = 15
	pgPoolMinConns          = 2
	pgPoolMaxConnLifetime   = 30 * time.Minute
	pgPoolMaxConnIdleTime   = 10 * time.Minute
	pgPoolHealthCheckPeriod = 1 * time.Minute

	retentionTickInterval    = 1 * time.Minute
	retentionRunInterval     = 24 * time.Hour
	retentionMinRetryBackoff = 1 * time.Minute
	retentionMaxRetryBackoff = 30 * time.Minute
)

// PostgresPool, pgxpool'u sarmalar.
// pgxpool goroutine-safe'dir — tek bir instance uygulama boyunca paylaşılır.
// Repository layer bu struct'ı alır, doğrudan pgxpool kullanır.
type PostgresPool struct {
	pool *pgxpool.Pool
}

// NewPostgresPool, PostgreSQL'e bağlantı pool'u oluşturur ve şema güncellemelerini doğrular.
// DSN format: "postgres://user:password@host:port/dbname?sslmode=disable"
func NewPostgresPool(ctx context.Context, dsn string) (*PostgresPool, error) {
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parsing postgres dsn: %w", err)
	}
	poolCfg.MaxConns = pgPoolMaxConns
	poolCfg.MinConns = pgPoolMinConns
	poolCfg.MaxConnLifetime = pgPoolMaxConnLifetime
	poolCfg.MaxConnIdleTime = pgPoolMaxConnIdleTime
	poolCfg.HealthCheckPeriod = pgPoolHealthCheckPeriod

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("creating postgres connection pool: %w", err)
	}

	// Gerçekten bağlanabildiğimizi doğrula — sadece parse başarısı yetmez
	pingCtx, pingCancel := context.WithTimeout(ctx, 10*time.Second)
	defer pingCancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres ping failed — is the container running?: %w", err)
	}

	// Idempotent şema kontrolü (Migration 001/002/003/004/005 kolonları, index ve trigger'ların her ortamda varlığını garanti eder)
	if err := ensureSchema(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ensuring database schema: %w", err)
	}

	stats := pool.Stat()
	slog.Info("postgres connected",
		"max_conns", stats.MaxConns(),
		"total_conns", stats.TotalConns(),
	)

	return &PostgresPool{pool: pool}, nil
}

// ensureSchema, hem sıfır kurulumda (docker-entrypoint-initdb.d çalışmamış harici DB'ler dahil)
// ana jobs tablosunun hem de sonradan eklenen AI Tailor/Interview kolonlarının varlığını idempotent olarak garanti eder.
func ensureSchema(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		CREATE EXTENSION IF NOT EXISTS "pgcrypto";

		CREATE TABLE IF NOT EXISTS jobs (
			id              UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
			source          VARCHAR(50)  NOT NULL,
			external_id     VARCHAR(255) NOT NULL,
			url             TEXT         NOT NULL,
			title           VARCHAR(255) NOT NULL,
			company         VARCHAR(255) NOT NULL,
			location        VARCHAR(255),
			description     TEXT,
			posted_at       TIMESTAMPTZ,
			scraped_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
			match_score     NUMERIC(4,2),
			skill_overlap   TEXT[]       DEFAULT '{}',
			missing_skills  TEXT[]       DEFAULT '{}',
			red_flags       TEXT[]       DEFAULT '{}',
			ai_action       VARCHAR(20),
			ai_reasoning    TEXT,
			role_family     VARCHAR(20),
			status          VARCHAR(30)  NOT NULL DEFAULT 'new',
			is_duplicate    BOOLEAN      NOT NULL DEFAULT FALSE,
			notified_at     TIMESTAMPTZ,
			created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
			updated_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
			UNIQUE (source, external_id)
		);

		CREATE INDEX IF NOT EXISTS idx_jobs_score ON jobs (match_score DESC NULLS LAST);
		CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs (status);
		CREATE INDEX IF NOT EXISTS idx_jobs_company ON jobs (company);
		CREATE INDEX IF NOT EXISTS idx_jobs_scraped_at ON jobs (scraped_at DESC);
		CREATE INDEX IF NOT EXISTS idx_jobs_source ON jobs (source);
		CREATE INDEX IF NOT EXISTS idx_jobs_role_family ON jobs (role_family);
		CREATE INDEX IF NOT EXISTS idx_jobs_norm_company_title ON jobs (LOWER(company), LOWER(title));

		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS cover_letter TEXT;
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS tailored_cv JSONB;
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS interview_prep JSONB;
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS score_breakdown JSONB;
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS cold_outreach JSONB;
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS notes TEXT NOT NULL DEFAULT '';
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS outreach_status TEXT NOT NULL DEFAULT 'none';
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS follow_up_at TIMESTAMPTZ;
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS applied_at TIMESTAMPTZ;
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS content_hash VARCHAR(16);
		ALTER TABLE jobs ADD COLUMN IF NOT EXISTS availability TEXT NOT NULL DEFAULT 'unknown';
  ALTER TABLE jobs ADD COLUMN IF NOT EXISTS checked_at TIMESTAMPTZ;
  ALTER TABLE jobs ADD COLUMN IF NOT EXISTS last_seen_at TIMESTAMPTZ;
  ALTER TABLE jobs ADD COLUMN IF NOT EXISTS skip_reason TEXT NOT NULL DEFAULT '';
		CREATE INDEX IF NOT EXISTS idx_jobs_effective_posted ON jobs (COALESCE(posted_at, scraped_at) DESC);
		CREATE INDEX IF NOT EXISTS idx_jobs_follow_up_at ON jobs (follow_up_at) WHERE follow_up_at IS NOT NULL;

		CREATE OR REPLACE FUNCTION set_updated_at()
		RETURNS TRIGGER AS $$
		BEGIN
			IF NEW.checked_at IS NOT DISTINCT FROM OLD.checked_at THEN
     NEW.updated_at = NOW();
    END IF;
			RETURN NEW;
		END;
		$$ LANGUAGE plpgsql;

		DROP TRIGGER IF EXISTS trigger_jobs_updated_at ON jobs;
		CREATE TRIGGER trigger_jobs_updated_at
			BEFORE UPDATE ON jobs
			FOR EACH ROW
			EXECUTE FUNCTION set_updated_at();
	`)
	return err
}

// StartRetentionCleaner, veritabanının zamanla eski ve düşük skorlu gürültü ilanlarla
// şişmesini önlemek için arka planda güvenli temizlik (auto-prune) başlatır.
func (p *PostgresPool) StartRetentionCleaner(ctx context.Context) {
	go p.RunRetentionCleaner(ctx)
}

// RunRetentionCleaner, başlangıçta ve her 24 saatte bir güvenli temizlik (auto-prune) yapar:
// - 14+ günlük ve match_score < 6.0 (veya NULL) olanlar
// - 21+ günlük ve match_score < 7.0 olanlar
// Başvurulan (applied), mülakat (interview), teklif (offer), >= 7.0 skorlu veya
// CV/Mülakat kiti üretilmiş hiçbir ilana dokunmaz.
// macOS uyku modunda monotonic clock donmasını aşmak için 1 dakikalık ticker + wall-clock kontrolü kullanır.
func (p *PostgresPool) RunRetentionCleaner(ctx context.Context) {
	var lastRun time.Time
	var nextRetry time.Time
	var retryBackoff time.Duration

	runOnce := func(now time.Time) {
		nowWall := now.Round(0)
		if p.pruneOldLowScoreJobs(ctx) {
			lastRun = nowWall
			retryBackoff = 0
			nextRetry = time.Time{}
			return
		}
		if retryBackoff <= 0 {
			retryBackoff = retentionMinRetryBackoff
		} else {
			retryBackoff *= 2
			if retryBackoff > retentionMaxRetryBackoff {
				retryBackoff = retentionMaxRetryBackoff
			}
		}
		nextRetry = nowWall.Add(retryBackoff)
	}

	runOnce(time.Now())

	ticker := time.NewTicker(retentionTickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			nowWall := time.Now().Round(0)
			if !shouldRunRetention(nowWall, lastRun, retentionRunInterval) {
				continue
			}
			if !nextRetry.IsZero() && nowWall.Before(nextRetry) {
				continue
			}
			runOnce(nowWall)
		}
	}
}

// shouldRunRetention, monotonic clock okumasını soyarak gerçek wall-clock zamanı üzerinden
// belirtilen aralığın geçip geçmediğini kontrol eder (Mac uyku modu uyumlu).
func shouldRunRetention(now, lastRun time.Time, interval time.Duration) bool {
	if lastRun.IsZero() {
		return true
	}
	return now.Round(0).Sub(lastRun.Round(0)) >= interval
}

func (p *PostgresPool) pruneOldLowScoreJobs(ctx context.Context) bool {
	tag, err := p.pool.Exec(ctx, `
		DELETE FROM jobs
		WHERE status IN ('new', 'skipped') AND source <> 'manual' AND skip_reason = ''
		  AND COALESCE(BTRIM(notes), '') = ''
		  AND COALESCE(outreach_status, 'none') IN ('', 'none')
		  AND follow_up_at IS NULL
		  AND applied_at IS NULL
		  AND cover_letter IS NULL
		  AND tailored_cv IS NULL
		  AND interview_prep IS NULL
		  AND cold_outreach IS NULL
		  AND (
			((match_score IS NULL OR match_score < 6.0) AND scraped_at < NOW() - INTERVAL '14 days')
			OR
			(match_score < 7.0 AND scraped_at < NOW() - INTERVAL '21 days')
		  )
	`)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("db auto-retention cleanup failed", "error", err)
		}
		return false
	}
	if deleted := tag.RowsAffected(); deleted > 0 {
		slog.Info("db auto-retention cleanup completed (eski düşük skorlu gürültü ilanlar temizlendi)", "deleted_rows", deleted)
	}
	return true
}

// Pool, raw pgxpool'u döndürür.
// Repository fonksiyonları bu pool üzerinden query çalıştırır.
func (p *PostgresPool) Pool() *pgxpool.Pool {
	return p.pool
}

// Close, tüm bağlantıları graceful olarak kapatır.
// defer pg.Close() ile main'de çağrılır.
func (p *PostgresPool) Close() {
	p.pool.Close()
	slog.Info("postgres connection pool closed")
}
