package filter

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ulasdursun/job-hunter/internal/config"
)

// FilterResult, cheap filter kararını ve gerekçesini tutar.
type FilterResult struct {
	Rejected bool
	Reason   string
}

// CheapFilter, AI'ya gitmeden önce açıkça uygunsuz ilanları eler.
// Tasarım prensibi: Yanlış negatif (iyi ilanı elemek) her zaman
// yanlış pozitiften (kötü ilanı geçirmek) daha kötüdür.
// Şüpheli ilanlar AI'ya gider — bu filter sadece %100 uygunsuzları keser.
type CheapFilter struct {
	blacklist []string // config'den gelir, küçük harfe normalize edilmiş
}

var defaultBlacklistKeywords = []string{
	"offre de stage", "stagiaire", "stagiair", "stajyeri", "stajı", "team leader", "müdür", "müdürü", "yöneticisi", "ürün yöneticisi",
	"product manager", "project manager", "scrum master", "account management",
	"customer success", "fincrime", "financial crime", "risk analyst", "operational risk",
	"credit risk", "deal intelligence", "cost analyst", "strategic finance",
	"investor relations", "workday", "field engineer", "dijital pazarlama", "architect",
	// Mobile
	"ios developer", "android developer", "ios engineer", "android engineer",
	"flutter", "react native", "mobile developer", "mobile engineer",
	// Non-SWE / Hardware / EE / RF / Aerospace-donanım
	"electrical engineer", "electronic warfare", "propulsion engineer", "pic layout",
	"pcb", "rf engineer", "firmware", "rtos", "fpga", "verilog", "vhdl", "asic",
	"mechanical engineer", "hardware engineer",
	// Low-fit / CMS / ERP / Manual QA / Speech tester / Sales-BDR (containsWord tam kelime sınırı kontrolü yapar; "asap" etkilenmez)
	"shopify", "wordpress", "drupal", "magento", "salesforce", "servicenow", "abap", "sap",
	"manual qa", "qa analyst", "manual test", "quality assurance", "speech tester",
	"business development representative", "sales development representative", "business development", "bdr", "sdr", "sales",
}

// normalizeLower, Türkçe büyük "İ" (U+0130) karakterini ve NFD "i\u0307" dizisini
// lowercasing öncesi temiz ASCII "i" olarak normalize eder (örn. "İŞ ZEKASI UZMANI").
func normalizeLower(s string) string {
	s = strings.ReplaceAll(s, "İ", "i")
	s = strings.ToLower(s)
	return strings.ReplaceAll(s, "i\u0307", "i")
}

// NewCheapFilter, config'deki blacklist_keywords listesinden ve yerleşik kurumsal/kıdem redlerinden filter oluşturur.
func NewCheapFilter(cfg *config.CandidateConfig) *CheapFilter {
	var userKeywords []string
	if cfg != nil {
		userKeywords = cfg.BlacklistKeywords
	}
	seen := make(map[string]struct{}, len(userKeywords)+len(defaultBlacklistKeywords))
	blacklist := make([]string, 0, len(userKeywords)+len(defaultBlacklistKeywords))
	for _, kw := range userKeywords {
		k := normalizeLower(strings.TrimSpace(kw))
		if k != "" {
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				blacklist = append(blacklist, k)
			}
		}
	}
	for _, kw := range defaultBlacklistKeywords {
		k := normalizeLower(kw)
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			blacklist = append(blacklist, k)
		}
	}
	return &CheapFilter{blacklist: blacklist}
}

var techTitleKeywords = []string{
	"developer", "engineer", "software", "backend", "frontend", "fullstack", "full-stack", "full stack",
	"programmer", "geliştirici", "mühendis", "yazılım", "bilişim",
	"devops", "devsecops", "cloud", "platform", "sre", "site reliability",
	"infrastructure", "sysadmin", "systems",
	"data", "data analyst", "analytics", "analytics engineer", "business intelligence",
	"bi analyst", "bi developer", "bi specialist", "bi engineer",
	"technical analyst", "systems analyst", "security analyst", "soc analyst", "database", "dba",
	"golang", "python", "java", "rust", "c++", "sql",
	"cns", "avionics", "atm", "asterix", "surveillance",
	"genç yetenek", "mt programı", "management trainee", "uzman yardımcısı",
	"security", "cybersecurity", "siber güvenlik",
	// ML / Data / AI ve geniş teknoloji/çözüm rolleri (yazılım mühendisi geniş yelpazede başvurabilir)
	"scientist", "machine learning", "ml", "mlops", "ai",
	"artificial intelligence", "veri", "veri analisti", "veri bilimci",
	"iş zekası", "iş zekâsı", "iş zekasi", "iş zekâsi",
	"sistem analisti", "yapay zeka",
	"solutions engineer", "solution engineer", "support engineer", "forward deployed", "integration", "automation", "sdet",
}

// entrySignals, ilanın giriş seviyesi (new grad / junior / 0-2 yıl) olduğunu gösteren ifadelerdir.
// Başlıkta veya açıklamanın ilk bölümünde bu sinyal varsa ve ilan bariz kara listede değilse,
// yumuşak filtre (soft pass) devreye girer ve ilanı AI değerlendirmesine geçirir.
var entrySignals = []string{
	"graduate", "graduates", "new grad", "entry level", "entry-level", "junior", "juniors", "jr",
	"trainee", "traineeship", "associate", "starter", "v.i.e", "vie", "young potential",
	"yeni mezun", "genç yetenek", "mt programı", "management trainee", "uzman yardımcısı",
	"0-2 years", "0-1 years", "0-2 yıl", "0-1 yıl", "1-2 years", "1-3 years", "early career", "young graduate",
}

// techDescTerms, açıklamanın gerçekten yazılım/veri işi olduğunu kanıtlayan somut araç/teknoloji terimleridir.
var techDescTerms = []string{
	"python", "java", "golang", "sql", "backend", "software", "api", "rest", "docker", "kubernetes",
	"machine learning", "aws", "linux", "git", "yazılım", "database", "postgresql", "redis", "mongodb",
	"c++", "rust", "microservices", "pipeline", "etl", "pandas", "spark", "power bi", "tableau",
	"computer science", "software engineering", "bilgisayar mühendisliği", "yazılım mühendisliği",
}

var remoteIndicators = []string{
	"remote", "home based", "home-based", "anywhere",
}

var nonTargetRemoteRegions = []string{
	"ksa", "saudi", "uae", "dubai", "us only", "us", "usa", "united states", "americas",
	"namer", "north america", "canada", "latam", "latin america", "apac", "india", "brazil",
	"mexico", "argentina", "colombia", "chile", "australia", "new zealand", "japan", "korea",
	"singapore", "philippines", "taiwan", "china", "hong kong", "south africa", "indonesia",
	"vietnam", "nigeria", "egypt", "san francisco", "new york", "seattle", "austin", "boston",
	"chicago", "california", "texas", "toronto", "vancouver", "sydney", "melbourne", "tokyo",
	"bengaluru", "bangalore", "mumbai",
}

var targetRemoteRegions = []string{
	"emea", "europe", "eu", "european union", "belgium", "belgique", "belgië", "belgie",
	"brussels", "bruxelles", "brüksel", "leuven", "antwerp", "antwerpen", "ghent", "gent",
	"zaventem", "liège", "liege", "mechelen", "louvain-la-neuve",
	"netherlands", "amsterdam", "rotterdam", "eindhoven", "utrecht", "the hague", "maastricht",
	"germany", "deutschland", "berlin", "munich", "münchen", "frankfurt", "hamburg",
	"uk", "united kingdom", "london",
	"france", "paris",
	"spain", "madrid", "barcelona",
	"switzerland", "zurich", "zürich", "geneva", "genève",
	"turkey", "türkiye", "istanbul", "i\u0307stanbul", "ankara", "izmir", "i\u0307zmir",
	"ireland", "dublin", "cork",
	"denmark", "danimarka", "copenhagen", "københavn", "kobenhavn", "aarhus", "odense",
	"luxembourg", "austria", "vienna", "wien",
	"poland", "warsaw", "portugal", "lisbon",
	"italy", "milan", "rome", "sweden", "stockholm",
	"finland", "helsinki", "norway", "estonia", "tallinn",
	"romania", "bucharest", "cluj", "czech", "prague",
	"hungary", "bulgaria", "greece",
}

var nonTargetOnSiteRegions = []string{
	"united states", "usa", "u.s.a.", "u.s.", "us only", "us", "north america", "namer",
	"canada", "toronto", "vancouver", "montreal", "ottawa", "calgary",
	"san francisco", "new york", "nyc", "austin", "seattle", "boston", "chicago",
	"houston", "raleigh", "dallas", "denver", "atlanta", "miami", "los angeles",
	"san diego", "san jose", "california", "texas", "massachusetts", "washington",
	"illinois", "new jersey", "ohio",
	"ksa", "saudi", "uae", "dubai", "latam", "latin america", "apac",
	"india", "bengaluru", "bangalore", "mumbai", "hyderabad",
	"brazil", "mexico", "argentina", "colombia", "chile",
	"australia", "sydney", "melbourne", "new zealand",
	"japan", "tokyo", "korea", "singapore", "philippines", "taiwan", "china", "hong kong",
	"south africa", "indonesia", "vietnam", "nigeria", "egypt",
}

// reUSStateSuffix: yalnızca virgül sonrası ABD eyalet kısaltmalarını yakalar.
// DE (Almanya/Delaware çakışması) bilinçli olarak hariç tutulur (örn. "Wilmington, DE" korunur).
var reUSStateSuffix = regexp.MustCompile(`,\s*(?:ca|tx|ny|wa|ma|il|nj|oh)(?:\s*(?:,|$|\d|-|\(|\)|/))`)

// CheckLocation, lokasyon metninin hedef dışı bir ülke/bölgeye kilitli remote veya
// açıkça ABD/Kanada/APAC odaklı non-remote ilan olup olmadığını denetler.
// Geçerli ise (true, ""), hedef dışı remote bölge ise (false, "hedef dışı remote bölge: " + location),
// hedef dışı on-site/hybrid bölge ise (false, "hedef dışı lokasyon: " + location) döner.
func (f *CheapFilter) CheckLocation(location string) (bool, string) {
	locTrimmed := strings.TrimSpace(location)
	if locTrimmed == "" {
		return true, ""
	}
	locLower := normalizeLower(locTrimmed)

	hasTarget := false
	for _, target := range targetRemoteRegions {
		if containsWord(locLower, target) {
			hasTarget = true
			break
		}
	}

	isRemote := false
	for _, kw := range remoteIndicators {
		if containsWord(locLower, kw) {
			isRemote = true
			break
		}
	}
	if isRemote {
		hasNonTarget := false
		for _, region := range nonTargetRemoteRegions {
			if containsWord(locLower, region) {
				hasNonTarget = true
				break
			}
		}
		if !hasNonTarget || hasTarget {
			return true, ""
		}
		return false, "hedef dışı remote bölge: " + location
	}

	// Non-remote lokasyonlar: Avrupa/Türkiye/Brüksel sinyali yoksa açık ABD/Kanada/APAC konumlarını ele.
	if hasTarget {
		return true, ""
	}
	if reUSStateSuffix.MatchString(locLower) {
		return false, "hedef dışı lokasyon: " + location
	}
	for _, region := range nonTargetOnSiteRegions {
		if containsWord(locLower, region) {
			return false, "hedef dışı lokasyon: " + location
		}
	}
	return true, ""
}

// Check, ilanı dört katmanda filtreler:
//
//  1. Şirket adı geçerli mi?
//  2. Pozisyon bir teknoloji/yazılım/mühendislik rolü mü?
//  3. Title'da blacklist keyword var mı? (EUROCONTROL stajları hariç)
//  4. Description'da yanlış stack veya aşırı deneyim var mı?
func (f *CheapFilter) Check(title, company, description string, source ...string) FilterResult {
	sourceName := ""
	if len(source) > 0 {
		sourceName = strings.ToLower(strings.TrimSpace(source[0]))
	}

	// ── Katman 1: Şirket geçerlilik ──────────────────────────────────────────
	companyLower := normalizeLower(strings.TrimSpace(company))
	if companyLower == "" || companyLower == "nan" {
		return FilterResult{Rejected: true, Reason: "empty_company"}
	}

	// ── Katman 1b: Hedef dışı remote bölge kısıtı ───────────────────────────
	for _, arg := range source {
		if ok, reason := f.CheckLocation(arg); !ok {
			return FilterResult{Rejected: true, Reason: reason}
		}
	}
	if ok, reason := f.CheckLocation(title); !ok {
		return FilterResult{Rejected: true, Reason: reason}
	}

	// ── Katman 2: Pozitif Teknoloji/Analitik Uygunluğu + Yumuşak 0-2 Yıl Kapısı ──
	// Tıbbi, idari, satış veya tesisat gibi alakasız rolleri AI'ya göndermeden kes.
	// Ancak başlıkta VEYA açıklamada 0-2 yıl / new grad / junior sinyali varsa ve açıklamada
	// en az 1 teknik/yazılım/veri sinyali geçiyorsa yumuşak filtre ile geçir (AI değerlendirsin).
	titleLower := normalizeLower(title)
	// Şirket tanıtım metinleri 500-1000 karakter sürebildiği için tarama derinliği
	// 2500 byte ile genişletildi; çok baytlı (Türkçe/Almanca/Fransızca) karakteri ortadan kesme.
	checkLen := min(len(description), 2500)
	for checkLen > 0 && checkLen < len(description) && !utf8.RuneStart(description[checkLen]) {
		checkLen--
	}
	descPreview := normalizeLower(description[:checkLen])
	if sourceName != "eurocontrol" && !hasAnyTechKeyword(titleLower) {
		softEntryPass := (hasEntrySignal(titleLower) || hasEntrySignal(descPreview)) && countTechTerms(descPreview) >= 1
		if !softEntryPass {
			return FilterResult{Rejected: true, Reason: "non_tech_role"}
		}
	}

	// ── Katman 3: Title blacklist ─────────────────────────────────────────────
	// Config'deki blacklist_keywords title'da aranır.
	// EUROCONTROL resmi staj pozisyonları Kural 2 (staj reddi) istisnasıdır.
	for _, kw := range f.blacklist {
		if sourceName == "eurocontrol" && isInternshipKeyword(kw) {
			continue
		}
		if containsWord(titleLower, kw) {
			return FilterResult{Rejected: true, Reason: "title_blacklist:" + kw}
		}
	}

	// ── Katman 3: Description kontrolü ───────────────────────────────────────
	descLower := descPreview

	// Stack blacklist — title'da geçmeyip description'da primary requirement
	// olarak geçen yanlış teknoloji stack'leri.
	// Not: "c#" yerine "c# " ve "c#," kullanıyoruz — "C#" içeren Go veya
	// Rust tartışmalarını yanlışlıkla elemememek için.
	stackPatterns := []string{
		".net core",
		".net framework",
		"asp.net",
		"entity framework",
		"c# developer",
		"c# engineer",
		"expertise in c#",
		"proficiency in c#",
		"strong in c#",
		"ruby on rails",
		"laravel",
		"symfony",
		"django only",
	}
	for _, pattern := range stackPatterns {
		if i := strings.Index(descLower, pattern); i >= 0 && !reExperienceSoft.MatchString(extractSentenceWindow(descLower, i, i+len(pattern))) {
			return FilterResult{Rejected: true, Reason: "desc_stack:" + pattern}
		}
	}

	// ── Katman 4: Deterministik dil / kıdem kapıları (AI kotası koruma) ─────────
	// Tüm açıklama taranır (gereksinimler sıklıkla 2500. karakterden sonra gelir).
	fullLower := normalizeLower(description)

	if sourceName != "eurocontrol" {
		if p, ok := hasLanguageBarrier(fullLower); ok {
			return FilterResult{Rejected: true, Reason: "language_barrier:" + p}
		}
		if lang, ok := nonEnglishPosting(fullLower); ok {
			return FilterResult{Rejected: true, Reason: "non_english_posting:" + lang}
		}
	}

	// Junior başlığı açıkça zorunlu deneyim veya eğitim şartını kaldırmaz.
	if n := minYearsRequired(titleLower + "\n" + fullLower); n >= maxAllowedMinYears {
		return FilterResult{Rejected: true, Reason: "exp_req_years:" + strconv.Itoa(n)}
	}
	if educationBarrier(fullLower) {
		return FilterResult{Rejected: true, Reason: "education_barrier"}
	}

	return FilterResult{Rejected: false}
}

// containsWord, s metninde word kelimesinin/ifadesinin tam kelime sınırı ile geçip geçmediğini
// Unicode (Türkçe ve İngilizce) karakter uyumlu olarak denetler.
// Örneğin: "intern" arandığında "international" eşleşmez, ama "Software Engineer Intern" eşleşir.
func containsWord(s, word string) bool {
	if len(word) == 0 {
		return false
	}
	start := 0
	for {
		idx := strings.Index(s[start:], word)
		if idx == -1 {
			return false
		}
		actualIdx := start + idx
		endIdx := actualIdx + len(word)

		// Önceki karakter harf/rakam olmamalı
		beforeOk := true
		if actualIdx > 0 {
			r, _ := utf8.DecodeLastRuneInString(s[:actualIdx])
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				beforeOk = false
			}
		}

		// Sonraki karakter harf/rakam olmamalı
		afterOk := true
		if endIdx < len(s) {
			r, _ := utf8.DecodeRuneInString(s[endIdx:])
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				afterOk = false
			}
		}

		if beforeOk && afterOk {
			return true
		}

		start = actualIdx + 1
		if start >= len(s) {
			break
		}
	}
	return false
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func hasAnyTechKeyword(titleLower string) bool {
	for _, kw := range techTitleKeywords {
		if containsWord(titleLower, kw) {
			return true
		}
	}
	return false
}

func hasEntrySignal(titleLower string) bool {
	for _, kw := range entrySignals {
		if containsWord(titleLower, kw) {
			return true
		}
	}
	return false
}

func countTechTerms(descLower string) int {
	n := 0
	for _, kw := range techDescTerms {
		if containsWord(descLower, kw) {
			n++
		}
	}
	return n
}

func isInternshipKeyword(kw string) bool {
	switch strings.ToLower(kw) {
	case "intern", "internship", "stajyer", "stajyeri", "staj", "stajı", "working student", "werkstudent", "part-time intern", "long-term intern",
		"praktikum", "praktikant", "praktikantin", "stagiair", "stagiaire", "offre de stage":
		return true
	default:
		return false
	}
}
