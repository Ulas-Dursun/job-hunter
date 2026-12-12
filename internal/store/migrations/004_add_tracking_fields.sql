-- ─────────────────────────────────────────────────────────────────────────
-- Migration 004: Add tracking fields and freshness / follow-up indexes
-- Idempotent: güvenle birden fazla çalıştırılabilir
-- ─────────────────────────────────────────────────────────────────────────

ALTER TABLE jobs ADD COLUMN IF NOT EXISTS notes TEXT NOT NULL DEFAULT '';
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS outreach_status TEXT NOT NULL DEFAULT 'none';
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS follow_up_at TIMESTAMPTZ;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS applied_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_jobs_effective_posted ON jobs (COALESCE(posted_at, scraped_at) DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_follow_up_at ON jobs (follow_up_at) WHERE follow_up_at IS NOT NULL;
