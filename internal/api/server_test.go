package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
	if !strings.Contains(listJobColumns, "left(COALESCE(description, ''), 2000)") {
		t.Fatalf("liste sorgusu açıklamayı kırpmalı: %s", listJobColumns)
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
	h := NewHandlers(nil, nil)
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
