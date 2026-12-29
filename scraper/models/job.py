"""
Job — Pipeline'ın tek veri modeli.

Tüm scraper'lar (KariyerNet, LinkedIn, Indeed) bu modeli üretir.
Go orchestrator Redis'ten bu alanları okur.
Farklı kaynaklardan gelen verilerin normalizasyonu burada olur.
"""

import hashlib
import re
from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Optional
from urllib.parse import parse_qs, urlparse


# Uzun ilandaki kritik şartları, şartın öncesindeki "isteğe bağlı" bağlamıyla koru.
_ELIGIBILITY = re.compile(
    r"sponsor|work (?:authori[sz]ation|permit)|right to work|authori[sz]ed to work|"
    r"citizenship|çalışma izni|vatandaşlık|\d+\s*\+?\s*(?:years?|yrs?|yıl)|"
    r"french|dutch|german|fransızca|almanca|deadline|start date|başlangıç tarihi|"
    r"AI.generated|own words|use of AI|generative AI", re.I,
)


@dataclass
class Job:
    # ── Zorunlu alanlar ──────────────────────────────────────────────────────
    source:      str   # "kariyer_net" | "linkedin" | "indeed"
    external_id: str   # Kaynağın kendi benzersiz ID'si
    url:         str   # İlana direkt link
    title:       str   # "Backend Developer"
    company:     str   # "Trendyol"

    # ── Opsiyonel alanlar ────────────────────────────────────────────────────
    location:    str            = ""
    description: str            = ""
    posted_at:   Optional[str]  = None  # ISO 8601 — kaynak sağlıyorsa

    # ── Otomatik alanlar ─────────────────────────────────────────────────────
    scraped_at: str = field(
        default_factory=lambda: datetime.now(timezone.utc).isoformat()
    )

    def dedup_hash(self) -> str:
        """
        URL ve kaynak bazlı 16-karakter deduplication hash'i.
        - Indeed: 'jk' veya 'vjk' parametresini korur, tracking parametrelerini (utm_*, from, tk vb.) temizler.
        - LinkedIn: '/jobs/view/<id>' yolunu normalize eder, query string'i temizler.
        - Diğer kaynaklar: source + external_id veya canonical host+path üzerinden deterministik hash üretir.
        """
        parsed = urlparse(self.url)
        netloc = (parsed.netloc or "").lower()
        path = (parsed.path or "").rstrip("/")

        if "indeed" in netloc:
            qs = parse_qs(parsed.query)
            jk = qs.get("jk", [None])[0] or qs.get("vjk", [None])[0]
            if jk:
                canonical = f"{netloc}{path}?jk={jk}"
            elif self.external_id:
                canonical = f"indeed:{self.external_id}"
            else:
                canonical = f"{netloc}{path}?{parsed.query}"
        elif "linkedin" in netloc:
            canonical = f"linkedin:{path}"
        elif self.source and self.external_id:
            canonical = f"{self.source}:{self.external_id}"
        else:
            canonical = f"{netloc}{path}"

        return hashlib.sha256(canonical.encode("utf-8")).hexdigest()[:16]

    def content_hash(self) -> str:
        """
        Çapraz-site duplicate tespiti: aynı ilan LinkedIn ve Indeed'de farklı URL ile gelir.
        Aynı şirket, başlık ve şehirde farklı roller olabilir. Tam açıklamayı kesmeden karşılaştır.
        """
        def norm(s: str) -> str:
            s = re.sub(r"\((?:[mfwdx]\s*/\s*){1,3}[mfwdx]\)", " ", (s or "").lower())
            return re.sub(r"[^\w]+", " ", s, flags=re.UNICODE).strip()

        city = norm((self.location or "").split(",")[0])
        description = " ".join((self.description or "").lower().split())
        if not description:
            # Açıklama yoksa yalnızca güvenilir URL/ID ile tekilleştir.
            return self.dedup_hash()
        canonical = f"{norm(self.company)}|{norm(self.title)}|{city}|{description}"
        return hashlib.sha256(canonical.encode("utf-8")).hexdigest()[:16]

    @staticmethod
    def _smart_truncate(text: str, max_len: int = 4000, head: int = 1500, tail: int = 2450) -> str:
        """
        Uzun ilan açıklamalarını baştan kesmek yerine başını ve sonunu korur.
        Sondaki Requirements / Qualifications / Languages bölümlerinin kaybolmasını önler.
        """
        if not text:
            return ""
        if len(text) <= max_len:
            return text
        if tail <= 0:
            return text[:max_len]
        marker = "\n...\n"
        pieces: list[str] = []
        # Aktarılan metnin ortasından en fazla 1000 karakter. Pencere uçlarını
        # birleştirerek komşu koşulların tekrarını ve yapay cümleleri önle.
        if not _ELIGIBILITY.search(text, max(0, head - 100), len(text)-tail+100):
            return f"{text[:head]}{marker}{text[-tail:]}"
        # Önce en eski ve son bölüm için sabit yer ayır, açılan aralığı yeniden tara.
        prefix = min(head, 1150)
        suffix = min(tail, 1750)
        budget = max_len - prefix - suffix - 2 * len(marker)
        end = prefix
        for match in _ELIGIBILITY.finditer(text):
            if match.end() < prefix-80 or match.start() > len(text)-suffix+80:
                continue
            left, right = max(end, match.start()-80), min(len(text)-suffix, match.end()+100)
            if right <= left:
                continue
            section = text[left:right]
            if left > end:
                section = marker + section
            if len(section) > budget:
                break
            pieces.append(section)
            end = right
            budget -= len(section)
        return text[:prefix] + "".join(pieces) + (marker if end < len(text)-suffix else "") + text[-suffix:]

    def to_redis_fields(self) -> dict[str, str]:
        """
        Redis XADD için flat string dict üretir.
        Redis Streams tüm değerleri string olarak saklar.
        Description 4000 karakterden uzunsa baş, son ve kritik şart pencereleri korunur.
        """
        return {
            "source":       self.source,
            "external_id":  self.external_id,
            "url":          self.url,
            "title":        self.title,
            "company":      self.company,
            "location":     self.location,
            "description":  self._smart_truncate(self.description),
            "posted_at":    self.posted_at or "",
            "scraped_at":   self.scraped_at,
            "dedup_hash":   self.dedup_hash(),
            "content_hash": self.content_hash(),
        }

    def __repr__(self) -> str:
        return f"Job(source={self.source!r}, company={self.company!r}, title={self.title!r})"