package analyzer

import (
	"fmt"
	"regexp"
	"strings"
)

// Yalnızca ölçülebilir iddiaları karşılaştır. Profilde geçen 25 ms, 25 kişilik
// bir ekip için kanıt olamaz. Aynı sayı ve birim de iddianın doğruluğunu ispatlamaz.
var measurableClaim = regexp.MustCompile(`(?i)%\s*\d+(?:[.,]\d+)?|\b(?:\d+(?:[.,]\d+)?\+?|one|two|three|four|five|six|seven|eight|nine|ten|bir|iki|üç|dört|beş|altı|yedi|sekiz|dokuz|on)[\s-]*(?:%|(?:percent|years?|yrs?|months?|engineers?|developers?|employees?|users?|customers?|requests?|concurrent|rps|qps|tps|ms|seconds?|million|billion|x|yıllık|yıl|aylık|ay|kişilik|kişi|mühendis|kullanıcı|istek|eşzamanlı|saniye|milyon|milyar|kat)\b)`)

func normalizedClaim(claim string) string {
	s := strings.ToLower(strings.Join(strings.Fields(claim), ""))
	s = strings.ReplaceAll(s, ",", ".")
	if strings.HasPrefix(s, "%") {
		return s[1:] + "%"
	}
	return strings.ReplaceAll(s, "percent", "%")
}

func (s *TailorService) reviewClaims(warnings *[]string, field string, texts ...string) {
	known := make(map[string]bool)
	for _, claim := range measurableClaim.FindAllString(s.masterProfile, -1) {
		known[normalizedClaim(claim)] = true
	}
	var review []string
	for _, input := range texts {
		for _, claim := range measurableClaim.FindAllString(input, -1) {
			key := normalizedClaim(claim)
			if !known[key] {
				review = append(review, strings.Join(strings.Fields(claim), " "))
				known[key] = true
			}
		}
	}
	if len(review) > 0 {
		*warnings = append(*warnings, fmt.Sprintf("%s içinde profille eşleştirilemeyen sayısal ifadeler var. Göndermeden önce kontrol et (%s).", field, strings.Join(review, ", ")))
	}
}
