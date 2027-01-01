package api

import (
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
)

// Uygunluk koşulları eski kayıtlarda da görünür, takip verisi ve ilk model çıktısı DB'de korunur.
func reviewJob(j *JobDTO) {
	if j.MatchScore != nil && (j.Status == "new" || j.Status == "") {
		score := analyzer.ScoreResult{MatchScore: *j.MatchScore, MissingSkills: j.MissingSkills, ScoreBreakdown: j.ScoreBreakdown, RedFlags: j.RedFlags}
		if j.AIAction != nil {
			score.Action = *j.AIAction
		}
		analyzer.ApplyEligibility(&score, j.Title, j.Description)
		j.AIAction = &score.Action
		j.MatchScore = &score.MatchScore
		j.RedFlags = score.RedFlags
	}
	reviewAvailability(j, time.Now())
	if bansGeneratedText(j.Description) {
		j.OwnWords = true
		j.RedFlags = append([]string{"İşveren başvuruyu kendi ifadelerinle yazmanı şart koşuyor."}, j.RedFlags...)
	}
}

var ownWordsRule = regexp.MustCompile(`(?i)(?:use (?:only )?(?:my|your) own words|(?:do not use|must not use|no use of|without using) (?:any )?(?:generative )?(?:ai\b|chatgpt)|(?:use of ai|ai.generated (?:content|responses|answers|applications)|chatgpt|yapay zek[âa] kullanımı)[^.!?]{0,65}(?:disqualif|not allowed|prohibited|forbidden|not permitted|yasak|kabul edilme))`)

func bansGeneratedText(text string) bool {
	return ownWordsRule.MatchString(strings.Join(strings.Fields(text), " "))
}

// İnceleme tam metinde yapılır, liste istemcisine yine en fazla 2000 karakter döner.
func listPreview(desc string) string {
	if len(desc) > 2000 && utf8.RuneCountInString(desc) > 2000 {
		return string([]rune(desc)[:2000])
	}
	return desc
}

func checkCacheVersion(warnings *[]string, saved, current string) {
	if saved == "" || saved != current {
		*warnings = append(*warnings, "Bu taslağın güncel ilan ve profille eşleştiği doğrulanamadı. Göndermeden önce kontrol et veya yeniden üret.")
	}
}
