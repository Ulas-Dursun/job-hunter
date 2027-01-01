package filter

import (
	"regexp"
	"strings"
	"time"
)

// Yalnızca açık başvuru bitiş tarihlerini tanı. Başlangıç tarihi bir son tarih değildir.
var deadlinePattern = regexp.MustCompile(`(?i)\b(?:application deadline|job closing date|closing date|apply by|applications? close(?:s)?|son başvuru(?: tarihi)?)\s*[:–-]?\s*(?:on\s+)?(?:(?:mon|tues|wednes|thurs|fri|satur|sun)day,?\s+)?(\d{4}-\d{2}-\d{2}|\d{1,2}[./]\d{1,2}[./]\d{4}|\d{1,2} [a-z]+ \d{4}|[a-z]+ \d{1,2},? \d{4})\b`)

func Deadline(description string) string {
	text := strings.Join(strings.Fields(strings.NewReplacer("\\.", ".", "\\-", "-", "*", "").Replace(description)), " ")
	var result string
	for _, match := range deadlinePattern.FindAllStringSubmatch(text, -1) {
		for _, format := range []string{"2006-01-02", "2.1.2006", "2 January 2006", "2 Jan 2006", "January 2 2006", "Jan 2 2006"} {
			value := strings.NewReplacer(",", "", "/", ".").Replace(match[1])
			if strings.Contains(match[1], "/") {
				// Do not close jobs on ambiguous US/EU dates.
				if us, err := time.Parse("1/2/2006", match[1]); err == nil && us.Day() != int(us.Month()) {
					break
				}
			}
			if d, e := time.Parse(format, value); e == nil {
				day := d.Format("2006-01-02")
				if result != "" && result != day {
					return ""
				}
				result = day
				break
			}
		}
	}
	return result
}
func DeadlinePassed(description string, now time.Time) bool {
	day := Deadline(description)
	return day != "" && day < now.Format("2006-01-02")
}
