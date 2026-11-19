#!/usr/bin/env bash
set -e

cd "$(dirname "$0")"

RESTART_ORCHESTRATOR=0
for arg in "$@"; do
    case "$arg" in
        --restart)
            RESTART_ORCHESTRATOR=1
            ;;
        *)
            echo "[!] Bilinmeyen parametre: $arg"
            echo "Kullanım: bash run_mac.sh [--restart]"
            exit 1
            ;;
    esac
done

echo "══════════════════════════════════════════════════"
echo "  JOB HUNTER — MACBOOK UÇTAN UCA BAŞLATICI        "
echo "══════════════════════════════════════════════════"

# 1. Docker/OrbStack daemon kontrolü ve servisleri başlat (PostgreSQL & Redis)
echo ""
echo "→ [1/4] PostgreSQL ve Redis (Docker) başlatılıyor..."
if ! docker info >/dev/null 2>&1; then
    echo "→ Docker/OrbStack daemon çalışmıyor, başlatılıyor..."
    if command -v orbctl >/dev/null 2>&1; then
        orbctl start >/dev/null 2>&1 || open -a OrbStack >/dev/null 2>&1 || true
    else
        open -a OrbStack >/dev/null 2>&1 || true
    fi

    DOCKER_READY=0
    for i in $(seq 1 30); do
        sleep 1
        if docker info >/dev/null 2>&1; then
            DOCKER_READY=1
            break
        fi
    done

    if [ "$DOCKER_READY" -ne 1 ]; then
        echo "[!] HATA: Docker/OrbStack daemon 30 saniye içinde hazır olmadı. Lütfen OrbStack veya Docker Desktop'ı manuel başlatıp tekrar deneyin."
        exit 1
    fi
    echo "✓ Docker/OrbStack daemon hazır!"
fi
docker compose up -d --wait postgres redis

# 2. Python sanal ortamı (.venv) yoksa otomatik kur
if [ ! -f ".venv/bin/python" ]; then
    echo ""
    echo "→ [2/4] MacBook için Python sanal ortamı (.venv) ilk kez kuruluyor..."
    python3 -m venv .venv
    ./.venv/bin/pip install --upgrade pip
    ./.venv/bin/pip install -r scraper/requirements.txt
else
    echo ""
    echo "→ [2/4] Python sanal ortamı (.venv) hazır."
fi

resolve_dashboard_port() {
    local port=""
    local cfg_file
    for cfg_file in "config.local.yaml" "config.yaml"; do
        if [ -f "$cfg_file" ]; then
            port=$(awk -F: '/^[[:space:]]*dashboard_port[[:space:]]*:/ {
                val=$2
                sub(/#.*/, "", val)
                gsub(/[^0-9]/, "", val)
                if (val != "") { print val; exit }
            }' "$cfg_file" 2>/dev/null || true)
            if [ -n "$port" ]; then
                break
            fi
        fi
    done
    if ! [[ "$port" =~ ^[0-9]+$ ]] || [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
        port=8080
    fi
    echo "$port"
}

resolve_env_value() {
    local key="$1"
    local default_val="$2"
    local val=""
    if [ -f ".env" ]; then
        val=$(awk -F= -v k="$key" '
            $0 ~ "^[[:space:]]*" k "[[:space:]]*=" {
                sub(/^[^=]*=/, "")
                gsub(/\r/, "")
                sub(/[[:space:]]*#.*/, "")
                gsub(/^[[:space:]]*["'\'']?|["'\'']?[[:space:]]*$/, "")
                print
                exit
            }
        ' ".env" 2>/dev/null || true)
    fi
    if [ -z "$val" ]; then
        val="$default_val"
    fi
    echo "$val"
}

rotate_orchestrator_log() {
    local log_file="./bin/orchestrator.log"
    local max_bytes=$((10 * 1024 * 1024))
    if [ -f "$log_file" ]; then
        local size
        size=$(wc -c < "$log_file" | tr -d '[:space:]')
        if [[ "$size" =~ ^[0-9]+$ ]] && [ "$size" -gt "$max_bytes" ]; then
            mv -f "$log_file" "${log_file}.1"
            echo "→ orchestrator.log > 10 MB (${size} bayt), orchestrator.log.1 olarak döndürüldü."
        fi
    fi
}

# 3. Go Orchestrator kontrolü ve arka planda başlatma
DASHBOARD_PORT="$(resolve_dashboard_port)"
DASHBOARD_URL="http://127.0.0.1:${DASHBOARD_PORT}/api/stats"
DASHBOARD_UI_URL="http://localhost:${DASHBOARD_PORT}"
if [ "$RESTART_ORCHESTRATOR" -eq 0 ] && curl -fsS --max-time 2 "$DASHBOARD_URL" >/dev/null 2>&1; then
    echo ""
    echo "→ [3/4] Go Orchestrator zaten aktif ($DASHBOARD_UI_URL)"
else
    echo ""
    if [ "$RESTART_ORCHESTRATOR" -eq 1 ]; then
        echo "→ [3/4] Go Orchestrator yeniden başlatılıyor (--restart)..."
    else
        echo "→ [3/4] Go Orchestrator MacBook için derlenip başlatılıyor..."
    fi
    # Eski çalışan orchestrator süreci varsa temizle ve kapanmasını bekle
    if pgrep -f "./bin/orchestrator" >/dev/null 2>&1; then
        pkill -f "./bin/orchestrator" >/dev/null 2>&1 || true
        STOPPED=0
        for i in $(seq 1 20); do
            if ! pgrep -f "./bin/orchestrator" >/dev/null 2>&1; then
                STOPPED=1
                break
            fi
            sleep 0.25
        done
        if [ "$STOPPED" -ne 1 ]; then
            pkill -9 -f "./bin/orchestrator" >/dev/null 2>&1 || true
            for i in $(seq 1 8); do
                if ! pgrep -f "./bin/orchestrator" >/dev/null 2>&1; then
                    STOPPED=1
                    break
                fi
                sleep 0.25
            done
        fi
        if [ "$STOPPED" -ne 1 ]; then
            echo "[!] HATA: Eski orchestrator süreci sonlandırılamadı."
            exit 1
        fi
    fi
    mkdir -p bin
    rotate_orchestrator_log
    go build -o ./bin/orchestrator ./cmd/orchestrator
    nohup ./bin/orchestrator > ./bin/orchestrator.log 2>&1 &

    READY=0
    for i in $(seq 1 20); do
        sleep 1
        if curl -fsS --max-time 1 "$DASHBOARD_URL" >/dev/null 2>&1; then
            READY=1
            break
        fi
    done

    if [ "$READY" -eq 1 ]; then
        echo "✓ Go Orchestrator hazır!"
    else
        echo "[!] HATA: Go Orchestrator başlatılamadı. Log: ./bin/orchestrator.log"
        exit 1
    fi
fi

# Eğer veritabanı yeni kurulduysa (0 ilan varsa), önceki başvurduğun (applied) 4 ilanı AI hafızası için yükle
PG_USER="$(resolve_env_value "POSTGRES_USER" "jobhunter")"
PG_DB="$(resolve_env_value "POSTGRES_DB" "jobhunter")"
JOB_COUNT=$(docker exec jobhunter_postgres psql -U "$PG_USER" -d "$PG_DB" -Atc "SELECT COUNT(*) FROM jobs;" 2>/dev/null || echo "0")
if [ "$JOB_COUNT" = "0" ] && [ -f "./backups/applied_history_seed.sql" ]; then
    echo "→ Önceki başvurduğun (applied) ilan hafızası yükleniyor (temiz başlangıç + AI hafızası)..."
    docker exec -i jobhunter_postgres psql -U "$PG_USER" -d "$PG_DB" < ./backups/applied_history_seed.sql >/dev/null 2>&1 || true
fi

# Tarayıcıda arayüzü aç
open "$DASHBOARD_UI_URL" >/dev/null 2>&1 || true

# 4. Python Scraper (Tek seferlik tarama)
echo ""
echo "→ [4/4] Scraper başlatılıyor (güncel Avrupa & TR ilanları çekiliyor)..."
PYTHONPATH="." ./.venv/bin/python -m scraper.main --once

echo ""
echo "✓ Tarama tamamlandı! Arayüz: $DASHBOARD_UI_URL"
echo "══════════════════════════════════════════════════"