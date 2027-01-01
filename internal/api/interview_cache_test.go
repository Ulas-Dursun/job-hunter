package api

import (
	"encoding/json"
	"github.com/ulasdursun/job-hunter/internal/analyzer"
	"testing"
)

func TestCachedInterviewVersion(t *testing.T) {
	b, err := json.Marshal(struct {
		*analyzer.InterviewPrepAssets
		InputVersion string `json:"input_version"`
	}{&analyzer.InterviewPrepAssets{RoleFocusSummary: "role", Warnings: []string{"review"}}, "old"})
	if err != nil {
		t.Fatal(err)
	}
	var cached InterviewPrepResponseDTO
	if err := json.Unmarshal(b, &cached); err != nil {
		t.Fatal(err)
	}
	if cached.InputVersion != "old" || cached.RoleFocusSummary != "role" || len(cached.Warnings) != 1 {
		t.Fatalf("cache: %+v", cached)
	}
	checkCacheVersion(&cached.Warnings, cached.InputVersion, "old")
	if len(cached.Warnings) != 1 {
		t.Fatal("unexpected stale warning")
	}
	checkCacheVersion(&cached.Warnings, cached.InputVersion, "new")
	if len(cached.Warnings) != 2 {
		t.Fatal("missing stale warning")
	}
}
