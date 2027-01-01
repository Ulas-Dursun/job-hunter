package analyzer

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

type mockQuotaTransport func(*http.Request) (*http.Response, error)

func (fn mockQuotaTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestRequestBudgetAndPrivateErrors(t *testing.T) {
	for _, status := range []int{400, 429} {
		calls := 0
		c := LLMClient{
			endpoints: []providerEndpoint{{provider: ProviderGroq}, {provider: ProviderGroq}},
			client: &http.Client{Transport: mockQuotaTransport(func(*http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("sensitive_payload"))}, nil
			})},
			limiter: rate.NewLimiter(rate.Every(time.Hour), 1),
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, err := c.Generate(ctx, "job", 100)
		cancel()
		if calls != 1 || err == nil || strings.Contains(err.Error(), "sensitive_payload") || strings.Contains(err.Error(), "rate limiter") != (status == 429) {
			t.Fatalf("status %d, %d calls, err %v", status, calls, err)
		}
	}
}

func TestInterviewEvidenceAndUnsupportedClaims(t *testing.T) {
	s := &TailorService{masterProfile: "LOCATION: Available for four days\n1. Implemented a Go worker pool"}
	prep := &InterviewPrepAssets{
		RoleFocusSummary: "Handled 500 requests",
		BehavioralQuestions: []BehavioralSTAR{
			{ProfileEvidence: "Implemented a Go worker pool", STARStoryGuide: "Invented fix"},
			{ProfileEvidence: "Available for four days", STARStoryGuide: "Invented incident"},
		},
	}
	s.groundInterview(prep)
	if len(prep.Warnings) != 2 || !strings.Contains(prep.BehavioralQuestions[0].STARStoryGuide, "Go worker pool") || strings.Contains(prep.BehavioralQuestions[1].STARStoryGuide, "Available") {
		t.Fatalf("evidence handling: %+v", prep)
	}
	for _, b := range prep.BehavioralQuestions {
		if strings.Contains(b.STARStoryGuide, "Invented") || b.ProfileEvidence != "" {
			t.Fatalf("ungrounded STAR: %+v", b)
		}
	}
}
