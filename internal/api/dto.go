package api

import (
	"time"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
)

type JobDTO struct {
	Availability      string                   `json:"availability"`
	CheckedAt         *time.Time               `json:"checked_at,omitempty"`
	LastSeenAt        *time.Time               `json:"last_seen_at,omitempty"`
	Deadline          string                   `json:"deadline,omitempty"`
	Eligibility       string                   `json:"eligibility"`
	EligibilityReason string                   `json:"eligibility_reason,omitempty"`
	SkipReason        string                   `json:"skip_reason,omitempty"`
	OwnWords          bool                     `json:"own_words,omitempty"`
	ID                string                   `json:"id"`
	Source            string                   `json:"source"`
	Title             string                   `json:"title"`
	Company           string                   `json:"company"`
	Location          string                   `json:"location"`
	URL               string                   `json:"url"`
	Description       string                   `json:"description"`
	PostedAt          *time.Time               `json:"posted_at"`
	EffectivePostedAt time.Time                `json:"effective_posted_at"`
	MatchScore        *float64                 `json:"match_score"`
	SkillOverlap      []string                 `json:"skill_overlap"`
	MissingSkills     []string                 `json:"missing_skills"`
	RedFlags          []string                 `json:"red_flags"`
	ScoreBreakdown    *analyzer.ScoreBreakdown `json:"score_breakdown,omitempty"`
	AIAction          *string                  `json:"ai_action"`
	AIReasoning       *string                  `json:"ai_reasoning"`
	RoleFamily        *string                  `json:"role_family"`
	Status            string                   `json:"status"`
	Notes             string                   `json:"notes"`
	OutreachStatus    string                   `json:"outreach_status"`
	FollowUpAt        *time.Time               `json:"follow_up_at"`
	AppliedAt         *time.Time               `json:"applied_at,omitempty"`
	HasTailored       bool                     `json:"has_tailored"`
	HasInterviewPrep  bool                     `json:"has_interview_prep"`
	HasColdOutreach   bool                     `json:"has_cold_outreach"`
	ScrapedAt         time.Time                `json:"scraped_at"`
}

// JobListResponse wraps a paginated job list with metadata.
type JobListResponse struct {
	Jobs  []JobDTO `json:"jobs"`
	Total int      `json:"total"`
}

// StatsDTO holds aggregated dashboard statistics.
type StatsDTO struct {
	TotalJobs    int           `json:"total_jobs"`
	ApplyCount   int           `json:"apply_count"`
	WatchCount   int           `json:"watch_count"`
	SkipCount    int           `json:"skip_count"`
	AvgScore     float64       `json:"avg_score"`
	TopScore     float64       `json:"top_score"`
	ScoreBuckets []ScoreBucket `json:"score_buckets"`
	TopCompanies []CompanyDTO  `json:"top_companies"`
}

// ScoreBucket represents one bar in the score distribution histogram.
type ScoreBucket struct {
	Range string `json:"range"`
	Count int    `json:"count"`
}

// CompanyDTO holds per-company aggregated statistics.
type CompanyDTO struct {
	Company  string  `json:"company"`
	JobCount int     `json:"job_count"`
	AvgScore float64 `json:"avg_score"`
}

// StatusUpdateRequest is the body for PATCH /api/jobs/{id}/status.
type StatusUpdateRequest struct {
	SkipReason string `json:"skip_reason,omitempty"`
	Status     string `json:"status"`
}

// TrackingUpdateRequest is the body for PATCH /api/jobs/{id}/tracking.
type TrackingUpdateRequest struct {
	Notes          *string `json:"notes"`
	OutreachStatus *string `json:"outreach_status"`
	FollowUpAt     *string `json:"follow_up_at"`
}

// HealthResponse represents the service and database health status.
type HealthResponse struct {
	Status    string `json:"status"`
	DB        string `json:"db"`
	Timestamp string `json:"timestamp"`
}

// TailorResponseDTO represents the response for generating ATS CV assets and Cover Letter.
type TailorResponseDTO struct {
	InputVersion              string   `json:"input_version,omitempty"`
	JobID                     string   `json:"job_id"`
	FitStrategy               string   `json:"fit_strategy,omitempty"`
	CoverLetter               string   `json:"cover_letter"`
	TailoredSummary           string   `json:"tailored_summary"`
	TailoredExperienceBullets []string `json:"tailored_experience_bullets"`
	TailoredProjectBullets    []string `json:"tailored_project_bullets"`
	SkillsHighlight           []string `json:"skills_highlight"`
	ATSKeywords               []string `json:"ats_keywords"`
	Warnings                  []string `json:"warnings,omitempty"`
	Cached                    bool     `json:"cached"`
}

// InterviewPrepResponseDTO represents the response for generating AI Interview Prep Kit.
type InterviewPrepResponseDTO struct {
	InputVersion        string                    `json:"input_version,omitempty"`
	Warnings            []string                  `json:"warnings,omitempty"`
	JobID               string                    `json:"job_id"`
	RoleFocusSummary    string                    `json:"role_focus_summary"`
	TechnicalQuestions  []analyzer.TechnicalQA    `json:"technical_questions"`
	BehavioralQuestions []analyzer.BehavioralSTAR `json:"behavioral_questions"`
	QuestionsToAsk      []string                  `json:"questions_to_ask"`
	Cached              bool                      `json:"cached"`
}

// ColdOutreachResponseDTO represents the response for generating Cold Outreach messages.
type ColdOutreachResponseDTO struct {
	InputVersion     string   `json:"input_version,omitempty"`
	JobID            string   `json:"job_id"`
	TargetPersona    string   `json:"target_persona"`
	KeyHook          string   `json:"key_hook"`
	LinkedInNote     string   `json:"linkedin_note"`
	LinkedInDM       string   `json:"linkedin_dm"`
	ColdEmailSubject string   `json:"cold_email_subject"`
	ColdEmailBody    string   `json:"cold_email_body"`
	FollowUpMessage  string   `json:"follow_up_message"`
	Warnings         []string `json:"warnings"`
	Cached           bool     `json:"cached"`
}

// ErrorResponse is the standard JSON error envelope.
type ErrorResponse struct {
	Error string `json:"error"`
}
