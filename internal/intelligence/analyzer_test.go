package intelligence

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMergeTopMarketSkills(t *testing.T) {
	overlap := []SkillStat{
		{Skill: "Go", Count: 8, Frequency: 1.0},
		{Skill: "Docker", Count: 5, Frequency: 0.625},
		{Skill: "Communication", Count: 12, Frequency: 1.0}, // noise -> elenmeli
		{Skill: "Rust", Count: 4, Frequency: 0.5},
		{Skill: "Python", Count: 4, Frequency: 0.5},
	}
	gap := []SkillStat{
		{Skill: "go", Count: 4, Frequency: 0.4},          // "Go" ile birleşmeli -> 12
		{Skill: "Docker", Count: 10, Frequency: 1.0},     // "Docker" ile birleşmeli -> 15 (> totalJobs=12 -> freq 1.0 cap)
		{Skill: "Kubernetes", Count: 9, Frequency: 0.9},
		{Skill: "Agile", Count: 7, Frequency: 0.7},       // noise -> elenmeli
		{Skill: "specific devops tools", Count: 6},       // pattern noise -> elenmeli
		{Skill: "  ", Count: 3},                          // boş -> elenmeli
		{Skill: "Terraform", Count: 6},
		{Skill: "Redis", Count: 3},
		{Skill: "PostgreSQL", Count: 3},
		{Skill: "gRPC", Count: 2},
		{Skill: "Kafka", Count: 2},
		{Skill: "Prometheus", Count: 2},
		{Skill: "Grafana", Count: 1},
		{Skill: "Linux", Count: 1},
		{Skill: "AWS", Count: 1}, // 13. eleman -> 12 sınırı dışında kalmalı
	}

	got := mergeTopMarketSkills(overlap, gap, 12)
	if len(got) != 12 {
		t.Fatalf("expected 12 top market skills, got %d: %+v", len(got), got)
	}

	// İlk sıra: docker (15/12 -> 1.0 cap), go (12/12 -> 1.0), kubernetes (9/12 -> 0.75), terraform (6/12 -> 0.5)
	if got[0].Skill != "docker" || got[0].Count != 15 || got[0].Frequency != 1.0 {
		t.Fatalf("unexpected #1 skill: %+v", got[0])
	}
	if got[1].Skill != "go" || got[1].Count != 12 || got[1].Frequency != 1.0 {
		t.Fatalf("unexpected #2 skill: %+v", got[1])
	}
	if got[2].Skill != "kubernetes" || got[2].Count != 9 || got[2].Frequency != 0.75 {
		t.Fatalf("unexpected #3 skill: %+v", got[2])
	}
	if got[3].Skill != "terraform" || got[3].Count != 6 || got[3].Frequency != 0.5 {
		t.Fatalf("unexpected #4 skill: %+v", got[3])
	}

	// Eşit sayıdaki python (4) ve rust (4) alfabetik sırayla gelmeli
	if got[4].Skill != "python" || got[5].Skill != "rust" {
		t.Fatalf("expected python before rust on tie count=4, got %q then %q", got[4].Skill, got[5].Skill)
	}

	// Noise skill'ler kesinlikle olmamalı
	for _, s := range got {
		if s.Skill == "communication" || s.Skill == "agile" || strings.Contains(s.Skill, "specific") {
			t.Fatalf("unexpected noise skill leaked into top market skills: %+v", s)
		}
	}
}

func TestMergeTopMarketSkills_EmptyAndZeroTotal(t *testing.T) {
	empty := mergeTopMarketSkills(nil, []SkillStat{{Skill: "english", Count: 5}}, 0)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", empty)
	}

	zeroTotal := mergeTopMarketSkills([]SkillStat{{Skill: "Go", Count: 3}}, nil, 0)
	if len(zeroTotal) != 1 || zeroTotal[0].Frequency != 0 {
		t.Fatalf("expected frequency 0 when totalJobs=0, got %+v", zeroTotal)
	}
}

func TestSkillFrequencyConsistentAcrossColumns(t *testing.T) {
	overlap := []SkillStat{
		{Skill: "go", Count: 5},
		{Skill: "docker", Count: 15}, // > totalJobs -> 1.0 cap
	}
	gap := []SkillStat{
		{Skill: "kubernetes", Count: 4},
	}

	totalJobs := 10
	applySkillFrequencies(overlap, totalJobs)
	applySkillFrequencies(gap, totalJobs)

	a := NewAnalyzer(nil, []string{"Go", "Docker"})
	matching := a.filterMatching(overlap)
	gaps := a.filterGaps(gap)
	top := mergeTopMarketSkills(overlap, gap, totalJobs)

	// MatchingSkills: docker=1.0 (capped), go=0.5 (not 5/15=0.33 and not 1.0 for #1!)
	if len(matching) != 2 || matching[0].Skill != "docker" || matching[0].Frequency != 1.0 || matching[1].Skill != "go" || matching[1].Frequency != 0.5 {
		t.Fatalf("unexpected MatchingSkills frequencies: %+v", matching)
	}
	// GapSkills: kubernetes=0.4 (4/10, not 1.0 relative to maxCount!)
	if len(gaps) != 1 || gaps[0].Skill != "kubernetes" || gaps[0].Frequency != 0.4 {
		t.Fatalf("unexpected GapSkills frequencies: %+v", gaps)
	}
	// TopMarketSkills: docker=1.0, go=0.5, kubernetes=0.4
	if len(top) != 3 || top[0].Frequency != 1.0 || top[1].Frequency != 0.5 || top[2].Frequency != 0.4 {
		t.Fatalf("unexpected TopMarketSkills frequencies: %+v", top)
	}

	// totalJobs <= 0 fallback -> 0
	applySkillFrequencies(overlap, 0)
	if overlap[0].Frequency != 0 || overlap[1].Frequency != 0 {
		t.Fatalf("expected 0 frequency when totalJobs=0, got %+v", overlap)
	}
}

func TestMarketReportJSONTagsAndNonNilSlices(t *testing.T) {
	a := NewAnalyzer(nil, []string{"Go"})
	report := &MarketReport{
		GeneratedAt:     time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
		PeriodDays:      30,
		TotalJobs:       5,
		ApplyJobs:       2,
		WatchJobs:       1,
		MatchingSkills:  a.filterMatching(nil),
		GapSkills:       a.filterGaps(nil),
		TopMarketSkills: mergeTopMarketSkills(nil, nil, 5),
		TopCompanies:    make([]CompanyStat, 0),
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal MarketReport failed: %v", err)
	}
	s := string(raw)

	for _, expected := range []string{
		`"generated_at":`,
		`"period_days":30`,
		`"total_jobs":5`,
		`"apply_jobs":2`,
		`"watch_jobs":1`,
		`"matching_skills":[]`,
		`"gap_skills":[]`,
		`"top_market_skills":[]`,
		`"top_companies":[]`,
	} {
		if !strings.Contains(s, expected) {
			t.Errorf("expected %s in JSON, got %s", expected, s)
		}
	}

	// Alt struct tag'leri de doğrula
	populated := MarketReport{
		GeneratedAt: time.Now().UTC(),
		PeriodDays:  30,
		TotalJobs:   10,
		MatchingSkills: []SkillStat{
			{Skill: "go", Count: 5, Frequency: 0.5},
		},
		GapSkills:       []SkillStat{},
		TopMarketSkills: []SkillStat{},
		TopCompanies: []CompanyStat{
			{Company: "Acme", JobCount: 3, AvgScore: 8.4},
		},
	}
	popRaw, err := json.Marshal(populated)
	if err != nil {
		t.Fatalf("marshal populated MarketReport failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(popRaw, &m); err != nil {
		t.Fatalf("unmarshal populated MarketReport failed: %v", err)
	}
	ms := m["matching_skills"].([]any)[0].(map[string]any)
	for _, key := range []string{"skill", "count", "frequency"} {
		if _, ok := ms[key]; !ok {
			t.Errorf("missing SkillStat JSON key %q", key)
		}
	}
	tc := m["top_companies"].([]any)[0].(map[string]any)
	for _, key := range []string{"company", "job_count", "avg_score"} {
		if _, ok := tc[key]; !ok {
			t.Errorf("missing CompanyStat JSON key %q", key)
		}
	}
}
