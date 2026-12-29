package analyzer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestReviewClaimsPreservesUnitsAndProfileEvidence(t *testing.T) {
	s := TailorService{masterProfile: "Improved latency by 12.5% to 25ms for 500 concurrent users. 2026 graduate."}
	var warnings []string
	s.reviewClaims(&warnings, "test", "25 ms, %12,5 and 500 concurrent users. Go 1.23 and Java 21.")
	if len(warnings) != 0 {
		t.Fatalf("unexpected warning: %v", warnings)
	}
	s.reviewClaims(&warnings, "test", "I managed 25 engineers for ten years and reduced costs by 91%.", "25 engineers.", "4 yıllık deneyim.")
	joined := strings.Join(warnings, " ")
	for _, claim := range []string{"25 engineers", "ten years", "91%", "4 yıllık"} {
		if strings.Count(joined, claim) != 1 {
			t.Errorf("%q missing or duplicated in %q", claim, joined)
		}
	}
}

func TestLinkedInNoteTwoHundredCharacterBoundary(t *testing.T) {
	for _, size := range []int{199, 200, 201, 225, 301} {
		r := ColdOutreachAssets{LinkedInNote: strings.Repeat("ğ", size)}
		finalizeColdOutreachResult(&r)
		if utf8.RuneCountInString(r.LinkedInNote) != min(size, 200) || !utf8.ValidString(r.LinkedInNote) || (size > 200) != (len(r.Warnings) > 0) {
			t.Errorf("%d chars: got %d, warnings %v", size, utf8.RuneCountInString(r.LinkedInNote), r.Warnings)
		}
	}
}

func TestGeneratedAssetsFlagInventedClaimsDespiteListingRequirements(t *testing.T) {
	// İlanda yer alan deneyim şartı, adayın gerçekten sahip olduğu deneyim değildir.
	const response = `{"fit_strategy":"Go project","tailored_summary":"Built Go services.","cover_letter":"I have 5 years of experience.","tailored_project_bullets":["Reduced latency by 90%."],"target_persona":"Recruiter","key_hook":"Go project","linkedin_note":"Hi!","linkedin_dm":"I have 5 years of experience.","cold_email_subject":"Go project","cold_email_body":"I managed 25 engineers.","follow_up_message":"Hello."}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": response}}}})
	}))
	defer srv.Close()
	s := TailorService{masterProfile: "New graduate. Built Go services.", client: &LLMClient{endpoints: []providerEndpoint{{provider: ProviderGroq, apiKey: "test", model: "demo", baseURL: srv.URL, label: "mock"}}, client: srv.Client()}}
	const description = "5 years required. Team of 25 engineers."
	cv, err := s.GenerateTailoredAssets(context.Background(), "Engineer", "Demo", "Remote", description)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.GenerateColdOutreach(context.Background(), "Engineer", "Demo", "Remote", description)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		warnings []string
		want     string
	}{{cv.Warnings, "5 years"}, {cv.Warnings, "90%"}, {out.Warnings, "5 years"}, {out.Warnings, "25 engineers"}} {
		if !strings.Contains(strings.Join(tc.warnings, " "), tc.want) {
			t.Errorf("missing %q in %v", tc.want, tc.warnings)
		}
	}
}
