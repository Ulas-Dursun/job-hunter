"""
ATSSource — Greenhouse, Lever, SmartRecruiters ve Ashby genel API çekicisi.

Şirketlerin kariyer sayfalarının arka planındaki halka açık JSON API'lerini kullanır.
Scraping, captcha veya ban riski yoktur; doğrudan güncel ilanları çeker.
"""

import html
import logging
import re
from typing import Optional
from urllib.parse import urlparse
import requests
from bs4 import BeautifulSoup

from scraper.models.job import Job
from scraper.sources.base import BaseSource
from scraper.sources.filters import (
    NON_TARGET_REMOTE_INDICATORS,
    REMOTE_ONLY_INDICATORS,
    has_us_state_abbr,
    has_word,
    is_target_location,
    is_tech_title,
    normalize_text,
)

logger = logging.getLogger("scraper.ats")


# SmartRecruiters liste uç noktası sayfalama kullanır; ilan başına detay isteği pahalı olduğundan
# yalnızca başlık+lokasyon filtresini geçen ilanlar için detay çekilir.
SR_PAGE_SIZE = 100
SR_MAX_POSTINGS = 500


DISALLOWED_REGIONS = {
    "united states", "usa", "u.s.", "san francisco", "new york", "chicago",
    "seattle", "austin", "boston", "los angeles", "california", "texas",
    "houston", "raleigh", "dallas", "atlanta", "denver", "miami",
    "philadelphia", "phoenix", "minneapolis", "detroit",
    "ohio", "new jersey", "illinois", "massachusetts", "virginia",
    "north carolina", "georgia", "florida", "pennsylvania", "colorado",
    "washington", "delaware", "wilmington", "dover", "newfoundland", "st. john's",
    "singapore", "australia", "sydney", "melbourne", "japan", "tokyo",
    "india", "bengaluru", "bangalore", "mumbai", "hyderabad", "pune",
    "brazil", "são paulo", "sao paulo", "sao jose dos campos",
    "canada", "toronto", "vancouver", "montreal", "kuala lumpur", "shanghai",
    "beijing", "seoul", "korea", "taipei", "taiwan", "manila", "jakarta",
    "mexico", "latin america", "north america", "bogota", "santiago", "buenos aires", "apac", "americas", "namer"
}

ALLOWED_EU_COUNTRY_CODES = {
    "de", "nl", "be", "fr", "gb", "ch", "dk", "lu", "tr",
    "at", "se", "no", "fi", "ie", "pl", "es", "it", "pt",
    "ro", "cz", "hu", "bg", "ee", "gr", "uk",
}

# US eyalet/Kanada eyalet kısaltmalarıyla çakışan 2 harfli ülke kodları (örn. DE = Delaware, NL = Newfoundland)
# Yalnızca açık country_code parametresi verildiğinde veya tek başına / remote bağlamında Avrupa sayılır.
_AMBIGUOUS_TRAILING_COUNTRY_CODES = {"de"}

EU_TR_INDICATORS = [
    "turkey", "türkiye", "istanbul", "ankara", "izmir", "bursa", "antalya", "kocaeli",
    "brussel", "brussels", "bruxelles", "brüksel", "belgium", "belgique", "belgië", "belgie",
    "antwerp", "antwerpen", "ghent", "gent", "leuven", "zaventem", "liège", "liege",
    "mechelen", "louvain-la-neuve", "luxembourg",
    "amsterdam", "netherlands", "rotterdam", "utrecht", "eindhoven", "the hague", "alkmaar", "maastricht",
    "germany", "deutschland", "berlin", "munich", "münchen", "frankfurt", "hamburg", "cologne", "köln",
    "stuttgart", "düsseldorf", "dusseldorf", "karlsruhe", "bonn", "aachen", "dresden", "leipzig",
    "nuremberg", "nürnberg", "heidelberg", "hannover", "bremen",
    "london", "uk", "united kingdom", "england", "scotland", "manchester", "edinburgh", "cambridge", "bristol",
    "france", "paris", "lyon", "toulouse",
    "switzerland", "zurich", "zürich", "geneva", "genève", "lausanne", "basel", "bern",
    "austria", "vienna", "wien", "graz",
    "romania", "cluj", "bucharest", "timisoara", "poland", "warsaw", "krakow", "wroclaw", "gdansk",
    "spain", "madrid", "barcelona", "malaga", "valencia", "portugal", "lisbon", "porto",
    "italy", "milan", "rome", "ireland", "dublin", "cork",
    "sweden", "stockholm", "gothenburg", "malmö", "finland", "helsinki", "espoo",
    "denmark", "copenhagen", "københavn", "kobenhavn", "aarhus", "odense", "danimarka", "norway", "oslo", "estonia", "tallinn",
    "hungary", "budapest", "czech", "prague", "brno", "bulgaria", "sofia", "greece", "athens",
    "emea", "europe", "european union", "eu"
]


def clean_html(text: str) -> str:
    """HTML etiketlerini temizler ve düz metne dönüştürür."""
    if not text:
        return ""
    text = html.unescape(text)
    soup = BeautifulSoup(text, "html.parser")
    # Fazla boşlukları düzenle
    return re.sub(r"\n{3,}", "\n\n", soup.get_text("\n")).strip()


_MULTI_REGION_EU_INDICATORS = ("emea", "europe", "european union", "eu", "uk", "united kingdom")


def _has_desc_eu_tr_signal(description: str) -> bool:
    """Boş lokasyonlu ilanlarda açıklamada açık EU/TR veya Remote-Avrupa sinyali arar."""
    if not description:
        return False
    desc_lower = normalize_text(description)
    if any(has_word(desc_lower, ind) for ind in EU_TR_INDICATORS if ind not in ("eu", "uk")):
        return True
    return bool(re.search(
        r"\bremote\b.{0,20}\b(?:eu|uk|europe|emea)\b|\b(?:eu|uk|europe|emea)\b.{0,20}\bremote\b",
        desc_lower,
    ))


def is_allowed_location(loc: str, country_code: str = "", description: str = "") -> bool:
    """Yalnızca Türkiye, Avrupa (Brüksel, Amsterdam, Berlin, Londra vb.) ve EMEA Remote lokasyonları kabul eder."""
    explicit_cc = country_code.strip().lower()
    if not loc or not loc.strip():
        if explicit_cc in ALLOWED_EU_COUNTRY_CODES:
            return True
        return _has_desc_eu_tr_signal(description)

    loc_lower = normalize_text(loc)
    inferred_cc = ""
    if not explicit_cc:
        m = re.search(r"(?:^|,\s*)([a-z]{2})$", loc_lower.strip())
        if m:
            inferred_cc = m.group(1)

    # SmartRecruiters tarafından doğrudan verilen ISO ülke kodu önce kabul edilir.
    if explicit_cc in ALLOWED_EU_COUNTRY_CODES:
        return True

    has_remote = any(has_word(loc_lower, ind) for ind in REMOTE_ONLY_INDICATORS)
    has_us_abbr = has_us_state_abbr(loc_lower)
    has_multi_eu = any(has_word(loc_lower, ind) for ind in _MULTI_REGION_EU_INDICATORS)

    # US eyalet/şehir ve hedef dışı bölge kontrolü, metinden çıkarılan 2 harfli koda (örn. "Wilmington, DE")
    # ve şehir adı çakışmalarına (örn. "Cambridge, MA", "Dublin, OH") göre önce çalışır.
    has_disallowed = (
        any(has_word(loc_lower, dis) for dis in DISALLOWED_REGIONS)
        or any(has_word(loc_lower, ind) for ind in NON_TARGET_REMOTE_INDICATORS)
        or has_us_abbr
        or has_word(loc_lower, "us")
    )
    if has_us_abbr and not (has_remote and has_multi_eu):
        return False

    # Açık EU/TR lokasyon göstergeleri (örn. "Remote - US / EU", "Brussels", "Maastricht", "İstanbul");
    # çok bölgeli ama remote olmayan karma ofisler (örn. "San Francisco; London") reddedilir.
    has_eu_tr = any(has_word(loc_lower, ind) for ind in EU_TR_INDICATORS)
    if has_eu_tr:
        if has_disallowed and not has_remote:
            return False
        return True

    if has_disallowed:
        return False

    if inferred_cc in ALLOWED_EU_COUNTRY_CODES:
        if inferred_cc in _AMBIGUOUS_TRAILING_COUNTRY_CODES:
            # ", DE" tek başına bir US Delaware şehri olabilir (örn. "Dover, DE");
            # yalnızca yalın "DE" veya Remote bağlamında Almanya kabul edilir (Alman şehirleri zaten EU_TR_INDICATORS'ta).
            if loc_lower.strip() == inferred_cc or has_remote:
                return True
        else:
            return True

    # Global şirketlerde yalnızca "Remote"/"Home Based"/"Anywhere" gibi bölge kısıtı olmayan lokasyonları kabul et;
    # tek başına "Hybrid" ifadesi EU/TR sinyali olmadan kabul edilmez.
    if is_target_location(loc):
        return True
    return False


class ATSSource(BaseSource):
    def __init__(self, cfg: dict):
        super().__init__(name="ats")
        self.cfg = cfg
        self.attempted = self.errors = 0
        self._board_error = False
        self.session = requests.Session()
        self.session.headers.update({
            "User-Agent": "JobHunter-ATS-Collector/1.0",
            "Accept": "application/json",
        })

    def fetch(self, keywords: list[str], location: str) -> list[Job]:
        jobs: list[Job] = []

        self.attempted = self.errors = 0
        for provider, key, fetch_board in (
            ("greenhouse", "token", self._fetch_greenhouse),
            ("lever", "slug", self._fetch_lever),
            ("smartrecruiters", "company_id", self._fetch_smartrecruiters),
            ("ashby", "slug", self._fetch_ashby),
        ):
            for board in self.cfg.get(provider, []):
                self.attempted += 1
                self._board_error = not board.get(key)
                if not self._board_error:
                    jobs.extend(fetch_board(board.get("name", "Unknown"), board[key]))
                self.errors += int(self._board_error)

        logger.info("ats source fetched total %d jobs across configured boards", len(jobs))
        return jobs

    def _fetch_greenhouse(self, company_name: str, token: str) -> list[Job]:
        url = f"https://boards-api.greenhouse.io/v1/boards/{token}/jobs?content=true"
        jobs: list[Job] = []
        try:
            r = self.session.get(url, timeout=12)
            if r.status_code != 200:
                self._board_error = True
                logger.warning("greenhouse board %s returned status %d", token, r.status_code)
                return jobs
            data = r.json()
            for item in data["jobs"]:
                title = item.get("title", "").strip()
                ext_id = str(item.get("id", ""))
                job_url = item.get("absolute_url", "")
                loc = item.get("location", {}).get("name", "") if isinstance(item.get("location"), dict) else ""
                desc = clean_html(item.get("content", ""))
                # Düzenleme zamanı yayın tarihi değildir.
                posted_at = item.get("first_published")

                if not title or not job_url:
                    continue
                if not is_tech_title(title, desc):
                    continue
                if not is_allowed_location(loc, description=desc):
                    continue

                jobs.append(Job(
                    source="greenhouse",
                    external_id=f"gh:{token}:{ext_id}",
                    url=job_url,
                    title=title,
                    company=company_name,
                    location=loc,
                    description=desc,
                    posted_at=posted_at,
                ))
            logger.info("greenhouse %s (%s): %d jobs found", company_name, token, len(jobs))
        except Exception as e:
            self._board_error = True
            logger.error("greenhouse fetch error for %s (%s): %s", company_name, token, e)
        return jobs

    def _fetch_lever(self, company_name: str, slug: str) -> list[Job]:
        url = f"https://api.lever.co/v0/postings/{slug}?mode=json"
        jobs: list[Job] = []
        try:
            r = self.session.get(url, timeout=12)
            if r.status_code != 200:
                self._board_error = True
                logger.warning("lever slug %s returned status %d", slug, r.status_code)
                return jobs
            data = r.json()
            if not isinstance(data, list):
                self._board_error = True
                return jobs
            for item in data:
                title = item.get("text", "").strip()
                ext_id = str(item.get("id", ""))
                job_url = item.get("hostedUrl", "")
                categories = item.get("categories", {})
                loc = categories.get("location", "") if isinstance(categories, dict) else ""
                # Lever, zorunlu yetkinlikleri ve son tarihi ayrı alanlarda döndürebilir.
                sections = [item.get("descriptionPlain") or item.get("description", "")]
                for block in item.get("lists") or []:
                    sections.extend([block.get("text"), block.get("content")])
                sections.append(item.get("additionalPlain") or item.get("additional"))
                desc = "\n".join(clean_html(part) for part in sections if part)
                posted_at = item.get("createdAt")

                if not title or not job_url:
                    continue
                if not is_tech_title(title, desc):
                    continue
                if not is_allowed_location(loc, description=desc):
                    continue

                jobs.append(Job(
                    source="lever",
                    external_id=f"lever:{slug}:{ext_id}",
                    url=job_url,
                    title=title,
                    company=company_name,
                    location=loc,
                    description=desc,
                    posted_at=str(posted_at) if posted_at else None,
                ))
            logger.info("lever %s (%s): %d jobs found", company_name, slug, len(jobs))
        except Exception as e:
            self._board_error = True
            logger.error("lever fetch error for %s (%s): %s", company_name, slug, e)
        return jobs

    def _fetch_smartrecruiters(self, company_name: str, company_id: str) -> list[Job]:
        """
        SmartRecruiters: liste uç noktası açıklama vermez ve sayfalıdır.
        1) Sayfalayarak tüm ilanları gez (SR_MAX_POSTINGS'e kadar)
        2) Başlık + lokasyon filtresini geçenler için detay uç noktasından açıklamayı çek
        (açıklamasız ilan LLM'e giderse yalnızca başlıkla puanlanır — güvenilmez skor).
        """
        base = f"https://api.smartrecruiters.com/v1/companies/{company_id}/postings"
        jobs: list[Job] = []
        try:
            items: list[dict] = []
            offset = 0
            while offset < SR_MAX_POSTINGS:
                r = self.session.get(base, params={"limit": SR_PAGE_SIZE, "offset": offset}, timeout=12)
                if r.status_code != 200:
                    self._board_error = True
                    logger.warning("smartrecruiters %s returned status %d", company_id, r.status_code)
                    break
                data = r.json()
                page = data["content"]
                items.extend(page)
                offset += SR_PAGE_SIZE
                if not page or offset >= int(data.get("totalFound", 0)):
                    break

            for item in items:
                title = item.get("name", "").strip()
                ext_id = str(item.get("id", ""))
                loc_data = item.get("location", {}) or {}
                city = (loc_data.get("city") or "").strip()
                country = (loc_data.get("country") or "").strip()
                loc_parts = [p for p in (city, country) if p]
                if loc_data.get("remote") and not any("remote" in p.lower() for p in loc_parts):
                    loc_parts.append("Remote")
                loc = ", ".join(loc_parts)
                job_url = f"https://jobs.smartrecruiters.com/{company_id}/{ext_id}"

                if not title or not ext_id:
                    continue
                # Başlık-only ön eleme (açıklama henüz yok): giriş sinyali olan teknik dışı başlıklar da ilk turu geçer.
                if not is_tech_title(title, "python software data"):
                    continue
                if not is_allowed_location(loc, country_code=country):
                    continue

                desc = self._sr_description(base, ext_id)
                if not desc:
                    self._board_error = True
                    continue
                if not is_tech_title(title, desc):
                    continue

                jobs.append(Job(
                    source="smartrecruiters",
                    external_id=f"sr:{company_id}:{ext_id}",
                    url=job_url,
                    title=title,
                    company=company_name,
                    location=loc,
                    description=desc,
                    posted_at=item.get("releasedDate"),
                ))
            logger.info("smartrecruiters %s (%s): %d jobs found", company_name, company_id, len(jobs))
        except Exception as e:
            self._board_error = True
            logger.error("smartrecruiters fetch error for %s (%s): %s", company_name, company_id, e)
        return jobs

    def _sr_description(self, base: str, posting_id: str) -> str:
        """İlan detayından (jobAd.sections) düz metin açıklama üretir; hata olursa boş döner."""
        try:
            r = self.session.get(f"{base}/{posting_id}", timeout=12)
            if r.status_code != 200:
                return ""
            sections = (r.json().get("jobAd") or {}).get("sections") or {}
            parts = []
            for key in ("companyDescription", "jobDescription", "qualifications", "additionalInformation"):
                text = (sections.get(key) or {}).get("text")
                if text:
                    parts.append(clean_html(text))
            return "\n\n".join(parts)
        except Exception as exc:
            logger.debug("smartrecruiters detail failed id=%s: %s", posting_id, exc)
            return ""

    def _fetch_ashby(self, company_name: str, slug: str) -> list[Job]:
        """Ashby halka açık posting API'sinden ilanları çeker ve filtreler."""
        url = f"https://api.ashbyhq.com/posting-api/job-board/{slug}"
        jobs: list[Job] = []
        try:
            r = self.session.get(url, timeout=12)
            if r.status_code != 200:
                self._board_error = True
                logger.warning("ashby slug %s returned status %d", slug, r.status_code)
                return jobs
            data = r.json()
            for item in data["jobs"]:
                if item.get("isListed") is False:
                    continue
                title = (item.get("title") or "").strip()
                ext_id = str(item.get("id") or "")
                job_url = item.get("jobUrl") or item.get("applyUrl") or ""
                loc_raw = item.get("location")
                if isinstance(loc_raw, dict):
                    loc = str(loc_raw.get("name") or "")
                else:
                    loc = str(loc_raw or "")
                desc = clean_html(item.get("descriptionPlain") or item.get("descriptionHtml") or "")
                posted_at = item.get("publishedAt")

                if not title or not job_url:
                    continue
                if not is_tech_title(title, desc):
                    continue
                if not is_allowed_location(loc, description=desc):
                    continue

                jobs.append(Job(
                    source="ashby",
                    external_id=f"ashby:{slug}:{ext_id}",
                    url=job_url,
                    title=title,
                    company=company_name,
                    location=loc,
                    description=desc,
                    posted_at=str(posted_at) if posted_at else None,
                ))
            logger.info("ashby %s (%s): %d jobs found", company_name, slug, len(jobs))
        except Exception as e:
            logger.warning("ashby fetch error for %s (%s): %s", company_name, slug, e)
        return jobs