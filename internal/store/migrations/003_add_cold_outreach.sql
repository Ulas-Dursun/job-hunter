-- ─────────────────────────────────────────────────────────────────────────
-- Migration 003: Add cold_outreach JSONB column
-- Idempotent: güvenle birden fazla çalıştırılabilir
-- ─────────────────────────────────────────────────────────────────────────

ALTER TABLE jobs ADD COLUMN IF NOT EXISTS cold_outreach JSONB;
