# System Architecture

`job-hunter` is a distributed, event-driven job aggregation, filtering, scoring, and career-ops pipeline built with **Go 1.25+**, **Python 3.11+**, **Redis 7 Streams**, and **PostgreSQL 16**. It decouples network-bound multi-source scraping from low-latency deterministic filtering, fault-tolerant LLM evaluation, and interactive triage.

---

## High-Level Data Flow

```mermaid
flowchart TD
    subgraph S1["1. Multi-Source Ingestion Layer (Python 3.11)"]
        A1["Global Job Boards (JobSpy: LinkedIn & Indeed)"]
        A2["Tech Hub Feeds (Arbeitnow)"]
        A3["Direct Company ATS (Greenhouse, Lever, Ashby & SmartRecruiters)"]
        A4["Regional Tech Portals (Kariyer.net, Techcareer, Coderspace)"]
        A5["Atomic Redis Dedup (URL 30d + Content Hash 14d)"]
    end

    subgraph S2["2. Event Broker (Redis 7 Streams)"]
        B["jobs:raw"]
        E["jobs:filtered"]
        F_DLQ["jobs:failed (DLQ)"]
    end

    subgraph S3["3. Go Orchestrator & AI Engine (Go 1.25)"]
        C["Stream Consumer Group"]
        D["Tier-1 CheapFilter (Title, Stack, Seniority & Language Gate)"]
        W["Concurrent Worker Pool (XAUTOCLAIM + Twin-Skip Cache)"]
        G["Tier-2 Multi-Key AI Router (Gemini + Groq Sticky Failover)"]
        FB["Kanban Feedback Loop (Preference Calibration)"]
        T["Sanitized CV Tailor, STAR Prep & Cold Outreach Engine"]
    end

    subgraph S4["4. Storage, Delivery & Observability"]
        H[("PostgreSQL 16 + 14d Auto-Retention")]
        I1["Telegram Instant Alert (Top Matches)"]
        I2["Telegram 20:00 Evening Digest"]
        I3["Queue & DLQ Health Monitor"]
        J["Web Dashboard & Kanban CRM (:8080)"]
        K["Prometheus (:9091) & Grafana (:3000)"]
    end

    A1 & A2 & A3 & A4 --> A5 -->|XADD| B
    B -->|XREADGROUP| C --> D
    D -->|Passed| E
    E -->|XREADGROUP| W
    W <--> G
    FB -.->|Injects Applied/Skipped Profile| G
    W -->|Transient 429/503 Backoff or DLQ| F_DLQ
    W -->|Upsert| H
    H --> I1 & I2 & J
    J <-->|REST API| T
    I3 -.->|Monitors Lag > 200| E & F_DLQ
    W -.-> K
```

---

## Pipeline Stages & Core Subsystems

### 1. Multi-Source Ingestion & Atomic Deduplication (`scraper/`)
* **Polymorphic Source Adapters (`scraper/sources/`)**: Every source implements `BaseSource.fetch(keywords, location) -> list[Job]`, isolating board-specific parsing and partial network failures so a single broken upstream never halts a batch.
* **Cross-Platform Atomic Deduplication (`scraper/publisher/redis_producer.py`)**: Before publishing to `jobs:raw`, the producer checks both a **posting revision hash (`30d TTL`)** and a normalized **`company + title + city + full normalized description` content hash (`14d TTL`, computed before description truncation; falls back to posting identity when description is empty)** via atomic Redis `SET NX EX`. Identical roles syndicated across LinkedIn, Indeed, and direct company ATS boards enter the stream only once.

### 2. Event Broker & Consumer Groups (Redis 7 Streams)
* **`jobs:raw` → `jobs:filtered` → `jobs:failed` (DLQ)**:
  * Raw postings land in `jobs:raw` and are read via `XREADGROUP` by the Go stream consumer.
  * Listings passing deterministic pre-filtering are promoted to `jobs:filtered` for asynchronous AI scoring.
  * Concurrent Go workers process `jobs:filtered` with `XAUTOCLAIM` recovery so crashed or stalled consumers never drop in-flight jobs. Unrecoverable payloads or exhausted retries are routed to `jobs:failed` (Dead-Letter Queue) with error metadata.

### 3. Dual-Stage Filtering (`internal/filter/` & `internal/worker/`)
* **Tier 1 — Deterministic `CheapFilter` (Go)**:
  * Rejects listings that fail the configured rules before they reach the scoring model. The rejection rate varies by source and search terms.
  * **Role & Seniority Gatekeeper**: Enforces configurable `blacklist_keywords`, drops mismatched seniority requirements (e.g., `4+ years` for entry-level profiles while ignoring company-age phrases like *"Over 20 years of industry experience"*), and blocks non-engineering corporate noise.
  * **Language Gatekeeper**: Uses stop-word ratio heuristics and explicit proficiency regexes (e.g., `Deutsch C1`, `vloeiend Nederlands`) to filter out postings requiring fluency in unspoken languages while preserving English-friendly bilingual listings.
* **Low-Score Twin Suppression**: Workers skip redundant LLM calls when the exact `company + title` pair (such as multi-city duplicates) already scored `< 5.0` within the past 30 days.

### 4. Multi-Key Sticky AI Failover & Explainable Scoring (`internal/analyzer/`)
* **Sticky Cursor Pool (`client.go`)**: Rotates across comma-separated **Google Gemini** (`gemini-flash`, `gemini-flash-lite`) and **Groq / OpenAI-compatible** (`openai/gpt-oss-120b`, `qwen/qwen3.8-27b`, plus optional OpenRouter `llama-3.3-70b-instruct:free`) API keys. On HTTP `413` (payload/TPM cap), `429` (rate limit), or `503` (overload), an atomic cursor immediately advances to the next healthy key (`413` skips that endpoint for the current call without wasting retry backoff). If all keys are temporarily saturated, messages stay safely in Redis pending state with exponential backoff.
* **Structured Chain-of-Thought Rubric (`gemini.go`, `prompt.go`)**:
  * Evaluates objective sub-scores first (`score_breakdown`: `tech_fit` `0–5.0`, `seniority_fit` `0–2.5`, `domain_fit` `0–1.5`, `location_fit` `0–1.0`) before deriving the final `match_score` (`0.0–10.0`), `skill_overlap`, `missing_skills`, `red_flags`, and explainable `reasoning`.
  * After eligibility checks, scores of 7 or more receive an `apply` recommendation, scores from 5 to under 7 receive `watch`, and lower scores receive `skip`. These recommendations leave the application status under user control.
* **Self-Calibrating Kanban Feedback Loop**: Queries historical `applied / interview / offer` vs. `skipped / rejected` triage actions from PostgreSQL and injects a compact preference summary into subsequent scoring prompts.

### 5. Human-Guarded CV Tailor, STAR Prep & Cold Outreach (`internal/analyzer/`)
* **Deterministic Hallucination Sanitizer (`tailor.go`)**:
  * Runs a pre-generation `fit_strategy` Chain-of-Thought check before drafting concise 3-paragraph cover letters (130–170 words) and high-impact CV bullets (≤ 22 words) strictly in first-person English, grounded in verified candidate experience and projects from `config.local.yaml` / `config.yaml`.
  * Enforces both a positive `ownedSkills` allowlist (`buildOwnedSkillsAllowlist`) and `unowned_tech` denylist: strips unverified tools from `skills_highlight`, marks skill gaps in `ats_keywords` with `⚠ (gap — do not claim on CV)`, and triggers a **"Manual Review Required"** UI warning if any unowned technology appears in free text.
* **Interview Prep Engine (`interview.go`)**: Produces 3 role-specific technical questions (with *Why They Ask* + *Answer Strategy*), 2 behavioral STAR stories mapped to real candidate projects, and 2 questions to ask the interviewer. Cached drafts carry a warning when the input version cannot be verified against the current profile and listing.
* **AI Cold Outreach Kit (`outreach.go`)**: Generates target-persona hooks, a deterministically clamped `≤ 300`-char LinkedIn connection note, cold email / DM copy, and follow-up templates with the same `unowned_tech` review guard.

### 6. Storage, Hardened Local API & Observability
* **PostgreSQL 16 (`internal/store/`)**: Stores normalized jobs, JSONB `score_breakdown`, Kanban status, tailored assets, and cold outreach kits, paired with an automated 14-day retention cleaner for stale untriaged low-score rows.
* **Web Dashboard & Hardened Local API (`internal/api/`, `web/`)**:
  * Single-page Tailwind CSS dashboard and drag-and-drop Kanban CRM served on `127.0.0.1:8080`.
  * Supports a safe **`--dashboard-only`** mode (`./bin/orchestrator --dashboard-only`) that connects only to PostgreSQL and serves the UI with AI draft generation, Redis consumer, workers, retention cleaner, and Telegram scheduler disabled.
  * Protected against DNS rebinding, cross-origin mutations, oversized request bodies, and duplicate concurrent LLM calls via per-job `singleflight`-style locking.
* **Sleep-Resilient Schedulers, Telegram Delivery & Health Monitor (`internal/notifier/`, `internal/intelligence/`)**:
  * Driven by a 1-minute wall-clock ticker with Redis idempotency keys (`scheduler.go`) so scheduled jobs survive laptop sleep/wake cycles cleanly.
  * Instant push alerts for top matches (`≥ threshold`), a calm **20:00 Evening Digest** summarizing the top 5 unnotified `6.8–7.9` matches of the day, and a **Monday 09:00 Weekly Market Report**.
  * Autonomous queue health monitor alerts when `jobs:filtered` lag exceeds `200` or when new entries land in `jobs:failed`.
* **Metrics (`internal/metrics/`)**: Exposes throughput, filter drop ratios, LLM latency, failover rotations, and queue depth on `:9091` for **Prometheus** (`:9090`) and **Grafana** (`:3000`).

---

## Repository Layout

```text
├── cmd/orchestrator/           # Go entrypoint (--dashboard-only mode, stream consumers, worker pool, HTTP server, schedulers)
├── internal/
│   ├── analyzer/               # Multi-key sticky AI client, scoring rubric, CV Tailor, STAR Prep & Cold Outreach
│   ├── api/                    # REST API handlers, repository layer, posting.go availability checks & localhost security middleware
│   ├── config/                 # YAML + .env loader with template profile safety check
│   ├── consumer/               # Redis Streams consumer group reader (jobs:raw -> jobs:filtered)
│   ├── filter/                 # Tier-1 CheapFilter + deadline.go, eligibility.go, seniority, stack & language signal detectors
│   ├── intelligence/           # Sleep-resilient scheduler, Mon 09:00 report, 20:00 Digest & DLQ Health Monitor
│   ├── metrics/                # Prometheus counters, histograms, and gauges (:9091)
│   ├── notifier/               # Optional Telegram HTML notification client
│   ├── store/                  # PostgreSQL 16 persistence, SQL migrations (incl. 006_posting_availability.sql) & 14d retention cleaner
│   └── worker/                 # Concurrent worker pool with XAUTOCLAIM & retry/DLQ processor
├── scraper/
│   ├── models/                 # Normalized Job schema with URL & content hashing
│   ├── publisher/              # Atomic Redis Streams producer with TTL deduplication
│   ├── sources/                # Pluggable adapters (JobSpy, Greenhouse, Lever, Ashby, SmartRecruiters, Arbeitnow, regional boards)
│   └── tests/                  # Python scraper & filter unit tests
├── tests/
│   └── ui.test.cjs             # Node.js UI unit tests (no browser or network required)
├── web/                        # Tailwind CSS single-page dashboard & drag-and-drop Kanban CRM
├── config.yaml                 # Candidate CV template, source toggles & scoring thresholds
└── docker-compose.yml          # Local PostgreSQL 16, Redis 7, Prometheus & Grafana stack
```
