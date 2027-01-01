-- Eski kayıtlar, işveren sayfası doğrulanana kadar belirsiz kalır.
ALTER TABLE public.jobs ADD COLUMN IF NOT EXISTS availability TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE public.jobs ADD COLUMN IF NOT EXISTS checked_at TIMESTAMPTZ;
ALTER TABLE public.jobs ADD COLUMN IF NOT EXISTS last_seen_at TIMESTAMPTZ;

-- İlan kontrolü, başvuru takibinin son değişiklik tarihini yenilemesin.
CREATE OR REPLACE FUNCTION public.set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.checked_at IS NOT DISTINCT FROM OLD.checked_at THEN
        NEW.updated_at = NOW();
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
