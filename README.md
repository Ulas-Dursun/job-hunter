# job-hunter

> A self-hosted job tracker for early-career engineers. Filter listings against your CV, review ranked matches and track applications in one place.

[![XERJ Corpus Hub contributor](https://hub.xerj.org/contributors/Ulas-Dursun/badge.svg)](https://hub.xerj.org/contributors/Ulas-Dursun)
[![Release](https://img.shields.io/github/v/tag/Ulas-Dursun/job-hunter?label=release&color=00b4d8)](https://github.com/Ulas-Dursun/job-hunter/tags)
[![CI](https://github.com/Ulas-Dursun/job-hunter/actions/workflows/ci.yml/badge.svg)](https://github.com/Ulas-Dursun/job-hunter/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.25+-00ADD8?style=flat&logo=go)](https://go.dev)
[![Python Version](https://img.shields.io/badge/Python-3.11+-3776AB?style=flat&logo=python)](https://www.python.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

[XERJ Corpus Hub profile](https://hub.xerj.org/contributors/Ulas-Dursun) · [Commit 48b79a8](https://github.com/Ulas-Dursun/job-hunter/commit/48b79a8228080936c49fd2683ea06861c27bc255) revised the writing prompts for CV tailoring and added interview preparation to the dashboard.

![job-hunter pipeline and match card demo](./docs/assets/demo.svg)

## Why job-hunter?

* **Collect listings across boards.** Search LinkedIn, Indeed, company ATS feeds and regional portals. The scraper uses both posting identity and content to detect duplicates.
* **Filter before scoring.** The Go pre-filter checks seniority, technology and language requirements before calling an LLM.
* **Review fit against your YAML CV.** Inspect score components, missing skills and risk flags. Generate role-specific CV suggestions, interview prep and outreach drafts for review.
* **Track applications.** Move jobs through the local Kanban board on port 8080 and optionally receive Telegram alerts or an evening digest. Only skips marked `role` count as negative feedback for scoring.

---

## Quick Start

**Prerequisites:** [Docker & Docker Compose](https://www.docker.com/), [Go 1.25+](https://go.dev/dl/), [Python 3.11+](https://www.python.org/downloads/), and a free [Google Gemini](https://aistudio.google.com/) or [Groq](https://console.groq.com/) API key.

### 1. Clone & configure your profile

```bash
git clone https://github.com/Ulas-Dursun/job-hunter.git
cd job-hunter
cp .env.example .env
cp config.yaml config.local.yaml
```

* **Configure the provider in `.env`.** For Gemini, set `AI_PROVIDER` to `gemini` and fill in `GEMINI_API_KEY`. For Groq, use `groq` and `GROQ_API_KEY`. Separate multiple keys with commas for failover. Set `TELEGRAM_BOT_TOKEN` and `TELEGRAM_CHAT_ID` only if you want alerts.
* **Edit `config.local.yaml`:** Replace the template `"Your Name"` profile with your real skills, experience, target roles, and preferred locations. Both Go and Python automatically load `config.local.yaml` while keeping it git-ignored.

### 2. Start infrastructure

```bash
docker compose up -d
```

Starts PostgreSQL 16 (`:5433`), Redis 7 Streams (`:6379`), Prometheus (`:9090`), and Grafana (`:3000`). SQL migrations run automatically on first boot.

### 3. Install Python scraper dependencies

```bash
python -m venv .venv
source .venv/bin/activate        # Windows PowerShell: .\.venv\Scripts\Activate.ps1
pip install -r scraper/requirements.txt
```

### 4. Run the pipeline

Launch everything (infrastructure check + Go orchestrator + one-shot scrape pass) with the platform helper script:

```bash
# macOS / Linux (add --restart to rebuild & restart the orchestrator)
bash run_mac.sh
```

```powershell
# Windows PowerShell
.\run_batch.ps1
```

Or run the Go orchestrator and Python scraper in separate terminals:

```bash
# Terminal 1 — Go orchestrator, AI worker pool & Web UI (http://localhost:8080)
go run ./cmd/orchestrator

# Terminal 2 — Single scrape pass (optional filter: --sources ats,arbeitnow)
python -m scraper.main --once

# Optional — Safe read/triage-only UI mode (PostgreSQL + dashboard only; no AI calls, Redis, workers, retention, or scheduler)
./bin/orchestrator --dashboard-only
```

Open **http://localhost:8080** to browse ranked matches, drag cards across your Kanban board, generate sanitized CV bullets, spin up STAR interview prep, or draft cold outreach kits.

---

## Architecture

1. **Python ingestion (`scraper/`)** checks two Redis keys before publishing to `jobs:raw`. The first identifies a posting revision (30 days by default). The second identifies matching content across boards (14 days).
2. **Go `CheapFilter` (`internal/filter/`)** consumes `jobs:raw` and deterministically drops seniority, stack, and language mismatches, forwarding viable candidates to `jobs:filtered`.
3. **Go workers (`internal/worker/`, `internal/analyzer/`)** score eligible jobs using Gemini or Groq, incorporate application history and store results in PostgreSQL. Workers use `XAUTOCLAIM` to recover pending work.
4. **Delivery & Observability (`internal/api/`, `web/`, `internal/notifier/`)** serves the hardened localhost Kanban UI on `:8080`, dispatches optional Telegram alerts/digests, and exports Prometheus metrics on `:9091`.

Full system diagram, failure recovery, and directory reference: **[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)**.

### How to review the results

- **Daily shortlist.** Review up to ten new jobs with an `apply` recommendation and no detected eligibility barrier. European matches come first. Within each region, confirmed openings precede unverified listings. Expand similar postings to compare sources for the same company, role and location. Check availability before applying.
- **Follow-up.** Use the seven-day deadline and due follow-up lists separately. A closed posting can still have an active application. Opening a job or moving its card to Interview does not generate AI content.
- **Manual entries.** Save a title, company and HTTPS link with `POST /api/jobs`. This leaves the job unscored and uses no model quota.
- **Availability.** Request a check for supported Greenhouse, Lever and SmartRecruiters links. An open result expires after 72 hours. If the status is unknown, visit the employer’s page before confirming that applications are still open.
- **Missing listings.** Check the latest attempt for each source in the dashboard or at `GET /api/source-status`. An empty board can also mean a scrape failed.
- **Similar roles.** Two jobs at the same company with the same title and city can have different requirements. The [scraper](scraper/models/job.py) fingerprints those fields together with the full normalized description before shortening it. Without a description it falls back to the posting identity. Changes to an existing posting can trigger a new assessment while preserving [application history](internal/store/job_store.go).
- **High scores.** Read the eligibility flags before applying. The [API](internal/api/application_policy.go) checks requirements again for new jobs, so a high model score alone does not determine the recommendation.
- **Application text.** Check suggested metrics against your own records. The dashboard flags some employers that require original wording. Always check the posting for restrictions before using a draft.

---

## Pluggable Sources & Responsible Scraping

All ingestion adapters live under `scraper/sources/` and can be toggled or tuned independently in `config.local.yaml`:

| Source Adapter | Coverage | Dedup & Polling |
| :--- | :--- | :--- |
| **Direct Company ATS** (`ats_source.py`) | Public JSON board feeds for **Greenhouse**, **Lever**, **Ashby**, and **SmartRecruiters** (add or remove company slugs under `sources.ats`) | Shared revision and content checks on each scheduled or single run |
| **Global Job Boards** (`jobspy_source.py`) | Multi-country keyword & city search across **LinkedIn** and **Indeed** (`max_age_days: 3`, primary + secondary role queries) | Conservative `poll_interval_minutes: 240` default + cross-board Redis deduplication before publishing to `jobs:raw` |
| **EU & Regional Tech Portals** (`arbeitnow`, `kariyer_net`, `techcareer`, `coderspace`, `eurocontrol`) | European remote/relocation feeds (**Arbeitnow**), Turkish engineering hubs, and optional **EUROCONTROL** portal | Independent `enabled: true/false` toggles per source with isolated adapter error boundaries |

> **Responsible Scraping Note:** Keep polling intervals conservative (default `poll_interval_minutes: 240`), narrow your `keywords` and `locations` to roles you genuinely target, rely on built-in Redis deduplication to avoid processing the same listing twice, and always respect each platform's terms of service and `robots.txt`.

---

## Contributing

Contributions—especially new `BaseSource` board adapters, filter heuristics, and LLM providers—are welcome! Run `go test -race -count=1 ./...`, `python -m unittest discover -s scraper/tests -t .` and `node --test tests/ui.test.cjs` before submitting a PR. See **[CONTRIBUTING.md](CONTRIBUTING.md)** for setup and adapter guidelines.

### Isolated integration tests

With `initdb`, `pg_ctl` and `redis-server` on your PATH, run the following as a non-root user. Both fixtures use temporary directories and Unix sockets with TCP disabled. These `-tags integration` tests are local-only (not run in GitHub Actions CI) and do not need the application stack or provider keys.

```sh
TMPDIR=/tmp go test -tags integration -race -count=1 -run '^TestIsolated' ./internal/api ./internal/consumer
```

## License

Distributed under the MIT License. See **[LICENSE](LICENSE)** for details.

---

## Support & Sponsorship

If `job-hunter` saves you hours of manual job-board triage or serves as a reference architecture for your own Go + Python event-driven systems:

* **Star this repository** on GitHub to help more engineers discover it
* **[Buy Me a Coffee](https://buymeacoffee.com/ulasdursun)** or **[Sponsor on GitHub](https://github.com/sponsors/Ulas-Dursun)** to support ongoing maintenance

Developed by **[Ulaş Dursun](https://github.com/Ulas-Dursun)**
