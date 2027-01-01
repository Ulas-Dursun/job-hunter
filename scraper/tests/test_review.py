"""İlan arşivinde görülen uç durumlar için ağsız testler."""
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import MagicMock, patch

from scraper.main import run_cycle
from scraper.models.job import Job
from scraper.sources.ats_source import ATSSource
from scraper.sources.jobspy_source import JobSpySource


def response(payload):
    result = MagicMock(status_code=200)
    result.json.return_value = payload
    return result


class ReviewTests(unittest.TestCase):
    def test_cross_board_markdown_and_technology(self):
        a = Job("indeed", "1", "https://a.test", "Robotics Engineer", "RoboService",
                "Berlin, BE, DE", "**Your role**\n------------\n* **Tools:** C++ -- Linux\n1\\-4 years")
        b = Job("linkedin", "2", "https://b.test", "Robotics Engineer", "Roboservice",
                "Berlin, Berlin, Germany", "Your role\n• **Tools**\n: C++ - Linux\n1-4 years")
        self.assertEqual(a.content_hash(), b.content_hash())
        self.assertNotEqual(a.content_hash(normalize_markup=False), b.content_hash(normalize_markup=False))
        b.description = b.description.replace("C++", "C#")
        self.assertNotEqual(a.content_hash(), b.content_hash())
        a.description = b.description
        a.title, b.title = "C++ Developer", "C# Developer"
        self.assertNotEqual(a.content_hash(), b.content_hash())

    def test_deadline_and_own_words_win_in_long_description(self):
        deadline = "Job closing date: 19.10.2026 at 23:59 CEST."
        policy = "Use only your own words."
        text = ("English and French a plus. " * 140 + deadline + "x" * 350 +
                policy + "y" * 4000)
        short = Job._smart_truncate(text)
        self.assertLessEqual(len(short), 4000)
        self.assertIn(deadline, short)
        self.assertIn(policy, short)

    def test_rotation_covers_extra_terms_without_extra_queries(self):
        primary = ["graduate software engineer", "backend engineer", "software engineer",
                   "data engineer", "yazılım mühendisi"]
        extra = ["site reliability engineer", "test automation engineer", "systems engineer"]
        source = JobSpySource({"secondary_keywords_limit": 3, "rotation_keywords": extra})
        seen = set()
        for day in range(10):
            with patch("scraper.sources.jobspy_source.time.time", return_value=day*86400):
                berlin = source._search_terms(primary, "Berlin, Germany")
                self.assertEqual(len(set(berlin)), 3)
                self.assertIn("graduate software engineer", berlin)
                self.assertNotIn("yazılım mühendisi", berlin)
                self.assertEqual(len(source._search_terms(primary, "Brussels")), 4)
                self.assertIn("yazılım mühendisi", source._search_terms(primary, "Istanbul"))
                seen.update(berlin)
        self.assertTrue(set(extra).issubset(seen))

    def test_partial_board_failure_and_lever_requirements(self):
        source = ATSSource({"greenhouse": [{"token": "secret"}],
                            "lever": [{"slug": "getmidas", "name": "Midas"}]})
        lever = response([{
            "id": "1", "text": "New Grad - Engineering", "hostedUrl": "https://example.org/1",
            "categories": {"location": "İstanbul, Turkey"},
            "descriptionPlain": "Build scalable systems.",
            "lists": [{"text": "Requirements", "content": "<li>Python</li>"}],
            "additionalPlain": "Apply by June 1, 2027.",
        }])
        producer = MagicMock(last_batch_errors=0)
        producer.publish_batch.return_value = (1, 0)
        with tempfile.TemporaryDirectory() as d, patch.object(
            source.session, "get", side_effect=[MagicMock(status_code=503), lever]
        ):
            run_cycle({"sources": {}}, [source], producer, status_dir=Path(d))
            record = json.loads((Path(d) / "ats.json").read_text())
        self.assertEqual((record["status"], record["attempted"], record["errors"]), ("partial", 2, 1))
        self.assertNotIn("secret", str(record))
        job = producer.publish_batch.call_args.args[0][0]
        self.assertIn("Python", job.description)
        self.assertIn("Apply by June 1", job.description)

    def test_smartrecruiters_detail_failure_skips_incomplete_scoring(self):
        src = ATSSource({"smartrecruiters": [{"company_id": "test"}]})
        listing = response({"content": [{"id": "1", "name": "Software Engineer",
                                          "location": {"country": "be"}}], "totalFound": 1})
        with patch.object(src.session, "get", side_effect=[listing, MagicMock(status_code=500)]):
            self.assertEqual(src.fetch([], ""), [])
        self.assertEqual((src.attempted, src.errors), (1, 1))

    def test_jobspy_partial_error_and_reset(self):
        src = JobSpySource({})
        with patch("scraper.sources.jobspy_source.time.sleep"), patch(
            "scraper.sources.jobspy_source.scrape_jobs",
            side_effect=[ValueError("network"), None, None, None]
        ):
            src.fetch(["software engineer"], "Brussels")
            self.assertEqual((src.attempted, src.errors), (2, 1))
            src.fetch(["software engineer"], "Brussels")
            self.assertEqual((src.attempted, src.errors), (2, 0))
