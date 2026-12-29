package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
)

func TestGuard(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	h := guard(8080, ok)

	cases := []struct {
		name    string
		method  string
		host    string
		headers map[string]string
		want    int
	}{
		{"same-origin GET", "GET", "localhost:8080", nil, 200},
		{"rebinding host", "GET", "evil.com:8080", nil, 403},
		{"other localhost port DELETE", "DELETE", "localhost:8080", map[string]string{"Origin": "http://localhost:3000"}, 403},
		{"same-origin DELETE", "DELETE", "127.0.0.1:8080", map[string]string{"Origin": "http://127.0.0.1:8080"}, 200},
		{"cross-site fetch metadata", "POST", "localhost:8080", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"preflight foreign origin", "OPTIONS", "localhost:8080", map[string]string{"Origin": "http://localhost:9999"}, 403},
		{"preflight allowed origin", "OPTIONS", "localhost:8080", map[string]string{"Origin": "http://localhost:8080"}, 204},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, "/api/jobs", nil)
			req.Host = c.host
			for k, v := range c.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Fatalf("got %d, want %d", rec.Code, c.want)
			}
		})
	}
}

func TestJobIDValidation(t *testing.T) {
	if uuidRe.MatchString("1; DROP TABLE jobs") {
		t.Fatal("invalid uuid accepted")
	}
	if !uuidRe.MatchString("123e4567-e89b-12d3-a456-426614174000") {
		t.Fatal("valid uuid rejected")
	}
}

func TestListJobColumnsTruncatesDescription(t *testing.T) {
	if listJobColumns != baseJobColumns {
		t.Fatal("inceleme tam metni görmeli")
	}
	full := strings.Repeat("ş", 2001)
	if listPreview(full) != strings.Repeat("ş", 2000) {
		t.Fatal("liste 2000 rune ile sınırlı olmalı")
	}
	if !strings.Contains(baseJobColumns, "COALESCE(description, '')") || strings.Contains(baseJobColumns, "left(") {
		t.Fatal("tek ilan sorgusu tam açıklamayı döndürmeli")
	}
}

func TestBaseJobColumnsIncludesColdOutreach(t *testing.T) {
	if !strings.Contains(baseJobColumns, "has_cold_outreach") {
		t.Fatalf("baseJobColumns must select has_cold_outreach: %s", baseJobColumns)
	}
}

func TestColdOutreachResponseDTOJSONContract(t *testing.T) {
	dto := ColdOutreachResponseDTO{
		JobID:            "123e4567-e89b-12d3-a456-426614174000",
		TargetPersona:    "Engineering Manager",
		KeyHook:          "Go + Redis Streams",
		LinkedInNote:     "Hi, connecting regarding the Go role.",
		LinkedInDM:       "Thanks for connecting!",
		ColdEmailSubject: "Backend Engineer — Go",
		ColdEmailBody:    "Hi, I built Go services.",
		FollowUpMessage:  "Following up on my note.",
		Warnings:         []string{},
		Cached:           false,
	}

	raw, err := json.Marshal(dto)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	requiredKeys := []string{
		"job_id", "target_persona", "key_hook", "linkedin_note",
		"linkedin_dm", "cold_email_subject", "cold_email_body",
		"follow_up_message", "warnings", "cached",
	}
	for _, k := range requiredKeys {
		if _, ok := m[k]; !ok {
			t.Errorf("missing expected JSON key %q in ColdOutreachResponseDTO", k)
		}
	}

	jobRaw, err := json.Marshal(JobDTO{HasColdOutreach: true})
	if err != nil {
		t.Fatalf("marshal JobDTO failed: %v", err)
	}
	if !strings.Contains(string(jobRaw), `"has_cold_outreach":true`) {
		t.Fatalf("expected has_cold_outreach in JobDTO JSON, got: %s", string(jobRaw))
	}
}

func TestColdOutreachRoute_InvalidIDAndLock(t *testing.T) {
	h := NewHandlers(nil, nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/jobs/{id}/outreach", h.ColdOutreachJob)

	req := httptest.NewRequest(http.MethodPost, "/api/jobs/not-a-uuid/outreach", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid uuid on outreach route, got %d", rec.Code)
	}

	id := "123e4567-e89b-12d3-a456-426614174000"
	release, ok := h.acquire("outreach:" + id)
	if !ok {
		t.Fatalf("expected first acquire to succeed")
	}
	defer release()
	if _, ok2 := h.acquire("outreach:" + id); ok2 {
		t.Fatalf("expected concurrent acquire for same outreach job to fail")
	}
}

func TestTailorResponseDTO_FitStrategyAndLegacyCacheRoundTrip(t *testing.T) {
	// 1. Yeni TailoredAssets -> SaveTailoredAssets (JSONB) -> GetTailoredAssets (TailorResponseDTO) round-trip
	assets := analyzer.TailoredAssets{
		FitStrategy:               "Align Go and Redis Streams; highlight worker pool project and exclude Kubernetes.",
		CoverLetter:               "I built concurrent Go services.",
		TailoredSummary:           "Backend engineer experienced in Go and PostgreSQL.",
		TailoredExperienceBullets: []string{"Developed Go APIs."},
		TailoredProjectBullets:    []string{"Engineered Redis worker pool."},
		SkillsHighlight:           []string{"Go", "PostgreSQL"},
		ATSKeywords:               []string{"Go", "Kubernetes (gap — do not claim on CV)"},
	}
	rawSaved, err := json.Marshal(assets)
	if err != nil {
		t.Fatalf("marshal TailoredAssets failed: %v", err)
	}

	var cachedNew TailorResponseDTO
	if err := json.Unmarshal(rawSaved, &cachedNew); err != nil {
		t.Fatalf("unmarshal new TailoredAssets into TailorResponseDTO failed: %v", err)
	}
	cachedNew.JobID = "123e4567-e89b-12d3-a456-426614174000"
	cachedNew.Cached = true
	if cachedNew.FitStrategy != assets.FitStrategy {
		t.Fatalf("expected FitStrategy %q, got %q", assets.FitStrategy, cachedNew.FitStrategy)
	}

	newRespBytes, err := json.Marshal(cachedNew)
	if err != nil {
		t.Fatalf("marshal new TailorResponseDTO failed: %v", err)
	}
	if !strings.Contains(string(newRespBytes), `"fit_strategy":`) {
		t.Errorf("expected fit_strategy in serialized new TailorResponseDTO, got: %s", string(newRespBytes))
	}

	// 2. Eski DB cache kaydı (fit_strategy yok) -> GetTailoredAssets geriye dönük uyumluluk
	legacyRawCV := `{
		"cover_letter": "Legacy cover letter.",
		"tailored_summary": "Legacy summary.",
		"tailored_experience_bullets": ["Legacy exp bullet"],
		"tailored_project_bullets": ["Legacy proj bullet"],
		"skills_highlight": ["Go"],
		"ats_keywords": ["Go"]
	}`
	var cachedLegacy TailorResponseDTO
	if err := json.Unmarshal([]byte(legacyRawCV), &cachedLegacy); err != nil {
		t.Fatalf("unmarshal legacy tailored_cv failed: %v", err)
	}
	cachedLegacy.JobID = "123e4567-e89b-12d3-a456-426614174000"
	cachedLegacy.Cached = true
	if cachedLegacy.FitStrategy != "" {
		t.Errorf("expected empty FitStrategy for legacy cache, got %q", cachedLegacy.FitStrategy)
	}
	if cachedLegacy.TailoredSummary != "Legacy summary." {
		t.Errorf("expected legacy summary preserved, got %q", cachedLegacy.TailoredSummary)
	}

	legacyRespBytes, err := json.Marshal(cachedLegacy)
	if err != nil {
		t.Fatalf("marshal legacy TailorResponseDTO failed: %v", err)
	}
	if strings.Contains(string(legacyRespBytes), `"fit_strategy"`) {
		t.Errorf("expected fit_strategy to be omitted when empty (omitempty) for legacy cache, got: %s", string(legacyRespBytes))
	}
}

func TestRepository_EscapeLikePatternAndSQLClauses(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"plain", "plain"},
		{"100% remote", `100\% remote`},
		{"data_engineer", `data\_engineer`},
		{`a\b%c_d`, `a\\b\%c\_d`},
	}
	for _, tc := range cases {
		if got := escapeLikePattern(tc.in); got != tc.want {
			t.Errorf("escapeLikePattern(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if escapeSearchParam(nil) != nil {
		t.Errorf("expected nil search param to remain nil")
	}
	raw := "go_%test"
	escaped := escapeSearchParam(&raw)
	if escaped == nil || *escaped != `go\_\%test` {
		t.Errorf("unexpected escapeSearchParam result: %v", escaped)
	}

	listDefaultQ, _ := buildListJobsQuery(JobFilter{Limit: 50})
	listDateQ, _ := buildListJobsQuery(JobFilter{Sort: "date", Limit: 50})
	listFreshQ, _ := buildListJobsQuery(JobFilter{Sort: "fresh_score", MaxAgeHours: 24, Limit: 50})
	countQ, _ := buildCountJobsQuery(JobFilter{})
	for _, q := range []string{listDefaultQ, listDateQ, listFreshQ, countQ} {
		if !strings.Contains(q, `ESCAPE '\'`) {
			t.Errorf("expected ILIKE ESCAPE clause in query: %s", q)
		}
	}
	if !strings.Contains(updateStatusQuery, "updated_at = NOW()") {
		t.Errorf("expected updated_at = NOW() in updateStatusQuery: %s", updateStatusQuery)
	}
	if !strings.Contains(updateStatusQuery, "COALESCE(applied_at, NOW())") {
		t.Errorf("expected COALESCE(applied_at, NOW()) in updateStatusQuery: %s", updateStatusQuery)
	}
	if !strings.Contains(saveColdOutreachQuery, "outreach_status") || !strings.Contains(saveColdOutreachQuery, "'drafted'") {
		t.Errorf("expected outreach_status transition to drafted in saveColdOutreachQuery: %s", saveColdOutreachQuery)
	}
}

func TestEmptySlicesSerializeAsJSONArrayNotNull(t *testing.T) {
	jobsResp := JobListResponse{Jobs: make([]JobDTO, 0), Total: 0}
	rawJobs, err := json.Marshal(jobsResp)
	if err != nil {
		t.Fatalf("marshal JobListResponse: %v", err)
	}
	if !strings.Contains(string(rawJobs), `"jobs":[]`) {
		t.Errorf("expected empty jobs slice to serialize as [], got: %s", string(rawJobs))
	}

	statsResp := StatsDTO{
		ScoreBuckets: make([]ScoreBucket, 0),
		TopCompanies: make([]CompanyDTO, 0),
	}
	rawStats, err := json.Marshal(statsResp)
	if err != nil {
		t.Fatalf("marshal StatsDTO: %v", err)
	}
	if !strings.Contains(string(rawStats), `"top_companies":[]`) {
		t.Errorf("expected empty top_companies slice to serialize as [], got: %s", string(rawStats))
	}
}

func TestHandlerTimeoutsConfigured(t *testing.T) {
	if llmGenerateTimeout != 120*time.Second {
		t.Errorf("expected llmGenerateTimeout=120s, got %v", llmGenerateTimeout)
	}
	if cacheSaveTimeout != 5*time.Second {
		t.Errorf("expected cacheSaveTimeout=5s, got %v", cacheSaveTimeout)
	}
}
