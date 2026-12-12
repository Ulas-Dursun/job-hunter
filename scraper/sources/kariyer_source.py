"""
KariyerNetSource — Kariyer.net Güncel Nuxt.js Scraper'ı.

Kariyer.net'in güncel SEO kategori sayfalarını (/is-ilanlari/yazilim-muhendisi,
/yazilim-gelistirme-uzmani, /devops-muhendisi, /veri-analisti, /veri-bilimci)
tarar; kart başlıklarını (_should_drop_kariyer_title) ile henüz liste aşamasında süzerek
yalnızca aday profiliyle uyumlu ilanların detay sayfasını (.job-detail-qualifications) çeker.
"""

import json
import logging
import re
import time
from datetime import date, datetime
from urllib.parse import urljoin

import requests
from bs4 import BeautifulSoup
from requests.adapters import HTTPAdapter
from urllib3.util.retry import Retry

try:
    import tls_client  # type: ignore
except ImportError:
    tls_client = None

from scraper.models.job import Job
from scraper.sources.base import BaseSource
from scraper.sources.filters import is_rejected_title

logger = logging.getLogger("scraper.kariyer")

_BASE_URL = "https://www.kariyer.net"
# Ham açıklamayı geniş tut ki Job.to_redis_fields() içindeki _smart_truncate sondaki şartları koruyabilsin.
MAX_DESCRIPTION_CHARS = 25000

_DEFAULT_SLUGS = [
    "yazilim-muhendisi",
    "yazilim-gelistirme-uzmani",
    "devops-muhendisi",
    "veri-analisti",
    "veri-bilimci",
]

# Go CheapFilter ve scraper/sources/filters.py ile tam uyumlu ek Kariyer.net gürültü kelimeleri:
_KARIYER_EXTRA_REJECT = [
    ".net", "c#", "php", "laravel", "symfony", "wordpress", "drupal", "cobol", "abap",
    "flutter", "react native", "unity", "unreal", "ios developer", "android developer",
    "yazılım test", "manuel test", "test uzman", "qa ",
    "muhasebe", "insan kaynakları", "destek uzman", "helpdesk", "çağrı merkezi",
    "grafik", "ui/ux", "elektrik", "mekanik", "inşaat", "makine mühendis", "endüstri mühendis",
    "disabled candidate", "engelli", "başmühendis", "baş mühendis",
]


def _should_drop_kariyer_title(title: str) -> bool:
    """
    Başlığı önce ortak kelime-sınırlı is_rejected_title() ile, ardından Kariyer.net'e özgü
    stack/alan kara listesiyle kontrol eder. Go CheapFilter ile %100 uyumludur.
    """
    if not title or not title.strip():
        return True
    if is_rejected_title(title):
        return True
    low = title.lower().strip()
    for bad in _KARIYER_EXTRA_REJECT:
        if bad in low:
            return True
    return False


def _is_job_posting(node: dict) -> bool:
    """JSON-LD düğümünün schema.org JobPosting tipinde olup olmadığını kontrol eder."""
    node_type = node.get("@type")
    if isinstance(node_type, str):
        return node_type.rsplit("/", 1)[-1].rsplit(":", 1)[-1] == "JobPosting"
    if isinstance(node_type, list):
        return any(
            isinstance(item, str)
            and item.rsplit("/", 1)[-1].rsplit(":", 1)[-1] == "JobPosting"
            for item in node_type
        )
    return False


def _iter_job_postings(data):
    """Üst düzey dict, liste ve @graph dizileri içindeki tüm JobPosting bloklarını üretir."""
    if isinstance(data, dict):
        if _is_job_posting(data):
            yield data
        graph = data.get("@graph")
        if graph is not None:
            yield from _iter_job_postings(graph)
    elif isinstance(data, list):
        for item in data:
            yield from _iter_job_postings(item)


def _normalize_date_posted(raw: object) -> str | None:
    """
    schema.org datePosted değerini Go parsePostedAt() ile uyumlu ISO-8601 string'e normalleştirir.
    Eksik, boş veya geçersiz/ayrıştırılamayan değerlerde None döner.
    """
    if not isinstance(raw, str):
        return None
    value = raw.strip()
    if not value:
        return None

    # Salt tarih (YYYY-MM-DD) geldiğinde gereksiz saat/TZ eklemeden koru (Go time.DateOnly ile uyumlu)
    if re.fullmatch(r"\d{4}-\d{2}-\d{2}", value):
        try:
            return date.fromisoformat(value).isoformat()
        except ValueError:
            return None

    try:
        dt = datetime.fromisoformat(value)
    except ValueError:
        return None

    # Go parsePostedAt() naive mikrosaniye formatını kabul etmez; TZ yoksa mikrosaniyeyi temizle
    if dt.tzinfo is None and dt.microsecond:
        dt = dt.replace(microsecond=0)
    return dt.isoformat()


class KariyerNetSource(BaseSource):
    """Kariyer.net Nuxt.js kategori sayfalarından yazılım, veri ve bulut ilanlarını çeker."""

    def __init__(self, cfg: dict):
        super().__init__(name="kariyer_net")
        self.cfg = cfg
        self.slugs = cfg.get("category_slugs", _DEFAULT_SLUGS)
        self.max_details_per_cycle = int(cfg.get("max_details_per_cycle", 50))
        self._last_detail_status: int | None = None
        headers = {
            "User-Agent": (
                "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
                "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
            ),
            "Accept": "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8",
            "Accept-Language": "tr-TR,tr;q=0.9,en-US;q=0.8,en;q=0.7",
            "Upgrade-Insecure-Requests": "1",
        }

        self._use_tls_client = False
        if tls_client is not None:
            try:
                self.session = tls_client.Session(
                    client_identifier="chrome_120",
                    random_tls_extension_order=True,
                )
                self.session.headers.update(headers)
                self._use_tls_client = True
            except Exception as exc:
                logger.warning("kariyer_net tls_client init failed (%s) — falling back to requests.Session", exc)

        if not self._use_tls_client:
            self.session = requests.Session()
            self.session.headers.update(headers)
            retry_strategy = Retry(
                total=2,
                backoff_factor=0.6,
                status_forcelist=[500, 502, 503, 504],
                allowed_methods=["GET"],
            )
            adapter = HTTPAdapter(max_retries=retry_strategy)
            self.session.mount("https://", adapter)
            self.session.mount("http://", adapter)

    def _http_get(self, url: str, timeout: int = 12):
        """tls_client.Session ile requests.Session arasındaki timeout parametre farkını soyutlar."""
        if self._use_tls_client:
            return self.session.get(url, timeout_seconds=timeout, allow_redirects=True)
        return self.session.get(url, timeout=timeout)

    def fetch(self, keywords: list[str], location: str) -> list[Job]:
        jobs: list[Job] = []
        seen_ids: set[str] = set()
        details_fetched = 0
        blocked_stop = False

        for slug in self.slugs:
            if details_fetched >= self.max_details_per_cycle or blocked_stop:
                break

            list_url = f"{_BASE_URL}/is-ilanlari/{slug}"
            try:
                resp = self._http_get(list_url, timeout=12)
                if resp.status_code == 403:
                    logger.warning(
                        "kariyer_net blocked (status=403) on slug=%s — stopping gracefully with %d jobs",
                        slug, len(jobs),
                    )
                    break
                if resp.status_code == 429:
                    logger.warning(
                        "kariyer_net rate-limited (status=429) on slug=%s — backing off",
                        slug,
                    )
                    time.sleep(2.0)
                    continue
                if resp.status_code != 200:
                    logger.warning("kariyer_net non-200 status=%d url=%s", resp.status_code, list_url)
                    continue

                soup = BeautifulSoup(resp.text or "", "html.parser")
                cards = soup.select("a.k-ad-card")
                if not cards:
                    # Nuxt DOM sınıfı değişirse yedek seçicileri dene
                    cards = soup.select('a[data-test="ad-card-item"], a[href*="/is-ilani/"]')
                if not cards:
                    logger.warning(
                        "kariyer_net DOM selector returned 0 cards for slug=%s — page structure may have changed",
                        slug,
                    )
                    continue

                for card in cards:
                    href = (card.get("href") or "").strip()
                    if not href:
                        continue
                    full_url = urljoin(_BASE_URL, href)
                    if "/is-ilani/" not in full_url:
                        continue

                    ext_id = self._extract_id(href)
                    if ext_id in seen_ids:
                        continue

                    title_el = card.select_one('.k-ad-card-title, [data-test="ad-card-title"]')
                    comp_el = card.select_one('.subtitle, [data-test="subtitle"]')
                    loc_el = card.select_one('.location, [data-test="location"]')

                    title = " ".join(title_el.get_text(" ", strip=True).split()) if title_el else ""
                    if not title:
                        continue
                    seen_ids.add(ext_id)

                    raw_company = " ".join(comp_el.get_text(" ", strip=True).split()) if comp_el else ""
                    company = raw_company or "Kariyer.net İşveren"
                    raw_loc = " ".join(loc_el.get_text(" ", strip=True).split()) if loc_el else ""
                    loc_text = raw_loc or (location or "İstanbul, Turkey")

                    if _should_drop_kariyer_title(title):
                        continue

                    if details_fetched >= self.max_details_per_cycle:
                        break

                    description, posted_at = self._fetch_detail(full_url)
                    details_fetched += 1
                    if self._last_detail_status in (403, 429):
                        logger.warning(
                            "kariyer_net detail blocked (status=%d) on slug=%s — stopping gracefully with %d jobs",
                            self._last_detail_status, slug, len(jobs),
                        )
                        blocked_stop = True
                        break
                    time.sleep(0.15)

                    if not description:
                        continue

                    jobs.append(
                        Job(
                            source="kariyer_net",
                            external_id=f"kariyer_{ext_id}",
                            url=full_url,
                            title=title,
                            company=company,
                            location=loc_text,
                            description=description,
                            posted_at=posted_at,
                        )
                    )
                if blocked_stop:
                    break
            except Exception as exc:
                logger.warning("kariyer_net fetch failed for slug %s: %s", slug, exc)

        logger.info("kariyer_net fetched %d pre-filtered jobs (%d detail pages)", len(jobs), details_fetched)
        return jobs

    @staticmethod
    def _extract_jsonld_details(
        soup: BeautifulSoup, *, extract_description: bool = True
    ) -> tuple[str, str | None]:
        """Sayfadaki schema.org JobPosting JSON-LD bloklarından (yedek açıklama, posted_at) çıkarır."""
        fallback_desc = ""
        posted_at: str | None = None

        for ld in soup.find_all("script", type=re.compile(r"application/ld\+json", re.I)):
            raw_ld = (ld.string if ld.string is not None else ld.get_text()).strip()
            if not raw_ld:
                continue
            try:
                obj = json.loads(raw_ld)
            except Exception:
                continue

            for posting in _iter_job_postings(obj):
                if posted_at is None:
                    # Yalnızca datePosted kullanılır; validThrough hiçbir zaman posted_at yerine kullanılmaz.
                    posted_at = _normalize_date_posted(posting.get("datePosted"))
                if extract_description and not fallback_desc:
                    desc = posting.get("description")
                    if isinstance(desc, str) and desc.strip():
                        clean = " ".join(BeautifulSoup(desc, "html.parser").get_text(" ", strip=True).split())
                        if clean:
                            fallback_desc = clean[:MAX_DESCRIPTION_CHARS]
                if posted_at is not None and (not extract_description or fallback_desc):
                    return fallback_desc, posted_at

        return fallback_desc, posted_at

    def _fetch_detail(self, url: str) -> tuple[str, str | None]:
        """İlan detay sayfasından (açıklama, ISO-8601 posted_at) ikilisini döner."""
        self._last_detail_status = None
        try:
            resp = self._http_get(url, timeout=10)
            self._last_detail_status = resp.status_code
            if resp.status_code in (429, 403):
                logger.warning("kariyer_net detail rate-limited/blocked status=%d url=%s", resp.status_code, url)
                return "", None
            if resp.status_code != 200:
                logger.debug("kariyer_net detail non-200 status=%d url=%s", resp.status_code, url)
                return "", None

            soup = BeautifulSoup(resp.text or "", "html.parser")
            dom_desc = ""
            node = (
                soup.select_one(".job-detail-qualifications")
                or soup.select_one(".job-detail-content")
                or soup.select_one(".job-sub-detail")
                or soup.select_one('[data-test="qualifications"]')
                or soup.select_one(".aligment-container")
            )
            if node:
                text = " ".join(node.get_text(" ", strip=True).split())
                if len(text) >= 40:
                    dom_desc = text[:MAX_DESCRIPTION_CHARS]

            # DOM açıklaması bulunsa bile JSON-LD içindeki datePosted bilgisini mutlaka çıkar
            ld_desc, posted_at = self._extract_jsonld_details(soup, extract_description=not dom_desc)
            description = dom_desc or ld_desc
            if not description:
                logger.debug("kariyer_net detail description selector matched empty for url=%s", url)
                return "", None

            return description, posted_at
        except Exception as exc:
            logger.debug("kariyer_net detail fetch error url=%s: %s", url, exc)
            return "", None

    def _fetch_detail_description(self, url: str) -> str:
        description, _ = self._fetch_detail(url)
        return description

    @staticmethod
    def _extract_id(href: str) -> str:
        m = re.search(r"-(\d+)(?:[/?#]|$)", href)
        if m:
            return m.group(1)
        return href.rstrip("/").split("/")[-1]
