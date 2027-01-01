package store

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeCompanyName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"plain", "IONOS", "ionos"},
		{"group suffix", "IONOS Group", "ionos"},
		{"multi suffix group + gmbh", "IONOS Group GmbH", "ionos"},
		{"technology suffix", "Tesco Technology", "tesco"},
		{"technologies + ltd suffix", "Acme Technologies Ltd.", "acme"},
		{"b.v. dotted", "Mollie B.V.", "mollie"},
		{"bv dotless", "Adyen BV", "adyen"},
		{"domain with b.v.", "Booking.com B.V.", "booking.com"},
		{"comma inc.", "Stripe, Inc.", "stripe"},
		{"inc dotless", "Datadog Inc", "datadog"},
		{"ltd dotless", "Deliveroo Ltd", "deliveroo"},
		{"llc with comma", "Cloudflare, LLC", "cloudflare"},
		{"sa dotted", "BNP Paribas S.A.", "bnp paribas"},
		{"sa dotless", "TotalEnergies SA", "totalenergies"},
		{"nv dotted", "Adyen N.V.", "adyen"},
		{"ag suffix", "Siemens AG", "siemens"},
		{"dash separator before suffix", "Acme - Technology", "acme"},
		{"multiple spaces", "  Bending   Spoons  ", "bending spoons"},
		{"single token suffix preserved", "Group", "group"},
		{"empty string", "   ", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeCompanyName(tt.input); got != tt.expected {
				t.Errorf("normalizeCompanyName(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestIsCrossSourceDuplicate(t *testing.T) {
	tests := []struct {
		name            string
		existingCompany string
		existingLoc     string
		incomingCompany string
		incomingLoc     string
		want            bool
	}{
		{
			name:            "IONOS vs IONOS Group same country",
			existingCompany: "IONOS",
			existingLoc:     "Berlin, Germany",
			incomingCompany: "IONOS Group",
			incomingLoc:     "Karlsruhe, Deutschland",
			want:            true,
		},
		{
			name:            "Tesco vs Tesco Technology same country",
			existingCompany: "Tesco",
			existingLoc:     "London, United Kingdom",
			incomingCompany: "Tesco Technology",
			incomingLoc:     "London, England",
			want:            true,
		},
		{
			name:            "Bending Spoons city format variation",
			existingCompany: "Bending Spoons",
			existingLoc:     "Milan, Italy",
			incomingCompany: "Bending Spoons",
			incomingLoc:     "Milano, Italia",
			want:            true,
		},
		{
			name:            "same normalized company different country",
			existingCompany: "IONOS Group",
			existingLoc:     "Berlin, Germany",
			incomingCompany: "IONOS Inc.",
			incomingLoc:     "New York, USA",
			want:            false,
		},
		{
			name:            "different companies same location",
			existingCompany: "Mollie B.V.",
			existingLoc:     "Amsterdam, Netherlands",
			incomingCompany: "Adyen N.V.",
			incomingLoc:     "Amsterdam, Netherlands",
			want:            false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := isCrossSourceDuplicate(tt.existingCompany, tt.existingLoc, tt.incomingCompany, tt.incomingLoc)
			if got != tt.want {
				t.Errorf("isCrossSourceDuplicate(%q, %q, %q, %q) = %v, want %v",
					tt.existingCompany, tt.existingLoc, tt.incomingCompany, tt.incomingLoc, got, tt.want)
			}
		})
	}
}

func TestTruncateRunesUTF8(t *testing.T) {
	// 260 Türkçe 'ş' karakteri: 255 rune olarak kesilmeli (UTF-8 bozulmadan)
	longID := strings.Repeat("ş", 260)
	got := truncateRunes("  "+longID+"  ", 255)
	if len([]rune(got)) != 255 {
		t.Fatalf("expected 255 runes, got %d", len([]rune(got)))
	}
	if truncateRunes("linkedin", 50) != "linkedin" {
		t.Errorf("expected short string unchanged")
	}
}

func TestShouldRunRetentionWallClock(t *testing.T) {
	base := time.Date(2026, 11, 15, 23, 0, 0, 0, time.UTC)

	if !shouldRunRetention(base, time.Time{}, 24*time.Hour) {
		t.Error("expected true when lastRun is zero")
	}
	if shouldRunRetention(base.Add(23*time.Hour+59*time.Minute), base, 24*time.Hour) {
		t.Error("expected false before 24h elapsed")
	}
	if !shouldRunRetention(base.Add(24*time.Hour), base, 24*time.Hour) {
		t.Error("expected true at exactly 24h elapsed")
	}
	if !shouldRunRetention(base.Add(36*time.Hour), base, 24*time.Hour) {
		t.Error("expected true after wake-up > 24h")
	}
}

func TestNormalizedDescription(t *testing.T) {
	platform := normalizedDescription("Platform team, Go")
	if platform == "" || platform != normalizedDescription("  PLATFORM  team,\nGo  ") {
		t.Fatal("aynı açıklamanın biçim farkları tekilleştirmeyi engellememeli")
	}
	if platform == normalizedDescription("Payments team, Java") {
		t.Fatal("farklı roller birleştirilmemeli")
	}
	if normalizedDescription("C++") == normalizedDescription("C#") {
		t.Fatal("teknoloji adlarını ayıran noktalama korunmalı")
	}
	for _, input := range []string{"", "  ", "common header\n...\ncommon footer"} {
		if normalizedDescription(input) != "" {
			t.Fatalf("eksik açıklama benzerlik kanıtı olmamalı: %q", input)
		}
	}
}

func TestSamePostingRevision(t *testing.T) {
	for _, tc := range []struct {
		old, next string
		skip      bool
	}{
		{"Go + Python", "  go +   PYTHON\n", true},
		{"Go", "  ", true},
		{"**RoboService**\n- C\\+\\+\n• C#", "RoboService C++ C#", true},
		{"**RoboService**\n- C++", "RoboService C#", false},
		{"", "Go", false},
		{"C++", "C#", false},
		{"Java\n...\nVisa available", "Java\n...\nNo sponsorship", false},
		{"Graduate", "Graduate. Minimum four years required.", false},
	} {
		if got := samePostingRevision(JobRecord{Company: "Acme", Description: tc.old}, JobRecord{Company: " ACME ", Description: tc.next}); got != tc.skip {
			t.Errorf("old=%q next=%q skip=%v", tc.old, tc.next, got)
		}
	}
	if !samePostingRevision(JobRecord{Company: "Acme", Description: "Go"}, JobRecord{Company: "Different", Description: "Python"}) {
		t.Fatal("an ID reused by another employer must not overwrite tracked applications")
	}
}

func TestTruncatedPostingRevisionAndTwins(t *testing.T) {
	base := JobRecord{
		Source: "ats", ExternalID: "123", Company: "Acme", Title: "Backend",
		Location: "London, United Kingdom", ContentHash: "0123456789abcdef",
		Description: strings.Repeat("x", 1500) + "\n...\n" + strings.Repeat("y", 2450),
	}
	for _, tc := range []struct {
		name         string
		change       func(old, next *JobRecord)
		skipID, twin bool
	}{
		{"identical", func(_, _ *JobRecord) {}, true, true},
		{"hidden middle changed", func(_, n *JobRecord) { n.ContentHash = "0123456789abcde0" }, false, false},
		{"new visible conditions", func(_, n *JobRecord) { n.Description += " German required" }, false, false},
		{"legacy row", func(o, _ *JobRecord) { o.ContentHash = "" }, false, false},
		{"legacy stream", func(_, n *JobRecord) { n.ContentHash = "" }, false, false},
		{"both unknown", func(o, n *JobRecord) { o.ContentHash, n.ContentHash = "", "" }, false, false},
		{"invalid hash", func(o, n *JobRecord) { o.ContentHash, n.ContentHash = strings.Repeat("z", 16), strings.Repeat("z", 16) }, false, false},
		{"short hash", func(o, n *JobRecord) { o.ContentHash, n.ContentHash = "abc", "abc" }, false, false},
		{"title changed", func(_, n *JobRecord) { n.Title = "DevOps" }, false, false},
		{"city changed", func(_, n *JobRecord) { n.Location = "Bristol, United Kingdom" }, false, false},
		{"country changed", func(_, n *JobRecord) { n.Location = "London, Ontario, Canada" }, false, false},
		{"reused ID protected", func(_, n *JobRecord) { n.Company = "Other" }, true, false},
		{"empty description protected", func(_, n *JobRecord) { n.Description = "" }, true, false},
		{"legacy full text", func(o, n *JobRecord) {
			o.ContentHash = ""
			o.Description, n.Description = "Full text", " FULL    text "
		}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, next := base, base
			tc.change(&old, &next)
			if got := samePostingRevision(old, next); got != tc.skipID {
				t.Fatalf("skip identical source and ID = %v, want %v", got, tc.skipID)
			}
			next.Source = "linkedin"
			if got := sameTwin(old, next); got != tc.twin {
				t.Fatalf("cross-source duplicate = %v, want %v", got, tc.twin)
			}
		})
	}
}
