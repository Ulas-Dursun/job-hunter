package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
	"github.com/ulasdursun/job-hunter/internal/intelligence"
)

const (
	// llmGenerateTimeout, tek bir kullanıcı tetiklemeli LLM isteği için üst zaman sınırıdır
	// (http.Server.WriteTimeout r.Context()'i iptal etmediği için inflight kilidini korur).
	llmGenerateTimeout = 120 * time.Second
	// cacheSaveTimeout, modal kapansa bile ödenmiş LLM çıktısını DB'ye yazmak için bağımsız kayıt süresidir.
	cacheSaveTimeout = 5 * time.Second

	healthPingTimeout     = 2 * time.Second
	maxTrackingNotesRunes = 4000
	maxAgeHoursLimit      = 24 * 365
)

type marketSkillsAnalyzer interface {
	Analyze(ctx context.Context, periodDays int) (*intelligence.MarketReport, error)
}

// Handlers holds the repository dependency and exposes HTTP handler methods.
type Handlers struct {
	repo             *Repository
	tailor           *analyzer.TailorService
	market           marketSkillsAnalyzer
	pingFn           func(context.Context) error
	getJobFn         func(context.Context, string) (*JobDTO, error)
	listJobsFn       func(context.Context, JobFilter) ([]JobDTO, int, error)
	updateTrackingFn func(context.Context, string, TrackingUpdate) (*JobDTO, error)

	mu       sync.Mutex
	inflight map[string]bool // devam eden LLM üretimleri (çift tıklama / kota koruması)
}

func NewHandlers(repo *Repository, tailor *analyzer.TailorService, marketAnalyzer *intelligence.Analyzer) *Handlers {
	h := &Handlers{
		repo:     repo,
		tailor:   tailor,
		inflight: make(map[string]bool),
	}
	if repo != nil {
		h.pingFn = repo.Ping
		h.getJobFn = repo.GetJob
		h.listJobsFn = repo.ListJobs
		h.updateTrackingFn = repo.UpdateTracking
	}
	if marketAnalyzer != nil {
		h.market = marketAnalyzer
	}
	return h
}

// Health handles GET /api/health
func (h *Handlers) Health(w http.ResponseWriter, r *http.Request) {
	ts := time.Now().UTC().Format(time.RFC3339)

	if h.pingFn == nil {
		writeJSON(w, http.StatusServiceUnavailable, HealthResponse{
			Status:    "degraded",
			DB:        "down",
			Timestamp: ts,
		})
		return
	}

	pingCtx, cancel := context.WithTimeout(r.Context(), healthPingTimeout)
	defer cancel()

	if err := h.pingFn(pingCtx); err != nil {
		slog.Warn("health check db ping failed")
		writeJSON(w, http.StatusServiceUnavailable, HealthResponse{
			Status:    "degraded",
			DB:        "down",
			Timestamp: ts,
		})
		return
	}

	writeJSON(w, http.StatusOK, HealthResponse{
		Status:    "ok",
		DB:        "up",
		Timestamp: ts,
	})
}

// GetMarketSkills handles GET /api/market-skills?days=30
func (h *Handlers) GetMarketSkills(w http.ResponseWriter, r *http.Request) {
	if h.market == nil {
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "market analyzer is not configured"})
		return
	}

	days := parseMarketSkillsDays(r.URL.Query().Get("days"))
	report, err := h.market.Analyze(r.Context(), days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusOK, report)
}

// ListJobs handles GET /api/jobs?status=&action=&role_family=&min_score=&search=&sort=&max_age_hours=&limit=&offset=
func (h *Handlers) ListJobs(w http.ResponseWriter, r *http.Request) {
	if h.listJobsFn == nil {
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "database is not configured"})
		return
	}

	q := r.URL.Query()

	filter := JobFilter{
		Status:      nullableParam(q.Get("status")),
		Action:      nullableParam(q.Get("action")),
		RoleFamily:  nullableParam(q.Get("role_family")),
		Search:      nullableParam(q.Get("search")),
		Sort:        normalizeSort(q.Get("sort")),
		MaxAgeHours: parseMaxAgeHours(q.Get("max_age_hours")),
		Limit:       clampInt(parseIntDefault(q.Get("limit"), 50), 1, maxListLimit),
		Offset:      clampInt(parseIntDefault(q.Get("offset"), 0), 0, 1_000_000),
	}

	if minScoreStr := q.Get("min_score"); minScoreStr != "" {
		if v, err := strconv.ParseFloat(minScoreStr, 64); err == nil {
			filter.MinScore = &v
		}
	}

	jobs, total, err := h.listJobsFn(r.Context(), filter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusOK, JobListResponse{
		Jobs:  jobs,
		Total: total,
	})
}

// GetStats handles GET /api/stats
func (h *Handlers) GetStats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.repo.GetStats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

// UpdateJobStatus handles PATCH /api/jobs/{id}/status
func (h *Handlers) UpdateJobStatus(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}

	var body StatusUpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest("invalid request body"))
		return
	}

	if err := h.repo.UpdateStatus(r.Context(), id, body.Status, body.SkipReason); err != nil {
		writeRepoError(w, err)
		return
	}

	job, err := h.repo.GetJob(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}

	slog.Info("job status updated", "id", id, "status", body.Status)
	writeJSON(w, http.StatusOK, job)
}

// UpdateJobTracking handles PATCH /api/jobs/{id}/tracking
func (h *Handlers) UpdateJobTracking(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}

	if r.Body == nil {
		writeError(w, http.StatusBadRequest, errBadRequest("invalid request body"))
		return
	}

	var body TrackingUpdateRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, errBadRequest("invalid request body"))
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, errBadRequest("invalid request body"))
		return
	}

	if body.Notes != nil && utf8.RuneCountInString(*body.Notes) > maxTrackingNotesRunes {
		writeError(w, http.StatusBadRequest, errBadRequest("notes exceed maximum length of 4000 characters"))
		return
	}

	if body.OutreachStatus != nil && !allowedOutreachStatuses[*body.OutreachStatus] {
		writeError(w, http.StatusBadRequest, errBadRequest("invalid outreach_status"))
		return
	}

	var setFollowUpAt bool
	var followUpAt *time.Time
	if body.FollowUpAt != nil {
		setFollowUpAt = true
		parsed, err := parseFollowUpAt(*body.FollowUpAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		followUpAt = parsed
	}

	if h.updateTrackingFn == nil {
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "database is not configured"})
		return
	}

	job, err := h.updateTrackingFn(r.Context(), id, TrackingUpdate{
		Notes:          body.Notes,
		OutreachStatus: body.OutreachStatus,
		SetFollowUpAt:  setFollowUpAt,
		FollowUpAt:     followUpAt,
	})
	if err != nil {
		writeRepoError(w, err)
		return
	}

	slog.Info("job tracking updated", "id", id)
	writeJSON(w, http.StatusOK, job)
}

// GetJob handles GET /api/jobs/{id} (tam açıklama dahil tek ilan).
func (h *Handlers) GetJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	job, err := h.repo.GetJob(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

// DeleteJob handles DELETE /api/jobs/{id}
func (h *Handlers) DeleteJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}

	if err := h.repo.DeleteJob(r.Context(), id); err != nil {
		writeRepoError(w, err)
		return
	}

	slog.Info("job deleted", "id", id)
	w.WriteHeader(http.StatusNoContent)
}

// ClearJobs handles DELETE /api/jobs
// Yıkıcı işlem: yalnızca özel X-Confirm başlığı kabul edilir (query param ile tetiklenemez;
// özel header cross-origin isteklerde CORS preflight zorunlu kılar).
func (h *Handlers) ClearJobs(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Confirm") != "true" {
		writeError(w, http.StatusBadRequest, errBadRequest("confirmation required: send header X-Confirm: true to remove untracked listings"))
		return
	}

	if err := h.repo.ClearAllJobs(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	slog.Info("untracked jobs cleared")
	w.WriteHeader(http.StatusNoContent)
}

// TailorJob handles POST /api/jobs/{id}/tailor
func (h *Handlers) TailorJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	if h.tailor == nil {
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "tailor service is not configured"})
		return
	}

	forceRefresh := r.URL.Query().Get("refresh") == "true"

	job, err := h.repo.GetJob(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if job.OwnWords {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("İşveren kendi ifadelerini kullanmanı istiyor. Bu ilan için metin üretimi kapalı."))
		return
	}
	version := h.tailor.AssetVersion(job.Title, job.Company, job.Location, job.Description)
	if !forceRefresh {
		cached, err := h.repo.GetTailoredAssets(r.Context(), id)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if cached != nil {
			checkCacheVersion(&cached.Warnings, cached.InputVersion, version)
			cached.InputVersion = ""
			writeJSON(w, http.StatusOK, cached)
			return
		}
	}

	// Aynı ilan için eşzamanlı (çift tıklama) LLM çağrısını engelle — kota/maliyet koruması.
	release, acquired := h.acquire("tailor:" + id)
	if !acquired {
		writeError(w, http.StatusConflict, errBadRequest("generation already in progress for this job"))
		return
	}
	defer release()

	llmCtx, llmCancel := context.WithTimeout(r.Context(), llmGenerateTimeout)
	defer llmCancel()

	assets, err := h.tailor.GenerateTailoredAssets(
		llmCtx,
		job.Title,
		job.Company,
		job.Location,
		job.Description,
	)
	if err != nil {
		slog.Error("failed to generate tailored assets", "id", id, "error", err)
		writeError(w, http.StatusInternalServerError, fmt.Errorf("generating tailored assets: %w", err))
		return
	}

	// 4. Save to DB cache (detached context: modal kapansa da ödenmiş LLM çıktısı kaybolmaz)
	saveCtx, saveCancel := context.WithTimeout(context.Background(), cacheSaveTimeout)
	defer saveCancel()
	if err := h.repo.SaveTailoredAssets(saveCtx, id, assets.CoverLetter, struct {
		*analyzer.TailoredAssets
		InputVersion string `json:"input_version"`
	}{assets, version}); err != nil {
		slog.Warn("failed to cache tailored assets in db", "id", id, "error", err)
	}

	res := TailorResponseDTO{
		JobID:                     id,
		FitStrategy:               assets.FitStrategy,
		CoverLetter:               assets.CoverLetter,
		TailoredSummary:           assets.TailoredSummary,
		TailoredExperienceBullets: assets.TailoredExperienceBullets,
		TailoredProjectBullets:    assets.TailoredProjectBullets,
		SkillsHighlight:           assets.SkillsHighlight,
		ATSKeywords:               assets.ATSKeywords,
		Warnings:                  assets.Warnings,
		Cached:                    false,
	}

	slog.Info("tailored assets generated successfully", "id", id, "company", job.Company)
	writeJSON(w, http.StatusOK, res)
}

// InterviewPrepJob handles POST /api/jobs/{id}/interview-prep
func (h *Handlers) InterviewPrepJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	if h.tailor == nil {
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "tailor service is not configured"})
		return
	}

	forceRefresh := r.URL.Query().Get("refresh") == "true"

	job, err := h.repo.GetJob(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	version := h.tailor.AssetVersion(job.Title, job.Company, job.Location, job.Description)
	if !forceRefresh {
		cached, err := h.repo.GetInterviewPrep(r.Context(), id)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if cached != nil {
			checkCacheVersion(&cached.Warnings, cached.InputVersion, version)
			cached.InputVersion = ""
			writeJSON(w, http.StatusOK, cached)
			return
		}
	}

	release, acquired := h.acquire("prep:" + id)
	if !acquired {
		writeError(w, http.StatusConflict, errBadRequest("generation already in progress for this job"))
		return
	}
	defer release()

	llmCtx, llmCancel := context.WithTimeout(r.Context(), llmGenerateTimeout)
	defer llmCancel()

	prep, err := h.tailor.GenerateInterviewPrep(
		llmCtx,
		job.Title,
		job.Company,
		job.Location,
		job.Description,
	)
	if err != nil {
		slog.Error("failed to generate interview prep", "id", id, "error", err)
		writeError(w, http.StatusInternalServerError, fmt.Errorf("generating interview prep: %w", err))
		return
	}

	// 4. Save to DB cache (detached context: modal kapansa da ödenmiş LLM çıktısı kaybolmaz)
	saveCtx, saveCancel := context.WithTimeout(context.Background(), cacheSaveTimeout)
	defer saveCancel()
	if err := h.repo.SaveInterviewPrep(saveCtx, id, struct {
		*analyzer.InterviewPrepAssets
		InputVersion string `json:"input_version"`
	}{prep, version}); err != nil {
		slog.Warn("failed to cache interview prep in db", "id", id, "error", err)
	}

	res := InterviewPrepResponseDTO{
		Warnings:            prep.Warnings,
		JobID:               id,
		RoleFocusSummary:    prep.RoleFocusSummary,
		TechnicalQuestions:  prep.TechnicalQuestions,
		BehavioralQuestions: prep.BehavioralQuestions,
		QuestionsToAsk:      prep.QuestionsToAsk,
		Cached:              false,
	}

	slog.Info("interview prep generated successfully", "id", id, "company", job.Company)
	writeJSON(w, http.StatusOK, res)
}

// ColdOutreachJob handles POST /api/jobs/{id}/outreach
func (h *Handlers) ColdOutreachJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	if h.tailor == nil {
		writeJSON(w, http.StatusServiceUnavailable, ErrorResponse{Error: "tailor service is not configured"})
		return
	}

	forceRefresh := r.URL.Query().Get("refresh") == "true"

	job, err := h.repo.GetJob(r.Context(), id)
	if err != nil {
		writeRepoError(w, err)
		return
	}
	if job.OwnWords {
		writeError(w, http.StatusUnprocessableEntity, fmt.Errorf("İşveren kendi ifadelerini kullanmanı istiyor. Bu ilan için metin üretimi kapalı."))
		return
	}
	version := h.tailor.AssetVersion(job.Title, job.Company, job.Location, job.Description)
	if !forceRefresh {
		cached, err := h.repo.GetColdOutreach(r.Context(), id)
		if err != nil {
			writeRepoError(w, err)
			return
		}
		if cached != nil {
			checkCacheVersion(&cached.Warnings, cached.InputVersion, version)
			cached.InputVersion = ""
			writeJSON(w, http.StatusOK, cached)
			return
		}
	}

	release, acquired := h.acquire("outreach:" + id)
	if !acquired {
		writeError(w, http.StatusConflict, errBadRequest("generation already in progress for this job"))
		return
	}
	defer release()

	llmCtx, llmCancel := context.WithTimeout(r.Context(), llmGenerateTimeout)
	defer llmCancel()

	outreach, err := h.tailor.GenerateColdOutreach(
		llmCtx,
		job.Title,
		job.Company,
		job.Location,
		job.Description,
	)
	if err != nil {
		slog.Error("failed to generate cold outreach", "id", id, "error", err)
		writeError(w, http.StatusInternalServerError, fmt.Errorf("generating cold outreach: %w", err))
		return
	}

	// 4. Save to DB cache (detached context: modal kapansa da ödenmiş LLM çıktısı kaybolmaz)
	saveCtx, saveCancel := context.WithTimeout(context.Background(), cacheSaveTimeout)
	defer saveCancel()
	if err := h.repo.SaveColdOutreach(saveCtx, id, struct {
		*analyzer.ColdOutreachAssets
		InputVersion string `json:"input_version"`
	}{outreach, version}); err != nil {
		slog.Warn("failed to cache cold outreach in db", "id", id, "error", err)
	}

	warnings := outreach.Warnings
	if warnings == nil {
		warnings = []string{}
	}

	res := ColdOutreachResponseDTO{
		JobID:            id,
		TargetPersona:    outreach.TargetPersona,
		KeyHook:          outreach.KeyHook,
		LinkedInNote:     outreach.LinkedInNote,
		LinkedInDM:       outreach.LinkedInDM,
		ColdEmailSubject: outreach.ColdEmailSubject,
		ColdEmailBody:    outreach.ColdEmailBody,
		FollowUpMessage:  outreach.FollowUpMessage,
		Warnings:         warnings,
		Cached:           false,
	}

	slog.Info("cold outreach generated successfully", "id", id, "company", job.Company)
	writeJSON(w, http.StatusOK, res)
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func nullableParam(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func parseIntDefault(v string, def int) int {
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		slog.Error("failed to encode JSON response", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, err error) {
	slog.Error("api error", "status", status, "error", err)
	msg := err.Error()
	// 5xx hatalarında iç detay (SQL, sağlayıcı yanıtı vb.) istemciye sızdırılmaz; ayrıntı yalnızca log'dadır.
	if status >= 500 {
		msg = "internal server error"
	}
	writeJSON(w, status, ErrorResponse{Error: msg})
}

func parseMarketSkillsDays(raw string) int {
	if raw == "" {
		return 30
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 30
	}
	if n > 90 {
		return 90
	}
	return n
}

func parseMaxAgeHours(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	if n > maxAgeHoursLimit {
		return maxAgeHoursLimit
	}
	return n
}

func normalizeSort(raw string) string {
	switch raw {
	case "date", "fresh_score", "score":
		return raw
	default:
		return "score"
	}
}

func parseFollowUpAt(raw string) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		utc := t.UTC()
		return &utc, nil
	}
	if t, err := time.Parse("2006-01-02", trimmed); err == nil {
		utc := t.UTC()
		return &utc, nil
	}
	return nil, errBadRequest("invalid follow_up_at format: expected RFC3339 or YYYY-MM-DD")
}

// writeRepoError repository hatalarını uygun HTTP durum koduna çevirir.
func writeRepoError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, ErrNotFound)
	case errors.Is(err, ErrInvalidStatus), errors.Is(err, ErrInvalidOutreachStatus):
		writeError(w, http.StatusBadRequest, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

const maxListLimit = 1000

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// jobID path parametresini doğrular; geçersiz UUID için DB'ye gitmeden 400 döner.
func jobID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !uuidRe.MatchString(id) {
		writeError(w, http.StatusBadRequest, errBadRequest("invalid job id"))
		return "", false
	}
	return id, true
}

// acquire aynı anahtar için eşzamanlı çalışmayı engeller. Başarılıysa release fonksiyonunu döner.
func (h *Handlers) acquire(key string) (release func(), ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inflight[key] {
		return nil, false
	}
	h.inflight[key] = true
	return func() {
		h.mu.Lock()
		delete(h.inflight, key)
		h.mu.Unlock()
	}, true
}

type simpleError string

func (e simpleError) Error() string  { return string(e) }
func errBadRequest(msg string) error { return simpleError(msg) }
