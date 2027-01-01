package analyzer

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ulasdursun/job-hunter/internal/filter"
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
	const base = `{"role_family":"primary","skill_overlap":["Go"],"missing_skills":[],"reasoning":"Check availability.",`
	const breakdown = `"score_breakdown":{"tech_fit":4,"seniority_fit":2,"domain_fit":1.2,"location_fit":0.8},`
	for _, raw := range []string{
		base + breakdown + `"match_score":8,"action":"skip","red_flags":["Visa sponsorship not available; right to work in UK required"]}`,
		base + breakdown + `"match_score":8,"action":"skip","red_flags":[]}`,
		base + `"red_flags":[],"match_score":7.3,"action":"apply","score_breakdown":{"tech_fit":5,"seniority_fit":0,"domain_fit":1.5,"location_fit":0.8}}`,
	} {
		r, err := parseResult(raw)
		if err != nil || r.Action != "watch" || r.MatchScore >= 7 || len(r.RedFlags) == 0 {
			t.Fatalf("%s => %+v, %v", raw, r, err)
		}
	}
}

func TestIncompleteAIResponseIsNotARecommendation(t *testing.T) {
	const valid = `{"reasoning":"Check availability.","action":"watch","role_family":"primary","skill_overlap":["Go"],"missing_skills":[],"red_flags":[],"match_score":8,"score_breakdown":{"tech_fit":4,"seniority_fit":2,"domain_fit":1.2,"location_fit":0.8}}`
	if r, err := parseResult(valid); err != nil || r.Action != "watch" || r.MatchScore >= 7 {
		t.Fatalf("unexpected promotion %+v, %v", r, err)
	}
	for _, raw := range []string{"{}", `{"match_score":9}`,
		strings.Replace(valid, `"seniority_fit":2,`, "", 1),
		strings.Replace(valid, `"role_family":"primary"`, `"role_family":"test"`, 1),
		strings.Replace(valid, `"match_score":8`, `"match_score":"NaN"`, 1),
		strings.Replace(valid, `"match_score":8`, `"match_score":null`, 1),
		strings.Replace(valid, `"missing_skills":[]`, `"missing_skills":null`, 1),
		strings.Replace(valid, `"watch"`, `"send"`, 1),
		strings.Replace(valid, `"Check availability."`, `" "`, 1),
	} {
		if _, err := parseResult(raw); err == nil {
			t.Errorf("expected schema rejection: %s", raw)
		}
	}
}

func TestSopraOptionalLanguageAndEnglishRequired(t *testing.T) {
	r := ScoreResult{MatchScore: 7.5, Action: "apply", RedFlags: []string{"French and/or Dutch desirable (though English required)"}}
	ApplyEligibility(&r, "Java Developer", "English (required), French and/or Dutch desirable")
	if r.Action != "apply" {
		t.Fatalf("optional language downgraded: %+v", r)
	}
}

func TestPermitUncertaintyDoesNotOverrideHardBarriers(t *testing.T) {
	for _, tc := range []struct{ flag, description, want string }{
		{"Visa sponsorship not explicitly stated", "", "watch"},
		{"", "Work authorization unknown", "watch"},
		{"Visa sponsorship unknown", "French required", "skip"},
		{"Work authorization unknown", "", "watch"},
		{"French required, Dutch preferred", "", "skip"},
		{"Remote locked to KSA", "", "skip"},
	} {
		raw := `{"reasoning":"Verify restrictions.","action":"watch","role_family":"primary","skill_overlap":["Go"],"missing_skills":[],"red_flags":["` + tc.flag + `"],"match_score":6,"score_breakdown":{"tech_fit":4,"seniority_fit":2,"domain_fit":1,"location_fit":0}}`
		r, err := parseJobResult(raw, "Software Engineer", tc.description)
		if err != nil || r.Action != tc.want {
			t.Errorf("%q: got %+v, error %v", tc.flag, r, err)
		}
	}
}

func TestGlovoBarcelonaNotNukedToSkip(t *testing.T) {
	t.Run("location_fit 0.5 stays apply", func(t *testing.T) {
		raw := `{"reasoning":"Strong Go/Java backend fit at Glovo in Barcelona, Spain.","action":"apply","role_family":"primary","skill_overlap":["Go","Java","Docker"],"missing_skills":[],"red_flags":[],"match_score":8.2,"score_breakdown":{"tech_fit":4.5,"seniority_fit":2.0,"domain_fit":1.2,"location_fit":0.5}}`
		r, err := parseJobResult(raw, "Junior Backend Engineer", "Location: Barcelona, Spain. Go and Java microservices.")
		if err != nil {
			t.Fatalf("parseJobResult failed: %v", err)
		}
		if r.Action != "apply" || r.MatchScore < 8.0 {
			t.Fatalf("expected Glovo/Barcelona (location_fit 0.5) to stay apply >= 8.0, got %+v", r)
		}
	})

	t.Run("location_fit 0.0 with strong EU tech fit becomes watch not 3.5 skip", func(t *testing.T) {
		raw := `{"reasoning":"Strong Go/Java backend fit at Glovo in Barcelona, Spain.","action":"apply","role_family":"primary","skill_overlap":["Go","Java","Docker"],"missing_skills":[],"red_flags":["Barcelona not in top-tier list"],"match_score":8.2,"score_breakdown":{"tech_fit":4.5,"seniority_fit":2.0,"domain_fit":1.2,"location_fit":0.0}}`
		r, err := parseJobResult(raw, "Junior Backend Engineer", "Location: Barcelona, Spain. Go and Java microservices.")
		if err != nil {
			t.Fatalf("parseJobResult failed: %v", err)
		}
		if r.Action != "watch" || r.MatchScore <= 5.0 {
			t.Fatalf("expected Glovo/Barcelona (location_fit 0.0, no visa ban) to be watch not 3.5 skip, got %+v", r)
		}
	})

	t.Run("non-EU Austin TX with location_fit 0.0 still caps to 3.5 skip", func(t *testing.T) {
		raw := `{"reasoning":"Strong Go fit in Austin, TX.","action":"apply","role_family":"primary","skill_overlap":["Go"],"missing_skills":[],"red_flags":[],"match_score":8.0,"score_breakdown":{"tech_fit":4.5,"seniority_fit":2.0,"domain_fit":1.5,"location_fit":0.0}}`
		r, err := parseJobResult(raw, "Junior Backend Engineer", "On-site in Austin, TX, USA.")
		if err != nil {
			t.Fatalf("parseJobResult failed: %v", err)
		}
		if r.Action != "skip" || r.MatchScore > 3.5 {
			t.Fatalf("expected non-EU Austin TX to cap to <= 3.5 skip, got %+v", r)
		}
	})

	t.Run("non-EU Tokyo mentioning not in Europe still caps to 3.5 skip", func(t *testing.T) {
		raw := `{"reasoning":"Strong backend fit, but based in Tokyo, not in Europe.","action":"apply","role_family":"primary","skill_overlap":["Go","Python"],"missing_skills":[],"red_flags":["Outside Europe"],"match_score":8.1,"score_breakdown":{"tech_fit":4.6,"seniority_fit":2.0,"domain_fit":1.5,"location_fit":0.0}}`
		r, err := parseJobResult(raw, "Junior Backend Engineer", "Location: Tokyo, Japan. Collaborates with EU customers.")
		if err != nil {
			t.Fatalf("parseJobResult failed: %v", err)
		}
		if r.Action != "skip" || r.MatchScore > 3.5 {
			t.Fatalf("expected Tokyo role mentioning EU customers / not in Europe to cap to <= 3.5 skip, got %+v", r)
		}
	})
}

func TestCommitmentToLearnFrenchNotCapped(t *testing.T) {
	raw := `{"reasoning":"Dataiku Paris role values English fluency and willingness to learn French.","action":"apply","role_family":"primary","skill_overlap":["Python","SQL","Docker"],"missing_skills":["Commitment to learn French language"],"red_flags":[],"match_score":7.8,"score_breakdown":{"tech_fit":4.2,"seniority_fit":2.0,"domain_fit":1.1,"location_fit":0.5}}`
	r, err := parseJobResult(raw, "Junior Software Engineer", "Location: Paris, France. English is the working language. Commitment to learn French is appreciated.")
	if err != nil {
		t.Fatalf("parseJobResult failed: %v", err)
	}
	if r.Action != "apply" || r.MatchScore < 7.5 {
		t.Fatalf("expected 'commitment to learn French' NOT to be capped to skip, got %+v", r)
	}
}

func TestCERNStartDateAndNationalityFlaggedAsWatch(t *testing.T) {
	filter.SetEarliestStartDate(time.Date(2027, time.May, 1, 0, 0, 0, 0, time.UTC))
	t.Cleanup(func() { filter.SetEarliestStartDate(time.Time{}) })

	raw := `{"reasoning":"Strong Python/C++ systems fit for CERN graduate role in Geneva.","action":"apply","role_family":"primary","skill_overlap":["Python","C++","Linux"],"missing_skills":[],"red_flags":[],"match_score":7.9,"score_breakdown":{"tech_fit":4.2,"seniority_fit":2.1,"domain_fit":1.1,"location_fit":0.5}}`
	desc := "Target start date: 01-March-2027. You must hold the nationality of a CERN Member State."
	r, err := parseJobResult(raw, "Graduate Software Engineer", desc)
	if err != nil {
		t.Fatalf("parseJobResult failed: %v", err)
	}
	if r.Action != "watch" || r.MatchScore > 6.5 {
		t.Fatalf("expected CERN (March 2027 + nationality) to be watch <= 6.5, got %+v", r)
	}
}
