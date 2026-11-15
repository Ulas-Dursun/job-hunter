package analyzer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ulasdursun/job-hunter/internal/config"
)

func TestParseColdOutreachResult_Valid(t *testing.T) {
	rawJSON := `{
		"target_persona": "Engineering Manager (Backend Platform) — owns the Go microservices roadmap.",
		"key_hook": "I built a concurrent Go worker pool with Redis Streams and PostgreSQL that processes job pipelines reliably.",
		"linkedin_note": "Hi Alex, I noticed your team scales Go/PostgreSQL pipelines at Acme. I recently built a concurrent Go worker pool with Redis Streams and would love to connect.",
		"linkedin_dm": "Thanks for connecting, Alex! I saw Acme's Backend Engineer opening and wanted to share how my Go + Redis Streams experience maps to your ingestion service. Open to a quick 10-minute chat this week?",
		"cold_email_subject": "Backend Engineer role — Go & Redis Streams experience",
		"cold_email_body": "Hi Alex,\n\nI saw Acme is hiring a Backend Engineer to scale high-throughput data services. I recently engineered a concurrent Go worker pool backed by PostgreSQL and Redis Streams with automatic rate-limit failover.\n\nCould we schedule a brief 10-minute call this week?\n\nBest,\nCandidate",
		"follow_up_message": "Hi Alex, following up on my note from last week regarding the Backend Engineer role. Happy to share a quick walkthrough of my Go concurrency architecture if helpful."
	}`

	res, err := parseColdOutreachResult(rawJSON)
	if err != nil {
		t.Fatalf("unexpected error parsing cold outreach json: %v", err)
	}
	if res.TargetPersona == "" || res.KeyHook == "" || res.LinkedInNote == "" || res.LinkedInDM == "" ||
		res.ColdEmailSubject == "" || res.ColdEmailBody == "" || res.FollowUpMessage == "" {
		t.Fatalf("expected all outreach fields to be non-empty: %+v", res)
	}
	if res.Warnings == nil {
		t.Fatalf("expected non-nil warnings slice")
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("expected 0 warnings for clean outreach within 300 chars, got: %v", res.Warnings)
	}
}

func TestParseColdOutreachResult_ValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"no json", "plain text without braces"},
		{"invalid json", `{"target_persona": "EM",`},
		{"empty follow_up_message", `{
			"target_persona": "EM",
			"key_hook": "Hook",
			"linkedin_note": "Short note",
			"linkedin_dm": "DM",
			"cold_email_subject": "Subj",
			"cold_email_body": "Body",
			"follow_up_message": "   "
		}`},
		{"missing cold_email_subject", `{
			"target_persona": "EM",
			"key_hook": "Hook",
			"linkedin_note": "Short note",
			"linkedin_dm": "DM",
			"cold_email_body": "Body",
			"follow_up_message": "Follow up"
		}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseColdOutreachResult(tc.raw); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

func TestParseColdOutreachResult_LinkedInNoteOverLimitWarning(t *testing.T) {
	longNote := strings.Repeat("a", 305)
	rawJSON := `{
		"target_persona": "Engineering Manager",
		"key_hook": "Built Go services.",
		"linkedin_note": "` + longNote + `",
		"linkedin_dm": "Hello, I built Go services.",
		"cold_email_subject": "Go Backend Engineer",
		"cold_email_body": "Hi, I am reaching out about the backend role.",
		"follow_up_message": "Checking back in on my previous note."
	}`

	res, err := parseColdOutreachResult(rawJSON)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Warnings) == 0 {
		t.Fatalf("expected warning when linkedin_note exceeds 300 chars")
	}
	if !strings.Contains(res.Warnings[0], "300") {
		t.Fatalf("expected 300-char warning, got: %v", res.Warnings)
	}
}

func TestParseColdOutreachResult_UnownedTechWarning(t *testing.T) {
	rawJSON := `{
		"target_persona": "Engineering Manager",
		"key_hook": "I encapsulate clean Go APIs with PostgreSQL.",
		"linkedin_note": "Hi, I build Go services and would love to connect.",
		"linkedin_dm": "I have production experience with Kubernetes and Terraform.",
		"cold_email_subject": "Backend Engineer — Go & Cloud",
		"cold_email_body": "Hi, I built Go services and deployed them cleanly.",
		"follow_up_message": "Following up on my note."
	}`

	res, err := parseColdOutreachResult(rawJSON, "kubernetes", "terraform", "sap")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	joined := strings.Join(res.Warnings, " | ")
	if !strings.Contains(joined, "kubernetes") || !strings.Contains(joined, "terraform") {
		t.Fatalf("expected warnings for kubernetes and terraform, got: %v", res.Warnings)
	}
	if strings.Contains(joined, "sap") {
		t.Fatalf("unexpected false-positive warning for 'sap' inside 'encapsulate': %v", res.Warnings)
	}
}

func TestGenerateColdOutreach_WithMockLLM(t *testing.T) {
	var capturedPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(bodyBytes)
		capturedPrompt = string(bodyBytes)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"target_persona\":\"Backend Tech Lead\",\"key_hook\":\"Built Go + Redis Streams worker pool.\",\"linkedin_note\":\"Hi, I noticed your Go backend role and built a similar Redis Streams pipeline.\",\"linkedin_dm\":\"Thanks for connecting! Would love to chat about the Go role.\",\"cold_email_subject\":\"Backend Engineer — Go & Redis\",\"cold_email_body\":\"Hi, I engineered a Go worker pool with PostgreSQL.\",\"follow_up_message\":\"Following up on my email from last week.\"}"}}]}`))
	}))
	defer srv.Close()

	svc := &TailorService{
		client: &LLMClient{
			endpoints: []providerEndpoint{
				{provider: ProviderGroq, apiKey: "test-key", model: "test-model", baseURL: srv.URL, label: "mock"},
			},
			client:      &http.Client{Timeout: 2 * time.Second},
			baseBackoff: 10 * time.Millisecond,
		},
		candidateName: "Test Engineer",
		masterProfile: "CANDIDATE FULL NAME: Test Engineer\nLOCATION: Istanbul\nSKILLS: Go, PostgreSQL, Redis",
		unownedTech:   []string{"kubernetes", "terraform"},
	}

	res, err := svc.GenerateColdOutreach(context.Background(), "Backend Engineer", "Acme", "Remote", "Go and PostgreSQL services")
	if err != nil {
		t.Fatalf("GenerateColdOutreach failed: %v", err)
	}
	if res.TargetPersona != "Backend Tech Lead" {
		t.Errorf("unexpected target_persona: %q", res.TargetPersona)
	}
	if !strings.Contains(capturedPrompt, "Test Engineer") || !strings.Contains(capturedPrompt, "kubernetes, terraform") {
		t.Errorf("expected prompt to include candidate name and unowned tech guardrails")
	}
}

func TestDynamicPromptLocationStrategy(t *testing.T) {
	t.Run("Brussels EU base keeps Tier-1 EU and Tier-3 Turkey", func(t *testing.T) {
		cfg := &config.CandidateConfig{
			Name:            "Candidate EU",
			Location:        "Brussels, Belgium",
			TargetLocations: []string{"Brussels", "Amsterdam", "Remote"},
		}
		pb := NewPromptBuilder(cfg)
		prompt := pb.Build("Backend Engineer", "TechCo", "Brussels", "Go backend role")
		if !strings.Contains(prompt, "Brussels & Belgium") {
			t.Errorf("expected Brussels & Belgium Tier-1 rule for Brussels location")
		}
		if !strings.Contains(prompt, "roles located in Turkey are Tier-3") {
			t.Errorf("expected Turkey Tier-3 rule for Brussels location")
		}

		interviewStrat := buildInterviewLocationStrategy(buildMasterProfile(cfg))
		if !strings.Contains(interviewStrat, "BELGIUM / EU HIRING") {
			t.Errorf("expected BELGIUM / EU HIRING strategy for Brussels location, got: %s", interviewStrat)
		}
	})

	t.Run("Non-EU home base uses configured location as Tier-1", func(t *testing.T) {
		cfg := &config.CandidateConfig{
			Name:            "Candidate OSS",
			Location:        "Istanbul",
			TargetLocations: []string{"Istanbul", "Ankara", "Remote"},
		}
		pb := NewPromptBuilder(cfg)
		prompt := pb.Build("Backend Engineer", "TechCo", "Istanbul", "Go backend role")
		if !strings.Contains(prompt, "TIER-1 HOME BASE & HIGH ACCESSIBILITY (location_fit 0.8-1.0): Istanbul") {
			t.Errorf("expected Istanbul as Tier-1 home base in prompt")
		}
		if strings.Contains(prompt, "Since the candidate is currently based in Brussels") {
			t.Errorf("did not expect hardcoded Brussels base assumption for Istanbul candidate")
		}

		interviewStrat := buildInterviewLocationStrategy(buildMasterProfile(cfg))
		if !strings.Contains(interviewStrat, "ISTANBUL / TARGET MARKET HIRING") {
			t.Errorf("expected ISTANBUL / TARGET MARKET HIRING strategy, got: %s", interviewStrat)
		}
	})
}
