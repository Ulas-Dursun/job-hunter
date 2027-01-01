package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPostingEvidence(t *testing.T) {
	const id = "744000156354869"
	const wise = "https://jobs.smartrecruiters.com/Wise/" + id
	if url, key := postingEndpoint(wise); key != id || url != "https://api.smartrecruiters.com/v1/companies/Wise/postings/"+id {
		t.Fatal(url, key)
	}
	for _, raw := range []string{"http://example.org", "https://a:b@example.org", "javascript:alert(1)"} {
		m := manualPosting{Title: "Role", Company: "Demo", URL: raw}
		if m.valid() {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{wise + "/extra", "https://jobs.smartrecruiters.com.example.org/Wise/" + id, "https://user@jobs.lever.co/org/" + id} {
		if url, _ := postingEndpoint(raw); url != "" {
			t.Fatal(raw)
		}
	}
	for _, tc := range []struct {
		code       int
		body, want string
	}{
		{410, "", "closed"}, {404, "", "unknown"}, {429, "", "unknown"}, {200, "{}", "unknown"},
		{200, `{"id":"1","name":"Graduate"}`, "unknown"}, {200, `{"id":"744000156354869","name":"Graduate"}`, "open"},
	} {
		res := &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}
		if got := postingStatus(res, id); got != tc.want {
			t.Fatal(tc, got)
		}
	}
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	checked := now.Add(-72 * time.Hour)
	j := JobDTO{Availability: "open", CheckedAt: &checked, Status: "applied"}
	reviewAvailability(&j, now)
	if j.Availability != "open" {
		t.Fatal(j)
	}
	reviewAvailability(&j, now.Add(time.Second))
	if j.Availability != "unknown" {
		t.Fatal(j)
	}
	j.Description = "Beyond Sports. Applications close on Monday, 7 December 2026."
	reviewAvailability(&j, now)
	if j.Availability != "closed" || j.Status != "applied" || j.AIAction != nil {
		t.Fatal(j)
	}
	if !bansGeneratedText("Canonical: use your own words.") {
		t.Fatal("own words")
	}
}

func TestCheckPostingManualRejectsClosedOrExpired(t *testing.T) {
	const validID = "123e4567-e89b-12d3-a456-426614174000"
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	if blocked, _ := isManualOpenBlocked(JobDTO{SkipReason: "closed"}, now); !blocked {
		t.Fatal("expected skip_reason=closed to be blocked")
	}
	if blocked, _ := isManualOpenBlocked(JobDTO{Description: "Job closing date: 19.10.2026"}, now); !blocked {
		t.Fatal("expected past deadline to be blocked")
	}
	if blocked, _ := isManualOpenBlocked(JobDTO{Description: "No deadline listed"}, now); blocked {
		t.Fatal("expected open job without deadline to be allowed")
	}

	for _, tc := range []struct {
		name string
		job  JobDTO
	}{
		{"skip_reason closed", JobDTO{ID: validID, SkipReason: "closed"}},
		{"deadline passed", JobDTO{ID: validID, Description: "Job closing date: 19.10.1999"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandlers(nil, nil, nil)
			job := tc.job
			h.getJobFn = func(context.Context, string) (*JobDTO, error) { return &job, nil }

			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/jobs/{id}/check", h.CheckPosting)

			req := httptest.NewRequest(http.MethodPost, "/api/jobs/"+validID+"/check?manual=true", nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusConflict {
				t.Fatalf("got %d, want 409 (body: %s)", rec.Code, rec.Body.String())
			}
		})
	}
}
