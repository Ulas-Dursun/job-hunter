"""
Scraper Service — Multi-Source Ingestion Entry Point.

Aktif kaynakları (JobSpy, ATS, Arbeitnow, Kariyer.net, Techcareer, Coderspace, Eurocontrol)
okur ve Redis Streams (jobs:raw) kuyruğuna atomik tekilleştirme ile yazar.
"""

import argparse
import inspect
import json
import logging
import tempfile
from datetime import datetime, timezone
from pathlib import Path
import time

import redis
from dotenv import load_dotenv

from scraper.config import load_config, get_redis_url
from scraper.publisher.redis_producer import RedisProducer
from scraper.sources.jobspy_source import JobSpySource
from scraper.sources.ats_source import ATSSource
from scraper.sources.eurocontrol_source import EurocontrolSource
from scraper.sources.techcareer_source import TechcareerSource
from scraper.sources.coderspace_source import CoderspaceSource
from scraper.sources.kariyer_source import KariyerNetSource
from scraper.sources.arbeitnow_source import ArbeitnowSource

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s [%(levelname)s] %(name)s: %(message)s",
    datefmt="%Y-%m-%d %H:%M:%S",
)
logger = logging.getLogger("scraper")


def filter_sources_by_arg(sources: list, sources_arg: str) -> list:
    """--sources CLI argümanına göre aktif kaynakları orijinal sırasını koruyarak filtreler."""
    if not sources_arg or not sources_arg.strip():
        return sources
    selected = {s.strip().lower() for s in sources_arg.split(",") if s.strip()}
    return [source for source in sources if source.name.lower() in selected]


def _record_status(directory: Path, name: str, fetched: int, queued: int, failed: bool,
                   attempted: int = 0, errors: int = 0) -> None:
    """Kaynak başına son deneme. Boş liste alt servislerin sağlıklı olduğunu göstermez."""
    if name not in {"ats", "jobspy", "eurocontrol", "arbeitnow", "techcareer", "coderspace", "kariyer_net"}:
        return
    record = {
        "at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "status": "failed" if failed else "completed" if fetched else "empty",
        "queued": queued,
        "fetched": fetched,
    }
    if attempted:
        record.update(attempted=attempted, errors=errors)
        if errors and not failed:
            record["status"] = "failed" if errors == attempted and not fetched else "partial"
    tmp = None
    try:
        directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        with tempfile.NamedTemporaryFile(mode="w", dir=directory, delete=False) as file:
            tmp = Path(file.name)
            json.dump(record, file)
        tmp.replace(directory / f"{name}.json")
    except OSError:
        logger.warning("could not save source status for %s", name)
        if tmp:
            try:
                tmp.unlink(missing_ok=True)
            except OSError:
                pass


def run_cycle(cfg: dict, sources: list, producer: RedisProducer, *, status_dir: Path | None = None) -> tuple[int, int]:
    """Tek bir tarama döngüsü yürütür ve (yayınlanan, atlanan) sayılarını döner."""
    total_published = 0
    total_skipped = 0

    for source in sources:
        source_cfg = cfg["sources"].get(source.name, {})
        published = skipped = fetched = 0
        failed = False
        try:
            supports_on_batch = isinstance(source, JobSpySource) or (
                "on_batch" in inspect.signature(source.fetch).parameters
            )
            if supports_on_batch:

                def _on_batch(batch: list) -> None:
                    nonlocal published, skipped, fetched, failed
                    fetched += len(batch)
                    try:
                        pub, skip = producer.publish_batch(batch)
                        published += pub
                        skipped += skip
                        failed |= bool(getattr(producer, "last_batch_errors", 0))
                        logger.info(
                            "jobspy incremental publish  batch=%d  published=%d  skipped=%d",
                            len(batch), pub, skip,
                        )
                    except Exception as exc:
                        failed = True
                        logger.error(
                            "jobspy incremental publish failed  batch=%d  error=%s",
                            len(batch), exc, exc_info=True,
                        )

                jobs = source.fetch(
                    keywords=source_cfg.get("keywords", []),
                    location=source_cfg.get("location", "Brussels, Belgium"),
                    on_batch=_on_batch,
                )
                fetched = max(fetched, len(jobs))
            else:
                jobs = source.fetch(
                    keywords=source_cfg.get("keywords", []),
                    location=source_cfg.get("location", "Brussels, Belgium"),
                )
                fetched = len(jobs)
                published, skipped = producer.publish_batch(jobs)
                failed = bool(getattr(producer, "last_batch_errors", 0))

            logger.info(
                "cycle done  source=%s  fetched=%d  published=%d  skipped=%d",
                source.name, len(jobs), published, skipped,
            )
        except Exception as exc:
            failed = True
            logger.error("source %s failed: %s", source.name, exc, exc_info=True)
        total_published += published
        total_skipped += skipped
        if status_dir is not None:
            _record_status(status_dir, source.name, fetched, published, failed,
                           getattr(source, "attempted", 0), getattr(source, "errors", 0))

    return total_published, total_skipped


def main() -> None:
    parser = argparse.ArgumentParser(description="Job Hunter Scraper Service")
    parser.add_argument(
        "--once",
        action="store_true",
        help="Sonsuz döngü yerine tek bir tarama döngüsü çalıştırıp çıkar (batch modu)",
    )
    parser.add_argument(
        "--sources",
        type=str,
        default="",
        help="Virgülle ayrılmış çalıştırılacak kaynak isimleri, örn: ats,eurocontrol,arbeitnow",
    )
    args = parser.parse_args()

    load_dotenv()

    cfg       = load_config("config.yaml")
    redis_cfg = cfg["redis"]

    logger.info("scraper starting — candidate: %s", cfg["candidate"]["name"])

    # ── Redis bağlantısı ──────────────────────────────────────────────────
    redis_client = redis.from_url(get_redis_url(), decode_responses=True)
    try:
        redis_client.ping()
        logger.info("redis connected")
    except redis.ConnectionError as exc:
        logger.error("redis connection failed: %s", exc)
        raise SystemExit(1)

    # ── Producer ──────────────────────────────────────────────────────────
    producer = RedisProducer(
        client=redis_client,
        stream_name=redis_cfg["stream_raw"],
        dedup_set_key=redis_cfg["dedup_set_key"],
        ttl_days=redis_cfg.get("dedup_ttl_days", 30),
    )

    # ── Sources (Hızlı AB/TR kaynakları önce, ağır JobSpy en sonda) ───────
    sources = []
    if cfg["sources"].get("eurocontrol", {}).get("enabled", False):
        sources.append(EurocontrolSource(cfg["sources"]["eurocontrol"]))
        logger.info("eurocontrol source enabled (official brussels portal)")

    if cfg["sources"].get("ats", {}).get("enabled", False):
        sources.append(ATSSource(cfg["sources"]["ats"]))
        logger.info("ats source enabled (greenhouse + smartrecruiters)")

    if cfg["sources"].get("arbeitnow", {}).get("enabled", False):
        sources.append(ArbeitnowSource(cfg["sources"]["arbeitnow"]))
        logger.info("arbeitnow source enabled (eu tech jobs)")

    if cfg["sources"].get("techcareer", {}).get("enabled", False):
        sources.append(TechcareerSource(cfg["sources"]["techcareer"]))
        logger.info("techcareer source enabled (techcareer.net)")

    if cfg["sources"].get("coderspace", {}).get("enabled", False):
        sources.append(CoderspaceSource(cfg["sources"]["coderspace"]))
        logger.info("coderspace source enabled (coderspace.io talent programs)")

    if cfg["sources"].get("kariyer_net", {}).get("enabled", False):
        sources.append(KariyerNetSource(cfg["sources"]["kariyer_net"]))
        logger.info("kariyer_net source enabled (kariyer.net nuxt categories)")

    if cfg["sources"].get("jobspy", {}).get("enabled", False):
        sources.append(JobSpySource(cfg["sources"]["jobspy"]))
        logger.info("jobspy source enabled (linkedin + indeed)")

    sources = filter_sources_by_arg(sources, args.sources)
    if args.sources and args.sources.strip() and sources:
        logger.info("filtered sources: %s", [s.name for s in sources])

    if not sources:
        logger.warning("no sources enabled — check config.yaml")

    logger.info("active sources: %d", len(sources))

    # ── Batch Modu (--once) ────────────────────────────────────────────────
    status_dir = Path("tmp") / "source-status"
    if args.once:
        logger.info("─── batch mode (--once) starting ───")
        pub, skip = run_cycle(cfg, sources, producer, status_dir=status_dir)
        logger.info("─── batch mode done  published=%d  skipped=%d ───", pub, skip)
        return

    # ── Sürekli Döngü Modu ────────────────────────────────────────────────
    poll_interval = cfg["sources"].get("jobspy", {}).get("poll_interval_minutes", 240) * 60

    while True:
        logger.info("─── poll cycle starting ───")
        run_cycle(cfg, sources, producer, status_dir=status_dir)
        logger.info("─── poll cycle done, sleeping %d minutes ───", poll_interval // 60)
        time.sleep(poll_interval)


if __name__ == "__main__":
    main()
