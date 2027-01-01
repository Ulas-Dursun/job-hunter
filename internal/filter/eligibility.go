package filter

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	seniorTitle      = regexp.MustCompile(`(?i)\b(?:senior|sr|principal|staff (?:engineer|software|platform|backend|data|site reliability)|director|team lead|tech lead|head of|kıdemli|lider yazılım|engineering lead|lead (?:software|cloud|platform|data|backend|engineer|developer))\b`)
	workPermitReview = regexp.MustCompile(`(?i)\b(?:without (?:the need for )?(?:visa |work permit |employer )?sponsorship|(?:eligible|authori[sz]ed) to work in |no (?:visa |work permit )?sponsorship|(?:cannot|can't|unable to|do not|will not|won't) (?:provide |offer )?sponsor|(?:sponsorship|work authori[sz]ation|right to work|work permit) (?:is )?(?:uncertain|not (?:available|offered|provided|possible|stated|explicitly)|unavailable|unclear|unknown|unconfirmed)|must (?:already )?(?:be authori[sz]ed|have (?:the )?(?:legal )?right to work|hold [^.\n]{0,28}permit)|(?:right to work|work authori[sz]ation|work permit|citizenship) (?:in [^.!?\n]{1,24} )?(?:is )?(?:strictly )?required|requires (?:the )?nationality|nationality of a [^.!?;\n]{1,40}member state|location[- ]based eligibility|çalışma izni (?:şart|zorunlu)|vize sponsorluğu (?:yok|verilme))`)
	startDatePattern = regexp.MustCompile(`(?i)\b(?:(?:target|expected|anticipated|earliest|intended|planned)\s+start(?:\s+date)?|start(?:ing)?\s+date|starting(?:\s+(?:in|on|from|as of))?|commencing(?:\s+(?:in|on|from))?|başlangıç\s+tarihi)\s*[:–-]?\s*(\d{4}-\d{2}-\d{2}|\d{4}-\d{2}|\d{1,2}[./-]\d{1,2}[./-]\d{4}|\d{1,2}[-\s]+(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)[-\s]+\d{4}|(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\s+\d{1,2},?\s+\d{4}|(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|jun(?:e)?|jul(?:y)?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\s+\d{4})\b`)
	reISODatePrefix  = regexp.MustCompile(`^\d{4}-\d{2}`)
)

// earliestStartDate, yapılandırıldığında (candidate.earliest_start_date) adayın tam zamanlı
// başlayabileceği en erken tarihtir; varsayılan olarak boş (devre dışı) bırakılır.
var (
	earliestStartMu   sync.RWMutex
	earliestStartDate time.Time
)

// SetEarliestStartDate, EligibilityReview tarafından kullanılacak en erken uygunluk tarihini günceller.
func SetEarliestStartDate(t time.Time) {
	earliestStartMu.Lock()
	earliestStartDate = t
	earliestStartMu.Unlock()
}

func getEarliestStartDate() time.Time {
	earliestStartMu.RLock()
	d := earliestStartDate
	earliestStartMu.RUnlock()
	return d
}

// EarliestStartDateMismatch, ilan metnindeki açık başlangıç tarihi earliest tarihinden önceyse
// (ISO YYYY-MM-DD, true) döndürür. Eski tarihsel referansları (earliest'tan 1 yıldan fazla önce) yok sayar.
func EarliestStartDateMismatch(description string, earliest time.Time) (string, bool) {
	if earliest.IsZero() || strings.TrimSpace(description) == "" {
		return "", false
	}
	text := strings.Join(strings.Fields(strings.NewReplacer("\\.", ".", "\\-", "-", "*", "").Replace(description)), " ")
	earliestDay := time.Date(earliest.Year(), earliest.Month(), earliest.Day(), 0, 0, 0, 0, time.UTC)
	minYear := earliestDay.Year() - 1

	layouts := []string{
		"2006-01-02",
		"2006-01",
		"2 January 2006",
		"2 Jan 2006",
		"January 2 2006",
		"Jan 2 2006",
		"January 2006",
		"Jan 2006",
		"2.1.2006",
	}

	for _, match := range startDatePattern.FindAllStringSubmatch(text, -1) {
		raw := strings.TrimSpace(match[1])
		if strings.Contains(raw, "/") {
			if us, err := time.Parse("1/2/2006", raw); err == nil && us.Day() != int(us.Month()) {
				continue
			}
			raw = strings.ReplaceAll(raw, "/", ".")
		}
		norm := raw
		if strings.Contains(norm, "-") && !reISODatePrefix.MatchString(norm) {
			// "01-March-2027" gibi metinli tarihlerde tireleri boşluğa çevir.
			norm = strings.ReplaceAll(norm, "-", " ")
		}
		norm = strings.ReplaceAll(norm, ",", "")
		norm = strings.Join(strings.Fields(norm), " ")

		for _, layout := range layouts {
			d, err := time.Parse(layout, norm)
			if err != nil {
				continue
			}
			if d.Year() >= minYear && d.Before(earliestDay) {
				return d.Format("2006-01-02"), true
			}
			break
		}
	}
	return "", false
}

// Aday mezun ve lisans derecesine sahip. Tercihler, alternatif dereceler ve
// açıkça yeni mezunları kabul eden programlar otomatik engel sayılmaz.
var (
	studentOnly         = regexp.MustCompile(`(?i)\b(?:(?:must (?:currently )?be|you (?:are|need to be)|required to be|only) (?:currently )?(?:enrolled|registered as a student|an? (?:active |current )?student)|current students only|(?:active |current )?student status (?:is )?(?:required|mandatory)|(?:current )?enrollment (?:is )?(?:required|mandatory)|aktif öğrenci olmak (?:zorunlu|şart))\b`)
	postgraduateOnly    = regexp.MustCompile(`(?i)\b(?:(?:must (?:have|hold)|requires?|minimum(?: of)?|required:) (?:at least )?(?:an? )?(?:master['’]?s(?: degree)?|phd|doctorate)|(?:master['’]?s(?: degree)?|phd|doctorate)(?: in [^.!?;\n]{1,50})? (?:is )?(?:required|mandatory)|yüksek lisans (?:mezuniyeti )?(?:zorunlu|şart))\b`)
	degreeAlternatives  = regexp.MustCompile(`(?i)\b(?:bachelor|bsc|equivalent experience|or equivalent|lisans veya)\b`)
	graduateAlternative = regexp.MustCompile(`(?i)\b(?:or (?:a )?(?:recent )?graduates?|or (?:have )?graduated|recent graduates? (?:are )?(?:also )?welcome)\b`)
	reviewTitle         = regexp.MustCompile(`(?i)\b(?:talent pool|talent community|thesis student|working student|open application|expression of interest)\b`)
)

func educationBarrier(description string) bool {
	for _, rule := range []*regexp.Regexp{studentOnly, postgraduateOnly} {
		for _, ix := range rule.FindAllStringIndex(description, -1) {
			sentence := extractSentenceWindow(description, ix[0], ix[1])
			if !reExperienceSoft.MatchString(sentence) && !graduateAlternative.MatchString(sentence) && !(rule == postgraduateOnly && degreeAlternatives.MatchString(sentence)) {
				return true
			}
		}
	}
	return false
}

// PermitReview, ülkeye özgü çalışma hakkı doğrulanmadan adayın elenmesini engeller.
func PermitReview(text string) bool { return workPermitReview.MatchString(text) }

// EligibilityReview yalnızca ilan metnindeki kısıtları inceler.
// "clear" çalışma hakkı veya açık ilan garantisi vermez.
func EligibilityReview(title, description string) (state, reason string) {
	if seniorTitle.MatchString(title) {
		return "blocked", "Başlık kıdemli veya lider seviye."
	}
	years := RequiredYears(title + "\n" + description)
	earliest := getEarliestStartDate()
	startDay, startMismatch := EarliestStartDateMismatch(description, earliest)
	switch {
	case years >= maxAllowedMinYears:
		return "blocked", fmt.Sprintf("Asgari deneyim %d yıl. Hedef 0–2 yıl.", years)
	case RequiresLanguage(description):
		return "blocked", "Zorunlu dil koşulu profille uyuşmuyor."
	case educationBarrier(normalizeLower(description)):
		return "blocked", "Aktif öğrencilik veya lisansüstü derece zorunlu."
	case years == 3:
		return "review", "3 yıl deneyim isteniyor. Kıdem şartını kontrol et."
	case PermitReview(description):
		if startMismatch {
			return "review", fmt.Sprintf("Çalışma hakkı veya sponsorluk koşulunu doğrula. Başlangıç tarihi (%s) uygunluk tarihinden (%s) önce.", startDay, earliest.Format("2006-01"))
		}
		return "review", "Çalışma hakkı veya sponsorluk koşulunu doğrula."
	case startMismatch:
		return "review", fmt.Sprintf("Başlangıç tarihi (%s) adayın uygunluk tarihinden (%s) önce. Kontrol et.", startDay, earliest.Format("2006-01"))
	case reviewTitle.MatchString(title):
		return "review", "Aktif ve mezunlara açık bir pozisyon olduğunu doğrula."
	}
	return "clear", ""
}
