package filter

import (
	"testing"
	"time"
)

func TestNewGraduateEligibility(t *testing.T) {
	for _, tc := range []struct{ title, text, state string }{
		{"Cloud Engineer", `1\-4 years experience with Linux, virtualization, or Kubernetes.`, "clear"},
		{"Cloud Engineer", "2 to 6 years of post-graduation professional experience", "clear"},
		{"Cloud Engineer", "3 to 6 years of experience", "review"},
		{"Cloud Engineer", "5 to 7 years of experience preferred", "clear"},
		{"Software Developer", "Eligible to work in London.", "review"},
		{"Software Developer", "Applicants must be eligible to work in the UK without sponsorship.", "review"},
		{"Software Developer", "You must be currently enrolled in a bachelor's degree.", "blocked"},
		{"Software Developer", "Must be enrolled or a recent graduate.", "clear"},
		{"Software Developer", "Master’s degree in computer science required.", "blocked"},
		{"Software Developer", "Master's degree preferred.", "clear"},
		{"Software Developer", "Bachelor's or Master's degree required.", "clear"},
		{"Software Developer", "PhD not required.", "clear"},
		{"Software Developer", "Visa sponsorship available.", "clear"},
		{"Thesis Student - Software Engineering", "", "review"},
		{"Join our Talent Pool - Software Engineer", "", "review"},
	} {
		state, reason := EligibilityReview(tc.title, tc.text)
		if state != tc.state || (state == "clear") != (reason == "") {
			t.Errorf("%s %s: %s %s", tc.title, tc.text, state, reason)
		}
	}
	f := NewCheapFilter(nil)
	for _, d := range []string{`1\-4 years experience with Linux`, "2 to 6 years of experience", "Java required. ASP.NET experience is optional."} {
		if r := f.Check("Cloud Engineer", "Acme", d); r.Rejected {
			t.Errorf("dropped %q: %+v", d, r)
		}
	}
}

// Devirdeki örneklerden türetilmiş koşullar. Gerçek ilan veya sıralama ölçümü değildir.
func TestGraduateScreeningExamples(t *testing.T) {
	SetEarliestStartDate(time.Date(2027, time.May, 1, 0, 0, 0, 0, time.UTC))
	t.Cleanup(func() { SetEarliestStartDate(time.Time{}) })

	f := NewCheapFilter(nil)
	for _, tc := range []struct{ company, title, description, want string }{
		{"Jobdev.be", "Cloud Engineer", `1\-4 years of experience with Linux`, "clear"},
		{"Sopra Steria", "Java Developer", "English required, French desirable.", "clear"},
		{"Waternet", "Data Engineer", "SQL required, SSIS/SSRS optional.", "clear"},
		{"CERN", "Graduate Software Engineer", "You must hold a Master's degree or a PhD. Job closing date: 19.10.2026", "blocked"},
		{"AGFA", "Thesis Student Software Engineering", "You must be currently enrolled.", "blocked"},
		{"NavVis", "Software Engineer - Talent Pool", "", "review"},
		{"Example", "Graduate Software Engineer", "4+ years of experience required, AWS preferred.", "blocked"},
		{"Example", "Junior Software Engineer", "4+ years of experience preferred.", "clear"},
		{"Example", "Junior Software Engineer", `4\+ years of experience required.`, "blocked"},
		{"Example", "Junior Software Engineer", "German B2 not necessary.", "clear"},
		{"Example", "Junior Software Engineer", "French required, Dutch optional.", "blocked"},
		{"Example", "Junior Software Engineer", "French is not required, English mandatory.", "clear"},
		{"Example", "Junior Software Engineer", "English required, German B2 mandatory.", "blocked"},
		{"Example", "Junior Software Engineer", "Visa sponsorship is uncertain.", "review"},
		{"Example", "Junior Software Engineer", "Work authorization is not required.", "clear"},
		{"CERN", "Graduate Software Engineer", "Target start date: 01-March-2027. Requires nationality of a CERN Member State.", "review"},
		{"CERN", "Graduate Software Engineer", "Location-based eligibility applies. Starting March 2027.", "review"},
		{"Example", "Junior Software Engineer", "Expected start date: February 2027.", "review"},
		{"Example", "Junior Software Engineer", "Target start date: 01-June-2027.", "clear"},
		{"Example", "Junior Software Engineer", "Starting May 2027 in Brussels.", "clear"},
		{"Example", "Junior Software Engineer", "4 years at least in Go backend.", "blocked"},
		{"Example", "Junior Software Engineer", "4+ years or more of Python experience.", "blocked"},
		{"Example", "Junior Software Engineer", "5 years plus experience.", "blocked"},
	} {
		t.Run(tc.company+" "+tc.description, func(t *testing.T) {
			state, _ := EligibilityReview(tc.title, tc.description)
			pre := f.Check(tc.title, tc.company, tc.description)
			if state != tc.want || pre.Rejected != (tc.want == "blocked") {
				t.Errorf("want %s, got %s with prefilter %+v", tc.want, state, pre)
			}
		})
	}
}

func TestEarliestStartDateDisabledByDefault(t *testing.T) {
	SetEarliestStartDate(time.Time{})
	state, reason := EligibilityReview("Junior Software Engineer", "Expected start date: February 2027.")
	if state != "clear" || reason != "" {
		t.Fatalf("expected unconfigured earliest_start_date to stay clear, got state=%q reason=%q", state, reason)
	}
}
