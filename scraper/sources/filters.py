"""
Ortak başlık/lokasyon filtreleri — ATS ve Arbeitnow kaynakları aynı kuralları paylaşır.

Tasarım prensibi:
- Yazılım mühendisi aday (0-2 yıl / new grad) Backend, Cloud/DevOps, Data/ML, Analitik,
  Sistem/Havacılık ve geniş teknoloji/çözüm rollerine başvurabilir.
- Bariz Senior/Lead/Manager veya Staj/QA/Mobile başlıkları anında elenir (performans ve kota koruması).
- Pozitif kapı yumuşaktır: Başlıkta geniş teknoloji/analitik terimi varsa VEYA (başlık/açıklamada
  0-2 yıl / junior / graduate sinyali + en az 1 teknik terim varsa) ilan AI'ya geçer.
"""

import re

TECH_TITLE_KEYWORDS = [
    "developer", "engineer", "software", "backend", "frontend", "fullstack", "full-stack", "full stack",
    "programmer", "geliştirici", "mühendis", "yazılım", "yazilim", "bilişim",
    "devops", "devsecops", "cloud", "platform", "sre", "site reliability",
    "infrastructure", "sysadmin", "systems",
    "data", "data analyst", "analytics", "analytics engineer", "business intelligence",
    "bi analyst", "bi developer", "bi specialist", "bi engineer",
    "technical analyst", "systems analyst", "security analyst", "soc analyst", "database", "dba",
    "golang", "python", "java", "rust", "c++", "sql",
    "cns", "avionics", "atm", "asterix", "surveillance",
    "genç yetenek", "mt programı", "mt programi", "management trainee", "uzman yardımcısı", "uzman yardimcisi",
    "security", "cybersecurity", "siber güvenlik",
    "scientist", "machine learning", "ml", "mlops", "ai",
    "artificial intelligence", "veri", "veri analisti", "veri bilimci",
    "iş zekası", "iş zekasi", "iş zekâsı", "iş zekâsi", "sistem analisti", "yapay zeka",
    "solutions engineer", "solution engineer", "support engineer", "forward deployed",
    "integration", "automation", "sdet",
]

ENTRY_SIGNALS = [
    "graduate", "graduates", "new grad", "entry level", "entry-level", "junior", "juniors",
    "jr", "trainee", "traineeship", "associate", "starter", "v.i.e", "vie", "young potential",
    "yeni mezun", "genç yetenek", "mt programı", "management trainee", "uzman yardımcısı",
    "0-2 years", "0-1 years", "0-2 yıl", "0-1 yıl", "1-2 years", "1-3 years", "early career", "young graduate",
]

# Yumuşak filtrede açıklamanın gerçekten yazılım/veri işi olduğunu kanıtlayan somut araç/teknoloji terimleri
TECH_DESC_TERMS = [
    "python", "java", "golang", "sql", "backend", "software", "software engineering", "computer science",
    "api", "rest", "rest api", "database", "pipeline", "docker", "kubernetes", "machine learning", "aws", "linux", "git",
    "yazılım", "veri tabanı", "veritabanı", "postgresql", "redis", "mongodb", "c++", "rust",
    "microservices", "data pipeline", "etl", "pandas", "spark", "power bi", "tableau",
    "bilgisayar mühendisliği", "yazılım mühendisliği",
]

_TECH_RE = re.compile(
    r"(?<![\w])(?:" + "|".join(re.escape(k) for k in TECH_TITLE_KEYWORDS) + r")(?![\w])"
)

_ENTRY_RE = re.compile(
    r"(?<![\w])(?:" + "|".join(re.escape(k) for k in ENTRY_SIGNALS) + r")(?![\w])"
)

_DESC_TECH_RE = re.compile(
    r"(?<![\w])(?:" + "|".join(re.escape(k) for k in TECH_DESC_TERMS) + r")(?![\w])"
)

# Go cheap_filter ile uyumlu bariz kıdem / staj / alakasız departman red kelimeleri:
REJECT_TITLE_KEYWORDS = [
    "senior", "sr", "staff", "principal", "manager", "lead", "team leader", "director", "head of",
    "vp", "vice president", "chief", "architect", "mimar", "mimarı", "kıdemli", "kidemli",
    "takım lideri", "ekip lideri", "team lead", "tech lead", "engineering manager", "müdür", "müdürü", "yöneticisi",
    "ürün yöneticisi", "product manager", "project manager", "scrum master", "delivery manager",
    "intern", "internship", "stajyer", "stajyeri", "staj", "stajı", "working student", "werkstudent",
    "praktikum", "praktikant", "praktikantin", "stagiair", "stagiaire", "offre de stage", "ausbildung",
    "ios developer", "android developer",
    # Mobile
    "ios engineer", "android engineer", "flutter", "react native", "mobile developer", "mobile engineer",
    # Non-SWE / Hardware / EE / RF / Aerospace-donanım
    "electrical engineer", "electronic warfare", "propulsion engineer", "pic layout",
    "pcb", "rf engineer", "firmware", "rtos", "fpga", "verilog", "vhdl", "asic",
    "mechanical engineer", "hardware engineer",
    # Low-fit / CMS / ERP / Manual QA / Speech tester (_REJECT_RE tam kelime sınırı kullanır; "asap" etkilenmez)
    "shopify", "wordpress", "drupal", "magento", "salesforce", "servicenow", "abap", "sap",
    "manual qa", "qa analyst", "manual test", "quality assurance", "speech tester",
    "business development representative", "sales development representative", "business development", "bdr", "sdr",
    "sales", "satış", "account executive", "account management", "account manager",
    "customer success", "customer support", "recruiter", "talent acquisition", "human resources",
    "marketing", "pazarlama", "dijital pazarlama", "seo", "legal", "counsel", "paralegal",
    "finance manager", "accountant", "fincrime", "financial crime", "risk analyst", "operational risk",
    "credit risk", "deal intelligence", "cost analyst", "strategic finance", "investor relations",
    "workday", "mikro erp", "field engineer",
]

_REJECT_RE = re.compile(
    r"(?<![\w])(?:" + "|".join(re.escape(k) for k in REJECT_TITLE_KEYWORDS) + r")(?![\w])"
)


def normalize_text(text: str) -> str:
    """Lowercasing öncesi Türkçe büyük İ harfini normalize eder ('İ' -> 'i')."""
    if not text:
        return ""
    return text.replace("İ", "i").replace("I\u0307", "i").lower().replace("i\u0307", "i")


def is_rejected_title(title: str) -> bool:
    """Başlık bariz Senior/Lead/Manager, Staj veya Satış/İK/Hukuk ise True döner."""
    if not title:
        return True
    return _REJECT_RE.search(normalize_text(title)) is not None


def has_tech_keyword(text: str) -> bool:
    """Metinde (red kontrolü uygulamadan) yalnızca pozitif teknoloji/analitik terimi arar."""
    if not text:
        return False
    return _TECH_RE.search(normalize_text(text)) is not None


def has_tech_description(description: str) -> bool:
    """Açıklamada somut yazılım/veri araçları (Python, SQL, Docker, API vb.) geçiyorsa True döner."""
    if not description:
        return False
    return _DESC_TECH_RE.search(normalize_text(description)) is not None


def is_tech_title(title: str, description: str = "") -> bool:
    """
    Yumuşak filtre:
    1) Bariz red (Senior/Lead/Manager/Staj/Satış/İK) varsa eler.
    2) Başlıkta geniş teknoloji/analitik/giriş sinyali varsa:
       - Eğer başlık sadece genel bir kelimeyse ('associate', 'graduate', 'trainee', 'junior', 'analyst', 'solutions')
         ve açıklama verilmişse, açıklamada en az 1 teknik/veri terimi aranır (örn. 'Junior HR Associate' sızmasın diye).
       - Doğrudan mühendislik/yazılım/veri başlığıysa ('software', 'backend', 'data', 'devops' vb.) doğrudan geçer.
    """
    if not title or is_rejected_title(title):
        return False
    t = normalize_text(title)
    d = normalize_text(description or "")

    # 1) Başlıkta doğrudan teknoloji / veri / analitik / bilişim terimi varsa geçer
    if _TECH_RE.search(t):
        return True

    # 2) Yumuşak 0-2 yıl kapısı: Başlıkta veya açıklamada Junior/Graduate/Associate/0-2 yıl sinyali
    # varsa VE açıklamada somut yazılım/veri araçları (Python, SQL, Java, Docker, AWS vb.) geçiyorsa geçer.
    if d and (_ENTRY_RE.search(t) or _ENTRY_RE.search(d)) and _DESC_TECH_RE.search(d):
        return True

    return False


def has_word(text: str, token: str) -> bool:
    """Kısa token'ların ('uk', 'us') başka kelimelerin içinde eşleşmesini önleyen sınırlı arama."""
    return re.search(r"(?<![a-z0-9])" + re.escape(token) + r"(?![a-z0-9])", text) is not None


REMOTE_ONLY_INDICATORS = (
    "remote", "home based", "home-based", "anywhere",
)

TARGET_LOCATION_INDICATORS = (
    "turkey", "türkiye", "istanbul", "i\u0307stanbul", "ankara", "izmir", "i\u0307zmir", "bursa", "antalya", "kocaeli",
    "brussel", "brussels", "bruxelles", "brüksel", "belgium", "belgique", "belgië", "belgie",
    "antwerp", "antwerpen", "ghent", "gent", "leuven", "zaventem", "liège", "liege",
    "mechelen", "louvain-la-neuve", "luxembourg",
    "amsterdam", "netherlands", "hollanda", "rotterdam", "utrecht", "eindhoven", "the hague", "alkmaar", "maastricht",
    "germany", "deutschland", "almanya", "berlin", "munich", "münchen", "frankfurt", "hamburg", "cologne", "köln", "stuttgart", "düsseldorf", "dusseldorf", "karlsruhe", "bonn", "aachen", "dresden", "leipzig", "nuremberg", "nürnberg", "heidelberg", "hannover",
    "london", "uk", "united kingdom", "england", "scotland", "manchester", "edinburgh", "cambridge", "bristol",
    "france", "fransa", "paris", "lyon", "toulouse",
    "switzerland", "isviçre", "zurich", "zürich", "geneva", "genève", "lausanne", "basel", "bern",
    "austria", "avusturya", "vienna", "wien", "graz",
    "romania", "cluj", "bucharest", "timisoara",
    "poland", "polonya", "warsaw", "krakow", "wroclaw", "gdansk",
    "spain", "ispanya", "madrid", "barcelona", "malaga", "valencia",
    "portugal", "lisbon", "porto",
    "italy", "milan", "rome",
    "ireland", "irlanda", "dublin", "cork",
    "sweden", "isveç", "stockholm", "gothenburg", "malmö",
    "finland", "helsinki", "espoo",
    "denmark", "danimarka", "copenhagen", "københavn", "kobenhavn", "aarhus", "odense",
    "norway", "oslo", "estonia", "tallinn",
    "hungary", "budapest", "czech", "prague", "brno", "bulgaria", "sofia", "greece", "athens",
    "emea", "europe", "european union", "eu",
    *REMOTE_ONLY_INDICATORS,
)

_GEO_TARGET_INDICATORS = tuple(
    ind for ind in TARGET_LOCATION_INDICATORS if ind not in REMOTE_ONLY_INDICATORS
)

NON_TARGET_REMOTE_INDICATORS = (
    "ksa", "saudi", "uae", "dubai", "us only", "usa", "united states", "u.s.",
    "canada", "latam", "latin america", "apac", "india", "brazil", "mexico",
    "argentina", "colombia", "chile", "australia", "new zealand", "japan",
    "korea", "singapore", "philippines", "indonesia", "vietnam", "taiwan",
    "china", "hong kong", "south africa", "nigeria", "egypt",
    "san francisco", "new york", "seattle", "austin", "boston", "chicago",
    "houston", "raleigh", "dallas", "atlanta", "denver", "miami",
    "philadelphia", "phoenix", "minneapolis", "detroit",
    "california", "texas", "ohio", "new jersey", "illinois", "massachusetts",
    "virginia", "north carolina", "georgia", "florida", "pennsylvania",
    "colorado", "delaware", "washington",
    "toronto", "vancouver", "sydney", "melbourne",
    "tokyo", "bengaluru", "bangalore", "mumbai", "namer", "north america",
)

# Virgülle ayrılmış 2 harfli US eyalet kısaltmaları (örn. "Columbus, OH", "Cambridge, MA").
# "DE" (Delaware vs Almanya) kasıtlı olarak dışarıda bırakılır; ats_source.py ayrı kontrol eder.
_US_STATE_ABBR_RE = re.compile(
    r",\s*(?:oh|nj|il|ma|va|nc|ga|fl|pa|co|tx|ca|ny|wa|az|mn|mi)(?![a-z0-9])"
)

_MULTI_REGION_EU_INDICATORS = ("emea", "europe", "european union", "eu", "uk", "united kingdom")


def has_us_state_abbr(text: str) -> bool:
    """Metinde virgülle ayrılmış 2 harfli US eyalet kısaltması varsa True döner."""
    if not text:
        return False
    return _US_STATE_ABBR_RE.search(normalize_text(text)) is not None


def is_target_location(location: str) -> bool:
    """
    Hedef coğrafya (Avrupa/EMEA/Türkiye) ve gerçek Global/EMEA Remote kontrolü.
    Eğer lokasyon sadece 'remote' / 'home based' / 'anywhere' yüzünden eşleşecekse
    veya hedef dışı ABD/bölge sinyali içeriyorsa, açık ve uyumlu bir Avrupa/EMEA/Türkiye
    göstergesi olmadıkça False döner.
    """
    if not location or not location.strip():
        return False

    loc_lower = normalize_text(location)
    has_remote = any(has_word(loc_lower, ind) for ind in REMOTE_ONLY_INDICATORS)
    has_us_abbr = has_us_state_abbr(loc_lower)
    has_multi_eu = any(has_word(loc_lower, ind) for ind in _MULTI_REGION_EU_INDICATORS)
    has_non_target = (
        any(has_word(loc_lower, ind) for ind in NON_TARGET_REMOTE_INDICATORS)
        or has_us_abbr
        or has_word(loc_lower, "us")
        or has_word(loc_lower, "americas")
        or has_word(loc_lower, "namer")
    )

    # Şehir adı çakışmalarını (örn. "Cambridge, MA", "Dublin, OH", "Athens, GA") engelle
    if has_us_abbr and not (has_remote and has_multi_eu):
        return False

    has_geo_target = any(has_word(loc_lower, ind) for ind in _GEO_TARGET_INDICATORS)
    if has_geo_target:
        if has_non_target and not has_remote:
            return False
        return True

    if has_remote:
        if has_non_target:
            return False
        return True

    return False
