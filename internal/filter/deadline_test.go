package filter

import (
	"testing"
	"time"
)

func TestDeadlineCalendar(t *testing.T) {
	for s, w := range map[string]string{
		`Application deadline: 2026\-12\-07`:               "2026-12-07",
		"Applications close on Monday, 7 December 2026\\.": "2026-12-07",
		"Job closing date: 19.10.2026 at 23:59 CEST.":      "2026-10-19",
		"Son başvuru tarihi: 25/05/2027":                   "2027-05-25",
		"Apply by May 20, 2027":                            "2027-05-20",
		"Application deadline: 01/02/2027":                 "", "Start date: 18.04.2027": "",
		"Apply by 2027-01-03. Apply by 2027-02-04": "",
	} {
		if got := Deadline(s); got != w {
			t.Errorf("%s: %s", s, got)
		}
	}
	now := time.Date(2027, 1, 1, 23, 0, 0, 0, time.UTC)
	if DeadlinePassed("Apply by 2027-01-01", now) || !DeadlinePassed("Apply by 2026-12-31", now) {
		t.Fatal("day boundary")
	}
}
