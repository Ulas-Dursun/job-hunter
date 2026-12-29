"""
Faz 2A Scraper P0 düzeltmeleri için izole (mock destekli) birim testleri:
python3 -m unittest scraper/tests/test_sources.py
"""
import re
import sys
import types
import unittest
from pathlib import Path
from unittest.mock import MagicMock, patch


def _install_optional_stubs() -> None:
    """Ortamda kurulu olmayan 3. parti paketler için hafif test stub'ları yükler."""
    if "requests" not in sys.modules:
        try:
            import requests  # noqa: F401
        except ImportError:
            req_mod = types.ModuleType("requests")

            class _DummySession:
                def __init__(self):
                    self.headers = {}

                def get(self, *args, **kwargs):
                    raise NotImplementedError("mock me")

                def post(self, *args, **kwargs):
                    raise NotImplementedError("mock me")

            req_mod.Session = _DummySession
            sys.modules["requests"] = req_mod

    if "bs4" not in sys.modules:
        try:
            import bs4  # noqa: F401
        except ImportError:
            bs4_mod = types.ModuleType("bs4")

            class _DummyTag:
                def __init__(self, text: str):
                    self._text = text

                def get_text(self, sep: str = "") -> str:
                    clean = re.sub(r"<[^>]+>", sep if sep else " ", self._text)
                    return re.sub(r"[ \t]+", " ", clean).strip()

            class _DummySoup:
                def __init__(self, html_text: str, parser: str = "html.parser"):
                    self.html_text = html_text

                def find(self, tag: str, class_: str = ""):
                    if not class_:
                        return None
                    pattern = rf"<{tag}[^>]*class=[\"'][^\"']*\b{re.escape(class_)}\b[^\"']*[\"'][^>]*>(.*?)</{tag}>"
                    m = re.search(pattern, self.html_text, re.DOTALL | re.IGNORECASE)
                    return _DummyTag(m.group(1)) if m else None

                def get_text(self, sep: str = "") -> str:
                    return _DummyTag(self.html_text).get_text(sep)

            bs4_mod.BeautifulSoup = _DummySoup
            sys.modules["bs4"] = bs4_mod

    if "jobspy" not in sys.modules:
        try:
            import jobspy  # noqa: F401
        except ImportError:
            jobspy_mod = types.ModuleType("jobspy")
            jobspy_mod.scrape_jobs = MagicMock(return_value=None)
            sys.modules["jobspy"] = jobspy_mod


_install_optional_stubs()

from scraper.main import filter_sources_by_arg  # noqa: E402
from scraper.models.job import Job  # noqa: E402
from scraper.publisher.redis_producer import RedisProducer  # noqa: E402
from scraper.sources.arbeitnow_source import ArbeitnowSource  # noqa: E402
from scraper.sources.ats_source import ATSSource, is_allowed_location  # noqa: E402
from scraper.sources.coderspace_source import CoderspaceSource  # noqa: E402
from scraper.sources.eurocontrol_source import EurocontrolSource  # noqa: E402
from scraper.sources.filters import is_target_location, is_tech_title  # noqa: E402
from scraper.sources.jobspy_source import JobSpySource, resolve_indeed_country  # noqa: E402
from scraper.sources.kariyer_source import KariyerNetSource, _normalize_date_posted  # noqa: E402
from scraper.sources.techcareer_source import TechcareerSource  # noqa: E402


class TestPhase2ASources(unittest.TestCase):
    def test_ats_belgium_and_luxembourg_indicators(self):
        for loc in [
            "Brussels, Belgium",
            "Leuven",
            "Zaventem",
            "Liège",
            "Liege",
            "Luxembourg",
            "Antwerpen",
            "Gent",
            "Mechelen",
            "Louvain-la-Neuve",
            "België",
            "Belgie",
            "Belgique",
        ]:
            self.assertTrue(is_allowed_location(loc), f"expected allowed: {loc}")

        self.assertFalse(is_allowed_location("Remote, KSA"))
        self.assertFalse(is_allowed_location("San Francisco, CA (Remote)"))
        self.assertFalse(is_target_location("San Francisco, CA (Remote)"))
        self.assertTrue(is_allowed_location("Home Based - Americas; Home based - EMEA"))

    def test_filters_new_entry_signals_and_tech_terms(self):
        self.assertTrue(is_tech_title("Starter Programme", "Build REST API services"))
        self.assertTrue(is_tech_title("V.I.E Opportunity", "Software engineering with database"))
        self.assertTrue(is_tech_title("VIE Track", "Data pipeline development"))
        self.assertTrue(is_tech_title("Young Potential", "Backend API work"))
        self.assertTrue(is_tech_title("Jr Specialist", "SQL database"))
        self.assertTrue(is_tech_title("Graduates 2026", "REST service"))
        self.assertTrue(is_tech_title("Traineeship", "Software testing and pipeline"))
        self.assertTrue(is_tech_title("Juniors Welcome", "API integration"))
        self.assertFalse(is_tech_title("Young Potential", "HR and recruiting"))

    def test_eurocontrol_new_and_fallback_html_and_maastricht_detection(self):
        src = EurocontrolSource({})

        # 1) Yeni HTML: div.rich-editor-text + URL'de noc-ma -> Maastricht, Netherlands
        resp_new = MagicMock(status_code=200, text='<div class="rich-editor-text"><p>Cloud platform role</p></div>')
        with patch.object(src.session, "get", return_value=resp_new):
            desc, loc = src._fetch_job_detail("https://jobs.eurocontrol.int/jobs/platform-noc-ma-2026/", title="Platform Expert")
            self.assertIn("Cloud platform role", desc)
            self.assertEqual(loc, "Maastricht, Netherlands")

        # 2) Yeni HTML: div.jobs-detail-listing + metinde Maastricht -> Maastricht, Netherlands
        resp_listing = MagicMock(status_code=200, text='<div class="jobs-detail-listing"><p>Located in Maastricht center</p></div>')
        with patch.object(src.session, "get", return_value=resp_listing):
            desc, loc = src._fetch_job_detail("https://jobs.eurocontrol.int/jobs/atm-engineer-2026/", title="ATM Engineer")
            self.assertIn("Maastricht", desc)
            self.assertEqual(loc, "Maastricht, Netherlands")

        # 3) Eski HTML fallback: div.cs-job-detail -> Brussels, Belgium
        resp_old = MagicMock(status_code=200, text='<div class="cs-job-detail"><p>Headquarters role</p></div>')
        with patch.object(src.session, "get", return_value=resp_old):
            desc, loc = src._fetch_job_detail("https://jobs.eurocontrol.int/jobs/software-2026/", title="Software Engineer")
            self.assertIn("Headquarters role", desc)
            self.assertEqual(loc, "Brussels, Belgium")

    def test_jobspy_resolve_indeed_country_remote_eu_not_turkey(self):
        for loc in ["Remote", "Europe", "EU", "EMEA", "Remote - Europe"]:
            country = resolve_indeed_country(loc, default="Turkey")
            self.assertNotEqual(country, "Turkey", f"unexpected Turkey for {loc}")
            self.assertEqual(country, "Netherlands")

        self.assertEqual(resolve_indeed_country("Istanbul, Turkey"), "Turkey")
        self.assertEqual(resolve_indeed_country("Brussels, Belgium"), "Belgium")

    def test_jobspy_row_to_job_fallback_location_and_nat(self):
        src = JobSpySource({})
        row = {
            "title": "Junior Backend Engineer",
            "company": "Acme EU",
            "job_url": "https://example.com/jobs/123",
            "site": "linkedin",
            "id": "123",
            "location": float("nan"),
            "description": "Python and Go",
            "date_posted": "NaT",
        }
        job = src._row_to_job(row, fallback_location="Brussels, Belgium")
        self.assertIsNotNone(job)
        self.assertEqual(job.location, "Brussels, Belgium")
        self.assertIsNone(job.posted_at)

        row_empty_loc = dict(row, location="", date_posted="None")
        job2 = src._row_to_job(row_empty_loc, fallback_location="Amsterdam, Netherlands")
        self.assertEqual(job2.location, "Amsterdam, Netherlands")
        self.assertIsNone(job2.posted_at)

    def test_jobspy_fetch_sorts_turkey_locations_last(self):
        src = JobSpySource({
            "locations": ["Istanbul, Turkey", "Brussels, Belgium", "Ankara, Turkey", "Amsterdam, Netherlands"],
            "country_indeed": "Turkey",
        })
        visited = []

        def _fake_fetch_kw(keyword, location):
            visited.append(location)
            return []

        with patch.object(src, "_fetch_keyword", side_effect=_fake_fetch_kw), patch("scraper.sources.jobspy_source.time.sleep"):
            src.fetch(["backend engineer"], "Brussels, Belgium")

        self.assertEqual(
            visited,
            ["Brussels, Belgium", "Amsterdam, Netherlands", "Istanbul, Turkey", "Ankara, Turkey"],
        )

    def test_main_default_location_and_source_order(self):
        main_path = Path(__file__).resolve().parents[1] / "main.py"
        content = main_path.read_text(encoding="utf-8")
        self.assertIn('source_cfg.get("location", "Brussels, Belgium")', content)

        order = [
            'cfg["sources"].get("eurocontrol"',
            'cfg["sources"].get("ats"',
            'cfg["sources"].get("arbeitnow"',
            'cfg["sources"].get("techcareer"',
            'cfg["sources"].get("coderspace"',
            'cfg["sources"].get("kariyer_net"',
            'cfg["sources"].get("jobspy"',
        ]
        positions = [content.index(token) for token in order]
        self.assertEqual(positions, sorted(positions))

    def test_jobspy_secondary_keywords_limit_and_on_batch_streaming(self):
        src = JobSpySource({
            "locations": ["Brussels, Belgium", "Berlin, Germany", "Antwerp, Belgium", "Istanbul, Turkey"],
            "secondary_keywords_limit": 2,
            "country_indeed": "Turkey",
        })
        keywords = ["software engineer", "backend engineer", "go developer", "python developer"]
        queried_pairs = []
        streamed_batches = []

        def _fake_fetch_kw(keyword, location):
            queried_pairs.append((location, keyword))
            return [
                Job(
                    source="linkedin",
                    external_id=f"{location}:{keyword}",
                    url=f"https://example.com/{keyword}",
                    title=keyword,
                    company="Acme",
                    location=location,
                )
            ]

        with patch.object(src, "_fetch_keyword", side_effect=_fake_fetch_kw), patch(
            "scraper.sources.jobspy_source.time.sleep"
        ):
            all_jobs = src.fetch(keywords, "Brussels, Belgium", on_batch=lambda batch: streamed_batches.append(list(batch)))

        # Primary lokasyonlarda (Brussels, Istanbul) 4 keyword'ün tamamı; ikincil lokasyonlarda (Berlin, Antwerp) ilk 2 keyword aranmalı
        brussels_kws = [kw for loc, kw in queried_pairs if loc == "Brussels, Belgium"]
        istanbul_kws = [kw for loc, kw in queried_pairs if loc == "Istanbul, Turkey"]
        berlin_kws = [kw for loc, kw in queried_pairs if loc == "Berlin, Germany"]
        antwerp_kws = [kw for loc, kw in queried_pairs if loc == "Antwerp, Belgium"]

        self.assertEqual(brussels_kws, keywords)
        self.assertEqual(istanbul_kws, keywords)
        self.assertEqual(berlin_kws, keywords[:2])
        self.assertEqual(antwerp_kws, keywords[:2])

        # Toplam 4 + 2 + 2 + 4 = 12 alt sorgu -> her birinde on_batch anında çağrılmalı ve all_jobs da 12 eleman dönmeli
        self.assertEqual(len(streamed_batches), 12)
        self.assertEqual(len(all_jobs), 12)


class TestPhase2BSources(unittest.TestCase):
    def test_entry_terms_survive_secondary_budget(self):
        src = JobSpySource({"secondary_keywords_limit": 3})
        terms = ["software engineer", "data analyst", "backend engineer",
                 "cloud engineer", "graduate software engineer"]
        self.assertEqual(src._search_terms(terms, "London"),
                         ["backend engineer", "cloud engineer", "graduate software engineer"])
        self.assertEqual(src._search_terms(terms, "Brussels"), terms)

    def test_entry_conditions_survive_truncation(self):
        for clause in ("No sponsorship. French C1 is mandatory.",
                       "En az 5 yıl Python tecrübesi zorunlu.",
                       "Use of AI will disqualify your application."):
            for offset in (0, 1450, 2450, 3570, 5900):
                text = "a"*offset + clause + "b"*(6000-offset)
                excerpt = Job._smart_truncate(text)
                self.assertLessEqual(len(excerpt), 4000)
                self.assertIn(clause, excerpt)

    def test_job_smart_truncate_short_and_long_description(self):
        short_desc = "Short description with Requirements: Python"
        short_job = Job(
            source="ashby",
            external_id="ashby:alan:1",
            url="https://jobs.ashbyhq.com/alan/1",
            title="Backend Engineer",
            company="Alan",
            description=short_desc,
        )
        self.assertEqual(short_job.to_redis_fields()["description"], short_desc)

        head_part = "H" * 1500
        mid_part = "M" * 1200
        tail_part = ("R" * 2420) + "Requirements: Python, English"
        long_desc = head_part + mid_part + tail_part
        self.assertGreater(len(long_desc), 4000)

        long_job = Job(
            source="ashby",
            external_id="ashby:alan:2",
            url="https://jobs.ashbyhq.com/alan/2",
            title="Backend Engineer",
            company="Alan",
            description=long_desc,
        )
        truncated = long_job.to_redis_fields()["description"]
        self.assertEqual(len(truncated), 1500 + 5 + 2450)
        self.assertTrue(truncated.startswith(head_part))
        self.assertIn("\n...\n", truncated)
        self.assertTrue(truncated.endswith("Requirements: Python, English"))

    def test_ats_ashby_parse_and_filters(self):
        src = ATSSource({
            "ashby": [{"name": "Alan", "slug": "alan"}],
        })
        payload = {
            "jobs": [
                {
                    "id": "job-eu-1",
                    "title": "Software Engineer - Backend",
                    "location": "Brussels, Belgium",
                    "jobUrl": "https://jobs.ashbyhq.com/alan/job-eu-1",
                    "descriptionHtml": "<p>Build Python &amp; Go microservices.</p>",
                    "publishedAt": "2026-11-10T10:00:00Z",
                    "isListed": True,
                },
                {
                    "id": "job-us-2",
                    "title": "Software Engineer - Backend",
                    "location": "San Francisco, United States",
                    "jobUrl": "https://jobs.ashbyhq.com/alan/job-us-2",
                    "descriptionPlain": "Build Python services.",
                },
                {
                    "id": "job-hr-3",
                    "title": "People Partner",
                    "location": "Brussels, Belgium",
                    "jobUrl": "https://jobs.ashbyhq.com/alan/job-hr-3",
                    "descriptionPlain": "Recruiting and HR operations.",
                },
            ]
        }
        resp = MagicMock(status_code=200)
        resp.json.return_value = payload

        with patch.object(src.session, "get", return_value=resp) as mock_get:
            jobs = src.fetch(["backend"], "Brussels, Belgium")

        mock_get.assert_called_once_with(
            "https://api.ashbyhq.com/posting-api/job-board/alan",
            timeout=12,
        )
        self.assertEqual(len(jobs), 1)
        self.assertEqual(jobs[0].source, "ashby")
        self.assertEqual(jobs[0].external_id, "ashby:alan:job-eu-1")
        self.assertEqual(jobs[0].company, "Alan")
        self.assertEqual(jobs[0].location, "Brussels, Belgium")
        self.assertIn("Build Python & Go microservices.", jobs[0].description)

    def test_ats_ashby_404_and_network_error_resilience(self):
        src = ATSSource({
            "ashby": [{"name": "Payflip", "slug": "payflip"}],
        })

        resp_404 = MagicMock(status_code=404)
        with patch.object(src.session, "get", return_value=resp_404):
            self.assertEqual(src.fetch(["backend"], "Brussels, Belgium"), [])

        with patch.object(src.session, "get", side_effect=RuntimeError("network timeout")):
            self.assertEqual(src.fetch(["backend"], "Brussels, Belgium"), [])

    def test_ats_smartrecruiters_iso_country_codes(self):
        # Yeni eklenen ISO ülke kodlarının (cz, ro, hu, bg, ee, gr, uk) doğrudan kabul edildiğini doğrula
        for code in ("cz", "ro", "hu", "bg", "ee", "gr", "uk"):
            self.assertTrue(
                is_allowed_location("Unknown City", country_code=code),
                f"expected country_code={code!r} to be allowed",
            )

        # SmartRecruiters payload'ında EU_TR_INDICATORS'da olmayan şehir + ISO ülke kodu ("cz", "ro") akışı
        src = ATSSource({
            "smartrecruiters": [{"name": "TestCorp", "company_id": "testcorp"}],
        })
        list_resp = MagicMock(status_code=200)
        list_resp.json.return_value = {
            "totalFound": 2,
            "content": [
                {
                    "id": "sr-cz-1",
                    "name": "Backend Engineer",
                    "location": {"city": "Brno", "country": "cz", "remote": False},
                    "releasedDate": "2026-11-12T08:00:00Z",
                },
                {
                    "id": "sr-ro-2",
                    "name": "Software Engineer",
                    "location": {"city": "Timisoara", "country": "ro", "remote": False},
                    "releasedDate": "2026-11-12T09:00:00Z",
                },
            ],
        }
        detail_resp = MagicMock(status_code=200)
        detail_resp.json.return_value = {
            "jobAd": {
                "sections": {
                    "jobDescription": {"text": "<p>Build Python and Go services.</p>"}
                }
            }
        }

        with patch.object(src.session, "get", side_effect=[list_resp, detail_resp, detail_resp]):
            jobs = src.fetch(["backend"], "Brussels, Belgium")

        self.assertEqual(len(jobs), 2)
        self.assertEqual([j.external_id for j in jobs], ["sr:testcorp:sr-cz-1", "sr:testcorp:sr-ro-2"])
        self.assertEqual([j.location for j in jobs], ["Brno, cz", "Timisoara, ro"])

    def test_kariyer_tls_client_and_requests_fallback(self):
        import scraper.sources.kariyer_source as ks_mod

        # 1) tls_client aktif iken timeout_seconds kullanılır ve 403'te nazikçe 0 ilanla durur
        fake_tls_session = MagicMock()
        fake_tls_session.headers = {}
        fake_tls_session.get.return_value = MagicMock(status_code=403)
        fake_tls_mod = types.SimpleNamespace(Session=MagicMock(return_value=fake_tls_session))

        with patch.object(ks_mod, "tls_client", fake_tls_mod):
            src = KariyerNetSource({"category_slugs": ["yazilim-muhendisi", "devops-muhendisi"]})
            self.assertTrue(src._use_tls_client)
            jobs = src.fetch(["yazilim"], "Istanbul, Turkey")

        self.assertEqual(jobs, [])
        fake_tls_session.get.assert_called_once_with(
            "https://www.kariyer.net/is-ilanlari/yazilim-muhendisi",
            timeout_seconds=12,
            allow_redirects=True,
        )

        # 2) tls_client None veya init hatası verirse requests.Session fallback devreye girer
        failing_tls_mod = types.SimpleNamespace(Session=MagicMock(side_effect=RuntimeError("init error")))
        with patch.object(ks_mod, "tls_client", failing_tls_mod):
            src_fb = KariyerNetSource({"category_slugs": ["yazilim-muhendisi"]})
            self.assertFalse(src_fb._use_tls_client)

        with patch.object(ks_mod, "tls_client", None):
            src_none = KariyerNetSource({"category_slugs": ["yazilim-muhendisi"]})
            self.assertFalse(src_none._use_tls_client)
            resp_403 = MagicMock(status_code=403)
            with patch.object(src_none.session, "get", return_value=resp_403) as mock_req_get:
                self.assertEqual(src_none.fetch(["yazilim"], "Istanbul, Turkey"), [])
            mock_req_get.assert_called_once_with(
                "https://www.kariyer.net/is-ilanlari/yazilim-muhendisi",
                timeout=12,
            )

    def test_filter_sources_by_arg(self):
        sources = [
            types.SimpleNamespace(name="eurocontrol"),
            types.SimpleNamespace(name="ats"),
            types.SimpleNamespace(name="arbeitnow"),
            types.SimpleNamespace(name="jobspy"),
        ]

        # Boş string verildiğinde tüm kaynaklar orijinal sırasıyla korunur
        self.assertEqual(
            [s.name for s in filter_sources_by_arg(sources, "")],
            ["eurocontrol", "ats", "arbeitnow", "jobspy"],
        )

        # Virgülle ayrılmış isimler verildiğinde yalnızca eşleşenler orijinal sırasıyla seçilir
        self.assertEqual(
            [s.name for s in filter_sources_by_arg(sources, "ats,arbeitnow")],
            ["ats", "arbeitnow"],
        )
        self.assertEqual(
            [s.name for s in filter_sources_by_arg(sources, " ats , ARBEITNOW ")],
            ["ats", "arbeitnow"],
        )

    def test_jobspy_row_to_job_prefilters_noise_and_non_target_locations(self):
        src = JobSpySource({})
        base_row = {
            "company": "Acme Corp",
            "job_url": "https://example.com/jobs/999",
            "site": "linkedin",
            "id": "999",
            "location": "Brussels, Belgium",
            "description": "Python and Go backend services",
            "date_posted": None,
        }

        self.assertIsNone(src._row_to_job(dict(base_row, title="Senior Backend Engineer")))
        self.assertIsNone(src._row_to_job(dict(base_row, title="Electrical Engineer")))
        self.assertIsNone(src._row_to_job(dict(base_row, title="Développeur Fullstack Shopify")))
        self.assertIsNone(src._row_to_job(dict(base_row, title="Account Executive", description="B2B sales")))
        self.assertIsNone(src._row_to_job(dict(base_row, title="Backend Engineer", location="San Francisco, CA")))
        self.assertIsNone(src._row_to_job(dict(base_row, title="Backend Engineer", location="Remote - US")))

        valid = src._row_to_job(dict(base_row, title="Junior Software Engineer"))
        self.assertIsNotNone(valid)
        self.assertEqual(valid.title, "Junior Software Engineer")

    def test_arbeitnow_pagination_and_location_and_noise_filters(self):
        src = ArbeitnowSource({"max_pages": 2})

        page1 = MagicMock(status_code=200)
        page1.json.return_value = {
            "data": [
                {
                    "slug": "go-be-1",
                    "title": "Junior Backend Engineer",
                    "company_name": "BerlinCo",
                    "url": "https://arbeitnow.com/jobs/go-be-1",
                    "location": "Berlin",
                    "remote": False,
                    "description": "<p>Build Go and PostgreSQL APIs.</p>",
                    "tags": ["golang"],
                },
                {
                    "slug": "shopify-1",
                    "title": "Développeur Fullstack Shopify",
                    "company_name": "ShopCo",
                    "url": "https://arbeitnow.com/jobs/shopify-1",
                    "location": "Paris",
                    "remote": False,
                    "description": "<p>Shopify themes</p>",
                    "tags": ["shopify"],
                },
                {
                    "slug": "us-only-1",
                    "title": "Software Engineer",
                    "company_name": "USCo",
                    "url": "https://arbeitnow.com/jobs/us-only-1",
                    "location": "San Francisco, CA",
                    "remote": True,
                    "description": "<p>Python backend</p>",
                    "tags": ["python"],
                },
            ],
            "links": {"next": "https://www.arbeitnow.com/api/job-board-api?page=2"},
        }
        page2 = MagicMock(status_code=200)
        page2.json.return_value = {
            "data": [
                {
                    "slug": "go-be-1",  # duplicate across pages
                    "title": "Junior Backend Engineer",
                    "company_name": "BerlinCo",
                    "url": "https://arbeitnow.com/jobs/go-be-1",
                    "location": "Berlin",
                    "remote": False,
                    "description": "<p>Build Go and PostgreSQL APIs.</p>",
                    "tags": ["golang"],
                },
                {
                    "slug": "remote-eu-2",
                    "title": "Platform Engineer",
                    "company_name": "CloudEU",
                    "url": "https://arbeitnow.com/jobs/remote-eu-2",
                    "location": "",
                    "remote": True,
                    "description": "<p>Kubernetes and Go.</p>",
                    "tags": ["kubernetes"],
                },
            ],
            "links": {"next": "https://www.arbeitnow.com/api/job-board-api?page=3"},
        }

        with patch.object(src.session, "get", side_effect=[page1, page2]) as mock_get:
            jobs = src.fetch(["backend"], "Brussels, Belgium")

        self.assertEqual(mock_get.call_count, 2)
        self.assertEqual([j.external_id for j in jobs], ["an:go-be-1", "an:remote-eu-2"])
        self.assertEqual(jobs[1].location, "Remote (EU)")


class TestPhaseBSources(unittest.TestCase):
    def test_smart_truncate_preserved_in_jobspy_kariyer_coderspace(self):
        tail_marker = "Requirements: Fluent Dutch and 5+ years required"
        long_text = ("A" * 4200) + " " + tail_marker

        # 1) JobSpySource._row_to_job 4000'de erken kesmemeli -> to_redis_fields sondaki gereksinimi korumalı
        js_src = JobSpySource({})
        job = js_src._row_to_job({
            "title": "Backend Engineer",
            "company": "Acme EU",
            "job_url": "https://example.com/jobs/long-1",
            "site": "linkedin",
            "id": "long-1",
            "location": "Brussels, Belgium",
            "description": long_text,
            "date_posted": None,
        })
        self.assertIsNotNone(job)
        self.assertGreater(len(job.description), 4000)
        self.assertTrue(job.to_redis_fields()["description"].endswith(tail_marker))

        # 2) KariyerNetSource._fetch_detail_description 4000'de erken kesmemeli
        ks_src = KariyerNetSource({})
        ks_resp = MagicMock(status_code=200, text=f'<div class="job-detail-qualifications">{long_text}</div>')
        with patch.object(ks_src, "_http_get", return_value=ks_resp):
            ks_desc = ks_src._fetch_detail_description("https://www.kariyer.net/is-ilani/test-123")
        self.assertGreater(len(ks_desc), 4000)
        ks_job = Job(
            source="kariyer_net",
            external_id="kariyer_123",
            url="https://www.kariyer.net/is-ilani/test-123",
            title="Yazılım Mühendisi",
            company="TestCo",
            description=ks_desc,
        )
        self.assertTrue(ks_job.to_redis_fields()["description"].endswith(tail_marker))

        # 3) CoderspaceSource._fetch_program_detail 4000'de erken kesmemeli
        cs_src = CoderspaceSource({})
        cs_html = f"<html><body><h1>Acme Backend Bootcamp</h1><main>Python SQL {long_text}</main></body></html>"
        cs_resp = MagicMock(status_code=200, text=cs_html)
        with patch.object(cs_src.session, "get", return_value=cs_resp):
            cs_job = cs_src._fetch_program_detail("acme-bootcamp", "https://coderspace.io/etkinlikler/acme-bootcamp/")
        self.assertIsNotNone(cs_job)
        self.assertGreater(len(cs_job.description), 4000)
        self.assertTrue(cs_job.to_redis_fields()["description"].endswith(tail_marker))

    def test_jobspy_tr_only_guard_and_turkish_i_primary_location(self):
        src = JobSpySource({
            "locations": ["Brussels, Belgium", "İstanbul, Türkiye"],
            "secondary_keywords_limit": 1,
            "country_indeed": "Turkey",
        })
        self.assertTrue(src._is_primary_location("İstanbul, Türkiye"))
        self.assertTrue(src._is_primary_location("i\u0307stanbul, turkey"))

        queried = []

        def _fake_fetch_kw(keyword, location):
            queried.append((location, keyword))
            return []

        keywords = ["software engineer", "iş zekası analisti", "veri analisti", "İŞ ZEKASI UZMANI"]
        with patch.object(src, "_fetch_keyword", side_effect=_fake_fetch_kw), patch(
            "scraper.sources.jobspy_source.time.sleep"
        ):
            src.fetch(keywords, "Brussels, Belgium")

        brussels_kws = [kw for loc, kw in queried if loc == "Brussels, Belgium"]
        istanbul_kws = [kw for loc, kw in queried if loc == "İstanbul, Türkiye"]
        self.assertEqual(brussels_kws, ["software engineer"])
        self.assertEqual(istanbul_kws, keywords)

    def test_jobspy_circuit_breaker_isolates_blocked_site_and_stops_when_all_open(self):
        class _FakeDF:
            def __init__(self, rows):
                self._rows = rows
                self.empty = len(rows) == 0

            def iterrows(self):
                for idx, row in enumerate(self._rows):
                    yield idx, row

        src = JobSpySource({
            "locations": ["Brussels, Belgium", "Istanbul, Turkey"],
            "circuit_breaker_threshold": 3,
            "circuit_breaker_cooldown_seconds": 600,
            "circuit_breaker_base_backoff": 2.0,
            "country_indeed": "Turkey",
        })
        calls = []

        def _fake_scrape_jobs(**kwargs):
            site = kwargs["site_name"][0]
            calls.append((site, kwargs["location"], kwargs["search_term"]))
            if site == "linkedin":
                raise RuntimeError("429 Too Many Requests")
            return _FakeDF([
                {
                    "title": "Backend Engineer",
                    "company": "Acme",
                    "job_url": f"https://indeed.com/viewjob?jk={len(calls)}",
                    "site": "indeed",
                    "id": f"in-{len(calls)}",
                    "location": kwargs["location"],
                    "description": "Python Go SQL",
                    "date_posted": None,
                }
            ])

        with patch("scraper.sources.jobspy_source.scrape_jobs", side_effect=_fake_scrape_jobs), patch(
            "scraper.sources.jobspy_source.time.sleep"
        ) as mock_sleep:
            jobs = src.fetch(["kw1", "kw2", "kw3", "kw4"], "Brussels, Belgium")

        linkedin_calls = [c for c in calls if c[0] == "linkedin"]
        indeed_calls = [c for c in calls if c[0] == "indeed"]
        # LinkedIn 3 ardışık 429 sonrası devre kesici açılmalı -> 8 sorgunun sadece ilk 3'ünde çağrılmalı
        self.assertEqual(len(linkedin_calls), 3)
        # Indeed etkilenmeden tüm (2 lokasyon x 4 kw = 8) sorguyu tamamlamalı (İstanbul dahil)
        self.assertEqual(len(indeed_calls), 8)
        self.assertEqual(len(jobs), 8)
        self.assertTrue(any(j.location == "Istanbul, Turkey" for j in jobs))
        # İlk 2 hatada backoff (2.0s, 4.0s) uygulanmalı
        sleep_args = [call.args[0] for call in mock_sleep.call_args_list]
        self.assertIn(2.0, sleep_args)
        self.assertIn(4.0, sleep_args)

        # Tüm siteler circuit-open olduğunda döngü erken sonlanmalı
        src_all = JobSpySource({
            "locations": ["Brussels, Belgium", "Istanbul, Turkey"],
            "circuit_breaker_threshold": 2,
            "circuit_breaker_cooldown_seconds": 600,
        })
        all_calls = []

        def _always_timeout(**kwargs):
            all_calls.append((kwargs["site_name"][0], kwargs["location"], kwargs["search_term"]))
            raise TimeoutError("ReadTimeoutError")

        with patch("scraper.sources.jobspy_source.scrape_jobs", side_effect=_always_timeout), patch(
            "scraper.sources.jobspy_source.time.sleep"
        ):
            res = src_all.fetch(["kw1", "kw2", "kw3", "kw4"], "Brussels, Belgium")
        self.assertEqual(res, [])
        # 2 site x 2 threshold = 4 çağrıda her iki devre açılır; kalan 6 kombinasyon hiç denenmez
        self.assertEqual(len(all_calls), 4)

    def test_arbeitnow_tags_do_not_trigger_reject_title(self):
        src = ArbeitnowSource({"max_pages": 1})
        page = MagicMock(status_code=200)
        page.json.return_value = {
            "data": [
                {
                    "slug": "clean-swe-1",
                    "title": "Junior Software Engineer",
                    "company_name": "GoodCo",
                    "url": "https://arbeitnow.com/jobs/clean-swe-1",
                    "location": "Berlin",
                    "remote": False,
                    "description": "<p>Build backend APIs with Python.</p>",
                    "tags": ["sales", "customer support", "marketing"],
                },
                {
                    "slug": "bad-sales-2",
                    "title": "Sales Manager",
                    "company_name": "SalesCo",
                    "url": "https://arbeitnow.com/jobs/bad-sales-2",
                    "location": "Berlin",
                    "remote": False,
                    "description": "<p>Manage B2B pipeline.</p>",
                    "tags": ["software", "python"],
                },
                {
                    "slug": "tag-boost-3",
                    "title": "Tech Specialist",
                    "company_name": "TagCo",
                    "url": "https://arbeitnow.com/jobs/tag-boost-3",
                    "location": "Amsterdam",
                    "remote": False,
                    "description": "<p>Work with modern stack.</p>",
                    "tags": ["golang", "sales"],
                },
            ],
            "links": {},
        }
        with patch.object(src.session, "get", return_value=page):
            jobs = src.fetch(["backend"], "Brussels, Belgium")

        self.assertEqual([j.external_id for j in jobs], ["an:clean-swe-1", "an:tag-boost-3"])

    def test_kariyer_detail_403_and_429_breaks_loop_immediately(self):
        list_html = """
        <a class="k-ad-card" href="/is-ilani/acme-yazilim-muhendisi-101">
            <span class="k-ad-card-title">Yazılım Mühendisi</span>
            <span class="subtitle">Acme</span>
            <span class="location">İstanbul</span>
        </a>
        <a class="k-ad-card" href="/is-ilani/beta-veri-analisti-102">
            <span class="k-ad-card-title">Veri Analisti</span>
            <span class="subtitle">Beta</span>
            <span class="location">İstanbul</span>
        </a>
        <a class="k-ad-card" href="/is-ilani/gamma-backend-103">
            <span class="k-ad-card-title">Backend Developer</span>
            <span class="subtitle">Gamma</span>
            <span class="location">İstanbul</span>
        </a>
        """
        detail_ok = MagicMock(
            status_code=200,
            text='<div class="job-detail-qualifications">Python SQL PostgreSQL backend engineering role for new graduates.</div>',
        )
        for status_code in (403, 429):
            src = KariyerNetSource({"category_slugs": ["yazilim-muhendisi", "veri-analisti"]})
            list_resp = MagicMock(status_code=200, text=list_html)
            detail_blocked = MagicMock(status_code=status_code, text="blocked")
            with patch.object(src, "_http_get", side_effect=[list_resp, detail_ok, detail_blocked]) as mock_get, patch(
                "scraper.sources.kariyer_source.time.sleep"
            ):
                jobs = src.fetch(["yazilim"], "Istanbul, Turkey")

            # 1 liste + 1 başarılı detay + 1 bloklu detay = toplam 3 GET (3. kart ve 2. slug hiç denenmemeli)
            self.assertEqual(mock_get.call_count, 3, f"expected early break on HTTP {status_code}")
            self.assertEqual(len(jobs), 1)
            self.assertEqual(jobs[0].external_id, "kariyer_101")

    def test_techcareer_multiline_next_data_and_error_logging(self):
        src = TechcareerSource({})
        list_html = (
            '<html><script id="__NEXT_DATA__" type="application/json">\n'
            '{\n  "props": {\n    "pageProps": {\n      "initialJobList": {\n'
            '        "jobListItems": [{\n'
            '          "id": 42, "title": "Backend Developer", "slug": "backend-dev-42",\n'
            '          "owner": {"name": "TechCo"}, "location": {"name": "İstanbul"}, "workPlaces": ["Hybrid"]\n'
            '        }]\n      }\n    }\n  }\n}\n'
            '</script></html>'
        )
        detail_html = (
            '<html><script id="__NEXT_DATA__" type="application/json">\n'
            '{\n  "props": {\n    "pageProps": {\n      "jobDetail": {\n'
            '        "content": {"description": "<p>Python and Go microservices.</p>"}\n'
            '      }\n    }\n  }\n}\n'
            '</script></html>'
        )
        with patch.object(
            src.session,
            "get",
            side_effect=[MagicMock(status_code=200, text=list_html), MagicMock(status_code=200, text=detail_html)],
        ):
            jobs = src.fetch([], "Istanbul, Turkey")
        self.assertEqual(len(jobs), 1)
        self.assertEqual(jobs[0].description, "Python and Go microservices.")

        # Detay hatası sessizce yutulmamalı, WARNING loglanmalı
        with patch.object(src.session, "get", side_effect=RuntimeError("boom")), self.assertLogs(
            "scraper.techcareer", level="WARNING"
        ) as logs:
            self.assertEqual(src._fetch_detail_description("https://www.techcareer.net/jobs/detail/x"), "")
        self.assertTrue(any("boom" in msg for msg in logs.output))

    def test_coderspace_no_genc_yetenek_bypass_and_error_logging(self):
        src = CoderspaceSource({})

        # Teknik olmayan program artık sahte "Genç Yetenek" ekiyle filtreyi baypas etmemeli
        non_tech_html = "<html><body><h1>Acme Finans Programı</h1><main>Muhasebe, bütçe ve satış eğitimi.</main></body></html>"
        with patch.object(src.session, "get", return_value=MagicMock(status_code=200, text=non_tech_html)):
            self.assertIsNone(
                src._fetch_program_detail("acme-finans", "https://coderspace.io/etkinlikler/acme-finans/")
            )

        # Açıklamada somut teknik terimler içeren gerçek teknoloji programı geçmeli
        tech_html = "<html><body><h1>Acme Kariyer Programı</h1><main>Python, SQL ve Docker ile backend geliştirme.</main></body></html>"
        with patch.object(src.session, "get", return_value=MagicMock(status_code=200, text=tech_html)):
            job = src._fetch_program_detail("acme-kariyer", "https://coderspace.io/etkinlikler/acme-kariyer/")
        self.assertIsNotNone(job)
        self.assertEqual(job.external_id, "cs:acme-kariyer")

        # Exception sessizce yutulmamalı, WARNING loglanmalı
        with patch.object(src.session, "get", side_effect=RuntimeError("network fail")), self.assertLogs(
            "scraper.coderspace", level="WARNING"
        ) as logs:
            self.assertIsNone(
                src._fetch_program_detail("broken-slug", "https://coderspace.io/etkinlikler/broken-slug/")
            )
        self.assertTrue(any("network fail" in msg for msg in logs.output))

    def test_redis_dedup_distinguishes_roles_with_same_title(self):
        seen = set()

        def set_once(key, value, *, nx, ex):
            if key in seen:
                return False
            seen.add(key)
            return True

        client = MagicMock()
        client.sismember.return_value = False
        client.set.side_effect = set_once
        producer = RedisProducer(client, "jobs:raw", "jobs:seen")

        def posting(source, external_id, description):
            return Job(source, external_id, f"https://example.org/{external_id}",
                       "Graduate Engineer", "Example", "Istanbul", description)

        jobs = [
            posting("ats", "1", "Platform team, Go"),
            posting("ats", "2", "Payments team, Java"),
            posting("ats", "1", "Edited description"),
            posting("other", "3", " PLATFORM  team,\nGo "),
            posting("ats", "4", ""),
            posting("ats", "5", " "),
        ]
        self.assertEqual(producer.publish_batch(jobs), (4, 2))
        self.assertEqual([c.args[1]["external_id"] for c in client.xadd.call_args_list],
                         ["1", "2", "4", "5"])

    def test_same_id_changed_description_is_reassessed_on_next_scan(self):
        seen = set()
        client = MagicMock()
        client.sismember.return_value = False

        def set_once(key, value, *, nx, ex):
            if key in seen:
                return False
            seen.add(key)
            return True

        client.set.side_effect = set_once
        client.delete.side_effect = lambda *keys: seen.difference_update(keys)
        producer = RedisProducer(client, "jobs:raw", "jobs:seen")
        job = Job("ats", "1", "https://example.org/1", "Go Developer", "A", description="Go")
        self.assertTrue(producer.publish(job))
        job.description = " GO  "
        self.assertFalse(producer.publish(job))
        job.description = "Go. French C1 required."
        client.xadd.side_effect = RuntimeError("stream unavailable")
        with self.assertRaises(RuntimeError):
            producer.publish(job)
        client.xadd.side_effect = None
        self.assertTrue(producer.publish(job))
        fields = client.xadd.call_args.args[1]
        self.assertIn("jobs:seen:" + fields["dedup_hash"], seen)
        self.assertFalse(producer.publish(job))
        job.source = "other"
        self.assertFalse(producer.publish(job))

    def test_content_hash_uses_description_before_truncation(self):
        job = Job("ats", "1", "https://example.org/1", "Backend", "A",
                  description="x" * 2000 + "Platform" + "y" * 3000)
        first = job.to_redis_fields()
        job.description = "x" * 2000 + "Payments" + "y" * 3000
        second = job.to_redis_fields()
        self.assertEqual(first["description"], second["description"])
        self.assertNotEqual(first["content_hash"], second["content_hash"])

    def test_redis_producer_error_counter_separate_from_skipped(self):
        client = MagicMock()
        producer = RedisProducer(client=client, stream_name="jobs:raw", dedup_set_key="jobs:seen")
        jobs = [
            Job(source="ats", external_id="1", url="https://example.com/1", title="Backend", company="A"),
            Job(source="ats", external_id="2", url="https://example.com/2", title="Data", company="B"),
            Job(source="ats", external_id="3", url="https://example.com/3", title="Cloud", company="C"),
        ]
        with patch.object(producer, "publish", side_effect=[True, False, RuntimeError("redis down")]):
            published, skipped = producer.publish_batch(jobs)

        self.assertEqual(published, 1)
        self.assertEqual(skipped, 1)
        self.assertEqual(producer.last_batch_errors, 1)
        self.assertEqual(producer.total_errors, 1)

    def test_kariyer_jsonld_date_posted_and_graph_normalization(self):
        list_html = """
        <a class="k-ad-card" href="/is-ilani/acme-yazilim-201">
            <span class="k-ad-card-title">Yazılım Mühendisi</span>
            <span class="subtitle">Acme</span>
            <span class="location">İstanbul</span>
        </a>
        <a class="k-ad-card" href="/is-ilani/beta-backend-202">
            <span class="k-ad-card-title">Backend Developer</span>
            <span class="subtitle">Beta</span>
            <span class="location">Ankara</span>
        </a>
        <a class="k-ad-card" href="is-ilani/gamma-python-203">
            <span class="k-ad-card-title">Python Developer</span>
            <span class="subtitle">   </span>
            <span class="location">İzmir</span>
        </a>
        """
        detail_top_level = """
        <div class="job-detail-qualifications">Python, Go ve PostgreSQL ile ölçeklenebilir backend geliştirme deneyimi.</div>
        <script type="application/ld+json">
        {"@context": "https://schema.org", "@type": "JobPosting", "datePosted": "2026-12-10", "validThrough": "2027-01-10"}
        </script>
        """
        detail_graph = """
        <script type="application/ld+json; charset=utf-8">
        {
            "@context": "https://schema.org",
            "@graph": [
                {"@type": "Organization", "name": "Beta"},
                {
                    "@type": ["JobPosting"],
                    "datePosted": "2026-12-09T14:30:00+0300",
                    "validThrough": "2027-01-20",
                    "description": "<p>Go and PostgreSQL microservices.</p>"
                }
            ]
        }
        </script>
        """
        detail_list = """
        <script type="application/ld+json">
        [
            {"@type": "BreadcrumbList"},
            {
                "@type": "https://schema.org/JobPosting",
                "datePosted": "2026-12-08T08:00:00Z",
                "description": "<p>Python backend systems.</p>"
            }
        ]
        </script>
        """
        src = KariyerNetSource({"category_slugs": ["yazilim-muhendisi"]})
        responses = [
            MagicMock(status_code=200, text=list_html),
            MagicMock(status_code=200, text=detail_top_level),
            MagicMock(status_code=200, text=detail_graph),
            MagicMock(status_code=200, text=detail_list),
        ]
        with patch.object(src, "_http_get", side_effect=responses), patch(
            "scraper.sources.kariyer_source.time.sleep"
        ):
            jobs = src.fetch(["yazilim"], "Istanbul, Turkey")

        self.assertEqual(len(jobs), 3)
        self.assertEqual(jobs[0].posted_at, "2026-12-10")
        self.assertIn("ölçeklenebilir backend", jobs[0].description)
        self.assertEqual(jobs[1].posted_at, "2026-12-09T14:30:00+03:00")
        self.assertEqual(jobs[1].description, "Go and PostgreSQL microservices.")
        self.assertEqual(jobs[2].posted_at, "2026-12-08T08:00:00+00:00")
        self.assertEqual(jobs[2].url, "https://www.kariyer.net/is-ilani/gamma-python-203")
        self.assertEqual(jobs[2].company, "Kariyer.net İşveren")

        self.assertEqual(_normalize_date_posted("2026-12-10T10:15:00.123456"), "2026-12-10T10:15:00")
        self.assertEqual(_normalize_date_posted("2026-12-10 10:15:00+03:00"), "2026-12-10T10:15:00+03:00")
        self.assertEqual(_normalize_date_posted("2026-12-10T10:15:00.123Z"), "2026-12-10T10:15:00.123000+00:00")

    def test_kariyer_jsonld_missing_or_malformed_date_posted_safe(self):
        list_html = """
        <a class="k-ad-card" href="/is-ilani/acme-yazilim-301">
            <span class="k-ad-card-title">Yazılım Mühendisi</span>
            <span class="subtitle">Acme</span>
            <span class="location">İstanbul</span>
        </a>
        <a class="k-ad-card" href="/is-ilani/beta-yazilim-302">
            <span class="k-ad-card-title">Backend Developer</span>
            <span class="subtitle">Beta</span>
            <span class="location">İstanbul</span>
        </a>
        <a class="k-ad-card" href="/is-ilani/gamma-yazilim-303">
            <span class="k-ad-card-title">Data Analyst</span>
            <span class="subtitle">Gamma</span>
            <span class="location">İstanbul</span>
        </a>
        """
        # 1) datePosted yok ama validThrough var -> kesinlikle validThrough kullanılmamalı
        detail_only_valid_through = """
        <div class="job-detail-qualifications">Python SQL backend geliştirme ve mikroservis mimarisi tecrübesi.</div>
        <script type="application/ld+json">
        {"@context": "https://schema.org", "@type": "JobPosting", "validThrough": "2027-01-15"}
        </script>
        """
        # 2) Bozuk datePosted değeri
        detail_bad_date = """
        <div class="job-detail-qualifications">PostgreSQL ve Docker bilen yazılım mühendisi aranmaktadır.</div>
        <script type="application/ld+json">
        {"@context": "https://schema.org", "@type": "JobPosting", "datePosted": "not-a-valid-date"}
        </script>
        """
        # 3) Bozuk JSON-LD söz dizimi
        detail_bad_json = """
        <div class="job-detail-qualifications">Veri analizi, SQL ve Python raporlama deneyimi gerekmektedir.</div>
        <script type="application/ld+json">{broken json</script>
        """
        src = KariyerNetSource({"category_slugs": ["yazilim-muhendisi"]})
        responses = [
            MagicMock(status_code=200, text=list_html),
            MagicMock(status_code=200, text=detail_only_valid_through),
            MagicMock(status_code=200, text=detail_bad_date),
            MagicMock(status_code=200, text=detail_bad_json),
        ]
        with patch.object(src, "_http_get", side_effect=responses), patch(
            "scraper.sources.kariyer_source.time.sleep"
        ):
            jobs = src.fetch(["yazilim"], "Istanbul, Turkey")

        self.assertEqual(len(jobs), 3)
        for job in jobs:
            self.assertIsNone(job.posted_at)

        for bad in (None, "", "   ", "NaT", "None", "2026-02-30", "invalid-date", 1733800000, ["2026-12-10"]):
            self.assertIsNone(_normalize_date_posted(bad), f"expected None for {bad!r}")


if __name__ == "__main__":
    unittest.main()
