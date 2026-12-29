-- Kırpma öncesi içerik özeti. Eski kayıtlar için özet bilinmiyor.
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS content_hash VARCHAR(16);
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS skip_reason TEXT NOT NULL DEFAULT '';
