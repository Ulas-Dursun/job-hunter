package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
)

// JobRecord, PostgreSQL jobs tablosuna yazılacak veriyi tutar.
type JobRecord struct {
	Source      string
	ExternalID  string
	URL         string
	Title       string
	Company     string
	Location    string
	Description string
	ContentHash string
	PostedAt    string
	ScrapedAt   string
	Score       *analyzer.ScoreResult
}

// JobStore, jobs tablosuna yazma işlemlerini yönetir.
type JobStore struct {
	pool *pgxpool.Pool
}

func NewJobStore(pool *pgxpool.Pool) *JobStore {
	return &JobStore{pool: pool}
}

// ErrRevisionSkipped geç gelen eski mesajın bildirim üretmesini önler.
var ErrRevisionSkipped = errors.New("ilan revizyonu kaydedilmedi")

// Upsert, iş ilanını ve AI analiz sonucunu PostgreSQL'e yazar.
// Kaynak revizyonlarında sadece ilan ve analiz değişir. Takip bilgileri,
// bildirim, ilk görülme ve varsa ilk yayın zamanı olduğu gibi kalır.
func (s *JobStore) Upsert(ctx context.Context, rec JobRecord) error {
	var postedAt, observedAt *time.Time
	if t, err := parsePostedAt(rec.ScrapedAt); err == nil {
		observedAt = &t
	}
	if rec.PostedAt != "" && rec.PostedAt != "None" {
		if t, err := parsePostedAt(rec.PostedAt); err == nil {
			postedAt = &t
		}
	}

	var (
		matchScore         *float64
		skillOverlap       []string
		missingSkills      []string
		redFlags           []string
		aiAction           *string
		aiReasoning        *string
		roleFamily         *string
		scoreBreakdownJSON []byte
	)

	if rec.Score != nil {
		matchScore = &rec.Score.MatchScore
		skillOverlap = rec.Score.SkillOverlap
		missingSkills = rec.Score.MissingSkills
		redFlags = rec.Score.RedFlags
		aiAction = &rec.Score.Action
		aiReasoning = &rec.Score.Reasoning
		roleFamily = &rec.Score.RoleFamily
		if rec.Score.ScoreBreakdown != nil {
			if b, err := json.Marshal(rec.Score.ScoreBreakdown); err == nil {
				scoreBreakdownJSON = b
			}
		}

		// Nil slice yerine boş slice — PostgreSQL NULL yerine {} yazar
		if skillOverlap == nil {
			skillOverlap = []string{}
		}
		if missingSkills == nil {
			missingSkills = []string{}
		}
		if redFlags == nil {
			redFlags = []string{}
		}
	}

	tag, err := s.pool.Exec(ctx, `
		INSERT INTO jobs (
			source, external_id, url, title, company, location,
			description, posted_at,
			match_score, skill_overlap, missing_skills, red_flags,
			ai_action, ai_reasoning, role_family, score_breakdown, content_hash
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8,
			$9, $10, $11, $12,
			$13, $14, $15, $16, NULLIF($17::text, '')
		)
		ON CONFLICT (source, external_id)
		DO UPDATE SET
			url = EXCLUDED.url,
			availability = 'unknown', checked_at = NULL, last_seen_at = NOW(),
			title = EXCLUDED.title,
			location = COALESCE(NULLIF(EXCLUDED.location, ''), jobs.location),
			description = CASE WHEN BTRIM(EXCLUDED.description) <> '' THEN EXCLUDED.description ELSE jobs.description END,
			content_hash = CASE WHEN BTRIM(EXCLUDED.description) <> '' THEN EXCLUDED.content_hash ELSE jobs.content_hash END,
			posted_at = COALESCE(jobs.posted_at, EXCLUDED.posted_at),
			match_score     = EXCLUDED.match_score,
			skill_overlap   = EXCLUDED.skill_overlap,
			missing_skills  = EXCLUDED.missing_skills,
			red_flags       = EXCLUDED.red_flags,
			ai_action       = EXCLUDED.ai_action,
			ai_reasoning    = EXCLUDED.ai_reasoning,
			role_family     = EXCLUDED.role_family,
			score_breakdown = EXCLUDED.score_breakdown,
			updated_at      = NOW()
		WHERE jobs.availability <> 'closed' AND jobs.skip_reason <> 'closed' AND (jobs.match_score IS NULL OR (
			EXCLUDED.match_score IS NOT NULL
			AND LOWER(BTRIM(jobs.company)) = LOWER(BTRIM(EXCLUDED.company))
			AND BTRIM(EXCLUDED.description) <> ''
			AND (
				jobs.description IS DISTINCT FROM EXCLUDED.description
				OR (EXCLUDED.content_hash IS NOT NULL AND jobs.content_hash IS DISTINCT FROM EXCLUDED.content_hash)
				OR LOWER(jobs.title) <> LOWER(EXCLUDED.title)
				OR (EXCLUDED.location <> '' AND LOWER(jobs.location) IS DISTINCT FROM LOWER(EXCLUDED.location))
			)
			AND ($18::timestamptz IS NULL OR $18::timestamptz >= jobs.updated_at)
		))
	`,
		truncateRunes(rec.Source, 50),
		truncateRunes(rec.ExternalID, 255),
		rec.URL,
		truncateRunes(rec.Title, 255),
		truncateRunes(rec.Company, 255),
		truncateRunes(rec.Location, 255),
		rec.Description, postedAt,
		matchScore, skillOverlap, missingSkills, redFlags,
		aiAction, aiReasoning, roleFamily, scoreBreakdownJSON, validContentHash(rec.ContentHash), observedAt,
	)

	if err != nil {
		return fmt.Errorf("upserting job %s/%s: %w", rec.Source, rec.ExternalID, err)
	}

	if tag.RowsAffected() == 0 {
		return ErrRevisionSkipped
	}
	return nil
}

// GetNotifiedAt, bir ilanın daha önce Telegram bildirimi alıp almadığını kontrol eder.
// nil dönerse hiç bildirim gönderilmemiş demektir.
func (s *JobStore) GetNotifiedAt(ctx context.Context, source, externalID string) (*time.Time, error) {
	var notifiedAt *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT notified_at FROM jobs WHERE source = $1 AND external_id = $2
          AND status = 'new' AND availability <> 'closed' AND ai_action = 'apply'`,
		truncateRunes(source, 50), truncateRunes(externalID, 255),
	).Scan(&notifiedAt)
	if err != nil {
		return nil, err
	}
	return notifiedAt, nil
}

// MarkNotified, bir ilanı "bildirim gönderildi" olarak işaretler.
// Bu, Redis dedup hafızası silinse bile duplicate Telegram bildirimini engeller —
// ikinci savunma hattı.
func (s *JobStore) MarkNotified(ctx context.Context, source, externalID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE jobs SET notified_at = NOW() WHERE source = $1 AND external_id = $2`,
		truncateRunes(source, 50), truncateRunes(externalID, 255),
	)
	return err
}

func parsePostedAt(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	// UNIX epoch in seconds (e.g. 1791988821)
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		if n > 1e11 { // milliseconds
			return time.UnixMilli(n), nil
		}
		return time.Unix(n, 0), nil
	}

	formats := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		time.DateOnly,
		time.RFC1123,
		time.RFC822,
	}
	for _, f := range formats {
		if t, err := time.Parse(f, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unknown date format: %s", s)
}

// BuildPreferenceSummary, kullanıcının Kanban panosunda yaptığı gerçek seçimleri
// (applied/interview/offer vs skipped) son 45 gün penceresinde özetleyerek AI prompt'una geri bildirim üretir.
// 45 günlük pencerede hiç kullanıcı kararı yoksa son 10 gerçek karara (zaman sınırı olmadan) fallback yapar.
func (s *JobStore) BuildPreferenceSummary(ctx context.Context) (string, error) {
	posRows, err := s.pool.Query(ctx, `
		SELECT title, company, COALESCE(location, ''), COALESCE(array_to_string(skill_overlap, ', '), '')
		FROM jobs
		WHERE status IN ('applied', 'interview', 'offer')
		  AND updated_at >= NOW() - INTERVAL '45 days'
		ORDER BY updated_at DESC NULLS LAST, scraped_at DESC
		LIMIT 8
	`)
	if err != nil {
		return "", err
	}
	defer posRows.Close()

	var liked []string
	for posRows.Next() {
		var title, company, loc, overlap string
		if err := posRows.Scan(&title, &company, &loc, &overlap); err != nil {
			return "", fmt.Errorf("scanning positive preference row: %w", err)
		}
		liked = append(liked, fmt.Sprintf("  + APPLIED/INTERVIEW: %q at %s (%s) [Skills: %s]", title, company, loc, overlap))
	}
	if err := posRows.Err(); err != nil {
		return "", fmt.Errorf("iterating positive preference rows: %w", err)
	}

	// rejected ilanlar adayın sevdiği ama red aldığı rollerdir; negatif sinyal olarak beslenmez.
	negRows, err := s.pool.Query(ctx, `
		SELECT title, company, COALESCE(location, ''), COALESCE(array_to_string(red_flags, '; '), '')
		FROM jobs
		WHERE status = 'skipped' AND skip_reason = 'role'
		  AND updated_at >= NOW() - INTERVAL '45 days'
		ORDER BY updated_at DESC NULLS LAST, scraped_at DESC
		LIMIT 8
	`)
	if err != nil {
		return "", err
	}
	defer negRows.Close()

	var disliked []string
	for negRows.Next() {
		var title, company, loc, flags string
		if err := negRows.Scan(&title, &company, &loc, &flags); err != nil {
			return "", fmt.Errorf("scanning negative preference row: %w", err)
		}
		disliked = append(disliked, fmt.Sprintf("  - MANUALLY SKIPPED: %q at %s (%s) [Flags: %s]", title, company, loc, flags))
	}
	if err := negRows.Err(); err != nil {
		return "", fmt.Errorf("iterating negative preference rows: %w", err)
	}

	// 45 günlük pencerede karar yoksa son 10 gerçek applied/interview/offer/skipped kararına fallback yap.
	if len(liked) == 0 && len(disliked) == 0 {
		fbRows, err := s.pool.Query(ctx, `
			SELECT status, title, company, COALESCE(location, ''),
			       COALESCE(array_to_string(skill_overlap, ', '), ''),
			       COALESCE(array_to_string(red_flags, '; '), '')
			FROM jobs
			WHERE (status IN ('applied', 'interview', 'offer') OR (status = 'skipped' AND skip_reason = 'role'))
			ORDER BY updated_at DESC NULLS LAST, scraped_at DESC
			LIMIT 10
		`)
		if err != nil {
			return "", err
		}
		defer fbRows.Close()

		for fbRows.Next() {
			var status, title, company, loc, overlap, flags string
			if err := fbRows.Scan(&status, &title, &company, &loc, &overlap, &flags); err != nil {
				return "", fmt.Errorf("scanning fallback preference row: %w", err)
			}
			if status == "skipped" {
				disliked = append(disliked, fmt.Sprintf("  - MANUALLY SKIPPED: %q at %s (%s) [Flags: %s]", title, company, loc, flags))
			} else {
				liked = append(liked, fmt.Sprintf("  + APPLIED/INTERVIEW: %q at %s (%s) [Skills: %s]", title, company, loc, overlap))
			}
		}
		if err := fbRows.Err(); err != nil {
			return "", fmt.Errorf("iterating fallback preference rows: %w", err)
		}
	}

	if len(liked) == 0 && len(disliked) == 0 {
		return "", nil
	}

	var sb strings.Builder
	sb.WriteString("Note: Distinguish location-based skips (e.g., legacy non-target cities) from genuine role/tech preferences based on the candidate's current Location & Mobility.\n")
	if len(liked) > 0 {
		sb.WriteString("Roles the candidate actively chose to APPLY/INTERVIEW for (reward similar entry/junior roles +0.3):\n")
		sb.WriteString(strings.Join(liked, "\n") + "\n")
	}
	if len(disliked) > 0 {
		sb.WriteString("Roles explicitly marked not of interest (SKIPPED for role fit only, not timing, expiry or work permits):\n")
		sb.WriteString(strings.Join(disliked, "\n") + "\n")
	}
	return sb.String(), nil
}

// Kırpılmış metni tek başına eşleşme kanıtı olarak kullanma.
// Scraper'ın kaldırdığı biçim işaretlerini eski tam metinlerde de eşleştir.
var (
	escapedMarkdown = regexp.MustCompile(`\\([.+#*()\-])`)
	markdownList    = regexp.MustCompile(`(?m)^[ \t]*[-*•][ \t]+`)
	markdownBold    = regexp.MustCompile(`\*\*([^\n*]+)\*\*`)
)

func normalizedDescription(description string) string {
	if strings.Contains(description, "\n...\n") {
		return ""
	}
	description = escapedMarkdown.ReplaceAllString(description, "$1")
	description = markdownList.ReplaceAllString(description, "")
	description = markdownBold.ReplaceAllString(description, "$1")
	return strings.ToLower(strings.Join(strings.Fields(description), " "))
}

// Scraper, açıklamayı kırpmadan önce 16 küçük hex karakter üretir.
// Eksik veya bozuk özet iki kesik metnin aynı olduğuna kanıt olamaz.
func validContentHash(hash string) string {
	if len(hash) != 16 || strings.Trim(hash, "0123456789abcdef") != "" {
		return ""
	}
	return hash
}

func samePostingContent(old, next JobRecord) bool {
	if strings.TrimSpace(next.Description) == "" {
		return false
	}
	if strings.Contains(old.Description, "\n...\n") || strings.Contains(next.Description, "\n...\n") {
		hash := validContentHash(next.ContentHash)
		// Özet yalnızca ilk virgüle kadar olan konumu içeriyor.
		if hash == "" || old.ContentHash != hash || !strings.EqualFold(old.Location, truncateRunes(next.Location, 255)) {
			return false
		}
		// Kırpma kuralının değişmesi yeni koşulları görünür hale getirebilir.
		return strings.EqualFold(strings.Join(strings.Fields(old.Description), " "), strings.Join(strings.Fields(next.Description), " "))
	}
	return normalizedDescription(old.Description) == normalizedDescription(next.Description)
}

// Başka işverene verilen kimlik veya boş açıklama, takip edilen kaydı ezemez.
func samePostingRevision(old, next JobRecord) bool {
	if !strings.EqualFold(strings.TrimSpace(old.Company), truncateRunes(next.Company, 255)) || strings.TrimSpace(next.Description) == "" {
		return true
	}
	return strings.EqualFold(old.Title, truncateRunes(next.Title, 255)) &&
		(strings.TrimSpace(next.Location) == "" || strings.EqualFold(old.Location, truncateRunes(next.Location, 255))) &&
		samePostingContent(old, next)
}

// AlreadyScored aynı kaynakta yalnız değişmeyen kayıtları atlar.
func (s *JobStore) AlreadyScored(ctx context.Context, next JobRecord) (bool, error) {
	var old JobRecord
	var closed bool
	err := s.pool.QueryRow(ctx, `
		SELECT company, title, COALESCE(location, ''), COALESCE(description, ''), COALESCE(content_hash, ''), availability='closed' OR skip_reason='closed'
		FROM jobs WHERE source = $1 AND external_id = $2 AND (match_score IS NOT NULL OR availability='closed' OR skip_reason='closed')
	`, truncateRunes(next.Source, 50), truncateRunes(next.ExternalID, 255)).
		Scan(&old.Company, &old.Title, &old.Location, &old.Description, &old.ContentHash, &closed)
	if err == nil {
		return closed || samePostingRevision(old, next), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	return s.hasScoredTwin(ctx, next, false)
}

// HasLowScoreTwin bölge/dil kaynaklı düşük puanları diğer ilanlara taşımaz.
func (s *JobStore) HasLowScoreTwin(ctx context.Context, next JobRecord) (bool, error) {
	return s.hasScoredTwin(ctx, next, true)
}

func sameTwin(old, next JobRecord) bool {
	return strings.EqualFold(old.Title, strings.TrimSpace(next.Title)) &&
		isCrossSourceDuplicate(old.Company, old.Location, next.Company, next.Location) &&
		samePostingContent(old, next)
}

func (s *JobStore) hasScoredTwin(ctx context.Context, next JobRecord, lowOnly bool) (bool, error) {
	if normalizeCompanyName(next.Company) == "" || strings.TrimSpace(next.Title) == "" || strings.TrimSpace(next.Description) == "" {
		return false, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT company, title, COALESCE(location, ''), COALESCE(description, ''),
		       COALESCE(content_hash, ''), COALESCE(array_to_string(red_flags, ' '), '')
		FROM jobs
		WHERE lower(title) = lower($1)
		  AND match_score IS NOT NULL AND (NOT $2::boolean OR match_score < 5.0)
		  AND scraped_at > NOW() - INTERVAL '30 days'
		  AND (source, external_id) <> ($3, $4)
	`, strings.TrimSpace(next.Title), lowOnly, truncateRunes(next.Source, 50), truncateRunes(next.ExternalID, 255))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var old JobRecord
		var flags string
		if err := rows.Scan(&old.Company, &old.Title, &old.Location, &old.Description, &old.ContentHash, &flags); err != nil {
			return false, fmt.Errorf("scanning scored candidate row: %w", err)
		}
		if lowOnly && IsPoisonedByLanguageOrRegion(flags) {
			continue
		}
		if sameTwin(old, next) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// companySuffixes, cross-source şirket adı eşleştirmesinde son ek olarak soyulacak yasal/kurumsal eklerdir.
var companySuffixes = map[string]struct{}{
	"group":        {},
	"bv":           {},
	"gmbh":         {},
	"inc":          {},
	"ltd":          {},
	"llc":          {},
	"technology":   {},
	"technologies": {},
	"sa":           {},
	"nv":           {},
	"ag":           {},
}

// normalizeCompanyName, cross-source çift skorlamayı ("IONOS" vs "IONOS Group",
// "Tesco" vs "Tesco Technology", "Mollie" vs "Mollie B.V.") engellemek için
// şirket adındaki yaygın kurumsal son ekleri ve fazla boşluk/noktalamaları temizler.
func normalizeCompanyName(name string) string {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(name)))
	if len(tokens) == 0 {
		return ""
	}

	for len(tokens) > 1 {
		last := strings.TrimRight(tokens[len(tokens)-1], ",;-–—/|")
		if last == "" {
			tokens = tokens[:len(tokens)-1]
			continue
		}
		key := strings.ReplaceAll(last, ".", "")
		if _, isSuffix := companySuffixes[key]; isSuffix {
			tokens = tokens[:len(tokens)-1]
			// Bir önceki token sonunda kalan virgül/tire gibi ayırıcıları da temizle (örn. "Stripe, Inc.")
			for len(tokens) > 1 {
				trimmed := strings.TrimRight(tokens[len(tokens)-1], ",;-–—/|")
				if trimmed == "" {
					tokens = tokens[:len(tokens)-1]
					continue
				}
				tokens[len(tokens)-1] = trimmed
				break
			}
			continue
		}
		tokens[len(tokens)-1] = last
		break
	}

	// Tek token kaldıysa yalnızca sonundaki virgül/tire gibi ayırıcıyı temizle (domain noktalarını koru).
	if len(tokens) == 1 {
		tokens[0] = strings.TrimRight(tokens[0], ",;-–—/|")
	}

	return strings.Join(tokens, " ")
}

func isCrossSourceDuplicate(existingCompany, existingLoc, incomingCompany, incomingLoc string) bool {
	normA := normalizeCompanyName(existingCompany)
	normB := normalizeCompanyName(incomingCompany)
	if normA == "" || normA != normB {
		return false
	}
	return SameLocationScope(existingLoc, incomingLoc)
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxRunes {
		return string(r)
	}
	return string(r[:maxRunes])
}
