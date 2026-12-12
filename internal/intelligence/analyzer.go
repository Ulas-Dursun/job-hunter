package intelligence

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SkillStat holds a skill's market frequency data.
type SkillStat struct {
	Skill     string  `json:"skill"`
	Count     int     `json:"count"`
	Frequency float64 `json:"frequency"` // 0.0–1.0 arası, toplam iş ilanı sayısına göre
}

// MarketReport holds aggregated job market analysis for a time period.
type MarketReport struct {
	GeneratedAt time.Time `json:"generated_at"`
	PeriodDays  int       `json:"period_days"`
	TotalJobs   int       `json:"total_jobs"`
	ApplyJobs   int       `json:"apply_jobs"` // action = "apply"
	WatchJobs   int       `json:"watch_jobs"` // action = "watch"

	// CV'de olan ve piyasada istenen skill'ler
	MatchingSkills []SkillStat `json:"matching_skills"`

	// CV'de olmayan ama piyasada sık istenen skill'ler
	GapSkills []SkillStat `json:"gap_skills"`

	// Piyasada en çok görülen tüm skill'ler (hem matching hem gap)
	TopMarketSkills []SkillStat `json:"top_market_skills"`

	// En çok ilan veren şirketler
	TopCompanies []CompanyStat `json:"top_companies"`
}

// CompanyStat holds per-company job statistics.
type CompanyStat struct {
	Company  string  `json:"company"`
	JobCount int     `json:"job_count"`
	AvgScore float64 `json:"avg_score"`
}

// Analyzer produces market intelligence from PostgreSQL job data

// Analyzer produces market intelligence from PostgreSQL job data.
type Analyzer struct {
	pool            *pgxpool.Pool
	candidateSkills map[string]struct{} // CV'deki skill'ler (lowercase, hızlı lookup için)
}

func NewAnalyzer(pool *pgxpool.Pool, candidateSkills []string) *Analyzer {
	skillSet := make(map[string]struct{}, len(candidateSkills))
	for _, s := range candidateSkills {
		skillSet[strings.ToLower(s)] = struct{}{}
	}
	return &Analyzer{pool: pool, candidateSkills: skillSet}
}

// Analyze returns a MarketReport for the last N days of job data.
func (a *Analyzer) Analyze(ctx context.Context, periodDays int) (*MarketReport, error) {
	report := &MarketReport{
		GeneratedAt: time.Now(),
		PeriodDays:  periodDays,
	}

	// ── 1. Genel istatistikler ────────────────────────────────────────────────
	if err := a.fetchJobCounts(ctx, periodDays, report); err != nil {
		return nil, fmt.Errorf("fetching job counts: %w", err)
	}

	// ── 2. Skill frekans analizi ──────────────────────────────────────────────
	overlapStats, err := a.fetchSkillStats(ctx, periodDays, "skill_overlap", report.TotalJobs)
	if err != nil {
		return nil, fmt.Errorf("fetching overlap stats: %w", err)
	}

	gapStats, err := a.fetchSkillStats(ctx, periodDays, "missing_skills", report.TotalJobs)
	if err != nil {
		return nil, fmt.Errorf("fetching gap stats: %w", err)
	}

	// ── 3. CV diff ────────────────────────────────────────────────────────────
	report.TopMarketSkills = mergeTopMarketSkills(overlapStats, gapStats, report.TotalJobs)
	report.MatchingSkills = a.filterMatching(overlapStats)
	report.GapSkills = a.filterGaps(gapStats)

	// ── 4. Şirket analizi ─────────────────────────────────────────────────────
	companies, err := a.fetchTopCompanies(ctx, periodDays)
	if err != nil {
		return nil, fmt.Errorf("fetching top companies: %w", err)
	}
	report.TopCompanies = companies

	return report, nil
}

func (a *Analyzer) fetchJobCounts(ctx context.Context, days int, report *MarketReport) error {
	row := a.pool.QueryRow(ctx, `
		SELECT
			COUNT(*) AS total,
			COUNT(*) FILTER (WHERE ai_action = 'apply') AS apply_count,
			COUNT(*) FILTER (WHERE ai_action = 'watch') AS watch_count
		FROM jobs
		WHERE scraped_at > NOW() - ($1::integer * INTERVAL '1 day')
		  AND match_score IS NOT NULL
	`, days)

	return row.Scan(&report.TotalJobs, &report.ApplyJobs, &report.WatchJobs)
}

func (a *Analyzer) fetchSkillStats(ctx context.Context, days int, column string, totalJobs int) ([]SkillStat, error) {
	var query string
	switch column {
	case "skill_overlap":
		query = `
			SELECT LOWER(TRIM(skill)) AS skill, COUNT(*) AS frequency
			FROM jobs, unnest(skill_overlap) AS skill
			WHERE scraped_at > NOW() - ($1::integer * INTERVAL '1 day')
			  AND match_score IS NOT NULL
			  AND TRIM(skill) != ''
			GROUP BY LOWER(TRIM(skill))
			ORDER BY frequency DESC
			LIMIT 30`
	case "missing_skills":
		query = `
			SELECT LOWER(TRIM(skill)) AS skill, COUNT(*) AS frequency
			FROM jobs, unnest(missing_skills) AS skill
			WHERE scraped_at > NOW() - ($1::integer * INTERVAL '1 day')
			  AND match_score IS NOT NULL
			  AND TRIM(skill) != ''
			GROUP BY LOWER(TRIM(skill))
			ORDER BY frequency DESC
			LIMIT 30`
	default:
		return nil, fmt.Errorf("unknown column: %s", column)
	}

	rows, err := a.pool.Query(ctx, query, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	stats := make([]SkillStat, 0)
	for rows.Next() {
		var s SkillStat
		if err := rows.Scan(&s.Skill, &s.Count); err != nil {
			return nil, err
		}
		stats = append(stats, s)
	}

	applySkillFrequencies(stats, totalJobs)

	return stats, rows.Err()
}

func skillFrequency(count, totalJobs int) float64 {
	if count <= 0 || totalJobs <= 0 {
		return 0
	}
	freq := float64(count) / float64(totalJobs)
	if freq > 1.0 {
		return 1.0
	}
	return freq
}

func applySkillFrequencies(stats []SkillStat, totalJobs int) {
	for i := range stats {
		stats[i].Frequency = skillFrequency(stats[i].Count, totalJobs)
	}
}

func (a *Analyzer) fetchTopCompanies(ctx context.Context, days int) ([]CompanyStat, error) {
	rows, err := a.pool.Query(ctx, `
    SELECT
        company,
        COUNT(*) AS job_count,
        ROUND(AVG(match_score)::numeric, 2) AS avg_score
    FROM jobs
    WHERE scraped_at > NOW() - ($1::integer * INTERVAL '1 day')
      AND match_score IS NOT NULL
      AND ai_action IN ('apply', 'watch')
    GROUP BY company
    ORDER BY job_count DESC, avg_score DESC
    LIMIT 10
`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	companies := make([]CompanyStat, 0)
	for rows.Next() {
		var c CompanyStat
		if err := rows.Scan(&c.Company, &c.JobCount, &c.AvgScore); err != nil {
			return nil, err
		}
		companies = append(companies, c)
	}
	return companies, rows.Err()
}

// mergeTopMarketSkills, overlap ve gap skill listelerini lowercase isim bazında birleştirir,
// gürültü skill'leri eler, toplam ilan sayısına göre frekansı yeniden hesaplar (max 1.0)
// ve sayıya (eşitlikte ada) göre sıralı en üst 12 skill'i döner.
func mergeTopMarketSkills(overlapStats, gapStats []SkillStat, totalJobs int) []SkillStat {
	counts := make(map[string]int)
	for _, list := range [][]SkillStat{overlapStats, gapStats} {
		for _, s := range list {
			name := strings.ToLower(strings.TrimSpace(s.Skill))
			if name == "" || isNoiseSkill(name) {
				continue
			}
			counts[name] += s.Count
		}
	}

	merged := make([]SkillStat, 0, len(counts))
	for skill, count := range counts {
		merged = append(merged, SkillStat{
			Skill:     skill,
			Count:     count,
			Frequency: skillFrequency(count, totalJobs),
		})
	}

	sort.Slice(merged, func(i, j int) bool {
		if merged[i].Count != merged[j].Count {
			return merged[i].Count > merged[j].Count
		}
		return merged[i].Skill < merged[j].Skill
	})

	if len(merged) > 12 {
		merged = merged[:12]
	}
	return merged
}

// filterMatching, candidate CV'sindeki skill'leri döndürür.
func (a *Analyzer) filterMatching(stats []SkillStat) []SkillStat {
	result := make([]SkillStat, 0)
	for _, s := range stats {
		if _, ok := a.candidateSkills[s.Skill]; ok {
			result = append(result, s)
		}
	}
	// Frekansa göre sırala
	sort.Slice(result, func(i, j int) bool {
		return result[i].Count > result[j].Count
	})
	if len(result) > 8 {
		result = result[:8]
	}
	return result
}

// filterGaps, CV'de olmayan ama piyasada istenen skill'leri döndürür.
func (a *Analyzer) filterGaps(stats []SkillStat) []SkillStat {
	result := make([]SkillStat, 0)
	for _, s := range stats {
		if _, ok := a.candidateSkills[s.Skill]; !ok {
			// Çok generic veya irrelevant skill'leri filtrele
			if !isNoiseSkill(s.Skill) {
				result = append(result, s)
			}
		}
	}
	if len(result) > 8 {
		result = result[:8]
	}
	return result
}

// isNoiseSkill, "communication", "teamwork" gibi generic skill'leri filtreler.
func isNoiseSkill(skill string) bool {
	// Exact noise words — bunlar skill değil, kategori veya bağlam
	exactNoise := []string{
		"communication", "teamwork", "problem solving",
		"english", "turkish", "agile", "scrum", "git",
		"bachelor", "degree", "university",
	}
	for _, noise := range exactNoise {
		if skill == noise {
			return true
		}
	}

	// Pattern noise — bu substring'leri içerenler skill değil kategori tanımı
	// Groq bazen "specific devops tools", "frontend skills" gibi şeyler üretiyor
	patternNoise := []string{
		"specific", "skills", "tools", " development",
		"it ops", "ui component", "frontend skill",
		"devops tool", "backend skill", "cloud service",
		"canonical",           // Ubuntu şirket adı
		"offset",              // baskı teknolojisi
		"telecomm",            // telekom sektörü
		"pipeline management", // kategori
		"data curation",       // veri kategori
		"ubuntu",              // OS değil, genellikle context noise
	}
	skillLower := strings.ToLower(skill)
	for _, pattern := range patternNoise {
		if strings.Contains(skillLower, pattern) {
			return true
		}
	}

	// Çok uzun string'ler — bunlar skill değil, cümle parçası
	if len(skill) > 25 {
		return true
	}

	return false
}
