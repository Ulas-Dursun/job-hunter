package analyzer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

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

func TestColdOutreachPrompt_StrictLinkedInNoteTargets(t *testing.T) {
	svc := NewTailorService(nil)
	prompt := svc.buildColdOutreachPrompt("Backend Engineer", "Acme", "Brussels", "Go and PostgreSQL")
	want := "STRICT MAX 300 chars — write 180-240 chars (EXACTLY 2 short sentences, <= 38 words total, single line)"
	if !strings.Contains(prompt, want) {
		t.Errorf("expected strict linkedin_note guidance %q in prompt", want)
	}
}

func TestClampLinkedInNote_DeterministicGuarantees(t *testing.T) {
	t.Run("normalizes whitespace and newlines without clamping when under limit", func(t *testing.T) {
		in := "Hi Alex,\n\nI built   a Go worker pool.\tWould love to connect."
		got, clamped := clampLinkedInNote(in, 300)
		if clamped {
			t.Errorf("expected clamped=false, got true")
		}
		want := "Hi Alex, I built a Go worker pool. Would love to connect."
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("cuts at last full sentence boundary >= 140 runes without ellipsis", func(t *testing.T) {
		s1 := "Hi Alex, I saw Acme is scaling its Go 1.23 and Redis Streams ingestion pipeline across Brussels."
		s2 := "I recently engineered a concurrent Go worker pool with PostgreSQL and Prometheus metrics."
		s3 := "I would really love to connect and share architecture trade-offs, benchmarks, and concrete latency numbers from my recent distributed systems implementation at length."
		in := s1 + " " + s2 + " " + s3
		if utf8.RuneCountInString(in) <= 300 {
			t.Fatalf("test fixture must exceed 300 runes, got %d", utf8.RuneCountInString(in))
		}
		got, clamped := clampLinkedInNote(in, 300)
		if !clamped {
			t.Fatalf("expected clamped=true")
		}
		want := s1 + " " + s2
		if got != want {
			t.Errorf("expected clean sentence cut %q, got %q", want, got)
		}
		if utf8.RuneCountInString(got) > 300 {
			t.Errorf("expected <= 300 runes, got %d", utf8.RuneCountInString(got))
		}
	})

	t.Run("falls back to word boundary <= 297 + ellipsis when no sentence boundary >= 140", func(t *testing.T) {
		in := "Hi Alex, " + strings.Repeat("distributed systems backend engineering ", 10)
		got, clamped := clampLinkedInNote(in, 300)
		if !clamped {
			t.Fatalf("expected clamped=true")
		}
		if n := utf8.RuneCountInString(got); n > 300 {
			t.Errorf("expected <= 300 runes, got %d (%q)", n, got)
		}
		if !strings.HasSuffix(got, "...") {
			t.Errorf("expected ellipsis suffix on word-boundary clamp, got %q", got)
		}
	})

	t.Run("handles multibyte Turkish/Unicode runes and unbroken long token", func(t *testing.T) {
		in := strings.Repeat("şğüöçıİ", 50) // 350 runes, no spaces
		got, clamped := clampLinkedInNote(in, 300)
		if !clamped {
			t.Fatalf("expected clamped=true")
		}
		if n := utf8.RuneCountInString(got); n != 300 {
			t.Errorf("expected exact 300 runes, got %d", n)
		}
		if !utf8.ValidString(got) {
			t.Errorf("result is not valid UTF-8")
		}
	})
}

func TestGenerateColdOutreach_RewritesOverlongNoteOnceAndClampsFallback(t *testing.T) {
	longNote := "Hi Alex, I noticed your backend engineering team is scaling distributed Go and PostgreSQL services across Europe right now. I built a concurrent Go worker pool with Redis Streams, exponential backoff, and Prometheus observability for high-throughput job pipelines. Would love to connect and discuss how my experience maps to your platform roadmap!"
	if utf8.RuneCountInString(longNote) <= 300 {
		t.Fatalf("fixture must exceed 300 runes, got %d", utf8.RuneCountInString(longNote))
	}

	t.Run("single rewrite call shortens note under 300 without clamp warning", func(t *testing.T) {
		var calls int
		shortNote := "Hi Alex, I saw Acme scales Go and PostgreSQL pipelines. I built a concurrent Go + Redis Streams worker pool and would love to connect."
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			var content string
			if calls == 1 {
				b, _ := json.Marshal(map[string]string{
					"target_persona":     "Engineering Manager",
					"key_hook":           "Go + Redis Streams.",
					"linkedin_note":      longNote,
					"linkedin_dm":        "Thanks for connecting!",
					"cold_email_subject": "Backend Engineer — Go",
					"cold_email_body":    "Hi Alex, I built Go services.",
					"follow_up_message":  "Following up on my note.",
				})
				content = "<think>drafting {note}</think>\n" + string(b)
			} else {
				b, _ := json.Marshal(map[string]string{"linkedin_note": shortNote})
				content = string(b)
			}
			resp, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": content}}},
			})
			_, _ = w.Write(resp)
		}))
		defer srv.Close()

		svc := &TailorService{
			client: &LLMClient{
				endpoints: []providerEndpoint{
					{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "mock"},
				},
				client:      &http.Client{Timeout: 2 * time.Second},
				baseBackoff: 5 * time.Millisecond,
			},
			candidateName: "Test Engineer",
			masterProfile: "SKILLS: Go, PostgreSQL",
		}

		res, err := svc.GenerateColdOutreach(context.Background(), "Backend Engineer", "Acme", "Brussels", "Go services")
		if err != nil {
			t.Fatalf("GenerateColdOutreach failed: %v", err)
		}
		if calls != 2 {
			t.Errorf("expected exactly 2 LLM calls (initial + 1 rewrite), got %d", calls)
		}
		if res.LinkedInNote != shortNote {
			t.Errorf("expected rewritten short note, got %q", res.LinkedInNote)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("expected 0 warnings after clean rewrite, got %v", res.Warnings)
		}
	})

	t.Run("deterministic clamp guarantees <= 300 runes if rewrite still exceeds limit", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			var content string
			if calls == 1 {
				b, _ := json.Marshal(map[string]string{
					"target_persona":     "Engineering Manager",
					"key_hook":           "Go + Redis Streams.",
					"linkedin_note":      longNote,
					"linkedin_dm":        "Thanks for connecting!",
					"cold_email_subject": "Backend Engineer — Go",
					"cold_email_body":    "Hi Alex, I built Go services.",
					"follow_up_message":  "Following up on my note.",
				})
				content = string(b)
			} else {
				// Rewrite still exceeds 300 chars
				b, _ := json.Marshal(map[string]string{"linkedin_note": longNote})
				content = string(b)
			}
			resp, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": content}}},
			})
			_, _ = w.Write(resp)
		}))
		defer srv.Close()

		svc := &TailorService{
			client: &LLMClient{
				endpoints: []providerEndpoint{
					{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "mock"},
				},
				client:      &http.Client{Timeout: 2 * time.Second},
				baseBackoff: 5 * time.Millisecond,
			},
			candidateName: "Test Engineer",
			masterProfile: "SKILLS: Go, PostgreSQL",
		}

		res, err := svc.GenerateColdOutreach(context.Background(), "Backend Engineer", "Acme", "Brussels", "Go services")
		if err != nil {
			t.Fatalf("GenerateColdOutreach failed: %v", err)
		}
		if calls != 2 {
			t.Errorf("expected exactly 2 LLM calls (initial + 1 rewrite), got %d", calls)
		}
		if n := utf8.RuneCountInString(res.LinkedInNote); n > 300 {
			t.Errorf("expected deterministic clamp <= 300 runes, got %d (%q)", n, res.LinkedInNote)
		}
		if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "otomatik kısaltıldı") {
			t.Errorf("expected auto-clamped warning, got %v", res.Warnings)
		}
	})
}
