"""
RedisProducer — Scraper'dan Redis Stream'e köprü.

Tek sorumluluğu: Job nesnesini alıp jobs:raw stream'ine yayınlamak.
Deduplication burada yapılır:
  1) URL/ID ve revizyon: "<dedup_key>:<hash>:<content>"       (TTL'li, dedup_ttl_days)
  2) İçerik bazlı  : "<dedup_key>:c:<content>"   (TTL'li, çapraz-site duplicate: LinkedIn ↔ Indeed)
Eski Redis SET yalnızca açıklamasız kayıtlarda kullanılır. Diğer kayıtlarda
önce içerik anahtarı, ardından PostgreSQL aynı revizyonun yeniden puanlanmasını engeller.
"""

import logging
from redis import Redis
from scraper.models.job import Job

logger = logging.getLogger(__name__)

SECONDS_PER_DAY = 86400
CONTENT_DEDUP_DAYS = 14


class RedisProducer:
    def __init__(
        self,
        client: Redis,
        stream_name: str,
        dedup_set_key: str,
        ttl_days: int = 30,
    ):
        self._client       = client
        self._stream       = stream_name
        self._dedup_key    = dedup_set_key
        self._ttl          = max(1, int(ttl_days)) * SECONDS_PER_DAY
        self._content_ttl  = CONTENT_DEDUP_DAYS * SECONDS_PER_DAY
        self.last_batch_errors = 0
        self.total_errors      = 0

    def _is_duplicate(self, job: Job, revision: str, content: str) -> tuple[bool, list[str]]:
        """
        Duplicate mi? Ayrıca bu çağrıda yazılan anahtarları döner (XADD hatasında geri almak için).
        SET NX EX atomiktir: iki eşzamanlı yayıncı aynı ilanı iki kez geçiremez.
        """
        written: list[str] = []
        if not job.description.strip() and self._client.sismember(self._dedup_key, revision):
            return True, written

        url_key = f"{self._dedup_key}:{revision}"
        if not self._client.set(url_key, 1, nx=True, ex=self._ttl):
            return True, written
        written.append(url_key)

        content_key = f"{self._dedup_key}:c:{content}"
        try:
            first_seen = self._client.set(content_key, 1, nx=True, ex=self._content_ttl)
        except Exception:
            self._client.delete(url_key)
            raise
        if not first_seen:
            # Aynı ilan başka bir siteden zaten geldi → URL anahtarı kalsın (tekrar değerlendirilmesin)
            return True, written
        written.append(content_key)
        return False, written

    def publish(self, job: Job) -> bool:
        """
        İlanı stream'e yayınlar, daha önce görüldüyse atlar.

        Returns:
            True  → yayınlandı
            False → duplicate, atlandı
        """
        fields = job.to_redis_fields()
        # Worker geçici hata durumunda tam bu anahtarı serbest bırakır.
        if job.description.strip():
            # URL revizyon anahtarı mevcut taramalarda geçerli kalsın.
            # Farklı siteler arasında ise Markdown biçimi göz ardı edilir.
            fields["dedup_hash"] += ":" + job.content_hash(normalize_markup=False)
        duplicate, written = self._is_duplicate(job, fields["dedup_hash"], fields["content_hash"])
        if duplicate:
            logger.debug("duplicate skipped: %s — %s", job.company, job.title)
            return False

        try:
            self._client.xadd(self._stream, fields, maxlen=5000, approximate=True)
        except Exception:
            # XADD başarısızsa ilan "görüldü" olarak kalmasın; bir sonraki taramada tekrar denensin.
            if written:
                self._client.delete(*written)
            raise

        logger.info(
            "published  source=%-12s  company=%-20s  title=%s",
            job.source, job.company, job.title,
        )
        return True

    def publish_batch(self, jobs: list[Job]) -> tuple[int, int]:
        """
        Job listesini toplu yayınlar.

        Redis yazma hataları duplicate (skipped) sayacına karıştırılmaz;
        ayrı hata sayacında (self.last_batch_errors / self.total_errors) izlenir.

        Returns:
            (published_count, skipped_count)
        """
        published = skipped = failed = 0
        published_ids: set[str] = set()
        for job in jobs:
            try:
                # Aynı tarama grubundaki çelişkili sürümleri eşzamanlı puanlama.
                identity = job.dedup_hash()
                if identity in published_ids:
                    skipped += 1
                    continue
                ok = self.publish(job)
            except Exception as exc:
                logger.error("publish failed for %s — %s: %s", job.company, job.title, exc)
                failed += 1
                continue
            if ok:
                published_ids.add(identity)
                published += 1
            else:
                skipped += 1

        self.last_batch_errors = failed
        self.total_errors += failed
        logger.info(
            "batch done  total=%d  published=%d  skipped=%d  errors=%d",
            len(jobs), published, skipped, failed,
        )
        return published, skipped
