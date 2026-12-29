package analyzer

import (
	"reflect"
	"testing"
)

func TestEligibilityOverridesScoreWithoutHidingAdjacentRoles(t *testing.T) {
	for _, tc := range []struct{ title, text, want string }{
		{"Graduate Developer", "A minimum of 5 years of experience in Go required.", "skip"},
		{"Junior Go Engineer", "4-6 years of professional experience", "skip"},
		{"Data Engineer", "3+ years of experience", "watch"},
		{"Platform Engineer", "At least 3 years", "watch"},
		{"Backend Developer", "0–4 years of experience", "apply"},
		{"Cloud Engineer", "2+ years of experience", "apply"},
		{"Go Developer", "Preferred: 5 years of experience", "apply"},
		{"Go Developer", "Our team has 10 years of experience.", "apply"},
		{"Go Developer", "Work alongside senior engineers with 5+ years of experience.", "apply"},
		{"Go Developer", "Mentors with 5 years of experience. Minimum 4 years required.", "skip"},
		{"Yazılım Mühendisi", "En az 5 yıllık yazılım deneyimi", "skip"},
		{"Yazılım Mühendisi", "Tercihen 5 yıllık tecrübe", "apply"},
		{"Yazılım Mühendisi", "3 yıl deneyim şart", "watch"},
		{"Lead Platform Engineer", "Go", "skip"},
		{"Associate Director", "Go", "skip"},
		{"Senior Go Developer", "Go", "skip"},
		{"Junior Analyst", "French C1 required", "skip"},
		{"Junior Analyst", "French C1 optional", "apply"},
		{"Junior Analyst", "French C1 not required", "apply"},
		{"Graduate Analyst", "Applicants must be authorised to work in the U.K.", "watch"},
		{"Graduate Analyst", "No visa sponsorship provided", "watch"},
		{"Junior DevOps", "Visa sponsorship available", "apply"},
		{"Junior DevOps", "We cannot sponsor work visas", "watch"},
	} {
		t.Run(tc.text+tc.title, func(t *testing.T) {
			r := ScoreResult{MatchScore: 9, Action: "apply", Reasoning: "Strong Go fit."}
			ApplyEligibility(&r, tc.title, tc.text)
			first := r
			ApplyEligibility(&r, tc.title, tc.text)
			if r.Action != tc.want || !reflect.DeepEqual(r, first) || r.Reasoning != "Strong Go fit." || deriveActionFromScore(r.MatchScore) != r.Action {
				t.Fatalf("want stable %s, got %+v then %+v", tc.want, first, r)
			}
		})
	}
}

func TestContradictoryScoreIsNotApply(t *testing.T) {
	for _, raw := range []string{
		`{"match_score":8,"action":"skip","red_flags":["Visa sponsorship not available; right to work in UK required"]}`,
		`{"match_score":8,"action":"skip","reasoning":"Check availability."}`,
		`{"match_score":7.3,"action":"apply","score_breakdown":{"tech_fit":5,"seniority_fit":0,"domain_fit":1.5,"location_fit":0.8}}`,
	} {
		r, err := parseResult(raw)
		if err != nil || r.Action != "watch" || r.MatchScore >= 7 || len(r.RedFlags) == 0 {
			t.Fatalf("%s => %+v, %v", raw, r, err)
		}
	}
}
