package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"github.com/ulasdursun/job-hunter/internal/analyzer"
	"github.com/ulasdursun/job-hunter/internal/api"
	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/consumer"
	"github.com/ulasdursun/job-hunter/internal/filter"
	"github.com/ulasdursun/job-hunter/internal/intelligence"
	"github.com/ulasdursun/job-hunter/internal/metrics"
	"github.com/ulasdursun/job-hunter/internal/notifier"
	"github.com/ulasdursun/job-hunter/internal/store"
	"github.com/ulasdursun/job-hunter/internal/worker"
)

func main() {
	dashboardOnly := flag.Bool("dashboard-only", false, "run only PostgreSQL connection and Dashboard HTTP server (no retention cleaner, Redis consumer, worker pool, or scheduler)")
	flag.Parse()

	// ── 1. Logging ────────────────────────────────────────────────────────────
	logLevel := slog.LevelInfo
	if os.Getenv("LOG_LEVEL") == "debug" {
		logLevel = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: logLevel,
	})))

	slog.Info("job-hunter orchestrator starting")

	// ── 2. Environment Variables ──────────────────────────────────────────────
	// Overload: .env'deki değerler sistem env var'larını da override eder.
	// Bu sayede key değişikliği restart olmadan etkin olur.
	if err := godotenv.Overload(); err != nil {
		slog.Debug(".env file not found, using system environment variables")
	}

	// ── 3. Config ─────────────────────────────────────────────────────────────
	cfg, err := config.Load("config.yaml")
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	slog.Info("config loaded",
		"candidate", cfg.Candidate.Name,
		"primary_roles", len(cfg.Candidate.TargetRoles.Primary),
		"sources_enabled", countEnabledSources(cfg),
	)
	if rawDate := strings.TrimSpace(cfg.Candidate.EarliestStartDate); rawDate != "" {
		if parsed, parseErr := time.Parse("2006-01-02", rawDate); parseErr != nil {
			slog.Warn("invalid candidate.earliest_start_date; expected YYYY-MM-DD", "value", rawDate, "error", parseErr)
		} else {
			filter.SetEarliestStartDate(parsed)
		}
	}

	// ── 4. Context — graceful shutdown ────────────────────────────────────────
	ctx, cancel := signal.NotifyContext(context.Background(),
		syscall.SIGINT,
		syscall.SIGTERM,
	)
	defer cancel()

	// ── 5. PostgreSQL ─────────────────────────────────────────────────────────
	pg, err := store.NewPostgresPool(ctx, config.PostgresDSN())
	if err != nil {
		slog.Error("postgres connection failed — make sure docker compose is running",
			"error", err,
			"dsn", config.MaskedPostgresDSN(),
		)
		os.Exit(1)
	}
	defer pg.Close()

	// ── 5b. Dashboard-only modu (Redis, worker, retention ve scheduler kapalı) ─
	if *dashboardOnly {
		marketAnalyzer := intelligence.NewAnalyzer(pg.Pool(), collectCandidateSkills(cfg.Candidate.Skills))
		api.StartServer(ctx, cfg.Server.DashboardPort, pg.Pool(), nil, marketAnalyzer, nil)
		dashboardURL := fmt.Sprintf("http://localhost:%d", cfg.Server.DashboardPort)
		slog.Info("dashboard-only mode: AI draft generation, Redis consumer, workers, retention cleaner, and Telegram scheduler are disabled")
		slog.Info("════════════════════════════════════════")
		slog.Info("  📊 DASHBOARD READY (DASHBOARD-ONLY)")
		slog.Info("  " + dashboardURL)
		slog.Info("════════════════════════════════════════")

		<-ctx.Done()
		slog.Info("shutdown signal received, stopping dashboard gracefully")
		waitForServerStop(fmt.Sprintf("127.0.0.1:%d", cfg.Server.DashboardPort), 3*time.Second)
		slog.Info("dashboard server stopped cleanly")
		return
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		pg.RunRetentionCleaner(ctx)
	}()

	// ── 6. Redis ──────────────────────────────────────────────────────────────
	rc, err := store.NewRedisClient(ctx, config.RedisAddr(), &cfg.Redis)
	if err != nil {
		slog.Error("redis connection failed — make sure docker compose is running",
			"error", err,
			"addr", config.RedisAddr(),
		)
		os.Exit(1)
	}
	defer rc.Close()

	// ── 7. Prometheus Metrics ─────────────────────────────────────────────────
	appMetrics := metrics.New()
	metricsDone := metrics.StartServer(ctx, cfg.Server.MetricsPort)
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-metricsDone
	}()

	// ── 7b. Dashboard API Server & ATS Tailor Service ─────────────────────────
	tailorService := analyzer.NewTailorService(&cfg.Gemini, &cfg.Candidate)
	marketAnalyzer := intelligence.NewAnalyzer(pg.Pool(), collectCandidateSkills(cfg.Candidate.Skills))
	cheapFilter := filter.NewCheapFilter(&cfg.Candidate)
	jobConsumer := consumer.New(rc.Client(), cheapFilter, appMetrics, &cfg.Redis)
	api.StartServer(ctx, cfg.Server.DashboardPort, pg.Pool(), tailorService, marketAnalyzer, jobConsumer.RecentRejections)
	dashboardURL := fmt.Sprintf("http://localhost:%d", cfg.Server.DashboardPort)
	slog.Info("════════════════════════════════════════")
	slog.Info("  📊 DASHBOARD READY")
	slog.Info("  " + dashboardURL)
	slog.Info("════════════════════════════════════════")

	// ── 9. Consumer (jobs:raw → jobs:filtered) ────────────────────────────────
	wg.Add(1)
	go func() {
		defer wg.Done()
		jobConsumer.Run(ctx)
	}()

	// ── 10. Gemini Analyzer ───────────────────────────────────────────────────
	geminiAnalyzer := analyzer.NewGeminiAnalyzer(&cfg.Gemini, &cfg.Candidate)

	// ── 11. Job Store & Kanban Feedback Loop ──────────────────────────────────
	jobStore := store.NewJobStore(pg.Pool())
	if fb, err := jobStore.BuildPreferenceSummary(ctx); err == nil && fb != "" {
		geminiAnalyzer.SetFeedback(fb)
		slog.Info("loaded candidate feedback loop from kanban history")
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(3 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if fb, err := jobStore.BuildPreferenceSummary(ctx); err != nil {
					if ctx.Err() == nil {
						slog.Warn("feedback loop summary refresh failed", "error", err)
					}
				} else {
					geminiAnalyzer.SetFeedback(fb)
				}
			}
		}
	}()

	// ── 12. Telegram Notifier ─────────────────────────────────────────────────
	telegramNotifier := notifier.NewTelegram()
	if telegramNotifier.IsConfigured() {
		slog.Info("telegram notifications enabled")
	} else {
		slog.Warn("telegram not configured — set TELEGRAM_BOT_TOKEN and TELEGRAM_CHAT_ID in .env")
	}

	// ── 13. Worker Pool (jobs:filtered → Gemini → PostgreSQL) ─────────────────
	workerPool := worker.New(
		cfg.Worker.PoolSize,
		rc.Client(),
		geminiAnalyzer,
		jobStore,
		appMetrics,
		&cfg.Redis,
		&cfg.Scoring,
		telegramNotifier,
		cfg.Notifications.TelegramEnabled,
	)
	workerPool.SetPreFilter(cheapFilter)
	wg.Add(1)
	go func() {
		defer wg.Done()
		workerPool.Run(ctx)
	}()

	// ── 14. Market Intelligence Scheduler ────────────────────────────────────
	marketScheduler := intelligence.NewScheduler(pg.Pool(), &cfg.Candidate, telegramNotifier)
	marketScheduler.SetRedisMonitor(rc.Client(), &cfg.Redis)
	wg.Add(1)
	go func() {
		defer wg.Done()
		marketScheduler.Run(ctx)
	}()
	slog.Info("market intelligence scheduler started")

	slog.Info("all systems ready",
		"postgres", config.MaskedPostgresDSN(),
		"redis", config.RedisAddr(),
		"metrics", fmt.Sprintf("http://localhost:%d/metrics", cfg.Server.MetricsPort),
		"workers", cfg.Worker.PoolSize,
	)

	<-ctx.Done()
	slog.Info("shutdown signal received, stopping gracefully")

	// Tüm arka plan goroutine'leri (consumer, worker pool, scheduler + health monitor,
	// retention cleaner, feedback ticker, metrics server) ve dashboard API kapanışı
	// pg.Close() / rc.Close() öncesinde temiz şekilde beklenir.
	done := make(chan struct{})
	go func() {
		wg.Wait()
		waitForServerStop(fmt.Sprintf("127.0.0.1:%d", cfg.Server.DashboardPort), 3*time.Second)
		close(done)
	}()

	select {
	case <-done:
		slog.Info("all background services, servers, workers and consumer stopped cleanly")
	case <-time.After(10 * time.Second):
		slog.Warn("graceful shutdown timeout exceeded (10s), closing connections")
	}
}

// waitForServerStop, dashboard HTTP sunucusunun dahili Shutdown çağrısıyla dinleyiciyi
// kapatıp aktif bağlantıları boşaltması için pg.Close()/rc.Close() öncesinde kısa bir süre bekler.
func waitForServerStop(addr string, maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err != nil {
			// Listener kapandı; kısa bir sönümleme penceresi ver.
			time.Sleep(150 * time.Millisecond)
			return
		}
		_ = conn.Close()
		time.Sleep(50 * time.Millisecond)
	}
}

func collectCandidateSkills(s config.SkillsConfig) []string {
	var skills []string
	skills = append(skills, s.Languages...)
	skills = append(skills, s.Frameworks...)
	skills = append(skills, s.Databases...)
	skills = append(skills, s.OS...)
	skills = append(skills, s.Infra...)
	skills = append(skills, s.Cloud...)
	skills = append(skills, s.Concepts...)
	return skills
}

func countEnabledSources(cfg *config.Config) int {
	count := 0
	if cfg.Sources.KariyerNet.Enabled {
		count++
	}
	if cfg.Sources.JobSpy.Enabled {
		count++
	}
	if cfg.Sources.ATS.Enabled {
		count++
	}
	if cfg.Sources.Eurocontrol.Enabled {
		count++
	}
	if cfg.Sources.Techcareer.Enabled {
		count++
	}
	if cfg.Sources.Coderspace.Enabled {
		count++
	}
	if cfg.Sources.Arbeitnow.Enabled {
		count++
	}
	return count
}
