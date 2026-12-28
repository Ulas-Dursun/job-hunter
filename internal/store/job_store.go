package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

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
	PostedAt    string
	Score       *analyzer.ScoreResult
}

// JobStore, jobs tablosuna yazma işlemlerini yönetir.
type JobStore struct {
	pool *pgxpool.Pool
}

func NewJobStore(pool *pgxpool.Pool) *JobStore {
	return &JobStore{pool: pool}
}

// Upsert, iş ilanını ve AI analiz sonucunu PostgreSQL'e yazar.
// ON CONFLICT: aynı ilan tekrar gelirse sadece score güncellenir.
func (s *JobStore) Upsert(ctx context.Context, rec JobRecord) error {
	var postedAt *time.Time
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

	_, err := s.pool.Exec(ctx, `
		INSERT INTO jobs (
			source, external_id, url, title, company, location,
			description, posted_at,
			match_score, skill_overlap, missing_skills, red_flags,
			ai_action, ai_reasoning, role_family, score_breakdown
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8,
			$9, $10, $11, $12,
			$13, $14, $15, $16
		)
		ON CONFLICT (source, external_id)
		DO UPDATE SET
			match_score     = EXCLUDED.match_score,
			skill_overlap   = EXCLUDED.skill_overlap,
			missing_skills  = EXCLUDED.missing_skills,
			red_flags       = EXCLUDED.red_flags,
			ai_action       = EXCLUDED.ai_action,
			ai_reasoning    = EXCLUDED.ai_reasoning,
			role_family     = EXCLUDED.role_family,
			score_breakdown = EXCLUDED.score_breakdown,
			updated_at      = NOW()
		WHERE jobs.match_score IS NULL
	`,
		truncateRunes(rec.Source, 50),
		truncateRunes(rec.ExternalID, 255),
		rec.URL,
		truncateRunes(rec.Title, 255),
		truncateRunes(rec.Company, 255),
		truncateRunes(rec.Location, 255),
		rec.Description, postedAt,
		matchScore, skillOverlap, missingSkills, redFlags,
		aiAction, aiReasoning, roleFamily, scoreBreakdownJSON,
	)

	if err != nil {
		return fmt.Errorf("upserting job %s/%s: %w", rec.Source, rec.ExternalID, err)
	}

	return nil
}

// GetNotifiedAt, bir ilanın daha önce Telegram bildirimi alıp almadığını kontrol eder.
// nil dönerse hiç bildirim gönderilmemiş demektir.
func (s *JobStore) GetNotifiedAt(ctx context.Context, source, externalID string) (*time.Time, error) {
	var notifiedAt *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT notified_at FROM jobs WHERE source = $1 AND external_id = $2`,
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
		WHERE status = 'skipped'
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
			WHERE status IN ('applied', 'interview', 'offer', 'skipped')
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
		sb.WriteString("Roles the candidate manually SKIPPED (be more conservative on similar patterns):\n")
		sb.WriteString(strings.Join(disliked, "\n") + "\n")
	}
	return sb.String(), nil
}

// Açıklama eksikse veya scraper ortasını kestiyse başlık eşleşmesi tek başına
// kanıt değildir. Tam metinle Redis, aynı kaynak/ID ile PostgreSQL yine tekilleştirir.
func normalizedDescription(description string) string {
	if strings.Contains(description, "\n...\n") {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(description), " "))
}

// HasLowScoreTwin, normalize edilmiş aynı şirket + aynı başlıkta ve AYNI lokasyon/ülke kapsamında
// son 30 günde zaten düşük (<5.0) puanlanmış bir ilan olup olmadığını söyler.
// Farklı ülkelerdeki (örn. ABD/Asya) veya yerel dil bariyeri nedeniyle düşük puan alan bir ilanın,
// Amsterdam/Brüksel/İstanbul'daki İngilizce ikizini zehirlemesini engeller.
func (s *JobStore) HasLowScoreTwin(ctx context.Context, company, title, incomingLoc, description string) (bool, error) {
	targetDescription := normalizedDescription(description)
	targetCompany := normalizeCompanyName(company)
	if targetCompany == "" || targetDescription == "" {
		return false, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT company, COALESCE(location, ''), COALESCE(array_to_string(red_flags, ' '), ''), COALESCE(description, '')
		FROM jobs
		WHERE lower(title) = lower($1)
		  AND match_score IS NOT NULL AND match_score < 5.0
		  AND scraped_at > NOW() - INTERVAL '30 days'
	`, strings.TrimSpace(title))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var existingCompany, existingLoc, flags, existingDescription string
		if err := rows.Scan(&existingCompany, &existingLoc, &flags, &existingDescription); err != nil {
			return false, fmt.Errorf("scanning low-score twin row: %w", err)
		}
		if normalizeCompanyName(existingCompany) != targetCompany {
			continue
		}
		if IsPoisonedByLanguageOrRegion(flags) {
			continue
		}
		if SameLocationScope(existingLoc, incomingLoc) && normalizedDescription(existingDescription) == targetDescription {
			return true, nil
		}
	}
	return false, rows.Err()
}

// AlreadyScored, aynı (source, external_id) veya son 30 günde normalize edilmiş aynı
// (şirket, başlık, ülke/lokasyon, açıklama) kaydının veritabanında zaten puanlanmış olarak bulunup bulunmadığını kontrol eder.
// Redis TTL süresi dolduğunda veya farklı kaynaklardan şirket son eki varyasyonuyla ("IONOS" vs "IONOS Group")
// aynı ilan geldiğinde mükerrer LLM harcamasını engeller.
func (s *JobStore) AlreadyScored(ctx context.Context, source, externalID, company, title, location, description string) (bool, error) {
	var exactExists bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM jobs
			WHERE source = $1 AND external_id = $2 AND match_score IS NOT NULL
		)
	`, truncateRunes(source, 50), truncateRunes(externalID, 255)).Scan(&exactExists)
	if err != nil {
		return false, err
	}
	if exactExists {
		return true, nil
	}

	targetCompany := normalizeCompanyName(company)
	targetDescription := normalizedDescription(description)
	if targetCompany == "" || strings.TrimSpace(title) == "" || targetDescription == "" {
		return false, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT company, COALESCE(location, ''), COALESCE(description, '')
		FROM jobs
		WHERE lower(title) = lower($1)
		  AND match_score IS NOT NULL
		  AND scraped_at > NOW() - INTERVAL '30 days'
	`, strings.TrimSpace(title))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var existingCompany, existingLoc, existingDescription string
		if err := rows.Scan(&existingCompany, &existingLoc, &existingDescription); err != nil {
			return false, fmt.Errorf("scanning already-scored candidate row: %w", err)
		}
		if isCrossSourceDuplicate(existingCompany, existingLoc, company, location) && normalizedDescription(existingDescription) == targetDescription {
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
