import json
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from scraper.main import run_cycle


class SourceStatusTests(unittest.TestCase):
    def test_normal_empty_and_partial_failure(self):
        def stream(on_batch, **_):
            on_batch(["private"])
            raise ValueError("private")

        sources = [
            SimpleNamespace(name="ats", fetch=lambda **kw: [1, 2]),
            SimpleNamespace(name="jobspy", fetch=stream),
            SimpleNamespace(name="coderspace", fetch=lambda **kw: []),
        ]
        producer = SimpleNamespace(publish_batch=lambda batch: (int(bool(batch)), max(0, len(batch)-1)))
        with tempfile.TemporaryDirectory() as tmp, self.assertLogs("scraper", level="ERROR"):
            path = Path(tmp)
            self.assertEqual(run_cycle({"sources": {}}, sources, producer, status_dir=path), (2, 1))
            for name, status, queued, fetched in [
                ("ats", "completed", 1, 2), ("jobspy", "failed", 1, 1), ("coderspace", "empty", 0, 0)
            ]:
                payload = json.loads((path / f"{name}.json").read_text())
                self.assertNotIn("private", str(payload))
                self.assertTrue(payload.pop("at").endswith("Z"))
                self.assertEqual(payload, {"status": status, "queued": queued, "fetched": fetched})

    def test_telemetry_optional_and_nonfatal(self):
        producer = SimpleNamespace(publish_batch=lambda batch: (1, 0), last_batch_errors=1)
        sources = [SimpleNamespace(name="ats", fetch=lambda **kw: [1, 2])]
        with patch("scraper.main._record_status") as record:
            run_cycle({"sources": {}}, sources, producer)
            record.assert_not_called()
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp)
            run_cycle({"sources": {}}, sources, producer, status_dir=path)
            self.assertEqual(json.loads((path / "ats.json").read_text())["status"], "failed")
            with self.assertLogs("scraper", level="WARNING"):
                self.assertEqual(run_cycle({"sources": {}}, sources, producer, status_dir=path / "ats.json"), (1, 0))
