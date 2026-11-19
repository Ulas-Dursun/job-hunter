"""
ArbeitnowSource — Avrupa & Almanya İngilizce Teknoloji İlanları Çekicisi.

Arbeitnow, vize sponsorluğu ve uzaktan çalışma etiketleri sunan,
özellikle Avrupa ve Almanya'daki İngilizce konuşan yazılım pozisyonları için
ücretsiz ve resmi bir JSON API sağlar.
"""

from datetime import datetime, timezone
import html
import logging
import re
import requests
from bs4 import BeautifulSoup

from scraper.models.job import Job
from scraper.sources.base import BaseSource
from scraper.sources.filters import (
    has_tech_keyword,
    is_rejected_title,
    is_target_location,
    is_tech_title,
)

logger = logging.getLogger("scraper.arbeitnow")


def clean_html(text: str) -> str:
    if not text:
        return ""
    text = html.unescape(text)
    soup = BeautifulSoup(text, "html.parser")
    return re.sub(r"\n{3,}", "\n\n", soup.get_text("\n")).strip()


class ArbeitnowSource(BaseSource):
    API_URL = "https://www.arbeitnow.com/api/job-board-api"

    def __init__(self, cfg: dict):
        super().__init__(name="arbeitnow")
        self.cfg = cfg
        self.session = requests.Session()
        self.session.headers.update({
            "User-Agent": "JobHunter-EU-Collector/1.0",
            "Accept": "application/json",
        })

    def fetch(self, keywords: list[str], location: str) -> list[Job]:
        logger.info("fetching Arbeitnow EU tech jobs...")
        jobs: list[Job] = []
        seen_ids: set[str] = set()
        max_pages = max(1, int(self.cfg.get("max_pages", 3)))
        next_url: str | None = self.API_URL

        try:
            for page in range(1, max_pages + 1):
                if not next_url:
                    break

                r = self.session.get(next_url, timeout=15)
                if r.status_code != 200:
                    logger.warning("arbeitnow returned status %d on page %d", r.status_code, page)
                    break

                data = r.json()
                items = data.get("data", [])
                if not items:
                    break

                # Ortak filtre (scraper/sources/filters.py) — Go cheap filter ile uyumlu tutulur.
                for item in items:
                    title = item.get("title", "").strip()
                    company = item.get("company_name", "").strip()
                    job_url = item.get("url", "")
                    slug = item.get("slug", "")
                    loc = (item.get("location") or "").strip()
                    remote = item.get("remote", False)
                    visa = item.get("visa_sponsorship", False)
                    desc = clean_html(item.get("description", ""))
                    posted_at = item.get("created_at")
                    tags = [str(t).lower() for t in item.get("tags", [])]

                    if not title or not job_url:
                        continue

                    external_id = f"an:{slug}" if slug else f"an:{job_url}"
                    if external_id in seen_ids:
                        continue

                    # Red kontrolü yalnızca başlık (title) üzerinde yapılır;
                    # tags içindeki genel kategori etiketleri ("sales", "support", "marketing")
                    # temiz bir yazılım başlığını elemesin. Tags yalnızca pozitif tech sinyali için kullanılır.
                    if is_rejected_title(title):
                        continue
                    tags_text = " ".join(tags)
                    desc_with_tags = f"{desc}\n{tags_text}".strip() if tags_text else desc
                    if not (is_tech_title(title, desc_with_tags) or has_tech_keyword(tags_text)):
                        continue

                    if remote and not loc:
                        loc = "Remote (EU)"
                    elif remote and loc:
                        loc = f"{loc} (Remote)"

                    if not is_target_location(loc):
                        continue

                    # Eğer vize sponsorluğu varsa açıklamaya veya konuma not düş
                    if visa:
                        loc = f"{loc} [Visa Sponsored]"

                    posted_str = None
                    if posted_at:
                        try:
                            posted_str = datetime.fromtimestamp(int(posted_at), tz=timezone.utc).isoformat()
                        except Exception:
                            posted_str = str(posted_at)

                    seen_ids.add(external_id)
                    jobs.append(Job(
                        source="arbeitnow",
                        external_id=external_id,
                        url=job_url,
                        title=title,
                        company=company,
                        location=loc,
                        description=desc,
                        posted_at=posted_str,
                    ))

                links = data.get("links") or {}
                next_url = links.get("next") if isinstance(links, dict) else None

            logger.info("arbeitnow fetched %d jobs", len(jobs))
        except Exception as e:
            logger.error("arbeitnow fetch error: %s", e)

        return jobs