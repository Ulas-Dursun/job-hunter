package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ulasdursun/job-hunter/internal/config"
)

func TestCollectEnvKeys(t *testing.T) {
	os.Setenv("TEST_KEY_BASE", "key1, key2")
	os.Setenv("TEST_KEY_BASE_2", "key3")
	os.Setenv("TEST_KEY_BASE_3", "key1") // Duplicate

	defer func() {
		os.Unsetenv("TEST_KEY_BASE")
		os.Unsetenv("TEST_KEY_BASE_2")
		os.Unsetenv("TEST_KEY_BASE_3")
	}()

	keys := collectEnvKeys("TEST_KEY_BASE")
	if len(keys) != 3 {
		t.Fatalf("expected 3 unique keys, got %d (%v)", len(keys), keys)
	}
	if keys[0] != "key1" || keys[1] != "key2" || keys[2] != "key3" {
		t.Errorf("unexpected key sequence: %v", keys)
	}
}

func TestBuildFailoverChain_EmptyWhenNoKeys(t *testing.T) {
	chain := buildFailoverChain("gemini-2.5-flash")
	// If no env vars are set, chain should just have length equal to whatever keys are present in env
	if chain == nil {
		t.Errorf("expected non-nil chain slice")
	}
}

func TestNewLLMClient(t *testing.T) {
	client := NewLLMClient("gemini-2.5-flash", 10*time.Second)
	if client == nil {
		t.Fatalf("expected non-nil LLMClient")
	}
	if client.client.Timeout != 10*time.Second {
		t.Errorf("expected timeout 10s, got %v", client.client.Timeout)
	}
}

func TestGenerate_WrapsErrAIBusyWhenAllEndpoints429Or503(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls%2 == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limit exceeded"}`))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"service unavailable"}`))
	}))
	defer srv.Close()

	client := &LLMClient{
		endpoints: []providerEndpoint{
			{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
			{provider: ProviderGroq, apiKey: "k2", model: "m2", baseURL: srv.URL, label: "ep2"},
		},
		client:      &http.Client{Timeout: 2 * time.Second},
		baseBackoff: 10 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, err := client.Generate(ctx, "test prompt", 100, 0.10)
	if err == nil {
		t.Fatalf("expected error when all endpoints return 429/503, got nil")
	}
	if !errors.Is(err, ErrAIBusy) {
		t.Errorf("expected error to wrap ErrAIBusy, got: %v", err)
	}
	if !IsTransient(err) {
		t.Errorf("expected IsTransient(err) == true when all endpoints return 429/503, got false (err: %v)", err)
	}
}

func TestGenerate_ForwardsTemperaturePerCall(t *testing.T) {
	var capturedTemps []float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if temp, ok := body["temperature"].(float64); ok {
			capturedTemps = append(capturedTemps, temp)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
	}))
	defer srv.Close()

	client := &LLMClient{
		endpoints: []providerEndpoint{
			{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
		},
		client: &http.Client{Timeout: 2 * time.Second},
	}

	// 1. Scoring temperature (0.10)
	if _, err := client.Generate(context.Background(), "score", 200, 0.10); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 2. Tailor/Interview temperature (0.25)
	if _, err := client.Generate(context.Background(), "tailor", 200, 0.25); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(capturedTemps) != 2 || capturedTemps[0] != 0.10 || capturedTemps[1] != 0.25 {
		t.Errorf("expected temperatures [0.10, 0.25], got %v", capturedTemps)
	}
}

func TestSharedRateLimiter_SharedAcrossServices(t *testing.T) {
	lim1 := SharedRateLimiter(30)
	lim2 := SharedRateLimiter(30)
	if lim1 == nil || lim1 != lim2 {
		t.Errorf("expected identical shared rate limiter instance across services")
	}
}

func TestCallGemini_ConcatenatesMultipleParts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"candidates": [{
				"content": {
					"parts": [
						{"text": "{\"part1\": \"hello\", "},
						{"text": "\"part2\": \"world\"}"}
					]
				}
			}]
		}`))
	}))
	defer srv.Close()

	// callGemini URL'si geminiAPIURL formatını kullandığı için roundTripper üzerinden test sunucusuna yönlendiriyoruz.
	client := &LLMClient{
		client: &http.Client{
			Timeout: 2 * time.Second,
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				req2 := req.Clone(req.Context())
				req2.URL.Scheme = "http"
				req2.URL.Host = strings.TrimPrefix(srv.URL, "http://")
				return http.DefaultTransport.RoundTrip(req2)
			}),
		},
	}

	ep := providerEndpoint{
		provider: ProviderGemini,
		apiKey:   "test-key",
		model:    "gemini-flash-lite-latest",
		label:    "gemini#1",
	}

	got, err := client.callGemini(context.Background(), ep, "test prompt", 500, 0.1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := `{"part1": "hello", "part2": "world"}`
	if got != want {
		t.Errorf("expected combined parts %q, got %q", want, got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestGenerate_Retries502And504(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			w.WriteHeader(http.StatusBadGateway) // 502
			_, _ = w.Write([]byte(`bad gateway`))
		case 2:
			w.WriteHeader(http.StatusGatewayTimeout) // 504
			_, _ = w.Write([]byte(`gateway timeout`))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
		}
	}))
	defer srv.Close()

	client := &LLMClient{
		endpoints: []providerEndpoint{
			{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
			{provider: ProviderGroq, apiKey: "k2", model: "m2", baseURL: srv.URL, label: "ep2"},
		},
		client:      &http.Client{Timeout: 2 * time.Second},
		baseBackoff: 5 * time.Millisecond,
	}

	res, err := client.Generate(context.Background(), "prompt", 200, 0.1)
	if err != nil {
		t.Fatalf("expected failover recovery after 502 and 504, got error: %v", err)
	}
	if res != `{"ok":true}` {
		t.Errorf("unexpected response: %s", res)
	}
	if calls != 3 {
		t.Errorf("expected 3 calls (502 -> 504 -> backoff -> 200), got %d", calls)
	}
}

func TestIsFailoverRetryable_StatusAndTimeout(t *testing.T) {
	ctx := context.Background()
	for _, code := range []int{429, 500, 502, 503, 504} {
		err := &httpStatusError{Provider: "groq", Status: code, Body: "err"}
		if !isFailoverRetryable(ctx, err) {
			t.Errorf("expected HTTP %d to be retryable", code)
		}
	}
	if isFailoverRetryable(ctx, &httpStatusError{Provider: "groq", Status: 400, Body: "bad request"}) {
		t.Errorf("expected HTTP 400 not to be retryable")
	}

	// Client timeout (ctx.Err() == nil iken DeadlineExceeded)
	if !isFailoverRetryable(ctx, context.DeadlineExceeded) {
		t.Errorf("expected client timeout with active parent ctx to be retryable")
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if isFailoverRetryable(canceledCtx, context.DeadlineExceeded) {
		t.Errorf("expected timeout with canceled parent ctx NOT to be retryable")
	}
}

func TestCallGroq_MinTokensForReasoningAndProviderLabel(t *testing.T) {
	var capturedMaxTokens float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if mt, ok := body["max_tokens"].(float64); ok {
			capturedMaxTokens = mt
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`bad request`))
	}))
	defer srv.Close()

	client := &LLMClient{
		client: &http.Client{Timeout: 2 * time.Second},
	}
	ep := providerEndpoint{
		provider: ProviderOpenAIComp,
		apiKey:   "k1",
		model:    "openai/gpt-oss-120b",
		baseURL:  srv.URL,
		label:    "openrouter#1",
	}

	_, err := client.callGroq(context.Background(), ep, "hello", 500, 0.2)
	if err == nil {
		t.Fatalf("expected error on 400 status")
	}
	if int(capturedMaxTokens) != 1800 {
		t.Errorf("expected reasoning min max_tokens=1800, got %v", capturedMaxTokens)
	}
	if !strings.Contains(err.Error(), string(ProviderOpenAIComp)) {
		t.Errorf("expected error to contain provider %q, got %q", ProviderOpenAIComp, err.Error())
	}
}

func TestParseScoreResponse_SyncsMatchScoreAndActionWithBreakdown(t *testing.T) {
	// 1. LocationFit: 0.9, SeniorityFit: 1.8 (toplam 7.8) inceleme talebini tek başına geçersiz kılmaz.
	raw := `{
		"reasoning": "Strong Go distributed systems fit for Canonical Graduate Juju team.",
		"role_family": "primary",
		"skill_overlap": ["Go", "Docker", "Linux"],
		"missing_skills": ["Juju"],
		"red_flags": [],
		"score_breakdown": {
			"tech_fit": 3.6,
			"seniority_fit": 1.8,
			"domain_fit": 1.5,
			"location_fit": 0.9
		},
		"match_score": 6.8,
		"action": "watch"
	}`

	res, err := parseScoreResponse(raw)
	if err != nil {
		t.Fatalf("parseScoreResponse failed: %v", err)
	}
	if res.MatchScore != 6.8 || res.Action != "watch" {
		t.Errorf("expected watch at 6.8, got %+v", res)
	}

	// 2. LocationFit: 0.0 (toplam 7.2) ve match_score: 2.5, action: "skip" -> 7.2 apply'a EZİLMEMELİ (<= 3.5 ve "skip" kalmalı)
	rawDisqualifiedLoc := `{
		"reasoning": "Strong tech fit but remote locked to KSA.",
		"role_family": "primary",
		"skill_overlap": ["Go", "Docker"],
		"missing_skills": [],
		"red_flags": ["Remote locked to KSA"],
		"score_breakdown": {
			"tech_fit": 4.2,
			"seniority_fit": 1.8,
			"domain_fit": 1.2,
			"location_fit": 0.0
		},
		"match_score": 2.5,
		"action": "skip"
	}`

	resDisq, err := parseScoreResponse(rawDisqualifiedLoc)
	if err != nil {
		t.Fatalf("parseScoreResponse failed: %v", err)
	}
	if resDisq.MatchScore > 3.5 || resDisq.MatchScore != 2.5 {
		t.Errorf("expected disqualified MatchScore to remain 2.5 (<= 3.5), got %v", resDisq.MatchScore)
	}
	if resDisq.Action != "skip" {
		t.Errorf("expected Action %q, got %q", "skip", resDisq.Action)
	}

	// 3. LocationFit <= 0.1 iken yüksek match_score (6.0 watch) gelse bile <= 3.5 ve "skip" olmalı
	rawZeroLoc := `{
		"reasoning": "Non-target remote region penalty applied.",
		"role_family": "primary",
		"skill_overlap": ["Go"],
		"missing_skills": [],
		"red_flags": ["Remote locked to non-target region"],
		"score_breakdown": {
			"tech_fit": 4.2,
			"seniority_fit": 1.8,
			"domain_fit": 1.2,
			"location_fit": 0.0
		},
		"match_score": 6.0,
		"action": "watch"
	}`

	resZeroLoc, err := parseScoreResponse(rawZeroLoc)
	if err != nil {
		t.Fatalf("parseScoreResponse failed: %v", err)
	}
	if resZeroLoc.MatchScore != 3.5 {
		t.Errorf("expected MatchScore capped at 3.5 when LocationFit <= 0.1, got %v", resZeroLoc.MatchScore)
	}
	if resZeroLoc.Action != "skip" {
		t.Errorf("expected Action %q, got %q", "skip", resZeroLoc.Action)
	}
}

func TestParseScoreResponse_AcceptsStringAndFractionFloats(t *testing.T) {
	raw := `{
		"reasoning": "Canonical Graduate Software Engineer Open Source and Linux role.",
		"role_family": "primary",
		"skill_overlap": ["Go", "Python", "Linux"],
		"missing_skills": [],
		"red_flags": [],
		"score_breakdown": {
			"tech_fit": "4.2",
			"seniority_fit": "2.3/2.5",
			"domain_fit": "1,2 / 1.5",
			"location_fit": "0.8"
		},
		"match_score": "8.5",
		"action": "apply"
	}`

	res, err := parseScoreResponse(raw)
	if err != nil {
		t.Fatalf("parseScoreResponse failed on string floats: %v", err)
	}
	if res.ScoreBreakdown == nil {
		t.Fatalf("expected non-nil ScoreBreakdown")
	}
	if res.ScoreBreakdown.TechFit != 4.2 {
		t.Errorf("expected TechFit 4.2, got %v", res.ScoreBreakdown.TechFit)
	}
	if res.ScoreBreakdown.SeniorityFit != 2.3 {
		t.Errorf("expected SeniorityFit 2.3, got %v", res.ScoreBreakdown.SeniorityFit)
	}
	if res.ScoreBreakdown.DomainFit != 1.2 {
		t.Errorf("expected DomainFit 1.2, got %v", res.ScoreBreakdown.DomainFit)
	}
	if res.ScoreBreakdown.LocationFit != 0.8 {
		t.Errorf("expected LocationFit 0.8, got %v", res.ScoreBreakdown.LocationFit)
	}
	if res.MatchScore != 8.5 {
		t.Errorf("expected MatchScore 8.5, got %v", res.MatchScore)
	}
	if res.Action != "apply" {
		t.Errorf("expected Action apply, got %q", res.Action)
	}
}

func TestAnalyze_RetriesNextEndpointOnMalformedJSONAndMarksTransient(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"not valid json at all"}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"reasoning\":\"Good fit.\",\"role_family\":\"primary\",\"skill_overlap\":[\"Go\"],\"missing_skills\":[],\"red_flags\":[],\"score_breakdown\":{\"tech_fit\":\"4.2\",\"seniority_fit\":\"2.3/2.5\",\"domain_fit\":1.2,\"location_fit\":0.8},\"match_score\":\"8.5\",\"action\":\"apply\"}"}}]}`))
	}))
	defer srv.Close()

	ga := &GeminiAnalyzer{
		client: &LLMClient{
			endpoints: []providerEndpoint{
				{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
				{provider: ProviderGroq, apiKey: "k2", model: "m2", baseURL: srv.URL, label: "ep2"},
			},
			client: &http.Client{Timeout: 2 * time.Second},
		},
		builder: NewPromptBuilder(nil),
		maxTok:  500,
	}

	res, err := ga.Analyze(context.Background(), "Graduate Software Engineer", "Canonical", "Remote, EMEA", "Go and Linux")
	if err != nil {
		t.Fatalf("expected Analyze to recover on second endpoint after malformed JSON, got: %v", err)
	}
	if res.MatchScore != 8.5 || res.Action != "apply" {
		t.Errorf("unexpected result after failover: %+v", res)
	}
}

func TestParseScoreResponse_LanguageBarrierGuard(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "mandatory german in red_flags",
			raw: `{
				"reasoning": "Strong Go backend fit in Berlin.",
				"role_family": "primary",
				"skill_overlap": ["Go", "Docker"],
				"missing_skills": [],
				"red_flags": ["German fluency required for client communication"],
				"score_breakdown": {"tech_fit": 4.2, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.8},
				"match_score": 8.2,
				"action": "apply"
			}`,
		},
		{
			name: "dutch language skills in missing_skills",
			raw: `{
				"reasoning": "Good Python role in Brussels.",
				"role_family": "primary",
				"skill_overlap": ["Python", "SQL"],
				"missing_skills": ["Dutch language skills"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 4.0, "seniority_fit": 2.1, "domain_fit": 1.2, "location_fit": 1.0},
				"match_score": 8.3,
				"action": "apply"
			}`,
		},
		{
			name: "requires good dutch language skills in red_flags with technical missing_skills",
			raw: `{
				"reasoning": "Utrecht University software engineer role.",
				"role_family": "primary",
				"skill_overlap": ["Python", "Java", "Docker"],
				"missing_skills": ["SOLR"],
				"red_flags": ["Role requires good Dutch language skills"],
				"score_breakdown": {"tech_fit": 3.8, "seniority_fit": 2.0, "domain_fit": 1.1, "location_fit": 0.9},
				"match_score": 7.8,
				"action": "apply"
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseScoreResponse(tc.raw)
			if err != nil {
				t.Fatalf("parseScoreResponse failed: %v", err)
			}
			if res.ScoreBreakdown.LocationFit != 0.0 {
				t.Errorf("expected LocationFit 0.0, got %v", res.ScoreBreakdown.LocationFit)
			}
			if res.MatchScore > 3.5 {
				t.Errorf("expected MatchScore <= 3.5, got %v", res.MatchScore)
			}
			if res.Action != "skip" {
				t.Errorf("expected Action %q, got %q", "skip", res.Action)
			}
		})
	}
}

func TestParseScoreResponse_LanguageBarrierSoftExceptionsNotSkipped(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "preferred asset",
			raw: `{
				"reasoning": "Proximus Junior AI Engineer role in Brussels.",
				"role_family": "primary",
				"skill_overlap": ["Python", "SQL", "AWS"],
				"missing_skills": ["French or Dutch (preferred asset)"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 4.0, "seniority_fit": 2.1, "domain_fit": 1.2, "location_fit": 1.0},
				"match_score": 8.3,
				"action": "apply"
			}`,
		},
		{
			name: "strong asset english required",
			raw: `{
				"reasoning": "Proximus Junior AI Engineer role in Brussels.",
				"role_family": "primary",
				"skill_overlap": ["Python", "SQL", "AWS"],
				"missing_skills": [],
				"red_flags": ["French and/or Dutch mentioned as a strong asset (English is required)"],
				"score_breakdown": {"tech_fit": 4.0, "seniority_fit": 2.1, "domain_fit": 1.2, "location_fit": 1.0},
				"match_score": 8.3,
				"action": "apply"
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseScoreResponse(tc.raw)
			if err != nil {
				t.Fatalf("parseScoreResponse failed: %v", err)
			}
			if res.MatchScore != 8.3 {
				t.Errorf("expected MatchScore 8.3, got %v", res.MatchScore)
			}
			if res.Action != "apply" {
				t.Errorf("expected Action %q, got %q", "apply", res.Action)
			}
		})
	}
}

func TestParseScoreResponse_SeniorityGateCapsGeneralMidLevelToWatch(t *testing.T) {
	raw := `{
		"reasoning": "Strong Go fit for general Canonical Software Engineer role.",
		"role_family": "primary",
		"skill_overlap": ["Go", "Docker", "Linux"],
		"missing_skills": ["Juju"],
		"red_flags": [],
		"score_breakdown": {
			"tech_fit": 4.2,
			"seniority_fit": 1.2,
			"domain_fit": 1.5,
			"location_fit": 0.9
		},
		"match_score": 7.8,
		"action": "apply"
	}`

	res, err := parseScoreResponse(raw)
	if err != nil {
		t.Fatalf("parseScoreResponse failed: %v", err)
	}
	if res.MatchScore != 6.8 {
		t.Errorf("expected MatchScore capped at 6.8 when seniority_fit < 1.7, got %v", res.MatchScore)
	}
	if res.Action != "watch" {
		t.Errorf("expected Action %q when seniority_fit < 1.7, got %q", "watch", res.Action)
	}
}

func TestParseScoreResponse_PrimaryStackMismatchCapsCSharpDotNet(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "C# and .NET in missing_skills",
			raw: `{
				"reasoning": "Backend role using C# and .NET with Docker and SQL.",
				"role_family": "primary",
				"skill_overlap": ["Docker", "SQL", "REST APIs"],
				"missing_skills": ["C#", ".NET"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 4.0, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 8.1,
				"action": "apply"
			}`,
		},
		{
			name: "Requires C#/.NET stack in red_flags",
			raw: `{
				"reasoning": "Backend role using C#/.NET stack with Docker and SQL.",
				"role_family": "primary",
				"skill_overlap": ["Docker", "SQL", "REST APIs"],
				"missing_skills": [],
				"red_flags": ["Requires C#/.NET stack"],
				"score_breakdown": {"tech_fit": 4.0, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 8.1,
				"action": "apply"
			}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseScoreResponse(tc.raw)
			if err != nil {
				t.Fatalf("parseScoreResponse failed: %v", err)
			}
			if res.ScoreBreakdown.TechFit != 2.6 {
				t.Errorf("expected TechFit capped at 2.6, got %v", res.ScoreBreakdown.TechFit)
			}
			// 2.6 + 2.0 + 1.2 + 0.9 = 6.7
			if res.MatchScore != 6.7 {
				t.Errorf("expected MatchScore synced to 6.7, got %v", res.MatchScore)
			}
			if res.Action != "watch" {
				t.Errorf("expected Action %q, got %q", "watch", res.Action)
			}
		})
	}
}

func TestParseScoreResponse_PreservesValidArchitecturalAndPriorityBonus(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantScore  float64
		wantAction string
	}{
		{
			name: "preserves +0.8 architectural + priority company bonus",
			raw: `{
				"reasoning": "Strong Distributed Systems Go fit at priority company.",
				"role_family": "primary",
				"skill_overlap": ["Go", "Redis", "Docker"],
				"missing_skills": [],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 3.8, "seniority_fit": 1.8, "domain_fit": 1.1, "location_fit": 0.9},
				"match_score": 8.4,
				"action": "apply"
			}`,
			wantScore:  8.4,
			wantAction: "apply",
		},
		{
			name: "preserves exact +0.9 boundary bonus without float precision loss",
			raw: `{
				"reasoning": "Strong Architectural Match and Priority Company Bonus applied.",
				"role_family": "primary",
				"skill_overlap": ["Go", "Python", "AWS"],
				"missing_skills": [],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 3.8, "seniority_fit": 1.8, "domain_fit": 1.1, "location_fit": 0.9},
				"match_score": 8.5,
				"action": "apply"
			}`,
			wantScore:  8.5,
			wantAction: "apply",
		},
		{
			name: "rejects excessive bonus > 0.9 and falls back to breakdown sum",
			raw: `{
				"reasoning": "Good fit.",
				"role_family": "primary",
				"skill_overlap": ["Go"],
				"missing_skills": [],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 3.2, "seniority_fit": 1.7, "domain_fit": 0.9, "location_fit": 0.7},
				"match_score": 7.8,
				"action": "apply"
			}`,
			wantScore:  6.5,
			wantAction: "watch",
		},
		{
			name: "rejects bonus when LocationFit <= 0.5 (Tier-3 market)",
			raw: `{
				"reasoning": "Istanbul role with bonus attempt.",
				"role_family": "primary",
				"skill_overlap": ["Go", "Python"],
				"missing_skills": [],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 3.7, "seniority_fit": 1.8, "domain_fit": 1.0, "location_fit": 0.5},
				"match_score": 7.5,
				"action": "apply"
			}`,
			wantScore:  7.0,
			wantAction: "apply",
		},
		{
			name: "rejects bonus when SeniorityFit < 1.7",
			raw: `{
				"reasoning": "Mid-level role.",
				"role_family": "primary",
				"skill_overlap": ["Go", "Docker"],
				"missing_skills": [],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 3.6, "seniority_fit": 1.5, "domain_fit": 1.0, "location_fit": 0.8},
				"match_score": 7.4,
				"action": "apply"
			}`,
			wantScore:  6.9,
			wantAction: "watch",
		},
		{
			name: "rejects bonus when TechFit < 3.0",
			raw: `{
				"reasoning": "Adjacent tech stack.",
				"role_family": "secondary",
				"skill_overlap": ["SQL"],
				"missing_skills": ["Spark"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 2.8, "seniority_fit": 1.8, "domain_fit": 1.1, "location_fit": 0.9},
				"match_score": 7.1,
				"action": "apply"
			}`,
			wantScore:  6.6,
			wantAction: "watch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseScoreResponse(tc.raw)
			if err != nil {
				t.Fatalf("parseScoreResponse failed: %v", err)
			}
			if res.MatchScore != tc.wantScore {
				t.Errorf("expected MatchScore %v, got %v", tc.wantScore, res.MatchScore)
			}
			if res.Action != tc.wantAction {
				t.Errorf("expected Action %q, got %q", tc.wantAction, res.Action)
			}
		})
	}
}

func TestParseScoreResponse_PrimaryStackMismatchExtendedAndNoFalsePositives(t *testing.T) {
	mismatchCases := []struct {
		name string
		raw  string
	}{
		{
			name: "PHP and Laravel in missing_skills",
			raw: `{
				"reasoning": "Backend role using PHP and Laravel.",
				"role_family": "primary",
				"skill_overlap": ["SQL", "Docker"],
				"missing_skills": ["PHP", "Laravel"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 4.0, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 8.1,
				"action": "apply"
			}`,
		},
		{
			name: "Ruby on Rails primary stack in red_flags",
			raw: `{
				"reasoning": "Backend Ruby on Rails role.",
				"role_family": "primary",
				"skill_overlap": ["PostgreSQL", "Docker"],
				"missing_skills": [],
				"red_flags": ["Primary stack is Ruby on Rails"],
				"score_breakdown": {"tech_fit": 3.9, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 8.0,
				"action": "apply"
			}`,
		},
		{
			name: "Flutter and Dart in missing_skills",
			raw: `{
				"reasoning": "Cross-platform mobile role.",
				"role_family": "primary",
				"skill_overlap": ["REST APIs"],
				"missing_skills": ["Flutter", "Dart"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 3.8, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 7.9,
				"action": "apply"
			}`,
		},
		{
			name: "Swift/iOS stack in red_flags",
			raw: `{
				"reasoning": "Mobile iOS engineering role.",
				"role_family": "primary",
				"skill_overlap": ["Git"],
				"missing_skills": [],
				"red_flags": ["Requires Swift/iOS mobile stack"],
				"score_breakdown": {"tech_fit": 3.7, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 7.8,
				"action": "apply"
			}`,
		},
		{
			name: "Kotlin and Android in missing_skills",
			raw: `{
				"reasoning": "Android developer role.",
				"role_family": "primary",
				"skill_overlap": ["Java"],
				"missing_skills": ["Kotlin", "Android"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 4.1, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 8.2,
				"action": "apply"
			}`,
		},
	}

	for _, tc := range mismatchCases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseScoreResponse(tc.raw)
			if err != nil {
				t.Fatalf("parseScoreResponse failed: %v", err)
			}
			if res.ScoreBreakdown.TechFit != 2.6 {
				t.Errorf("expected TechFit capped at 2.6, got %v", res.ScoreBreakdown.TechFit)
			}
			if res.MatchScore != 6.7 {
				t.Errorf("expected MatchScore synced to 6.7, got %v", res.MatchScore)
			}
			if res.Action != "watch" {
				t.Errorf("expected Action %q, got %q", "watch", res.Action)
			}
		})
	}

	safeCases := []struct {
		name string
		raw  string
	}{
		{
			name: "Kotlin is a nice to have in red_flags and optional in missing_skills",
			raw: `{
				"reasoning": "Strong Java Spring Boot backend role.",
				"role_family": "primary",
				"skill_overlap": ["Java", "Spring Boot", "PostgreSQL"],
				"missing_skills": ["Kotlin (optional)"],
				"red_flags": ["Kotlin is a nice to have"],
				"score_breakdown": {"tech_fit": 4.2, "seniority_fit": 2.1, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 8.4,
				"action": "apply"
			}`,
		},
		{
			name: "Kotlin bare in missing_skills when reasoning notes nice to have",
			raw: `{
				"reasoning": "Strong Java Spring Boot backend role; Kotlin is a nice to have.",
				"role_family": "primary",
				"skill_overlap": ["Java", "Spring Boot", "Docker"],
				"missing_skills": ["Kotlin"],
				"red_flags": [],
				"score_breakdown": {"tech_fit": 4.2, "seniority_fit": 2.1, "domain_fit": 1.2, "location_fit": 0.9},
				"match_score": 8.4,
				"action": "apply"
			}`,
		},
	}

	for _, tc := range safeCases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseScoreResponse(tc.raw)
			if err != nil {
				t.Fatalf("parseScoreResponse failed: %v", err)
			}
			if res.ScoreBreakdown.TechFit != 4.2 {
				t.Errorf("expected TechFit NOT capped (4.2), got %v", res.ScoreBreakdown.TechFit)
			}
			if res.MatchScore != 8.4 || res.Action != "apply" {
				t.Errorf("expected 8.4/apply, got %v/%q", res.MatchScore, res.Action)
			}
		})
	}
}

func TestPromptBuilder_UsesGenderNeutralPronouns(t *testing.T) {
	pb := NewPromptBuilder(nil)
	pb.SetFeedback("Applied to Go backend roles.")
	prompt := pb.Build("Junior Go Engineer", "Acme", "Brussels", "Go and Docker")
	if strings.Contains(prompt, "using his real") || strings.Contains(prompt, "across his 4") {
		t.Errorf("expected gender-neutral pronouns in prompt, found gendered 'his'")
	}
	if !strings.Contains(prompt, "using their real past decisions") || !strings.Contains(prompt, "across their 4 core target pillars") {
		t.Errorf("expected 'their' pronouns in prompt")
	}
}

func TestTailorAndInterview_RetryNextEndpointOnMalformedJSON(t *testing.T) {
	t.Run("GenerateTailoredAssets retries second endpoint", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			if calls == 1 {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"broken json"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"fit_strategy\":\"Strong Go backend match.\",\"cover_letter\":\"I built Go services.\",\"tailored_summary\":\"Backend engineer.\",\"tailored_experience_bullets\":[\"Built API\"],\"tailored_project_bullets\":[\"Built queue\"],\"skills_highlight\":[\"Go\"],\"ats_keywords\":[\"Go\"]}"}}]}`))
		}))
		defer srv.Close()

		svc := &TailorService{
			client: &LLMClient{
				endpoints: []providerEndpoint{
					{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
					{provider: ProviderGroq, apiKey: "k2", model: "m2", baseURL: srv.URL, label: "ep2"},
				},
				client: &http.Client{Timeout: 2 * time.Second},
			},
		}

		res, err := svc.GenerateTailoredAssets(context.Background(), "Go Engineer", "Acme", "Brussels", "Go services")
		if err != nil {
			t.Fatalf("expected GenerateTailoredAssets to recover on second endpoint, got: %v", err)
		}
		if res.CoverLetter != "I built Go services." || calls != 2 {
			t.Errorf("unexpected result or call count (%d): %+v", calls, res)
		}
	})

	t.Run("GenerateInterviewPrep retries second endpoint and validates RoleFocusSummary", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.Header().Set("Content-Type", "application/json")
			if calls == 1 {
				// Empty role_focus_summary triggers validation retry on next endpoint
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"role_focus_summary\":\"\",\"technical_questions\":[{\"question\":\"Q1\",\"why_they_ask\":\"W1\",\"answer_strategy\":\"A1\"},{\"question\":\"Q2\",\"why_they_ask\":\"W2\",\"answer_strategy\":\"A2\"},{\"question\":\"Q3\",\"why_they_ask\":\"W3\",\"answer_strategy\":\"A3\"}],\"behavioral_questions\":[{\"question\":\"B1\",\"star_story_guide\":\"S1\"},{\"question\":\"B2\",\"star_story_guide\":\"S2\"}],\"questions_to_ask\":[\"R1\",\"R2\"]}"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"role_focus_summary\":\"Odak Go mikroservisleri.\",\"technical_questions\":[{\"question\":\"Q1\",\"why_they_ask\":\"W1\",\"answer_strategy\":\"A1\"},{\"question\":\"Q2\",\"why_they_ask\":\"W2\",\"answer_strategy\":\"A2\"},{\"question\":\"Q3\",\"why_they_ask\":\"W3\",\"answer_strategy\":\"A3\"}],\"behavioral_questions\":[{\"question\":\"B1\",\"star_story_guide\":\"S1\"},{\"question\":\"B2\",\"star_story_guide\":\"S2\"}],\"questions_to_ask\":[\"R1\",\"R2\"]}"}}]}`))
		}))
		defer srv.Close()

		svc := &TailorService{
			client: &LLMClient{
				endpoints: []providerEndpoint{
					{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
					{provider: ProviderGroq, apiKey: "k2", model: "m2", baseURL: srv.URL, label: "ep2"},
				},
				client: &http.Client{Timeout: 2 * time.Second},
			},
		}

		res, err := svc.GenerateInterviewPrep(context.Background(), "Go Engineer", "Acme", "Brussels", "Go services")
		if err != nil {
			t.Fatalf("expected GenerateInterviewPrep to recover on second endpoint, got: %v", err)
		}
		if res.RoleFocusSummary != "Odak Go mikroservisleri." || calls != 2 {
			t.Errorf("unexpected result or call count (%d): %+v", calls, res)
		}
	})
}

func TestAnalyze_ReturnsPermanentErrMalformedAIOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"totally broken non-json output"}}]}`))
	}))
	defer srv.Close()

	ga := &GeminiAnalyzer{
		client: &LLMClient{
			endpoints: []providerEndpoint{
				{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
				{provider: ProviderGroq, apiKey: "k2", model: "m2", baseURL: srv.URL, label: "ep2"},
			},
			client: &http.Client{Timeout: 2 * time.Second},
		},
		builder: NewPromptBuilder(nil),
		maxTok:  500,
	}

	_, err := ga.Analyze(context.Background(), "Backend Engineer", "Acme", "Brussels", "Go and PostgreSQL")
	if err == nil {
		t.Fatalf("expected error on permanently malformed JSON output, got nil")
	}
	if !errors.Is(err, ErrMalformedAIOutput) {
		t.Errorf("expected error to wrap ErrMalformedAIOutput, got: %v", err)
	}
	if errors.Is(err, ErrAIBusy) {
		t.Errorf("malformed output must NOT wrap ErrAIBusy, got: %v", err)
	}
	if IsTransient(err) {
		t.Errorf("expected IsTransient(ErrMalformedAIOutput) == false, got true")
	}
}

func TestExtractJSONObject_StripsThinkBlocksWithBraces(t *testing.T) {
	rawScore := `<think>Let me consider {"draft": true} and check score_breakdown {tech: 4}.</think>
	{
		"reasoning": "Strong Go distributed systems fit.",
		"role_family": "primary",
		"skill_overlap": ["Go", "Docker"],
		"missing_skills": [],
		"red_flags": [],
		"score_breakdown": {"tech_fit": 4.0, "seniority_fit": 2.0, "domain_fit": 1.2, "location_fit": 0.9},
		"match_score": 8.1,
		"action": "apply"
	}`

	res, err := parseScoreResponse(rawScore)
	if err != nil {
		t.Fatalf("parseScoreResponse failed with <think> block: %v", err)
	}
	if res.MatchScore != 8.1 || res.Action != "apply" {
		t.Errorf("unexpected parsed score result: %+v", res)
	}

	rawTailor := "<THINK>\nConsidering {unowned: k8s}\n</THINK>\n" + `{"fit_strategy":"Align Go.","cover_letter":"I built Go services.","tailored_summary":"Go engineer.","tailored_experience_bullets":["Built API"],"tailored_project_bullets":["Built queue"],"skills_highlight":["Go"],"ats_keywords":["Go"]}`
	tailored, err := parseTailoredResult(rawTailor)
	if err != nil {
		t.Fatalf("parseTailoredResult failed with <THINK> block: %v", err)
	}
	if tailored.FitStrategy != "Align Go." {
		t.Errorf("unexpected tailored fit_strategy: %q", tailored.FitStrategy)
	}

	rawInterview := "<think>Draft {q: 1}</think>\n" + `{"role_focus_summary":"Go odaklı.","technical_questions":[{"question":"Q1","why_they_ask":"W1","answer_strategy":"A1"},{"question":"Q2","why_they_ask":"W2","answer_strategy":"A2"},{"question":"Q3","why_they_ask":"W3","answer_strategy":"A3"}],"behavioral_questions":[{"question":"B1","star_story_guide":"S1"},{"question":"B2","star_story_guide":"S2"}],"questions_to_ask":["R1","R2"]}`
	prep, err := parseInterviewResult(rawInterview)
	if err != nil {
		t.Fatalf("parseInterviewResult failed with <think> block: %v", err)
	}
	if prep.RoleFocusSummary != "Go odaklı." {
		t.Errorf("unexpected interview role_focus_summary: %q", prep.RoleFocusSummary)
	}
}

func TestGenerate_SkipsFinalRoundBackoffSleep(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"rate limit"}`))
	}))
	defer srv.Close()

	base := 80 * time.Millisecond
	client := &LLMClient{
		endpoints: []providerEndpoint{
			{provider: ProviderGroq, apiKey: "k1", model: "m1", baseURL: srv.URL, label: "ep1"},
		},
		client:      &http.Client{Timeout: 2 * time.Second},
		baseBackoff: base,
	}

	start := time.Now()
	_, err := client.Generate(context.Background(), "prompt", 100, 0.1)
	elapsed := time.Since(start)

	if !errors.Is(err, ErrAIBusy) {
		t.Fatalf("expected ErrAIBusy, got: %v", err)
	}
	if calls != 2 {
		t.Fatalf("expected 2 calls across 2 rounds, got %d", calls)
	}
	// Round 0 sleeps 1*base (80ms); round 1 (final round) must NOT sleep 2*base (160ms).
	if elapsed >= 200*time.Millisecond {
		t.Errorf("expected final-round sleep to be skipped (elapsed=%v, base=%v)", elapsed, base)
	}
}

func TestPromptBuilder_TwoTierBIDataAnalystCalibration(t *testing.T) {
	pb := NewPromptBuilder(nil)
	prompt := pb.Build("Junior Analytics Engineer", "Silverfin", "Ghent", "SQL, Python, dbt, Data Warehouse")

	for _, needle := range []string{
		"6.2-6.9",
		"7.0-7.6",
		`role_family: "secondary"`,
		`rather than core software engineering`,
		"Pure reporting / low-code BI",
	} {
		if !strings.Contains(prompt, needle) {
			t.Errorf("expected two-tier BI/Data Analyst calibration rule %q in prompt", needle)
		}
	}
}

func TestGenerate_FailsOverImmediatelyOn413PayloadTooLarge(t *testing.T) {
	t.Run("rotates from groq 413 to gemini immediately without sleeping", func(t *testing.T) {
		var order []string
		groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "groq")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte(`{"error":"Request too large for model on tokens per minute (TPM)"}`))
		}))
		defer groqSrv.Close()

		geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "gemini")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
		}))
		defer geminiSrv.Close()

		client := &LLMClient{
			endpoints: []providerEndpoint{
				{provider: ProviderGroq, apiKey: "g1", model: "openai/gpt-oss-120b", baseURL: groqSrv.URL, label: "groq#1"},
				{provider: ProviderOpenAIComp, apiKey: "k2", model: "gemini-fallback", baseURL: geminiSrv.URL, label: "gemini-compat#1"},
			},
			client:      &http.Client{Timeout: 2 * time.Second},
			baseBackoff: 500 * time.Millisecond,
		}

		start := time.Now()
		res, err := client.Generate(context.Background(), "large prompt", 200, 0.1)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("expected clean failover after 413, got error: %v", err)
		}
		if res != `{"ok":true}` {
			t.Errorf("unexpected response: %s", res)
		}
		if strings.Join(order, ",") != "groq,gemini" {
			t.Errorf("expected call order groq,gemini, got %v", order)
		}
		if elapsed >= 200*time.Millisecond {
			t.Errorf("expected immediate failover without backoff sleep, elapsed=%v", elapsed)
		}
	})

	t.Run("skips 413 endpoint on subsequent retry round after 429", func(t *testing.T) {
		var order []string
		groqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			order = append(order, "groq")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}))
		defer groqSrv.Close()

		var gemCalls int
		geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gemCalls++
			order = append(order, "gemini")
			if gemCalls == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":true}"}}]}`))
		}))
		defer geminiSrv.Close()

		client := &LLMClient{
			endpoints: []providerEndpoint{
				{provider: ProviderGroq, apiKey: "g1", model: "m1", baseURL: groqSrv.URL, label: "groq#1"},
				{provider: ProviderOpenAIComp, apiKey: "k2", model: "m2", baseURL: geminiSrv.URL, label: "gemini-compat#1"},
			},
			client:      &http.Client{Timeout: 2 * time.Second},
			baseBackoff: 10 * time.Millisecond,
		}

		res, err := client.Generate(context.Background(), "large prompt", 200, 0.1)
		if err != nil || res != `{"ok":true}` {
			t.Fatalf("expected recovery on round 2 skipping groq 413, got res=%q err=%v", res, err)
		}
		if strings.Join(order, ",") != "groq,gemini,gemini" {
			t.Errorf("expected groq to be skipped in round 2 (groq,gemini,gemini), got %v", order)
		}
	})

	t.Run("all endpoints 413 returns immediately without backoff sleep", func(t *testing.T) {
		var calls int
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}))
		defer srv.Close()

		client := &LLMClient{
			endpoints: []providerEndpoint{
				{provider: ProviderGroq, apiKey: "g1", model: "m1", baseURL: srv.URL, label: "groq#1"},
				{provider: ProviderGroq, apiKey: "g2", model: "m2", baseURL: srv.URL, label: "groq#2"},
			},
			client:      &http.Client{Timeout: 2 * time.Second},
			baseBackoff: 500 * time.Millisecond,
		}

		start := time.Now()
		_, err := client.Generate(context.Background(), "huge", 200, 0.1)
		elapsed := time.Since(start)
		if err == nil || !isPayloadTooLarge(err) {
			t.Fatalf("expected 413 error when all endpoints reject payload, got %v", err)
		}
		if calls != 2 {
			t.Errorf("expected exactly 2 calls (1 per endpoint), got %d", calls)
		}
		if elapsed >= 200*time.Millisecond {
			t.Errorf("expected zero backoff sleep when all endpoints return 413, elapsed=%v", elapsed)
		}
	})
}

func TestPromptBuilder_TokenBudgetAndPriorityCompanyMatching(t *testing.T) {
	priority := make([]string, 60)
	for i := range priority {
		priority[i] = fmt.Sprintf("TargetCorp%02d", i+1)
	}
	priority[10] = "Glovo"
	priority[25] = "Dataiku"

	cities := make([]string, 20)
	for i := range cities {
		cities[i] = fmt.Sprintf("City%02d", i+1)
	}
	cities[0] = "Brussels"
	cities[1] = "Amsterdam"

	cfg := &config.CandidateConfig{
		Name:              "Test Candidate",
		Location:          "Brussels, Belgium",
		Status:            "Recent Graduate",
		Education:         "B.Sc. Software Engineering (2026)",
		MobilityNote:      "Available May 2027",
		TargetLocations:   cities,
		PriorityCompanies: priority,
		Experience: []string{
			"Software Engineering Trainee at EUROCONTROL (2026) — Go/Python telemetry pipelines",
			"Seasonal Bartender at Beach Hotel (2024)",
		},
		Projects: []string{
			"Distributed Job Hunter — Go, Redis Streams, Docker, PostgreSQL",
		},
		Skills: config.SkillsConfig{
			Languages:  []string{"Go", "Python", "Java", "SQL"},
			Frameworks: []string{"Spring Boot", "FastAPI"},
			Databases:  []string{"PostgreSQL", "Redis"},
			Infra:      []string{"Docker", "Linux", "GitHub Actions"},
			Cloud:      []string{"AWS"},
			Concepts:   []string{"Microservices", "REST APIs"},
			OS:         []string{"Linux"},
		},
		TargetRoles: config.TargetRoles{
			Primary:   []string{"Backend Engineer", "Software Engineer"},
			Secondary: []string{"Data Engineer", "Analytics Engineer"},
		},
		Seniority: config.SeniorityConfig{
			Preferred:  []string{"Junior", "New Grad"},
			Acceptable: []string{"Associate"},
			Rejected:   []string{"Senior", "Lead", "Principal"},
		},
	}

	pb := NewPromptBuilder(cfg)
	longDesc := strings.Repeat("We build distributed high-throughput microservices across Europe. ", 45) +
		"\nRequired: 0-2 years experience in Go or Python. Visa sponsorship available for strong applicants.\n" +
		strings.Repeat("Collaborate with product and platform engineers on resilient APIs. ", 50) +
		"\nTarget start date: 01-June-2027. Application deadline: 2027-04-15.\n"

	promptMatched := pb.Build("Junior Backend Engineer", "Glovo Spain", "Barcelona, Spain", longDesc)
	if len(promptMatched) >= 18000 {
		t.Errorf("prompt exceeds token diet budget: got %d chars (want < 18000)", len(promptMatched))
	}
	if !strings.Contains(promptMatched, "Priority target company: YES") {
		t.Errorf("expected matched priority company line for Glovo")
	}
	if strings.Contains(promptMatched, "TargetCorp01") || strings.Contains(promptMatched, "TargetCorp59") {
		t.Errorf("did not expect full 60-company priority list dumped into prompt")
	}
	if strings.Contains(promptMatched, "Bartender") {
		t.Errorf("expected non-engineering seasonal bullet to be filtered out")
	}
	if !strings.Contains(promptMatched, "EUROCONTROL") {
		t.Errorf("expected engineering experience bullet to be preserved")
	}
	if count := strings.Count(promptMatched, "Brussels, Amsterdam, City03"); count != 1 {
		t.Errorf("expected targetCities interpolated exactly once, got %d", count)
	}
	t.Logf("promptMatched length=%d chars (~%d est tokens)", len(promptMatched), len(promptMatched)/4)
	for _, needle := range []string{"Barcelona", "Paris", "Dublin", "Stockholm", "Warsaw", "Vienna", "Zurich", "Geneva", "London", "tech_fit <= 2.6", "Target start date: 01-June-2027", "Visa sponsorship available"} {
		if !strings.Contains(promptMatched, needle) {
			t.Errorf("expected prompt to contain %q", needle)
		}
	}

	promptUnmatched := pb.Build("Junior Backend Engineer", "RandomStartup", "Paris, France", longDesc)
	if strings.Contains(promptUnmatched, "Priority target company: YES") {
		t.Errorf("did not expect priority line for unmatched company")
	}
}
