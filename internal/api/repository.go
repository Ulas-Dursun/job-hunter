package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	id, source, title, company, location, url,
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
	scraped_at`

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
	args := []any{f.Status, f.Action, f.RoleFamily, f.MinScore, searchParam}
	where := `WHERE match_score IS NOT NULL
		  AND ($1::text   IS NULL OR status = $1::text)
		  AND ($2::text   IS NULL OR ai_action = $2::text)
		  AND ($3::text   IS NULL OR role_family = $3::text)
		  AND ($4::float8 IS NULL OR match_score >= $4::float8)
		  AND ($5::text   IS NULL OR title ILIKE '%' || $5::text || '%' ESCAPE '\' OR company ILIKE '%' || $5::text || '%' ESCAPE '\')`
	if f.MaxAgeHours > 0 {
		args = append(args, f.MaxAgeHours)
		where += fmt.Sprintf("\n\t\t  AND COALESCE(posted_at, scraped_at) >= NOW() - make_interval(hours => $%d)", len(args))
	}
	return where, args
}

func buildOrderByClause(sortMode string) string {
	switch sortMode {
	case "date":
		return "ORDER BY COALESCE(posted_at, scraped_at) DESC, match_score DESC NULLS LAST"
	case "fresh_score":
		return "ORDER BY (COALESCE(match_score, 0) + CASE WHEN COALESCE(posted_at, scraped_at) >= NOW() - INTERVAL '24 hours' THEN 0.8 WHEN COALESCE(posted_at, scraped_at) >= NOW() - INTERVAL '72 hours' THEN 0.4 ELSE 0 END) DESC, COALESCE(posted_at, scraped_at) DESC"
	default:
		return "ORDER BY match_score DESC NULLS LAST, COALESCE(posted_at, scraped_at) DESC"
	}
}

func buildListJobsQuery(f JobFilter) (string, []any) {
	where, args := buildJobsWhereClause(f)
	limitParam := len(args) + 1
	offsetParam := len(args) + 2
	args = append(args, f.Limit, f.Offset)
	query := fmt.Sprintf(
		"SELECT %s\n\t\tFROM jobs\n\t\t%s\n\t\t%s\n\t\tLIMIT $%d::int OFFSET $%d::int",
		listJobColumns, where, buildOrderByClause(f.Sort)+", id ASC", limitParam, offsetParam,
	)
	return query, args
}

func buildCountJobsQuery(f JobFilter) (string, []any) {
	where, args := buildJobsWhereClause(f)
	query := fmt.Sprintf("SELECT COUNT(*)\n\t\tFROM jobs\n\t\t%s", where)
	return query, args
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
		&j.HasTailored, &j.HasInterviewPrep, &j.HasColdOutreach, &j.ScrapedAt,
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
	query, args := buildListJobsQuery(f)

	rows, err := r.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("listing jobs: %w", err)
	}
	defer rows.Close()

	jobs := make([]JobDTO, 0)
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scanning job row: %w", err)
		}
		j.Description = listPreview(j.Description)
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	total, err := r.countJobs(ctx, f)
	if err != nil {
		return nil, 0, err
	}

	return jobs, total, nil
}

// countJobs returns the total number of jobs matching the filter,
// ignoring pagination — used for the "Total: N" UI element.
func (r *Repository) countJobs(ctx context.Context, f JobFilter) (int, error) {
	var total int
	query, args := buildCountJobsQuery(f)
	err := r.pool.QueryRow(ctx, query, args...).Scan(&total)
	return total, err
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
	stats := &StatsDTO{}

	row := r.pool.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COUNT(*) FILTER (WHERE ai_action = 'apply'),
			COUNT(*) FILTER (WHERE ai_action = 'watch'),
			COUNT(*) FILTER (WHERE ai_action = 'skip'),
			COALESCE(AVG(match_score)::float8, 0),
			COALESCE(MAX(match_score)::float8, 0)
		FROM jobs
		WHERE match_score IS NOT NULL
	`)
	if err := row.Scan(
		&stats.TotalJobs, &stats.ApplyCount, &stats.WatchCount, &stats.SkipCount,
		&stats.AvgScore, &stats.TopScore,
	); err != nil {
		return nil, fmt.Errorf("scanning stats: %w", err)
	}

	buckets, err := r.scoreBuckets(ctx)
	if err != nil {
		return nil, err
	}
	stats.ScoreBuckets = buckets

	companies, err := r.topCompanies(ctx)
	if err != nil {
		return nil, err
	}
	stats.TopCompanies = companies

	return stats, nil
}

// scoreBuckets returns a fixed-order histogram of match scores for charting.
func (r *Repository) scoreBuckets(ctx context.Context) ([]ScoreBucket, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT
			CASE
				WHEN match_score < 2 THEN '0-2'
				WHEN match_score < 4 THEN '2-4'
				WHEN match_score < 6 THEN '4-6'
				WHEN match_score < 7 THEN '6-7'
				WHEN match_score < 8 THEN '7-8'
				WHEN match_score < 9 THEN '8-9'
				ELSE '9-10'
			END AS bucket,
			COUNT(*)
		FROM jobs
		WHERE match_score IS NOT NULL
		GROUP BY bucket
	`)
	if err != nil {
		return nil, fmt.Errorf("scoring buckets: %w", err)
	}
	defer rows.Close()

	counts := make(map[string]int)
	for rows.Next() {
		var bucket string
		var count int
		if err := rows.Scan(&bucket, &count); err != nil {
			return nil, err
		}
		counts[bucket] = count
	}

	// Fixed order so the chart bars always appear left-to-right correctly.
	order := []string{"0-2", "2-4", "4-6", "6-7", "7-8", "8-9", "9-10"}
	result := make([]ScoreBucket, len(order))
	for i, r := range order {
		result[i] = ScoreBucket{Range: r, Count: counts[r]}
	}
	return result, rows.Err()
}

func (r *Repository) topCompanies(ctx context.Context) ([]CompanyDTO, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT company, COUNT(*), ROUND(AVG(match_score)::numeric, 2)::float8
		FROM jobs
		WHERE match_score IS NOT NULL
		  AND ai_action IN ('apply', 'watch')
		GROUP BY company
		ORDER BY COUNT(*) DESC, AVG(match_score) DESC
		LIMIT 8
	`)
	if err != nil {
		return nil, fmt.Errorf("top companies: %w", err)
	}
	defer rows.Close()

	companies := make([]CompanyDTO, 0)
	for rows.Next() {
		var c CompanyDTO
		if err := rows.Scan(&c.Company, &c.JobCount, &c.AvgScore); err != nil {
			return nil, err
		}
		companies = append(companies, c)
	}
	return companies, rows.Err()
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

// ClearAllJobs truncates the jobs table.
func (r *Repository) ClearAllJobs(ctx context.Context) error {
	_, err := r.pool.Exec(ctx, `TRUNCATE TABLE jobs`)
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
