package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/filter"
)

// ErrMalformedAIOutput, AI sağlayıcısı tekrar denemeye rağmen geçerli/doğrulanabilir JSON
// üretemediğinde döner. Kalıcı/yarı-kalıcı parse hatasıdır — IsTransient(ErrMalformedAIOutput) == false.
var ErrMalformedAIOutput = errors.New("malformed AI output")

var (
	reFlexFloat  = regexp.MustCompile(`[-+]?\d+(?:\.\d+)?`)
	reThinkBlock = regexp.MustCompile(`(?is)<think>.*?</think>`)
)

// extractJSONObject, reasoning modellerinin (örn. qwen3) ürettiği <think>...</think>
// bloklarını temizledikten sonra metin içindeki JSON nesnesini çıkarır.
func extractJSONObject(raw string) (string, error) {
	cleaned := reThinkBlock.ReplaceAllString(raw, "")
	if idx := strings.LastIndex(strings.ToLower(cleaned), "</think>"); idx != -1 {
		cleaned = cleaned[idx+len("</think>"):]
	}
	cleaned = strings.TrimSpace(cleaned)

	start := strings.Index(cleaned, "{")
	end := strings.LastIndex(cleaned, "}")
	if start == -1 || end == -1 || end < start {
		return "", fmt.Errorf("no valid JSON object in response: %s", truncateUTF8(cleaned, 200))
	}
	return cleaned[start : end+1], nil
}

// parseFlexFloat, JSON içindeki sayısal (4.2) veya string ("4.2", "2.3/2.5", "4,2") puan değerlerini float64'e çevirir.
func parseFlexFloat(raw json.RawMessage) (float64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, nil
	}

	var num float64
	if err := json.Unmarshal(raw, &num); err == nil {
		return num, nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if idx := strings.Index(s, "/"); idx != -1 {
		s = strings.TrimSpace(s[:idx])
	}
	s = strings.ReplaceAll(s, ",", ".")
	if m := reFlexFloat.FindString(s); m != "" {
		return strconv.ParseFloat(m, 64)
	}
	return strconv.ParseFloat(s, 64)
}

// ScoreBreakdown, AI eşleşme puanının nesnel alt bileşenlerini tutar.
type ScoreBreakdown struct {
	TechFit      float64 `json:"tech_fit"`
	SeniorityFit float64 `json:"seniority_fit"`
	DomainFit    float64 `json:"domain_fit"`
	LocationFit  float64 `json:"location_fit"`
}

func (b *ScoreBreakdown) UnmarshalJSON(data []byte) error {
	var raw struct {
		TechFit      json.RawMessage `json:"tech_fit"`
		SeniorityFit json.RawMessage `json:"seniority_fit"`
		DomainFit    json.RawMessage `json:"domain_fit"`
		LocationFit  json.RawMessage `json:"location_fit"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var err error
	if b.TechFit, err = parseFlexFloat(raw.TechFit); err != nil {
		return fmt.Errorf("tech_fit: %w", err)
	}
	if b.SeniorityFit, err = parseFlexFloat(raw.SeniorityFit); err != nil {
		return fmt.Errorf("seniority_fit: %w", err)
	}
	if b.DomainFit, err = parseFlexFloat(raw.DomainFit); err != nil {
		return fmt.Errorf("domain_fit: %w", err)
	}
	if b.LocationFit, err = parseFlexFloat(raw.LocationFit); err != nil {
		return fmt.Errorf("location_fit: %w", err)
	}
	return nil
}

// ScoreResult, AI'ın bir ilan için ürettiği yapılandırılmış analiz sonucu.
type ScoreResult struct {
	MatchScore     float64         `json:"match_score"`
	RoleFamily     string          `json:"role_family"`
	SkillOverlap   []string        `json:"skill_overlap"`
	MissingSkills  []string        `json:"missing_skills"`
	RedFlags       []string        `json:"red_flags"`
	ScoreBreakdown *ScoreBreakdown `json:"score_breakdown,omitempty"`
	Action         string          `json:"action"`
	Reasoning      string          `json:"reasoning"`
}

func (r *ScoreResult) UnmarshalJSON(data []byte) error {
	var raw struct {
		MatchScore     json.RawMessage `json:"match_score"`
		RoleFamily     string          `json:"role_family"`
		SkillOverlap   []string        `json:"skill_overlap"`
		MissingSkills  []string        `json:"missing_skills"`
		RedFlags       []string        `json:"red_flags"`
		ScoreBreakdown *ScoreBreakdown `json:"score_breakdown,omitempty"`
		Action         string          `json:"action"`
		Reasoning      string          `json:"reasoning"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	ms, err := parseFlexFloat(raw.MatchScore)
	if err != nil {
		return fmt.Errorf("match_score: %w", err)
	}
	r.MatchScore = ms
	r.RoleFamily = raw.RoleFamily
	r.SkillOverlap = raw.SkillOverlap
	r.MissingSkills = raw.MissingSkills
	r.RedFlags = raw.RedFlags
	r.ScoreBreakdown = raw.ScoreBreakdown
	r.Action = raw.Action
	r.Reasoning = raw.Reasoning
	return nil
}

// GeminiAnalyzer, Google Gemini ve Groq API havuzu üzerinden kesintisiz (failover destekli) iş ilanı analizi yapar.
type GeminiAnalyzer struct {
	client  *LLMClient
	builder *PromptBuilder
	maxTok  int
}

func NewGeminiAnalyzer(cfg *config.GeminiConfig, candidate *config.CandidateConfig) *GeminiAnalyzer {
	var cfgModel string
	rpm := 30
	maxTok := 1000
	if cfg != nil {
		cfgModel = cfg.Model
		if cfg.RateLimitRPM > 0 {
			rpm = cfg.RateLimitRPM
		}
		if cfg.MaxTokens > 0 {
			maxTok = cfg.MaxTokens
		}
	}

	client := NewLLMClient(cfgModel, 35*time.Second, rpm)
	if client.EndpointsCount() == 0 {
		slog.Warn("ai analyzer: ne GEMINI_API_KEY ne de GROQ_API_KEY ortamda bulunamadı!")
	} else {
		slog.Info("ai analyzer failover havuzu aktif",
			"toplam_istasyon", client.EndpointsCount(),
			"zincir", strings.Join(client.EndpointLabels(), " -> "),
			"rpm", rpm,
		)
	}

	return &GeminiAnalyzer{
		client:  client,
		builder: NewPromptBuilder(candidate),
		maxTok:  maxTok,
	}
}

// SetFeedback, kullanıcının Kanban kararlarından üretilen geri bildirim özetini PromptBuilder'a iletir.
func (g *GeminiAnalyzer) SetFeedback(feedback string) {
	if g != nil && g.builder != nil {
		g.builder.SetFeedback(feedback)
	}
}

// Analyze, bir iş ilanını AI ile analiz eder.
// Aktif anahtar 429 (Rate Limit) veya 503 döndüğünde imleci (cursor) kalıcı olarak sıradaki sağlam anahtara kaydırır.
// Yanıt bozuk JSON ise sıradaki LLM istasyonunda tekrar dener; yine başarısız olursa ErrMalformedAIOutput (kalıcı parse hatası) döner.
func (g *GeminiAnalyzer) Analyze(
	ctx context.Context,
	title, company, location, description string,
) (*ScoreResult, error) {
	prompt := g.builder.Build(title, company, location, description)
	result, err := generateWithParseRetry(ctx, g.client, prompt, g.maxTok, 0.10, "ai analyzer", parseResult)
	if err == nil {
		ApplyEligibility(result, title, description)
	}
	return result, err
}

func generateWithParseRetry[T any](
	ctx context.Context,
	client *LLMClient,
	prompt string,
	maxTokens int,
	temperature float64,
	opLabel string,
	parseFn func(string) (*T, error),
) (*T, error) {
	n := client.EndpointsCount()
	if n == 0 {
		return nil, fmt.Errorf("no AI API keys configured (set GEMINI_API_KEY or GROQ_API_KEY in .env)")
	}

	maxAttempts := min(n, 2)
	var lastParseErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		rawText, err := client.Generate(ctx, prompt, maxTokens, temperature)
		if err != nil {
			return nil, err
		}

		res, err := parseFn(rawText)
		if err == nil {
			return res, nil
		}
		lastParseErr = err
		client.cursor.Add(1)
		if attempt+1 < maxAttempts {
			slog.Warn(opLabel+": bozuk JSON yanıtı alındı, sıradaki istasyonda tekrar deneniyor",
				"attempt", attempt+1,
				"error", err,
			)
		}
	}

	return nil, fmt.Errorf("%w: %v", ErrMalformedAIOutput, lastParseErr)
}

func parseResult(text string) (*ScoreResult, error) {
	jsonStr, err := extractJSONObject(text)
	if err != nil {
		return nil, err
	}

	var result ScoreResult
	if err := json.Unmarshal([]byte(jsonStr), &result); err != nil {
		return nil, fmt.Errorf("parsing score JSON: %w", err)
	}

	rawMatchOutOfRange := result.MatchScore < 0 || result.MatchScore > 10
	if result.MatchScore < 0 {
		result.MatchScore = 0
	}
	if result.MatchScore > 10 {
		result.MatchScore = 10
	}

	langBarrier := hasLanguageBarrier(result.RedFlags, result.MissingSkills)
	stackMismatch := hasPrimaryStackMismatch(result.RedFlags, result.MissingSkills, result.Reasoning)

	if b := result.ScoreBreakdown; b != nil {
		b.TechFit = clampFloat(b.TechFit, 0, 5.0)
		b.SeniorityFit = clampFloat(b.SeniorityFit, 0, 2.5)
		b.DomainFit = clampFloat(b.DomainFit, 0, 1.5)
		b.LocationFit = clampFloat(b.LocationFit, 0, 1.0)

		if langBarrier {
			b.LocationFit = 0.0
		}

		techFitCapped := false
		if !langBarrier && stackMismatch && b.TechFit > 2.6 {
			b.TechFit = 2.6
			techFitCapped = true
		}

		// Alt bileşenlerden herhangi biri doluysa toplam ile match_score arasındaki tutarsızlığı kontrol et.
		if !rawMatchOutOfRange && (b.TechFit > 0 || b.SeniorityFit > 0 || b.DomainFit > 0 || b.LocationFit > 0) {
			breakdownSum := b.TechFit + b.SeniorityFit + b.DomainFit + b.LocationFit
			breakdownSum = clampFloat(math.Round(breakdownSum*10)/10, 0.0, 10.0)
			diff := math.Abs(breakdownSum - result.MatchScore)
			bonusDelta := math.Round((result.MatchScore-breakdownSum)*100) / 100
			validBonus := !langBarrier && !stackMismatch && !techFitCapped &&
				b.LocationFit > 0.5 && b.SeniorityFit >= 1.7 && b.TechFit >= 3.0 &&
				bonusDelta > 0 && bonusDelta <= 0.9

			if diff > 0.5 && !techFitCapped && !langBarrier && !validBonus {
				slog.Warn("ai score_breakdown ile match_score arasında tutarsızlık tespit edildi, breakdown toplamı esas alınıyor",
					"breakdown_sum", breakdownSum,
					"original_match_score", result.MatchScore,
					"diff", diff,
				)
			}

			if langBarrier || b.LocationFit <= 0.1 {
				if result.MatchScore > 3.5 {
					result.MatchScore = 3.5
				}
				result.Action = "skip"
			} else if techFitCapped {
				result.MatchScore = breakdownSum
				result.Action = deriveActionFromScore(result.MatchScore)
			} else if result.MatchScore < 5.0 || result.Action == "skip" {
				if breakdownSum < result.MatchScore && diff > 0.15 {
					result.MatchScore = breakdownSum
				}
				if result.MatchScore < 5.0 {
					result.Action = "skip"
				}
			} else if diff > 0.15 {
				explicitHardCap := result.MatchScore <= 6.5 && strings.Contains(strings.ToLower(result.Reasoning), "hard cap")
				if validBonus {
					result.MatchScore = clampFloat(result.MatchScore, 0.0, 10.0)
					result.Action = deriveActionFromScore(result.MatchScore)
				} else if !explicitHardCap {
					result.MatchScore = breakdownSum
					result.Action = deriveActionFromScore(result.MatchScore)
				}
			}
		} else if langBarrier {
			if result.MatchScore > 3.5 {
				result.MatchScore = 3.5
			}
			result.Action = "skip"
		}

	} else if langBarrier {
		if result.MatchScore > 3.5 {
			result.MatchScore = 3.5
		}
		result.Action = "skip"
	}

	ApplyEligibility(&result, "", "")
	return &result, nil
}

var (
	seniorTitle      = regexp.MustCompile(`(?i)\b(?:senior|sr|principal|staff (?:engineer|software|platform|backend|data|site reliability)|director|team lead|tech lead|head of|kıdemli|lider yazılım|engineering lead|lead (?:software|cloud|platform|data|backend|engineer|developer))\b`)
	workPermitReview = regexp.MustCompile(`(?i)\b(?:no (?:visa |work permit )?sponsorship|(?:cannot|can't|unable to|do not|will not|won't) (?:provide |offer )?sponsor|sponsorship (?:is )?(?:not (?:available|offered|provided|possible|stated|explicitly)|unavailable|unclear|unknown|unconfirmed)|must (?:already )?(?:be authori[sz]ed|have (?:the )?(?:legal )?right to work|hold [^.\n]{0,28}permit)|(?:right to work|work authori[sz]ation|work permit|citizenship) [^.!?\n]{0,30}required|çalışma izni (?:şart|zorunlu)|vize sponsorluğu (?:yok|verilme))`)
)

// ApplyEligibility, mevcut kayıtlar ve yeni LLM çıktılarında aynı sınırları uygular.
// Başvuru hakkı bilinmiyorsa doğru karar incelemedir. Puan hiçbir zaman yükseltilmez.
func ApplyEligibility(r *ScoreResult, title, description string) {
	if r == nil {
		return
	}
	capScore := func(limit float64, reason string) {
		r.MatchScore = math.Min(limit, r.MatchScore)
		for _, flag := range r.RedFlags {
			if flag == reason {
				return
			}
		}
		r.RedFlags = append([]string{reason}, r.RedFlags...)
	}
	flags := strings.Join(r.RedFlags, "\n")
	years := filter.RequiredYears(title + "\n" + description)
	switch {
	case seniorTitle.MatchString(title):
		capScore(3.5, "Başlık kıdemli veya lider seviye.")
	case years >= 4:
		capScore(3.5, fmt.Sprintf("Asgari deneyim %d yıl. Hedef 0–2 yıl.", years))
	case filter.RequiresLanguage(description) || hasLanguageBarrier(r.RedFlags, r.MissingSkills):
		capScore(3.5, "Zorunlu dil koşulu profille uyuşmuyor.")
	case r.ScoreBreakdown != nil && r.ScoreBreakdown.LocationFit <= 0.1:
		capScore(3.5, "Konum veya çalışma hakkı uyumsuz.")
	case years == 3:
		capScore(6.5, "3 yıl deneyim isteniyor. Kıdem şartını kontrol et.")
	case workPermitReview.MatchString(description) || workPermitReview.MatchString(flags):
		capScore(6.8, "Çalışma hakkı veya sponsorluk koşulunu doğrula.")
	case r.ScoreBreakdown != nil && r.ScoreBreakdown.SeniorityFit < 1.7 && r.MatchScore >= 7:
		capScore(6.8, "Yeni mezun uygunluğu belirsiz.")
	case strings.EqualFold(r.Action, "skip") && r.MatchScore >= 7:
		capScore(6.8, "Modelin eleme gerekçesi ile puanı çelişiyor.")
	}
	r.Action = deriveActionFromScore(r.MatchScore)
}

func deriveActionFromScore(score float64) string {
	if score >= 7.0 {
		return "apply"
	}
	if score >= 5.0 {
		return "watch"
	}
	return "skip"
}

func containsAny(s string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// hasLanguageBarrier, zorunlu Almanca/Felemenkçe/Fransızca vb. dil bariyeri olup olmadığını kontrol eder.
// "preferred", "asset", "plus", "nice to have" içeren istisnaları elemez.
func hasLanguageBarrier(redFlags, missingSkills []string) bool {
	softExceptions := []string{"preferred", "asset", "plus", "nice to have", "nice-to-have", "optional", "not required", "not mandatory", "no french required", "no dutch required", "no german required"}
	reqWords := []string{"mandatory", "required", "requires", "fluency", "fluent", "native", "c1", "c2", "b2", "must speak", "must be fluent"}
	langWords := []string{"german", "dutch", "french", "spanish", "italian", "polish", "danish"}
	directMissingPhrases := []string{
		"native-level german",
		"german language fluency",
		"dutch language skills",
		"french language",
		"dutch fluency",
		"german fluency",
	}

	for _, item := range redFlags {
		lower := strings.ToLower(item)
		if containsAny(lower, softExceptions) {
			continue
		}
		if (containsAny(lower, reqWords) && containsAny(lower, langWords)) || containsAny(lower, directMissingPhrases) {
			return true
		}
	}

	for _, item := range missingSkills {
		lower := strings.ToLower(item)
		if containsAny(lower, softExceptions) {
			continue
		}
		if (containsAny(lower, reqWords) && containsAny(lower, langWords)) || containsAny(lower, directMissingPhrases) {
			return true
		}
	}

	return false
}

// hasPrimaryStackMismatch, ilanın ana stack'inin adayın sahip olmadığı birincil dillerden/yığınlardan
// (C#/.NET, PHP, Ruby, Flutter/Dart, Swift/iOS, Kotlin/Android) biri olup olmadığını kontrol eder.
// "nice to have", "optional", "preferred", "plus", "asset" gibi yan ifadeler false-positive tetiklemez.
func hasPrimaryStackMismatch(redFlags, missingSkills []string, extraContext ...string) bool {
	softExceptions := []string{"preferred", "asset", "plus", "nice to have", "nice-to-have", "optional", "bonus"}
	primarySignals := []string{
		"primary", "main stack", "core stack", "wrong stack", "stack mismatch", "tech stack",
		"requires", "required", "mandatory", "must have", "developer", "engineer", "role",
		"backend", "mobile",
	}
	pairedPhrases := []string{
		"c#/.net", "php/laravel", "php/symfony", "ruby on rails",
		"flutter/dart", "swift/ios", "kotlin/android",
	}
	mismatchStacks := []string{
		"c#", ".net", "asp.net", "php", "laravel", "symfony",
		"ruby", "rails", "ruby on rails", "flutter", "dart",
		"swift", "ios", "kotlin", "android",
	}

	hasStackToken := func(s string) bool {
		for _, st := range mismatchStacks {
			if containsTechToken(s, st) {
				return true
			}
		}
		return false
	}

	for _, item := range redFlags {
		lower := strings.ToLower(strings.TrimSpace(item))
		if lower == "" || containsAny(lower, softExceptions) {
			continue
		}
		if strings.Contains(lower, "requires c#") ||
			strings.Contains(lower, "c#/.net stack") ||
			strings.Contains(lower, ".net stack") ||
			containsAny(lower, pairedPhrases) {
			return true
		}
		if hasStackToken(lower) && (containsAny(lower, primarySignals) || containsTechToken(lower, "stack")) {
			return true
		}
	}

	var hasCSharp, hasDotNet bool
	var hasPHP, hasPHPFw bool
	var hasRuby, hasRails bool
	var hasFlutter, hasDart bool
	var hasSwift, hasIOS bool
	var hasKotlin, hasAndroid bool

	for _, item := range missingSkills {
		lower := strings.ToLower(strings.TrimSpace(item))
		if lower == "" || containsAny(lower, softExceptions) {
			continue
		}
		if containsAny(lower, pairedPhrases) {
			return true
		}
		if hasStackToken(lower) && (containsAny(lower, primarySignals) || containsTechToken(lower, "stack")) {
			return true
		}

		if strings.Contains(lower, "c#") {
			hasCSharp = true
		}
		if strings.Contains(lower, ".net") {
			hasDotNet = true
		}
		if containsTechToken(lower, "php") {
			hasPHP = true
		}
		if containsTechToken(lower, "laravel") || containsTechToken(lower, "symfony") {
			hasPHPFw = true
		}
		if containsTechToken(lower, "ruby") {
			hasRuby = true
		}
		if containsTechToken(lower, "rails") || strings.Contains(lower, "ruby on rails") {
			hasRails = true
		}
		if containsTechToken(lower, "flutter") {
			hasFlutter = true
		}
		if containsTechToken(lower, "dart") {
			hasDart = true
		}
		if containsTechToken(lower, "swift") {
			hasSwift = true
		}
		if containsTechToken(lower, "ios") {
			hasIOS = true
		}
		if containsTechToken(lower, "kotlin") {
			hasKotlin = true
		}
		if containsTechToken(lower, "android") {
			hasAndroid = true
		}
	}

	if (hasCSharp && hasDotNet) ||
		(hasPHP && hasPHPFw) ||
		(hasRuby && hasRails) ||
		hasFlutter || (hasFlutter && hasDart) ||
		(hasSwift && hasIOS) ||
		(hasKotlin && hasAndroid) {
		return true
	}

	if len(extraContext) > 0 {
		ctxLower := strings.ToLower(strings.Join(extraContext, " "))
		if !containsAny(ctxLower, softExceptions) && containsAny(ctxLower, primarySignals) {
			singleChecks := []struct {
				flagged bool
				token   string
			}{
				{hasCSharp || hasDotNet, "c#"},
				{hasDotNet, ".net"},
				{hasPHP, "php"},
				{hasRuby, "ruby"},
				{hasSwift, "swift"},
				{hasKotlin, "kotlin"},
			}
			for _, sc := range singleChecks {
				if sc.flagged && containsTechToken(ctxLower, sc.token) {
					return true
				}
			}
		}
	}

	return false
}

func parseScoreResponse(text string) (*ScoreResult, error) {
	return parseResult(text)
}

func clampFloat(v, minVal, maxVal float64) float64 {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
