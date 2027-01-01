"""
JobSpySource — python-jobspy üzerinden LinkedIn + Indeed scraper.

python-jobspy anti-bot bypass dahil, aktif olarak maintain edilen
bir scraping kütüphanesidir. LinkedIn ve Indeed'i handle eder.
"""

import hashlib
import logging
import random
import time
from typing import Callable, Optional
from urllib.parse import parse_qs, urlparse

from jobspy import scrape_jobs

from scraper.models.job import Job
from scraper.sources.base import BaseSource
from scraper.sources.filters import (
    has_word,
    is_rejected_title,
    is_target_location,
    is_tech_title,
    normalize_text,
)

logger = logging.getLogger(__name__)

# Ham açıklamayı yeterince geniş tut ki Job.to_redis_fields() içindeki _smart_truncate
# ilan sonundaki Requirements / Languages bölümünü gerçekten koruyabilsin.
MAX_DESCRIPTION_CHARS = 25000

_TR_ONLY_KEYWORD_MARKERS = (
    "yazılım",
    "yazilim",
    "mühendis",
    "geliştirici",
    "yeni mezun",
    "genç yetenek",
    "uzman",
    "programı",
    "programi",
    "iş zek",
    "veri analist",
)

_RATE_LIMIT_OR_TIMEOUT_MARKERS = (
    "429",
    "403",
    "too many requests",
    "rate limit",
    "ratelimit",
    "forbidden",
    "blocked",
    "captcha",
    "timeout",
    "timed out",
    "readtimeout",
    "connecttimeout",
    "max retries exceeded",
)


def _is_rate_limit_or_timeout_error(exc: Exception) -> bool:
    """HTTP 429/403, anti-bot blokajı veya timeout hatalarını tespit eder."""
    if isinstance(exc, TimeoutError):
        return True
    err_text = f"{type(exc).__name__}: {exc}".lower()
    return any(marker in err_text for marker in _RATE_LIMIT_OR_TIMEOUT_MARKERS)


_INDEED_COUNTRY_MAP: list[tuple[tuple[str, ...], str]] = [
    (("turkey", "türkiye", "istanbul", "ankara", "izmir", "bursa", "kocaeli"), "Turkey"),
    (("belgium", "brussels", "bruxelles", "brüksel", "antwerp", "ghent"), "Belgium"),
    (("luxembourg", "lüksemburg"), "Luxembourg"),
    (("netherlands", "amsterdam", "rotterdam", "eindhoven", "utrecht", "hollanda"), "Netherlands"),
    (("germany", "deutschland", "berlin", "munich", "münchen", "frankfurt", "hamburg", "almanya"), "Germany"),
    (("denmark", "copenhagen", "københavn", "kobenhavn", "aarhus", "odense", "danimarka"), "Denmark"),
    (("switzerland", "zurich", "zürich", "geneva", "genève", "basel", "bern", "isviçre"), "Switzerland"),
    (("united kingdom", "uk", "england", "scotland", "london", "manchester", "edinburgh", "cambridge"), "UK"),
    (("sweden", "stockholm", "gothenburg", "malmö", "isveç"), "Sweden"),
    (("austria", "vienna", "wien", "graz", "avusturya"), "Austria"),
    (("ireland", "dublin", "cork", "irlanda"), "Ireland"),
    (("france", "paris", "lyon", "toulouse", "fransa"), "France"),
    (("poland", "warsaw", "krakow", "wroclaw", "polonya"), "Poland"),
    (("spain", "madrid", "barcelona", "ispanya"), "Spain"),
]


def resolve_indeed_country(location: str, default: str = "Turkey") -> str:
    """Hedef şehir/ülke metnini python-jobspy Country enum karşılığına eşler."""
    loc_lower = normalize_text(location)
    for markers, country_name in _INDEED_COUNTRY_MAP:
        if any(m in loc_lower for m in markers):
            return country_name
    # Remote/Europe/EU/EMEA aramaları varsayılan Turkey yerine AB merkezi (Netherlands) olarak çözümlenir
    if any(has_word(loc_lower, kw) for kw in ("remote", "europe", "eu", "emea")):
        return "Netherlands"
    return default


class JobSpySource(BaseSource):

    def __init__(self, source_config: dict):
        super().__init__("jobspy")
        self._max_age_days = source_config.get("max_age_days", 7)
        self._results_per_keyword = source_config.get("results_per_keyword", 20)
        self._country_indeed = source_config.get("country_indeed", "Turkey")
        self._locations = source_config.get("locations", [])
        self._secondary_keywords_limit = source_config.get("secondary_keywords_limit", 3)
        self._rotation = source_config.get("rotation_keywords") or []
        self.attempted = self.errors = 0
        self._sites = list(source_config.get("sites", ["linkedin", "indeed"]))
        self._cb_threshold = max(1, int(source_config.get("circuit_breaker_threshold", 3)))
        self._cb_cooldown_seconds = float(source_config.get("circuit_breaker_cooldown_seconds", 900.0))
        self._cb_base_backoff = float(source_config.get("circuit_breaker_base_backoff", 5.0))
        self._cb_max_backoff = float(source_config.get("circuit_breaker_max_backoff", 45.0))
        self._site_failures: dict[str, int] = {site: 0 for site in self._sites}
        self._site_open_until: dict[str, float] = {}
        self._primary_locations = source_config.get(
            "primary_locations",
            [
                "Brussels, Belgium",
                "Leuven, Belgium",
                "Amsterdam, Netherlands",
                "Luxembourg",
                "Istanbul, Turkey",
                "Remote",
            ],
        )

    def _is_site_circuit_open(self, site: str) -> bool:
        open_until = self._site_open_until.get(site, 0.0)
        if open_until <= 0.0:
            return False
        if time.monotonic() < open_until:
            return True
        # Cooldown süresi doldu; devreyi yarı-açık/kapalı duruma al
        self._site_open_until.pop(site, None)
        self._site_failures[site] = 0
        return False

    def _all_circuits_open(self) -> bool:
        return bool(self._sites) and all(self._is_site_circuit_open(site) for site in self._sites)

    def _is_primary_location(self, loc: str) -> bool:
        """Birincil merkezlerde (Brüksel, Leuven, Amsterdam, Lüksemburg, İstanbul, Remote) tüm keywordler aranır."""
        loc_lower = normalize_text(loc)
        primary_markers = {"brussels", "leuven", "amsterdam", "luxembourg", "istanbul", "remote"}
        for pl in self._primary_locations:
            if not pl:
                continue
            pl_lower = normalize_text(pl.strip())
            primary_markers.add(pl_lower)
            head = pl_lower.split(",")[0].strip()
            if head:
                primary_markers.add(head)
        return any(marker in loc_lower for marker in primary_markers)

    def _search_terms(self, keywords: list[str], location: str) -> list[str]:
        limit = self._secondary_keywords_limit
        if self._rotation and keywords:
            is_tr = resolve_indeed_country(location, self._country_indeed) == "Turkey"
            def local_only(term: str) -> bool:
                return any(marker in normalize_text(term) for marker in _TR_ONLY_KEYWORD_MARKERS)

            # Türkçe aramalar Avrupa sorgu bütçesini tüketmesin.
            terms = list(dict.fromkeys(k for k in keywords if is_tr or not local_only(k)))
            budget = len(terms) if limit <= 0 or self._is_primary_location(location) else min(limit, len(terms))
            if not budget:
                return []
            primary = ("graduate software engineer", "backend engineer", "junior software engineer",
                       "cloud engineer", "software engineer", "data engineer")
            fixed = [k for k in terms if is_tr and local_only(k)]
            fixed.extend(k for role in primary for k in terms if normalize_text(k) == role)
            # Küçük bütçede de en az bir döner sorgu tut. Tek sorguda graduate öncelikli.
            fixed = fixed[:max(1, budget // 2)]
            pool = list(dict.fromkeys(k for k in [*terms, *self._rotation]
                                      if k not in fixed and (is_tr or not local_only(k))))
            if not pool:
                return fixed
            slots = min(budget - len(fixed), len(pool))
            # --once her gün yeni süreç açtığından seçim UTC gününe göre değişir.
            start = int(time.time() // 86400) * slots % len(pool)
            return fixed + (pool[start:] + pool[:start])[:slots]

        if limit <= 0 or self._is_primary_location(location) or len(keywords) <= limit:
            return keywords
        # Kullanıcının tanımladığı aramaları yeniden sırala, istek sayısını artırma.
        priority = ("graduate software engineer", "junior backend engineer",
                    "backend engineer", "cloud engineer", "junior software engineer",
                    "software engineer", "data engineer")
        rank = {term: idx for idx, term in enumerate(priority)}
        selected = sorted(range(len(keywords)), key=lambda i: rank.get(normalize_text(keywords[i]), len(rank)))[:limit]
        return [keywords[i] for i in sorted(selected)]

    def fetch(
        self,
        keywords: list[str],
        location: str,
        on_batch: Optional[Callable[[list[Job]], None]] = None,
    ) -> list[Job]:
        self.attempted = self.errors = 0
        all_jobs: list[Job] = []
        raw_locations = self._locations if self._locations else [location]
        # Türkiye lokasyonlarını en sona sırala: önce Brüksel/Benelüks/AB taransın
        target_locations = sorted(
            raw_locations,
            key=lambda loc: resolve_indeed_country(loc, self._country_indeed) == "Turkey",
        )

        for loc in target_locations:
            if self._all_circuits_open():
                logger.warning("jobspy all site circuits open — stopping remaining locations early")
                break

            is_tr = resolve_indeed_country(loc, self._country_indeed) == "Turkey"
            loc_keywords = self._search_terms(keywords, loc)

            for keyword in loc_keywords:
                if self._all_circuits_open():
                    logger.warning("jobspy all site circuits open — stopping location=%r early", loc)
                    break

                # Yurt dışı (örn: Brüksel, Kopenhag) aranırken Türkçe anahtar kelimeleri atlayarak API limitlerini koru
                kw_norm = normalize_text(keyword)
                if not is_tr and any(tw in kw_norm for tw in _TR_ONLY_KEYWORD_MARKERS):
                    continue

                logger.info("fetching jobspy  keyword=%r  location=%r", keyword, loc)
                try:
                    jobs = self._fetch_keyword(keyword, loc)
                    all_jobs.extend(jobs)
                    if jobs and on_batch is not None:
                        on_batch(jobs)
                    logger.info(
                        "jobspy result  keyword=%r  location=%r  found=%d",
                        keyword, loc, len(jobs),
                    )
                except Exception as exc:
                    self.attempted += 1
                    self.errors += 1
                    logger.error(
                        "jobspy error  keyword=%r  location=%r  error=%s",
                        keyword, loc, exc,
                    )
                time.sleep(random.uniform(3.0, 5.0))

        if not self.attempted and self._all_circuits_open():
            raise RuntimeError("jobspy: all configured sites in cooldown")
        return all_jobs

    def _fetch_keyword(self, keyword: str, location: str) -> list[Job]:
        country = resolve_indeed_country(location, self._country_indeed)
        jobs: list[Job] = []

        for site in self._sites:
            if self._is_site_circuit_open(site):
                logger.debug("jobspy circuit open — skipping site=%s keyword=%r location=%r", site, keyword, location)
                continue

            self.attempted += 1
            try:
                df = scrape_jobs(
                    site_name=[site],
                    search_term=keyword,
                    location=location,
                    results_wanted=self._results_per_keyword,
                    hours_old=self._max_age_days * 24,
                    country_indeed=country,
                    linkedin_fetch_description=(site == "linkedin"),
                    verbose=0,
                )
            except Exception as exc:
                self.errors += 1
                logger.warning(
                    "scrape_jobs failed  site=%s  keyword=%r  location=%r  error=%s",
                    site, keyword, location, exc,
                )
                if _is_rate_limit_or_timeout_error(exc):
                    failures = self._site_failures.get(site, 0) + 1
                    self._site_failures[site] = failures
                    if failures >= self._cb_threshold:
                        self._site_open_until[site] = time.monotonic() + self._cb_cooldown_seconds
                        logger.warning(
                            "jobspy circuit breaker OPEN  site=%s  consecutive_failures=%d  cooldown=%.0fs",
                            site, failures, self._cb_cooldown_seconds,
                        )
                    else:
                        backoff = min(self._cb_base_backoff * (2 ** (failures - 1)), self._cb_max_backoff)
                        logger.warning(
                            "jobspy rate-limit/timeout backoff  site=%s  failures=%d/%d  sleep=%.1fs",
                            site, failures, self._cb_threshold, backoff,
                        )
                        time.sleep(backoff)
                continue

            self._site_failures[site] = 0
            if df is None or df.empty:
                logger.debug("empty dataframe  site=%s  keyword=%r  location=%r", site, keyword, location)
                continue

            for _, row in df.iterrows():
                job = self._row_to_job(row, fallback_location=location)
                if job:
                    jobs.append(job)

        return jobs

    def _row_to_job(self, row, fallback_location: str = "Brussels, Belgium") -> Optional[Job]:
        """DataFrame row'unu Job nesnesine dönüştürür."""
        title   = str(row.get("title") or "").strip()
        company = str(row.get("company") or "").strip()
        url     = str(row.get("job_url") or "").strip()
        site    = str(row.get("site") or "jobspy").strip()

        if not title or not url or url == "nan":
            return None

        raw_id = str(row.get("id") or "").strip()
        if raw_id and raw_id != "nan":
            external_id = raw_id
        else:
            parsed = urlparse(url)
            qs = parse_qs(parsed.query)
            jk = qs.get("jk", [None])[0] or qs.get("vjk", [None])[0]
            if jk:
                external_id = f"in-{jk}"
            elif "linkedin" in url:
                path_parts = [p for p in parsed.path.split("/") if p]
                external_id = f"li-{path_parts[-1]}" if path_parts else url
            else:
                external_id = url.rstrip("/").split("/")[-1] or url

        if len(external_id) > 200:
            external_id = hashlib.sha256(url.encode()).hexdigest()[:20]

        location = str(row.get("location") or "").strip()
        if not location or location.lower() in ("nan", "none", "nat"):
            location = fallback_location

        description = str(row.get("description") or "").strip()
        if description == "nan":
            description = ""

        # Redis'e basmadan önce ilgisiz başlık ve hedef dışı lokasyonları ön filtrele
        if is_rejected_title(title) or not is_tech_title(title, description):
            return None
        if not is_target_location(location):
            return None

        posted_at = None
        date_posted = row.get("date_posted")
        if date_posted is not None and str(date_posted).strip() not in ("nan", "NaT", "None", ""):
            try:
                if hasattr(date_posted, "isoformat"):
                    posted_at = date_posted.isoformat()
                else:
                    posted_at = str(date_posted)
            except Exception:
                pass

        return Job(
            source=site,
            external_id=external_id,
            url=url,
            title=title,
            company=company or "Bilinmiyor",
            location=location,
            description=description[:MAX_DESCRIPTION_CHARS],
            posted_at=posted_at,
        )

    def close(self) -> None:
        pass
