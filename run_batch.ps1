# Job Hunter — End-to-End Launcher & Batch Runner (Windows / PowerShell)
# 1) Validates active profile (config.local.yaml / config.yaml)
# 2) Starts/checks PostgreSQL and Redis (Docker)
# 3) Builds and launches Go Orchestrator in the background if not running
# 4) Runs a single Python Scraper pass (--once) across enabled sources

$ErrorActionPreference = "Stop"

Write-Host "══════════════════════════════════════════════════" -ForegroundColor Cyan
Write-Host "  JOB HUNTER — END-TO-END LAUNCHER (Windows)      " -ForegroundColor Cyan
Write-Host "══════════════════════════════════════════════════" -ForegroundColor Cyan

# 0. Template profile / active configuration check
$activeConfig = if (Test-Path ".\config.local.yaml") { ".\config.local.yaml" } else { ".\config.yaml" }
if (-not (Test-Path $activeConfig)) {
    Write-Host "`n[!] ERROR: Configuration file ($activeConfig) not found." -ForegroundColor Red
    exit 1
}
$cfgContent = Get-Content $activeConfig -Raw -ErrorAction Stop
if ($cfgContent -match 'name:\s*["'']?Your Name["'']?') {
    Write-Host "`n[!] ERROR: Default template profile ('Your Name') detected in $activeConfig. Create 'config.local.yaml' with your real CV profile first." -ForegroundColor Red
    Write-Host "    Example: Copy-Item config.yaml config.local.yaml`n" -ForegroundColor Yellow
    exit 1
}

# 1. Infrastructure check (PostgreSQL & Redis)
Write-Host "`n→ [1/3] Starting/checking PostgreSQL and Redis..." -ForegroundColor Cyan
docker compose up -d postgres redis
if ($LASTEXITCODE -ne 0) {
    Write-Host "`n[!] ERROR: Failed to start Docker services (postgres/redis)." -ForegroundColor Red
    exit 1
}

# 2. Go Orchestrator check and background startup
$dashboardUrl = "http://127.0.0.1:8080/api/stats"
$orchestratorRunning = $false

try {
    $resp = Invoke-WebRequest -Uri $dashboardUrl -UseBasicParsing -TimeoutSec 2 -ErrorAction Stop
    if ($resp.StatusCode -eq 200) {
        $orchestratorRunning = $true
    }
} catch {
    $orchestratorRunning = $false
}

if ($orchestratorRunning) {
    Write-Host "`n→ [2/3] Go Orchestrator already active (http://127.0.0.1:8080)" -ForegroundColor Green
} else {
    Write-Host "`n→ [2/3] Building and starting Go Orchestrator in background..." -ForegroundColor Cyan
    if (-not (Test-Path ".\bin")) {
        New-Item -ItemType Directory -Path ".\bin" | Out-Null
    }
    go build -o .\bin\orchestrator.exe .\cmd\orchestrator
    if ($LASTEXITCODE -ne 0) {
        Write-Host "[!] ERROR: Failed to build Go Orchestrator!" -ForegroundColor Red
        exit 1
    }

    Start-Process -FilePath ".\bin\orchestrator.exe" -WorkingDirectory (Get-Location).Path -WindowStyle Minimized

    # Wait up to 15s for port 8080
    $ready = $false
    for ($i = 0; $i -lt 15; $i++) {
        Start-Sleep -Seconds 1
        try {
            $check = Invoke-WebRequest -Uri $dashboardUrl -UseBasicParsing -TimeoutSec 1 -ErrorAction Stop
            if ($check.StatusCode -eq 200) {
                $ready = $true
                break
            }
        } catch {}
    }

    if ($ready) {
        Write-Host "✓ Go Orchestrator started and ready!" -ForegroundColor Green
    } else {
        Write-Host "`n[!] ERROR: Go Orchestrator did not become ready in time. Aborting scraper pass." -ForegroundColor Red
        exit 1
    }
}

# 3. Python Scraper (single batch pass)
Write-Host "`n→ [3/3] Running scraper pass across enabled job sources..." -ForegroundColor Cyan
$env:PYTHONPATH = "."
if (Test-Path ".\.venv\Scripts\python.exe") {
    .\.venv\Scripts\python.exe -m scraper.main --once
} else {
    python -m scraper.main --once
}

if ($LASTEXITCODE -ne 0) {
    Write-Host "`n[!] ERROR: Python Scraper exited with code $LASTEXITCODE." -ForegroundColor Red
    exit $LASTEXITCODE
}

Write-Host "`n✓ Scrape pass complete!" -ForegroundColor Green
Write-Host "  Orchestrator is scoring new listings in the background."
Write-Host "  Dashboard: http://localhost:8080" -ForegroundColor Yellow
Write-Host "══════════════════════════════════════════════════`n" -ForegroundColor Cyan
