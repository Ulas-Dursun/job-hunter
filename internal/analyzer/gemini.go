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
	reFlexFloat  = regexp.MustCompile(`^[-+]?\d+(?:\.\d+)?(?:\s*/\s*\d+(?:\.\d+)?)?$`)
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
		return "", errors.New("no valid JSON object in response")
	}
	return cleaned[start : end+1], nil
}

// parseFlexFloat, JSON içindeki sayısal (4.2) veya string ("4.2", "2.3/2.5", "4,2") puan değerlerini float64'e çevirir.
func parseFlexFloat(raw json.RawMessage) (float64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, errors.New("missing numeric score")
	}

	var num float64
	if err := json.Unmarshal(raw, &num); err == nil {
		return num, nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, err
	}
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", ".")
	if !reFlexFloat.MatchString(s) {
		return 0, errors.New("invalid numeric score")
	}
	value, _, _ := strings.Cut(s, "/")
	num, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0, errors.New("invalid numeric score")
	}
	return num, nil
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
	return generateWithParseRetry(ctx, g.client, prompt, g.maxTok, 0.10, "ai analyzer", func(raw string) (*ScoreResult, error) {
		return parseJobResult(raw, title, description)
	})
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
	return parseJobResult(text, "", "")
}

func parseJobResult(text, title, description string) (*ScoreResult, error) {
	jsonStr, err := extractJSONObject(text)
	if err != nil {
		return nil, err
	}

	var result ScoreResult
	if err := json.Unmarshal([]byte(jsonStr), &result); err != nil {
		return nil, fmt.Errorf("parsing score JSON: %w", err)
	}

	// Eksik bir model yanıtı geçerli puan veya bildirim üretmemeli.
	if result.ScoreBreakdown == nil || result.SkillOverlap == nil || result.MissingSkills == nil || result.RedFlags == nil || strings.TrimSpace(result.Reasoning) == "" {
		return nil, errors.New("incomplete score response")
	}
	switch result.RoleFamily {
	case "backend":
		result.RoleFamily = "primary" // Eski model etiketi.
	case "primary", "secondary":
	default:
		return nil, errors.New("invalid role family")
	}
	switch result.Action {
	case "apply", "watch", "skip":
	default:
		return nil, errors.New("invalid score action")
	}
	result.MatchScore = clampFloat(result.MatchScore, 0, 10)
	b := result.ScoreBreakdown
	b.TechFit = clampFloat(b.TechFit, 0, 5)
	b.SeniorityFit = clampFloat(b.SeniorityFit, 0, 2.5)
	b.DomainFit = clampFloat(b.DomainFit, 0, 1.5)
	b.LocationFit = clampFloat(b.LocationFit, 0, 1)
	if hasLanguageBarrier(result.RedFlags, result.MissingSkills) {
		b.LocationFit = 0
	}
	stackMismatch := hasPrimaryStackMismatch(result.RedFlags, result.MissingSkills, result.Reasoning)
	if stackMismatch {
		b.TechFit = math.Min(b.TechFit, 2.6)
	}

	// Bileşen toplamı modelin temkinli kararını başvuruya yükseltmemeli.
	// Sadece güçlü ve uyumlu profillerde sınırlı mimari/şirket bonusunu koru.
	sum := math.Round((b.TechFit+b.SeniorityFit+b.DomainFit+b.LocationFit)*10) / 10
	delta := math.Round((result.MatchScore-sum)*100) / 100
	bonus := !stackMismatch && b.LocationFit > 0.5 && b.SeniorityFit >= 1.7 && b.TechFit >= 3 && delta > 0 && delta <= 0.9
	if b.LocationFit > 0.1 && !bonus && math.Abs(delta) > 0.15 {
		if result.Action != "apply" || result.MatchScore < 7 {
			result.MatchScore = math.Min(result.MatchScore, sum)
		} else {
			result.MatchScore = sum
		}
	}
	ApplyEligibility(&result, title, description)
	return &result, nil
}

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
	state, reason := filter.EligibilityReview(title, description)
	switch {
	case state == "blocked":
		capScore(3.5, reason)
	case hasLanguageBarrier(r.RedFlags, r.MissingSkills):
		capScore(3.5, "Zorunlu dil koşulu profille uyuşmuyor.")
	// İzin şartı varsa düşük konum puanı tek başına kesin ret kanıtı değildir.
	// Benzer şekilde güçlü teknik eşleşmeli Avrupa teknoloji merkezi ilanlarında (örn. Barcelona/Paris)
	// açık bir non-EU/kısıtlayıcı lokasyon engeli yoksa 3.5 skip yerine incelemeye (watch) al.
	case r.ScoreBreakdown != nil && r.ScoreBreakdown.LocationFit <= 0.1 && !filter.PermitReview(flags) && !filter.PermitReview(description):
		if isLikelyEUHubWithoutHardBan(r, title, description, flags) {
			capScore(6.8, "Avrupa lokasyonu ve çalışma hakkı koşulunu doğrula.")
		} else {
			capScore(3.5, "Konum veya çalışma hakkı uyumsuz.")
		}
	case state == "review":
		capScore(6.5, reason)
	case filter.PermitReview(flags):
		capScore(6.8, "Çalışma hakkı veya sponsorluk koşulunu doğrula.")
	case r.ScoreBreakdown != nil && r.ScoreBreakdown.SeniorityFit < 1.7 && r.MatchScore >= 7:
		capScore(6.8, "Yeni mezun uygunluğu belirsiz.")
	case strings.EqualFold(r.Action, "watch") && r.MatchScore >= 7:
		capScore(6.8, "Model inceleme önerdi. Gerekçeyi doğrula.")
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

var (
	reExplicitLocDisqualifier = regexp.MustCompile(`(?i)\b(?:remote locked|locked to|outside (?:the )?(?:eu|europe)|not in europe|non[- ]eu|us only|u\.s\. only|usa only|united states|canada only|on[- ]site in (?:the )?(?:us|usa|canada|india|china|australia|apac|latam|ksa|japan|singapore|dubai|uae|brazil|mexico|korea)|tokyo|japan|singapore|dubai|uae|brazil|mexico|india|sydney|australia|seoul|south korea|china|hong kong|no (?:visa |work permit )?sponsorship|no relocation|must reside in|ksa|saudi|apac|latam)\b`)
	reEUHubSignal             = regexp.MustCompile(`(?i)\b(?:belgium|brussels|bruxelles|leuven|antwerp|netherlands|amsterdam|rotterdam|eindhoven|utrecht|germany|berlin|munich|frankfurt|hamburg|luxembourg|denmark|copenhagen|spain|barcelona|madrid|france|paris|lyon|ireland|dublin|sweden|stockholm|poland|warsaw|krakow|austria|vienna|switzerland|zurich|zürich|geneva|genève|united kingdom|london|edinburgh|portugal|lisbon|italy|milan|rome|finland|helsinki|norway|oslo|czech|prague|romania|bucharest|estonia|tallinn)\b`)
)

// isLikelyEUHubWithoutHardBan, LocationFit <= 0.1 olsa bile teknik eşleşmesi güçlü (tech_fit >= 3.5)
// ve açıkça AB-dışı/kısıtlayıcı olmayan Avrupa ilanlarının 3.5 skip'e düşmesini önler.
func isLikelyEUHubWithoutHardBan(r *ScoreResult, title, description, flags string) bool {
	if r == nil || r.ScoreBreakdown == nil || r.ScoreBreakdown.TechFit < 3.5 {
		return false
	}
	if reExplicitLocDisqualifier.MatchString(flags) || reExplicitLocDisqualifier.MatchString(description) || reExplicitLocDisqualifier.MatchString(r.Reasoning) {
		return false
	}
	// Yalnızca başlık ve ilan açıklamasındaki somut Avrupa şehir/ülke sinyaline bak;
	// r.Reasoning içindeki "not in Europe" gibi olumsuz cümlelerle yanlış kurtarma yapma.
	return reEUHubSignal.MatchString(title + " " + description)
}

// hasLanguageBarrier, zorunlu Almanca/Felemenkçe/Fransızca vb. dil bariyeri olup olmadığını kontrol eder.
// "preferred", "asset", "plus", "nice to have" içeren istisnaları elemez.
func hasLanguageBarrier(redFlags, missingSkills []string) bool {
	softExceptions := []string{"preferred", "desirable", "advantage", "bonus", "beneficial", "asset", "plus", "nice to have", "nice-to-have", "optional", "not required", "not mandatory", "not necessary", "no french required", "no dutch required", "no german required"}
	reqWords := []string{"mandatory", "required", "requires", "fluency", "fluent", "native", "c1", "c2", "b2", "must speak", "must be fluent"}
	langWords := []string{"german", "dutch", "french", "spanish", "italian", "polish", "danish"}
	directMissingPhrases := []string{
		"native-level german",
		"german language fluency",
		"dutch language skills",
		"fluent french",
		"french required",
		"french c1",
		"french b2",
		"mandatory french",
		"dutch fluency",
		"german fluency",
	}

	for _, group := range [][]string{redFlags, missingSkills} {
		for _, item := range group {
			lower := strings.ToLower(item)
			if filter.RequiresLanguage(lower) {
				return true
			}
			if containsAny(lower, softExceptions) {
				continue
			}
			if (containsAny(lower, reqWords) && containsAny(lower, langWords)) || containsAny(lower, directMissingPhrases) {
				return true
			}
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
