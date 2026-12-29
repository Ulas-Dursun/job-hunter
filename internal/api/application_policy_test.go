package api

import (
	"strings"
	"testing"
)

func TestReviewFullPosting(t *testing.T) {
	val := 9.0
	j := JobDTO{Title: "Software Engineer", Description: strings.Repeat("a ", 1150) + "Minimum 4 years of professional experience. Use only your own words.", MatchScore: &val, Status: "new"}
	reviewJob(&j)
	if !j.OwnWords || *j.AIAction != "skip" || *j.MatchScore > 3.5 || val != 9 {
		t.Fatalf("gate failed: %v %.1f %v", j.OwnWords, *j.MatchScore, j.RedFlags)
	}
	if bansGeneratedText("Our engineers use AI to develop applications. Applicants may use AI.") || !bansGeneratedText("The use of AI or other generated content will disqualify my application.") {
		t.Fatal("policy")
	}
	var warnings []string
	checkCacheVersion(&warnings, "same", "same")
	if len(warnings) != 0 {
		t.Fatal(warnings)
	}
	checkCacheVersion(&warnings, "", "new")
	checkCacheVersion(&warnings, "old", "new")
	if len(warnings) != 2 {
		t.Fatal(warnings)
	}
}

func TestSkipReasonScope(t *testing.T) {
	for _, reason := range []string{"", "closed", "timing", "permit", "seniority", "role"} {
		if !validSkipReason("skipped", reason) || validSkipReason("applied", reason) != (reason == "") {
			t.Fatal(reason)
		}
	}
	if validSkipReason("skipped", "random input") {
		t.Fatal("invalid reason")
	}
}
