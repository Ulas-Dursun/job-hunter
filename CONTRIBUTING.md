# Contributing to job-hunter

Thanks for your interest in improving `job-hunter`! Contributions to scraper adapters, deterministic pre-filtering, LLM provider support, and the Kanban UI are very welcome.

---

## Development Prerequisites

* **Go 1.25+**
* **Python 3.11+**
* **Docker & Docker Compose** (for local PostgreSQL 16 and Redis 7 Streams)

---

## Local Setup

1. Fork and clone the repository:
   ```bash
   git clone https://github.com/<your-username>/job-hunter.git
   cd job-hunter
   cp .env.example .env
   cp config.yaml config.local.yaml
   ```
2. Keep personal data and credentials strictly in `config.local.yaml` and `.env` (both are git-ignored). **Never commit real API keys, tokens, or personal CV profiles to `config.yaml`.**
3. Start Redis and PostgreSQL:
   ```bash
   docker compose up -d postgres redis
   ```
4. Set up the Python virtual environment:
   ```bash
   python -m venv .venv
   # macOS / Linux:
   source .venv/bin/activate
   # Windows PowerShell:
   # .\.venv\Scripts\Activate.ps1
   pip install -r scraper/requirements.txt
   ```

---

## Running Tests & Checks

CI runs Go, Python, and UI test suites on every push and pull request (`.github/workflows/ci.yml`). Please verify all three locally before opening a PR:

```bash
# Go build, vet, and race-enabled unit tests
go build ./...
go vet ./...
go test -race -count=1 ./...

# Python scraper & filter unit tests
python -m unittest discover -s scraper/tests -t . -v

# Frontend UI unit tests (no browser or network required)
node --test tests/ui.test.cjs
```

---

## Adding a New Job Source

All scrapers live in `scraper/sources/` and inherit from `BaseSource` (`scraper/sources/base.py`):

1. Subclass `BaseSource` and implement `fetch(self, keywords: list[str], location: str) -> list[Job]`.
2. Respect `max_age_days`, polite timeouts, and rate limits.
3. Fail gracefully: log partial upstream errors and return an empty list `[]` on total failure—never crash the batch runner.
4. Register the new source behind a `sources.<your_source>.enabled` toggle in `config.yaml` (defaulting to `false` if it requires region-specific setup or custom tokens) and add unit tests under `scraper/tests/`.

---

## Pull Request Checklist

- [ ] Focused, single-purpose diff with clear commit/PR description.
- [ ] `go vet ./...` and `go test -race -count=1 ./...` pass.
- [ ] `python -m unittest discover -s scraper/tests -t .` passes.
- [ ] `node --test tests/ui.test.cjs` passes.
- [ ] No secrets, personal CV details, or local environment artifacts committed.
- [ ] Documentation (`README.md` or `docs/ARCHITECTURE.md`) updated if behavior or configuration keys changed.
