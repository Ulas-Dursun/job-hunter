# job-hunter

> Your CV in, ranked job matches out. Self-hosted AI job scout that filters 70%+ of noise before it reaches you.

[![XERJ Corpus Hub contributor](https://hub.xerj.org/contributors/Ulas-Dursun/badge.svg)](https://hub.xerj.org/contributors/Ulas-Dursun)
[![CI](https://github.com/Ulas-Dursun/job-hunter/actions/workflows/ci.yml/badge.svg)](https://github.com/Ulas-Dursun/job-hunter/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/badge/Go-1.25+-00ADD8?style=flat&logo=go)](https://go.dev)
[![Python Version](https://img.shields.io/badge/Python-3.11+-3776AB?style=flat&logo=python)](https://www.python.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

> **Open-Source Ecosystem Recognition — [XERJ Corpus Hub](https://hub.xerj.org/contributors/Ulas-Dursun):** Indexed as a verified open-source contribution for dual-stage deterministic filtering, multi-key sticky AI failover, and hallucination-guarded ATS tailoring.

<!-- Drop 15s Kanban / Telegram alert GIF at docs/assets/demo.gif -->

```text
┌──────────────────────────────────────────────────────────────────────────────┐
│ 🔥 [9.2/10 MATCH]  Senior Backend Engineer (Go)                              │
│ 🏢 Grafana Labs  •  📍 Remote (EU)  •  🔌 Source: Greenhouse ATS             │
├──────────────────────────────────────────────────────────────────────────────┤
│ Why it matched : Strong overlap on high-concurrency Go microservices, Redis  │
│                  Streams, PostgreSQL, and Prometheus observability.          │
│ Matched skills : ✓ Go  • ✓ Redis  • ✓ PostgreSQL  • ✓ Docker  • ✓ Prometheus │
│ Missing skills : ⚡ Kubernetes (flagged as gap — never hallucinated on CV)    │
│ Breakdown      : Tech 4.7/5.0 · Seniority 2.2/2.5 · Domain 1.3/1.5 · Loc 1.0 │
│ Direct link    : https://boards.greenhouse.io/grafanalabs/jobs/...           │
│ Actions        : [📨 Applied]  [✨ Tailor CV]  [🎯 STAR Prep]  [✉️ Outreach]  │
└──────────────────────────────────────────────────────────────────────────────┘
```

## Why job-hunter?

* **Harvests & deduplicates across boards:** Pulls listings from LinkedIn, Indeed, direct company ATS feeds (Greenhouse, Lever, Ashby, SmartRecruiters), and tech portals, collapsing cross-posted duplicates via atomic Redis URL + content hashing.
* **Cuts 70%+ of noise at zero token cost:** A microsecond Go pre-filter (`CheapFilter`) drops mismatched seniority, blacklisted stacks, and unspoken-language requirements *before* spending a single LLM token.
* **Scores & explains fit against your YAML CV:** Evaluates surviving roles with multi-key Gemini / Groq sticky failover, generates hallucination-guarded CV bullets (explicitly flagging missing skills instead of inventing them), and drafts role-specific STAR interview prep & cold outreach kits.
* **Built-in Kanban CRM & calm alerts:** Routes every scored role to a local drag-and-drop web dashboard (`:8080`) and optional Telegram alerts (instant push for top matches + a single evening digest), feeding your `Applied` / `Skipped` decisions back into future scoring.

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

* **Add your API key in `.env`:** Comma-separated keys enable automatic sticky failover on rate limits (`429`/`503`). `TELEGRAM_BOT_TOKEN` and `TELEGRAM_CHAT_ID` are optional:
  ```env
  AI_PROVIDER=gemini
  GEMINI_API_KEY=your_primary_key,your_backup_key
  GROQ_API_KEY=your_groq_key_1,your_groq_key_2
  # Optional: TELEGRAM_BOT_TOKEN=... and TELEGRAM_CHAT_ID=...
  ```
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
```

Open **http://localhost:8080** to browse ranked matches, drag cards across your Kanban board, generate sanitized CV bullets, spin up STAR interview prep, or draft cold outreach kits.

---

## Architecture

1. **Python Ingestion (`scraper/`)** fetches listings from enabled adapters, deduplicates URLs (30d TTL) and normalized `company + title + city` hashes (14d TTL) in Redis, and publishes new jobs to the `jobs:raw` Redis Stream.
2. **Go `CheapFilter` (`internal/filter/`)** consumes `jobs:raw` and deterministically drops seniority, stack, and language mismatches in microseconds, forwarding viable candidates to `jobs:filtered`.
3. **Concurrent AI Worker Pool (`internal/worker/`, `internal/analyzer/`)** claims jobs via `XAUTOCLAIM`, scores fit with Chain-of-Thought sub-scores over a sticky multi-key Gemini/Groq pool, calibrates against Kanban history, and persists results to PostgreSQL 16.
4. **Delivery & Observability (`internal/api/`, `web/`, `internal/notifier/`)** serves the hardened localhost Kanban UI on `:8080`, dispatches optional Telegram alerts/digests, and exports Prometheus metrics on `:9091`.

Full system diagram, failure recovery, and directory reference: **[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)**.

---

## Pluggable Sources & Responsible Scraping

All ingestion adapters live under `scraper/sources/` and can be toggled or tuned independently in `config.local.yaml`:

* **Direct Company ATS Feeds:** Public JSON board endpoints for **Greenhouse**, **Lever**, **Ashby**, and **SmartRecruiters**—add or remove any company slug under `sources.ats`.
* **Global & Regional Boards:** Multi-country search via **JobSpy** (LinkedIn / Indeed), **Arbeitnow**, and optional regional tech portals (`kariyer_net`, `techcareer`, `coderspace`, `eurocontrol`).

> **Responsible Scraping Note:** Keep polling intervals conservative (default `poll_interval_minutes: 240`), narrow your `keywords` and `locations` to roles you genuinely target, rely on built-in Redis deduplication to avoid repeat fetches, and always respect each platform's terms of service and `robots.txt`.

---

## Contributing

Contributions—especially new `BaseSource` board adapters, filter heuristics, and LLM providers—are welcome! Run `go test -race -count=1 ./...` and `python -m unittest discover -s scraper/tests -t .` before submitting a PR. See **[CONTRIBUTING.md](CONTRIBUTING.md)** for setup and adapter guidelines.

## License

Distributed under the MIT License. See **[LICENSE](LICENSE)** for details.

---

## Support & Sponsorship

If `job-hunter` saves you hours of manual job-board triage or serves as a reference architecture for your own Go + Python event-driven systems:

* **Star this repository** on GitHub to help more engineers discover it
* **[Buy Me a Coffee](https://buymeacoffee.com/ulasdursun)** or **[Sponsor on GitHub](https://github.com/sponsors/Ulas-Dursun)** to support ongoing maintenance

Developed by **[Ulaş Dursun](https://github.com/Ulas-Dursun)**
