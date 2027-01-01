package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
)

// ErrNotFound, istenen ilan kaydı bulunamadığında döner (HTTP 404'e çevrilir).
var ErrNotFound = errors.New("job not found")

// ErrInvalidStatus, izin verilen durum listesinde olmayan status değeri için döner (HTTP 400).
var ErrInvalidStatus = errors.New("invalid status")

// ErrInvalidOutreachStatus, izin verilen outreach_status listesinde olmayan değer için döner (HTTP 400).
var ErrInvalidOutreachStatus = errors.New("invalid outreach status")

// Repository handles all database queries for the dashboard API.
type Repository struct {
	pool *pgxpool.Pool
}

func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// Ping verifies PostgreSQL connectivity.
func (r *Repository) Ping(ctx context.Context) error {
	if r == nil || r.pool == nil {
		return errors.New("database pool is not initialized")
	}
	return r.pool.Ping(ctx)
}

// JobFilter holds optional filters for listing jobs.
// Pointer fields mean "not set" — nil is passed straight to SQL as NULL,
// which the query treats as "don't filter on this".
type JobFilter struct {
	Status      *string
	Action      *string
	RoleFamily  *string
	MinScore    *float64
	Search      *string
	Sort        string
	MaxAgeHours int
	Limit       int
	Offset      int
}

const baseJobColumns = `
	id, source, title, company, COALESCE(location,''), url,
	COALESCE(description, ''), posted_at,
	COALESCE(posted_at, scraped_at) AS effective_posted_at,
	match_score::float8 AS match_score,
	COALESCE(skill_overlap, '{}'),
	COALESCE(missing_skills, '{}'),
	COALESCE(red_flags, '{}'),
	score_breakdown,
	ai_action, ai_reasoning, role_family, status,
	COALESCE(notes, ''),
	COALESCE(outreach_status, 'none'),
	follow_up_at,
	applied_at,
	(cover_letter IS NOT NULL AND cover_letter <> '' AND tailored_cv IS NOT NULL) AS has_tailored,
	(interview_prep IS NOT NULL) AS has_interview_prep,
	(cold_outreach IS NOT NULL) AS has_cold_outreach,
	scraped_at, availability, checked_at, COALESCE(last_seen_at,scraped_at), skip_reason`

// Filtreleme önce tam açıklama üzerinden yapılır, istemciye listPreview gönderilir.
const listJobColumns = baseJobColumns

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// escapeLikePattern, PostgreSQL ILIKE kalıplarındaki özel wildcard karakterlerini (\, %, _) kaçırır.
func escapeLikePattern(s string) string {
	return likeEscaper.Replace(s)
}

func escapeSearchParam(p *string) *string {
	if p == nil {
		return nil
	}
	escaped := escapeLikePattern(*p)
	return &escaped
}

func buildJobsWhereClause(f JobFilter) (string, []any) {
	searchParam := escapeSearchParam(f.Search)
	args := []any{f.Status, f.RoleFamily, searchParam}
	where := `WHERE (match_score IS NOT NULL OR source = 'manual')
		  AND ($1::text   IS NULL OR status = $1::text)
		  AND ($2::text   IS NULL OR role_family = $2::text)
		  AND ($3::text   IS NULL OR title ILIKE '%' || $3::text || '%' ESCAPE '\' OR company ILIKE '%' || $3::text || '%' ESCAPE '\')`
	if f.MaxAgeHours > 0 {
		args = append(args, f.MaxAgeHours)
		where += fmt.Sprintf("\n\t\t  AND COALESCE(posted_at, scraped_at) >= NOW() - make_interval(hours => $%d)", len(args))
	}
	return where, args
}

func buildListJobsQuery(f JobFilter) (string, []any) {
	where, args := buildJobsWhereClause(f)
	return "SELECT " + listJobColumns + " FROM jobs " + where, args
}

const updateStatusQuery = `
	UPDATE jobs
	SET status = $1::text,
        skip_reason = $3::text,
	    applied_at = CASE WHEN $1::text = 'applied' THEN COALESCE(applied_at, NOW()) ELSE applied_at END,
	    updated_at = NOW()
	WHERE id = $2::uuid`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanJob(row rowScanner) (JobDTO, error) {
	var j JobDTO
	var rawBreakdown []byte
	if err := row.Scan(
		&j.ID, &j.Source, &j.Title, &j.Company, &j.Location, &j.URL,
		&j.Description, &j.PostedAt,
		&j.EffectivePostedAt,
		&j.MatchScore, &j.SkillOverlap, &j.MissingSkills, &j.RedFlags,
		&rawBreakdown,
		&j.AIAction, &j.AIReasoning, &j.RoleFamily, &j.Status,
		&j.Notes,
		&j.OutreachStatus,
		&j.FollowUpAt,
		&j.AppliedAt,
		&j.HasTailored, &j.HasInterviewPrep, &j.HasColdOutreach, &j.ScrapedAt, &j.Availability, &j.CheckedAt, &j.LastSeenAt, &j.SkipReason,
	); err != nil {
		return JobDTO{}, err
	}
	if len(rawBreakdown) > 0 {
		var sb analyzer.ScoreBreakdown
		if err := json.Unmarshal(rawBreakdown, &sb); err == nil {
			j.ScoreBreakdown = &sb
		}
	}
	reviewJob(&j)
	return j, nil
}

// ListJobs returns jobs matching the given filter, sorted and paginated.
func (r *Repository) ListJobs(ctx context.Context, f JobFilter) ([]JobDTO, int, error) {
	jobs, err := r.reviewedJobs(ctx, f)
	if err != nil {
		return nil, 0, err
	}
	return pageJobs(jobs, f, time.Now()), len(jobs), nil
}

// Skor ve aksiyon tam metne göre değişebilir. Filtre ve sayfa sınırı bu karardan sonra uygulanır.
func (r *Repository) reviewedJobs(ctx context.Context, f JobFilter) ([]JobDTO, error) {
	query, args := buildListJobsQuery(f)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]JobDTO, 0)
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scanning job row: %w", err)
		}
		if f.Action != nil && (j.AIAction == nil || *j.AIAction != *f.Action) {
			continue
		}
		if f.MinScore != nil && (j.MatchScore == nil || *j.MatchScore < *f.MinScore) {
			continue
		}
		j.Description = listPreview(j.Description)
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return jobs, nil
}

func pageJobs(jobs []JobDTO, f JobFilter, now time.Time) []JobDTO {
	rank := func(j JobDTO) float64 {
		score := 0.0
		if j.MatchScore != nil {
			score = *j.MatchScore
		} else if f.Sort != "fresh_score" {
			return -1
		}
		if f.Sort == "fresh_score" {
			age := now.Sub(j.EffectivePostedAt)
			if age <= 24*time.Hour {
				score += 0.8
			} else if age <= 72*time.Hour {
				score += 0.4
			}
		}
		return score
	}
	sort.Slice(jobs, func(i, k int) bool {
		a, b := jobs[i], jobs[k]
		sameDate := a.EffectivePostedAt.Equal(b.EffectivePostedAt)
		if f.Sort == "date" && !sameDate {
			return a.EffectivePostedAt.After(b.EffectivePostedAt)
		}
		if x, y := rank(a), rank(b); x != y {
			return x > y
		}
		if !sameDate {
			return a.EffectivePostedAt.After(b.EffectivePostedAt)
		}
		return a.ID < b.ID
	})
	start := min(len(jobs), max(f.Offset, 0))
	return jobs[start : start+min(len(jobs)-start, max(f.Limit, 0))]
}

// GetJob returns a single job by ID.
func (r *Repository) GetJob(ctx context.Context, id string) (*JobDTO, error) {
	query := fmt.Sprintf(`SELECT %s FROM jobs WHERE id = $1::uuid`, baseJobColumns)

	j, err := scanJob(r.pool.QueryRow(ctx, query, id))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("getting job %s: %w", id, err)
	}
	return &j, nil
}

// allowedStatuses defines the valid job status state machine values.
var allowedStatuses = map[string]bool{
	"new": true, "seen": true, "applied": true,
	"interview": true, "rejected": true, "offer": true, "skipped": true,
}

// allowedOutreachStatuses defines the valid outreach_status enum values.
var allowedOutreachStatuses = map[string]bool{
	"none":        true,
	"drafted":     true,
	"sent":        true,
	"followed_up": true,
	"replied":     true,
}

// TrackingUpdate holds partial updates for a job's tracking fields.
type TrackingUpdate struct {
	Notes          *string
	OutreachStatus *string
	SetFollowUpAt  bool
	FollowUpAt     *time.Time // SetFollowUpAt true ve FollowUpAt nil ise NULL'a temizlenir
}

func buildUpdateTrackingQuery(id string, u TrackingUpdate) (string, []any) {
	sets := []string{"updated_at = NOW()"}
	args := make([]any, 0, 4)

	if u.Notes != nil {
		args = append(args, *u.Notes)
		sets = append(sets, fmt.Sprintf("notes = $%d::text", len(args)))
	}
	if u.OutreachStatus != nil {
		args = append(args, *u.OutreachStatus)
		sets = append(sets, fmt.Sprintf("outreach_status = $%d::text", len(args)))
	}
	if u.SetFollowUpAt {
		args = append(args, u.FollowUpAt)
		sets = append(sets, fmt.Sprintf("follow_up_at = $%d::timestamptz", len(args)))
	}

	args = append(args, id)
	idParam := len(args)

	query := fmt.Sprintf(
		"UPDATE jobs SET %s WHERE id = $%d::uuid RETURNING %s",
		strings.Join(sets, ", "),
		idParam,
		baseJobColumns,
	)
	return query, args
}

// UpdateTracking updates human-in-the-loop tracking fields and returns the updated JobDTO.
func (r *Repository) UpdateTracking(ctx context.Context, id string, u TrackingUpdate) (*JobDTO, error) {
	if u.OutreachStatus != nil && !allowedOutreachStatuses[*u.OutreachStatus] {
		return nil, fmt.Errorf("%w: %s", ErrInvalidOutreachStatus, *u.OutreachStatus)
	}

	query, args := buildUpdateTrackingQuery(id, u)
	j, err := scanJob(r.pool.QueryRow(ctx, query, args...))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("updating tracking for job %s: %w", id, err)
	}
	return &j, nil
}

func validSkipReason(status, reason string) bool {
	if reason == "" {
		return true
	}
	if status != "skipped" {
		return false
	}
	switch reason {
	case "closed", "timing", "permit", "seniority", "role":
		return true
	}
	return false
}

// UpdateStatus changes a job's tracking status.
// Returns an error if the status value is not in allowedStatuses.
func (r *Repository) UpdateStatus(ctx context.Context, id, status, reason string) error {
	if !allowedStatuses[status] || !validSkipReason(status, reason) {
		return fmt.Errorf("%w: %s", ErrInvalidStatus, status)
	}

	tag, err := r.pool.Exec(ctx, updateStatusQuery, status, id, reason)
	if err != nil {
		return fmt.Errorf("updating status for job %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetStats returns aggregated statistics for the dashboard header and charts.
func (r *Repository) GetStats(ctx context.Context) (*StatsDTO, error) {
	jobs, err := r.reviewedJobs(ctx, JobFilter{})
	if err != nil {
		return nil, err
	}
	return summarizeJobs(jobs), nil
}

func summarizeJobs(jobs []JobDTO) *StatsDTO {
	stats := &StatsDTO{TotalJobs: len(jobs), TopCompanies: []CompanyDTO{}}
	for _, label := range []string{"0-2", "2-4", "4-6", "6-7", "7-8", "8-9", "9-10"} {
		stats.ScoreBuckets = append(stats.ScoreBuckets, ScoreBucket{Range: label})
	}
	companies := make(map[string]CompanyDTO)
	scored := 0
	for _, j := range jobs {
		if j.MatchScore == nil {
			continue
		}
		score := *j.MatchScore
		scored++
		stats.AvgScore += score
		stats.TopScore = max(stats.TopScore, score)
		bucket := 0
		for _, edge := range []float64{2, 4, 6, 7, 8, 9} {
			if score < edge {
				break
			}
			bucket++
		}
		stats.ScoreBuckets[bucket].Count++
		if j.AIAction == nil {
			continue
		}
		switch *j.AIAction {
		case "apply":
			stats.ApplyCount++
		case "watch":
			stats.WatchCount++
		case "skip":
			stats.SkipCount++
			continue
		default:
			continue
		}
		c := companies[j.Company]
		c.Company = j.Company
		c.JobCount++
		c.AvgScore += score
		companies[j.Company] = c
	}
	if scored > 0 {
		stats.AvgScore /= float64(scored)
	}
	for _, c := range companies {
		c.AvgScore = math.Round(c.AvgScore*100/float64(c.JobCount)) / 100
		stats.TopCompanies = append(stats.TopCompanies, c)
	}
	sort.Slice(stats.TopCompanies, func(i, k int) bool {
		a, b := stats.TopCompanies[i], stats.TopCompanies[k]
		if a.JobCount != b.JobCount {
			return a.JobCount > b.JobCount
		}
		if a.AvgScore != b.AvgScore {
			return a.AvgScore > b.AvgScore
		}
		return a.Company < b.Company
	})
	stats.TopCompanies = stats.TopCompanies[:min(8, len(stats.TopCompanies))]
	return stats
}

// DeleteJob deletes a single job by id. Kayıt yoksa ErrNotFound döner.
func (r *Repository) DeleteJob(ctx context.Context, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM jobs WHERE id = $1::uuid`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Sadece takibe alınmamış, işlem görmemiş yeni ilanları temizle.
const clearUntrackedSQL = `DELETE FROM jobs WHERE status='new' AND source <> 'manual'
 AND applied_at IS NULL AND follow_up_at IS NULL AND BTRIM(notes)='' AND skip_reason=''
 AND outreach_status='none' AND cover_letter IS NULL AND tailored_cv IS NULL
 AND interview_prep IS NULL AND cold_outreach IS NULL`

func (r *Repository) ClearAllJobs(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, clearUntrackedSQL)
	return err
}

// GetTailoredAssets retrieves previously generated cover letter and tailored CV assets from DB if cached.
func (r *Repository) GetTailoredAssets(ctx context.Context, id string) (*TailorResponseDTO, error) {
	query := `SELECT id, cover_letter, tailored_cv FROM jobs WHERE id = $1::uuid`
	var jobID string
	var coverLetter *string
	var rawCV []byte

	err := r.pool.QueryRow(ctx, query, id).Scan(&jobID, &coverLetter, &rawCV)
	if err != nil {
		return nil, fmt.Errorf("fetching tailored assets: %w", err)
	}

	if coverLetter == nil || len(*coverLetter) == 0 || len(rawCV) == 0 {
		return nil, nil // Not cached yet
	}

	var res TailorResponseDTO
	if err := json.Unmarshal(rawCV, &res); err != nil {
		return nil, nil // Corrupted or invalid JSON, re-generate
	}
	res.JobID = jobID
	res.CoverLetter = *coverLetter
	res.Cached = true
	return &res, nil
}

// SaveTailoredAssets stores the generated cover letter and CV assets in the jobs table.
func (r *Repository) SaveTailoredAssets(ctx context.Context, id string, coverLetter string, assets any) error {
	rawJSON, err := json.Marshal(assets)
	if err != nil {
		return fmt.Errorf("marshaling tailored assets: %w", err)
	}

	query := `UPDATE jobs SET cover_letter = $1, tailored_cv = $2::jsonb WHERE id = $3::uuid`
	_, err = r.pool.Exec(ctx, query, coverLetter, rawJSON, id)
	if err != nil {
		return fmt.Errorf("saving tailored assets: %w", err)
	}
	return nil
}

// GetInterviewPrep retrieves previously generated interview prep kit from DB if cached.
func (r *Repository) GetInterviewPrep(ctx context.Context, id string) (*InterviewPrepResponseDTO, error) {
	query := `SELECT id, interview_prep FROM jobs WHERE id = $1::uuid`
	var jobID string
	var rawPrep []byte

	err := r.pool.QueryRow(ctx, query, id).Scan(&jobID, &rawPrep)
	if err != nil {
		return nil, fmt.Errorf("fetching interview prep: %w", err)
	}

	if len(rawPrep) == 0 {
		return nil, nil // Not cached yet
	}

	var res InterviewPrepResponseDTO
	if err := json.Unmarshal(rawPrep, &res); err != nil {
		return nil, nil
	}
	res.JobID = jobID
	res.Cached = true
	return &res, nil
}

// SaveInterviewPrep stores the generated interview prep kit in the jobs table.
func (r *Repository) SaveInterviewPrep(ctx context.Context, id string, assets any) error {
	rawJSON, err := json.Marshal(assets)
	if err != nil {
		return fmt.Errorf("marshaling interview prep: %w", err)
	}

	query := `UPDATE jobs SET interview_prep = $1::jsonb WHERE id = $2::uuid`
	_, err = r.pool.Exec(ctx, query, rawJSON, id)
	if err != nil {
		return fmt.Errorf("saving interview prep: %w", err)
	}
	return nil
}

// GetColdOutreach retrieves previously generated cold outreach messages from DB if cached.
func (r *Repository) GetColdOutreach(ctx context.Context, id string) (*ColdOutreachResponseDTO, error) {
	query := `SELECT id, cold_outreach FROM jobs WHERE id = $1::uuid`
	var jobID string
	var rawOutreach []byte

	err := r.pool.QueryRow(ctx, query, id).Scan(&jobID, &rawOutreach)
	if err != nil {
		return nil, fmt.Errorf("fetching cold outreach: %w", err)
	}

	if len(rawOutreach) == 0 {
		return nil, nil // Not cached yet
	}

	var res ColdOutreachResponseDTO
	if err := json.Unmarshal(rawOutreach, &res); err != nil {
		return nil, nil // Corrupted or invalid JSON, re-generate
	}
	if res.Warnings == nil {
		res.Warnings = []string{}
	}
	res.JobID = jobID
	res.Cached = true
	return &res, nil
}

const saveColdOutreachQuery = `
	UPDATE jobs
	SET cold_outreach = $1::jsonb,
	    outreach_status = CASE WHEN COALESCE(outreach_status, 'none') = 'none' THEN 'drafted' ELSE outreach_status END
	WHERE id = $2::uuid`

// SaveColdOutreach stores the generated cold outreach messages in the jobs table.
func (r *Repository) SaveColdOutreach(ctx context.Context, id string, assets any) error {
	rawJSON, err := json.Marshal(assets)
	if err != nil {
		return fmt.Errorf("marshaling cold outreach: %w", err)
	}

	_, err = r.pool.Exec(ctx, saveColdOutreachQuery, rawJSON, id)
	if err != nil {
		return fmt.Errorf("saving cold outreach: %w", err)
	}
	return nil
}
