package filter_test

import (
	"strings"
	"testing"

	"github.com/ulasdursun/job-hunter/internal/config"
	"github.com/ulasdursun/job-hunter/internal/filter"
)

func testFilter() *filter.CheapFilter {
	cfg := &config.CandidateConfig{
		BlacklistKeywords: []string{
			".NET", "C#", "PHP", "Ruby on Rails",
			"QA Engineer", "Test Engineer",
			"iOS Developer", "Android Developer",
			"7+ years", "8+ years", "10+ years",
			"Senior", "Manager", "Lead", "Principal",
			"Sales", "Satış", "Üretim", "6+ years",
			"intern", "stajyer", "working student", "werkstudent", "praktikum",
		},
	}
	return filter.NewCheapFilter(cfg)
}

func TestCheapFilter_RejectsTitleBlacklist(t *testing.T) {
	f := testFilter()

	cases := []struct{ title, company string }{
		{"Senior .NET Developer", "Acme"},
		{"PHP Backend Developer", "Corp"},
		{"QA Engineer", "TestCo"},
		{"iOS Developer - Remote", "Apple"},
		{"Senior Developer", "Firm"},
		{"Sales Engineer", "SalesCo"},
		{"Software Engineer Intern", "BigCo"},
		{"Stajyer Yazılım Mühendisi", "Trendyol"},
		{"Werkstudent Backend", "Siemens"},
	}

	for _, tc := range cases {
		result := f.Check(tc.title, tc.company, "")
		if !result.Rejected {
			t.Errorf("expected rejection for title=%q, got passed", tc.title)
		}
	}
}

func TestCheapFilter_PassesRelevantTitles(t *testing.T) {
	f := testFilter()

	cases := []struct{ title, company string }{
		{"International Software Engineer", "GlobalCo"}, // "intern" içermesine rağmen tam kelime olmadığı için geçmeli
		{"Backend Developer", "Trendyol"},
		{"Go Developer", "Getir"},
		{"Java Software Engineer", "Insider"},
		{"Software Engineer (New Grad)", "Dream Games"},
		{"DevOps Engineer", "Hepsiburada"},
		{"Platform Engineer", "Papara"},
		{"Data Engineer", "LC Waikiki"},
		{"Cloud Engineer", "Gunvor"},
		{"Junior Backend Developer", "Startup"},
		{"Software Engineer, Backend (New Grad)", "Peak"},
		{"Backend Developer (Node.js / Python / Go / Java)", "Alpaco"},
	}

	for _, tc := range cases {
		result := f.Check(tc.title, tc.company, "")
		if result.Rejected {
			t.Errorf("expected pass for title=%q, got rejected: %s", tc.title, result.Reason)
		}
	}
}

func TestCheapFilter_RejectsNonTechRoles(t *testing.T) {
	f := testFilter()

	nonTechTitles := []string{
		"Physical Therapist",
		"Clinic Director",
		"Facharzt Allgemeine Innere Medizin",
		"Plumbing and Maintenance - Installer",
		"Commercial Director, AU",
		"Psychotherapeut:in in Weiterbildung",
		"Account Executive",
		"Chef / Cook",
		"Barista",
	}

	for _, title := range nonTechTitles {
		result := f.Check(title, "Acme Corp", "")
		if !result.Rejected {
			t.Errorf("expected rejection for non-tech role %q, but passed", title)
		}
		if result.Reason != "non_tech_role" {
			t.Errorf("expected reason 'non_tech_role' for %q, got %q", title, result.Reason)
		}
	}
}

func TestCheapFilter_EurocontrolException(t *testing.T) {
	f := testFilter()

	// Normalde "intern" kara listede olduğu için reddedilmeli
	resNormal := f.Check("CNS Engineering Intern", "AviationCorp", "")
	if !resNormal.Rejected {
		t.Errorf("expected normal intern to be rejected")
	}

	// Ancak eurocontrol kaynağı için staj/traineeship serbest olmalı
	resEuro := f.Check("CNS Engineering Trainee", "EUROCONTROL", "", "eurocontrol")
	if resEuro.Rejected {
		t.Errorf("expected EUROCONTROL trainee to pass, got rejected: %s", resEuro.Reason)
	}
}

func TestCheapFilter_RejectsEmptyCompany(t *testing.T) {
	f := testFilter()

	for _, company := range []string{"nan", "NaN", "NAN", "", "   "} {
		result := f.Check("Backend Developer", company, "")
		if !result.Rejected {
			t.Errorf("expected rejection for company=%q", company)
		}
	}
}

func TestCheapFilter_RejectsDescriptionStack(t *testing.T) {
	f := testFilter()

	cases := []struct {
		title       string
		description string
	}{
		{
			"Backend Developer",
			"Strong expertise in .NET Core, C# developer and Entity Framework required.",
		},
		{
			"Software Engineer",
			"We use ASP.NET and entity framework for all backend services.",
		},
		{
			"Backend Engineer",
			"Expertise in C# and .net framework is mandatory for this position.",
		},
	}

	for _, tc := range cases {
		result := f.Check(tc.title, "Acme", tc.description)
		if !result.Rejected {
			t.Errorf("expected rejection for description stack, title=%q reason would be empty", tc.title)
		}
	}
}

func TestCheapFilter_NilConfig(t *testing.T) {
	f := filter.NewCheapFilter(nil)
	if f == nil {
		t.Fatal("expected non-nil filter even when config is nil")
	}
	result := f.Check("Backend Developer", "Acme Corp", "Go and Docker experience")
	if result.Rejected {
		t.Errorf("expected clean job to pass, got rejected: %s", result.Reason)
	}

	// Kara liste boş olsa bile non-tech ve uninformative title filtreleri çalışmalı
	rejectNonTech := f.Check("Physical Therapist", "Acme Health", "Medical role")
	if !rejectNonTech.Rejected {
		t.Errorf("expected non-tech title to be rejected even with nil config")
	}
}

func TestCheapFilter_RejectsHighExperienceInDescription(t *testing.T) {
	f := testFilter()

	cases := []struct {
		description string
	}{
		{"Minimum 5 yıl deneyim gereklidir."},
		{"minimum 10 years of experience required."},
		{"en az 6 yıl yazılım geliştirme deneyimi."},
		{"5+ years of hands-on backend experience."},
		{"At least 7 years of software development experience."},
	}

	for _, tc := range cases {
		result := f.Check("Software Engineer", "Acme", tc.description)
		if !result.Rejected {
			t.Errorf("expected rejection for high experience desc=%q", tc.description)
		}
	}
}

func TestCheapFilter_PassesAcceptableExperience(t *testing.T) {
	f := testFilter()

	cases := []struct {
		description string
	}{
		{"0-2 years of experience preferred."},
		{"Junior or entry level candidates welcome."},
		{"New grad position, no experience required."},
		{"1-3 years of backend experience is ideal."},
		{"3 years of experience in Go or Java."},
		{"Over 20 years of experience in the industry, we build great software."},
	}

	for _, tc := range cases {
		result := f.Check("Backend Developer", "Trendyol", tc.description)
		if result.Rejected {
			t.Errorf("expected pass for desc=%q, got rejected: %s", tc.description, result.Reason)
		}
	}
}

func TestCheapFilter_PraktikumRejected(t *testing.T) {
	f := testFilter()
	if r := f.Check("Praktikum Backend Developer (m/w/d)", "Stella", ""); !r.Rejected {
		t.Error("Praktikum ilanı elenmeliydi")
	}
}

func TestCheapFilter_MLAndDataTitlesPass(t *testing.T) {
	f := testFilter()
	for _, title := range []string{
		"Junior Data Scientist",
		"Machine Learning Engineer (Graduate)",
		"Veri Bilimci",
		"AI Engineer - New Grad",
		"Data Analyst",
		"Business Intelligence Analyst",
		"Veri Analisti",
	} {
		if r := f.Check(title, "Acme", "Python and SQL"); r.Rejected {
			t.Errorf("%q geçmeliydi, red: %s", title, r.Reason)
		}
	}
}

func TestCheapFilter_RejectsCorporateNoiseAndStage(t *testing.T) {
	f := testFilter()
	for _, title := range []string{
		"Operational Risk Analyst",
		"FinCrime Analyst",
		"Deal Intelligence Analyst",
		"Product Cost Analyst",
		"Offre de stage: Software Developer",
		"Stagiaire Software Developer",
		"Stagiair Backend Engineer",
		"Veri Merkezleri İşletme Müdürü",
		"Technical Account Management Team Leader France",
	} {
		if r := f.Check(title, "Acme", "We are a fast-growing cloud company."); !r.Rejected {
			t.Errorf("%q elenmeliydi ama geçti", title)
		}
	}

	// "Stage" kelimesi İngilizce startup / pipeline bağlamında geçtiğinde ELENMEMELİ:
	for _, title := range []string{
		"Early Stage Startup - Backend Engineer",
		"Seed Stage AI Engineer",
		"Multi-Stage Data Pipeline Engineer",
	} {
		if r := f.Check(title, "Acme", "Building distributed systems in Go and Python."); r.Rejected {
			t.Errorf("%q geçmeliydi, haksız yere elendi: %s", title, r.Reason)
		}
	}
}

func TestCheapFilter_EntrySignalGivesChance(t *testing.T) {
	f := testFilter()
	// Başlıkta engineer/developer yok ama new-grad sinyali + teknik açıklama → AI'ya gitmeli.
	desc := "Graduate programme: you will work with Python, SQL and backend APIs."
	if r := f.Check("Graduate Programme 2026", "Acme", desc); r.Rejected {
		t.Errorf("giriş seviyesi + teknik açıklama geçmeliydi, red: %s", r.Reason)
	}
	// Teknik içerik yoksa yine elenmeli.
	if r := f.Check("Graduate Programme 2026", "Acme", "Join our sales and marketing rotation."); !r.Rejected {
		t.Error("teknik olmayan graduate programı elenmeliydi")
	}
	// Sinyal yoksa katı kalmalı.
	if r := f.Check("Office Assistant", "Acme", "Python SQL backend software api"); !r.Rejected {
		t.Error("sinyalsiz alakasız başlık elenmeliydi")
	}
}

func TestCheapFilter_RejectsFourPlusYears(t *testing.T) {
	f := testFilter()
	for _, d := range []string{
		"You have 4+ years of experience in Go or Java.",
		"Experience of at least 5 years building backend services.",
		"4-6 years of professional experience required.",
		"Mindestens 4 Jahre Berufserfahrung als Entwickler.",
	} {
		if r := f.Check("Backend Developer", "Acme", d); !r.Rejected {
			t.Errorf("%q elenmeliydi", d)
		}
	}
	// Başlıkta açık giriş sinyali varsa yıl şartı AI'ya bırakılır.
	if r := f.Check("Junior Backend Developer", "Acme", "4+ years of experience preferred"); r.Rejected {
		t.Errorf("junior başlık yıl kapısına takılmamalı: %s", r.Reason)
	}
	// İlanda hem 1-2 yıl hem üst kademe / ekip kıdemi geçiyorsa en küçük yıl (1) baz alınmalı ve geçmeli.
	for _, d := range []string{
		"We are looking for 1-2 years of experience in Go. You will work with seniors having 5+ years of experience.",
		"Our team has 10 years of experience building cloud systems. Minimum 2 years of experience required.",
		"1-3 years of experience for Junior track, or 5+ years of experience for Senior track.",
	} {
		if r := f.Check("Backend Developer", "Acme", d); r.Rejected {
			t.Errorf("en küçük deneyim yılı / ekip kıdemi içeren ilan geçmeliydi, red: %s (%q)", r.Reason, d)
		}
	}
}

func TestCheapFilter_LanguageBarrier(t *testing.T) {
	f := testFilter()
	for _, d := range []string{
		"Fluent German (C1) is required for daily communication with customers.",
		"Fluent German and English required for this position.",
		"Fließend Deutsch und Englisch in Wort und Schrift.",
		"Sie bringen sehr gute Deutschkenntnisse mit.",
		"Vloeiend Nederlands is vereist voor deze rol.",
		"Vloeiend Nederlands en Engels vereist.",
		"Vi forventer at du taler flydende dansk i hverdagen.",
		"German required. Competitive salary plus annual bonus.",
		"Dutch speaking engineer needed for our local team.",
		"French required for client-facing meetings.",
		"Gute Deutschkenntnisse erforderlich. Moderne Hardware plus Bonus.",
	} {
		if r := f.Check("Software Engineer", "Acme", d); !r.Rejected {
			t.Errorf("%q dil bariyeri olarak elenmeliydi", d)
		}
	}
	for _, d := range []string{
		"German is a plus but not required. We work in English.",
		"Deutschkenntnisse von Vorteil, Arbeitssprache Englisch.",
		"Dutch speaking is a nice to have, working language is English.",
	} {
		if r := f.Check("Software Engineer", "Acme", d); r.Rejected {
			t.Errorf("%q yumuşak dil şartı, elenmemeli: %s", d, r.Reason)
		}
	}
}

func TestCheapFilter_NonEnglishPosting(t *testing.T) {
	f := testFilter()
	nl := strings.Repeat("Wij zoeken een ervaren developer voor ons team met een leuke sfeer bij een mooi bedrijf. ", 8)
	if r := f.Check("Software Engineer", "Acme", nl); !r.Rejected {
		t.Error("Felemenkçe ilan elenmeliydi")
	}
	en := strings.Repeat("We are looking for a developer to join our team and build the platform with you. ", 8)
	if r := f.Check("Software Engineer", "Acme", en); r.Rejected {
		t.Errorf("İngilizce ilan elenmemeli: %s", r.Reason)
	}
	friendly := nl + " Dutch is not required, we are an English-speaking team."
	if r := f.Check("Software Engineer", "Acme", friendly); r.Rejected {
		t.Errorf("İngilizce-dostu ilan elenmemeli: %s", r.Reason)
	}
	da := strings.Repeat("Vi søger en dygtig udvikler til vores team med fokus på kvalitet og samarbejde hos os. ", 8)
	if r := f.Check("Software Engineer", "Acme", da); !r.Rejected {
		t.Error("Danca ilan elenmeliydi")
	}
}

func TestCheapFilter_ExperienceCompanyClaimAndPlusFix(t *testing.T) {
	f := testFilter()

	// "for " ve "over " companyClaimPrefixes'ten kaldırıldığı için bu senior şartları artık elenmeli
	for _, d := range []string{
		"Looking for 5+ years of experience in backend systems.",
		"Over 5 years of experience required in Go or Python.",
		"At least 5+ years of experience building distributed services.",
	} {
		r := f.Check("Backend Developer", "Acme", d)
		if !r.Rejected {
			t.Errorf("%q yüksek deneyim şartı olarak elenmeliydi", d)
		}
	}
}

func TestCheapFilter_BrusselsBilingualLanguageBarriers(t *testing.T) {
	f := testFilter()

	// Elenmesi gereken Brüksel iki dilli / Fransızca / Felemenkçe bariyerleri
	for _, d := range []string{
		"Fluent in English and French is required for this Brussels role.",
		"Fluent in English and Dutch.",
		"We are looking for a Bilingual FR/NL engineer.",
		"Trilingual (EN/FR/NL) profile.",
		"Français courant exigé pour ce poste.",
		"French (C1) is required.",
		"French C1 level needed.",
		"Dutch (B2) required for client communication.",
		"French (B2) required.",
	} {
		if r := f.Check("Software Engineer", "BrusselsTech", d); !r.Rejected {
			t.Errorf("%q dil bariyeri olarak elenmeliydi", d)
		}
	}

	// Yumuşatıcı ifadeler ve iki satırlı madde yapıları geçmeli
	for _, d := range []string{
		"- Fluent in French\n  (nice to have)",
		"- Fluent in French\r\n\t(preferred)",
		"French (pas requis) for this role.",
		"Français courant (non requis).",
		"Français courant n'est pas nécessaire.",
		"Français courant pas obligatoire.",
		"French required: not mandatory for this role.",
		"Dutch required is not a requirement.",
		"Fluent in French, you don't need it for daily work.",
	} {
		if r := f.Check("Software Engineer", "BrusselsTech", d); r.Rejected {
			t.Errorf("%q yumuşak dil şartı, elenmemeli: %s", d, r.Reason)
		}
	}

	// İki satırlı madde kontrolü normal sonraki satırdaki "plus" kelimesini yanlışlıkla soft saymamalı
	if r := f.Check("Software Engineer", "BrusselsTech", "- Fluent in French\n- Salary plus annual bonus"); !r.Rejected {
		t.Error("sonraki satırdaki 'plus' kelimesi dil bariyerini iptal etmemeliydi")
	}

	// İngilizce-dostu Brüksel ifadeleri Fransızca ağırlıklı metni kurtarmalı
	fr := strings.Repeat("Nous cherchons un développeur pour notre équipe avec une bonne ambiance pour vos projets. ", 8)
	for _, phrase := range []string{
		"French is not required.",
		"No French required.",
		"Working language: English.",
		"Langue de travail : anglais.",
	} {
		if r := f.Check("Software Engineer", "BrusselsTech", fr+" "+phrase); r.Rejected {
			t.Errorf("englishFriendlyPhrase %q içeren ilan geçmeliydi, red: %s", phrase, r.Reason)
		}
	}
}

func TestCheapFilter_ArchitectRejected(t *testing.T) {
	f := testFilter()
	for _, title := range []string{
		"Software Architect",
		"Solutions Architect",
		"Cloud Architect",
	} {
		if r := f.Check(title, "Acme", "Go and Kubernetes"); !r.Rejected {
			t.Errorf("%q architect rolü elenmeliydi", title)
		}
	}
}

func TestCheapFilter_NewEntrySignalsAndDerivatives(t *testing.T) {
	f := testFilter()

	// Başlıkta tech keyword yok ama yeni entry sinyal + teknik açıklama -> geçmeli
	for _, title := range []string{
		"IT Starter Programme",
		"V.I.E Data & Cloud",
		"VIE Programme Brussels",
		"Young Potential 2026",
		"Graduates Programme 2026",
		"IT Traineeship",
		"Juniors Track",
	} {
		desc := "You will build backend services with Python, SQL and Docker."
		if r := f.Check(title, "Acme", desc); r.Rejected {
			t.Errorf("%q entry sinyali + teknik içerik geçmeliydi, red: %s", title, r.Reason)
		}
	}

	// "Jr." başlığı yıl kapısını da atlatmalı
	if r := f.Check("Jr. Backend Developer", "Acme", "4+ years of experience preferred"); r.Rejected {
		t.Errorf("Jr. başlığı yıl kapısına takılmamalı: %s", r.Reason)
	}
}

func TestCheapFilter_DescPreviewUTF8Safe(t *testing.T) {
	f := testFilter()
	// 2499 ASCII byte + 2 byte Türkçe karakter ('ğ' = 0xC4 0x9F) -> 2500. byte ortasına denk gelir
	prefix := strings.Repeat("a", 2499)
	desc := prefix + "ğ Python and SQL graduate program"
	// Panik veya UTF-8 bozulması olmadan çalışmalı; "graduate" ve "Python" 2500 sınırından sonra olduğu için
	// burada amaç 2500. byte sınırında keserken geçerli UTF-8 ürettiğini ve sorunsuz çalıştığını doğrulamaktır.
	_ = f.Check("Programme 2026", "Acme", desc)

	// 2498 ASCII byte + 'ğ' (2 byte = 2500) + 'ğ' ... sınırda bozulma olmamalı
	desc2 := strings.Repeat("a", 2498) + "ğ" + " Python"
	r := f.Check("Backend Developer", "Acme", desc2)
	if r.Rejected {
		t.Errorf("UTF-8 sınırındaki açıklama geçmeliydi, red: %s", r.Reason)
	}
}

func TestCheapFilter_RemoteLocationFilter(t *testing.T) {
	f := testFilter()

	rejectedLocations := []string{
		"Remote, KSA",
		"Remote - US",
		"Remote, India",
		"Home Based - APAC",
		"San Francisco, CA (Remote)",
	}

	for _, loc := range rejectedLocations {
		ok, reason := f.CheckLocation(loc)
		if ok {
			t.Errorf("expected CheckLocation(%q) to be rejected (false), got true", loc)
		}
		wantReason := "hedef dışı remote bölge: " + loc
		if reason != wantReason {
			t.Errorf("expected reason %q, got %q", wantReason, reason)
		}

		res := f.Check("Professional Services Engineer", "GitLab", "Go and cloud infrastructure", loc)
		if !res.Rejected {
			t.Errorf("expected Check with location=%q to be rejected, got passed", loc)
		}
		if res.Reason != wantReason {
			t.Errorf("expected Check reason %q, got %q", wantReason, res.Reason)
		}
	}

	allowedLocations := []string{
		"Home Based - Americas; Home based - EMEA",
		"Remote, Europe",
		"Remote - US or Dublin",
		"Remote - EMEA",
		"Remote, Belgium",
		"Remote, Turkey",
	}

	for _, loc := range allowedLocations {
		ok, reason := f.CheckLocation(loc)
		if !ok {
			t.Errorf("expected CheckLocation(%q) to pass (true), got false: %s", loc, reason)
		}
		res := f.Check("Backend Software Engineer", "GitLab", "Go and PostgreSQL", loc)
		if res.Rejected {
			t.Errorf("expected Check with location=%q to pass, got rejected: %s", loc, res.Reason)
		}
	}
}

func TestCheapFilter_RejectsNoiseRolesWithoutFalsePositives(t *testing.T) {
	f := filter.NewCheapFilter(nil)

	shouldReject := []string{
		"iOS Engineer",
		"Android Engineer",
		"Flutter Developer",
		"React Native Engineer",
		"Mobile Developer",
		"Mobile Engineer",
		"Electrical Engineer (Launcher/Electronic Warfare)",
		"AIT Propulsion Engineer",
		"PIC Layout Engineer",
		"PCB Design Engineer",
		"RF Engineer",
		"Firmware Engineer",
		"RTOS Software Engineer",
		"FPGA Engineer",
		"Verilog Design Engineer",
		"VHDL Engineer",
		"ASIC Verification Engineer",
		"Mechanical Engineer",
		"Hardware Engineer",
		"Développeur Fullstack Shopify",
		"WordPress Developer",
		"Drupal Developer",
		"Magento Backend Developer",
		"Salesforce Developer",
		"ServiceNow Developer",
		"SAP ABAP Developer",
		"SAP/ABAP Consultant",
		"Junior SAP Engineer",
		"Manual QA Engineer",
		"QA Analyst",
		"Manual Test Engineer",
		"Quality Assurance Engineer",
		"AI Speech Tester",
		"Business Development Representative",
		"Sales Development Representative",
		"Business Development Associate",
		"BDR",
		"SDR",
		"Sales Engineer",
	}

	for _, title := range shouldReject {
		res := f.Check(title, "Acme Corp", "Go and Python")
		if !res.Rejected {
			t.Errorf("expected rejection for noise role %q, got passed", title)
		}
	}

	shouldPass := []string{
		"Software Engineer",
		"Backend Software Engineer",
		"Junior Backend Software Engineer",
		"Platform Engineer",
		"Cloud Software Engineer",
		"Distributed Systems Engineer",
		"React Developer",
		"Software Engineer (ASAP Start)",
		"SDET Engineer",
		"Software Engineer in Test",
		"Software Development Engineer in Test",
		"Engineer in Test",
		"Basic Systems Software Engineer",
	}

	for _, title := range shouldPass {
		res := f.Check(title, "Acme Corp", "Go, Python and SQL")
		if res.Rejected {
			t.Errorf("expected pass for valid role %q, got rejected: %s", title, res.Reason)
		}
	}
}

func TestCheapFilter_TurkishDottedINormalizationAndExpandedTechTitles(t *testing.T) {
	f := testFilter()

	shouldPass := []string{
		"İŞ ZEKASI UZMANI",
		"İş Zekası Uzmanı",
		"İş Zekâsı Uzmanı",
		"İŞ ZEKÂSI UZMANI",
		"BI Specialist",
		"BI Engineer",
		"Analytics Engineer",
		"Solution Engineer",
		"Support Engineer",
		"Forward Deployed Engineer",
		"Forward Deployed Software Specialist",
		"DevSecOps Specialist",
		"Junior DevSecOps",
	}

	for _, title := range shouldPass {
		res := f.Check(title, "Acme Tech", "SQL, Python and cloud tooling")
		if res.Rejected {
			t.Errorf("expected pass for title=%q, got rejected: %s", title, res.Reason)
		}
	}

	// Türkçe İ ile başlayan kara liste kelimesi de normalize edilerek eşleşmeli
	trFilter := filter.NewCheapFilter(&config.CandidateConfig{
		BlacklistKeywords: []string{"İnşaat"},
	})
	if res := trFilter.Check("İNŞAAT YAZILIM UZMANI", "Acme", "SQL"); !res.Rejected {
		t.Errorf("expected Turkish İ blacklist keyword to match uppercase İNŞAAT")
	}

	// Türkçe İ içeren hedef lokasyon remote kontrolünden geçmeli
	if ok, reason := f.CheckLocation("Remote - US or İSTANBUL"); !ok {
		t.Errorf("expected İSTANBUL to be recognized as target remote region, got rejected: %s", reason)
	}
}

func TestCheapFilter_TrailingYearsQualifiers(t *testing.T) {
	f := testFilter()

	shouldReject := []string{
		"4 years at least in backend engineering.",
		"4+ years or more of Python development.",
		"5 years plus building distributed systems.",
		"4 years at least, AWS preferred.",
	}
	for _, d := range shouldReject {
		if r := f.Check("Backend Developer", "Acme", d); !r.Rejected {
			t.Errorf("expected %q to be rejected by experience filter", d)
		}
	}

	shouldPass := []string{
		"1-4 years experience with Linux.",
		"4+ years of experience preferred.",
		"3 years at least in backend engineering.",
	}
	for _, d := range shouldPass {
		if r := f.Check("Backend Developer", "Acme", d); r.Rejected {
			t.Errorf("expected %q to pass experience filter, got rejected: %s", d, r.Reason)
		}
	}
}

func TestCheapFilter_NonRemoteUSAndCanadaLocations(t *testing.T) {
	f := testFilter()

	rejected := []string{
		"United States",
		"USA",
		"San Francisco, CA",
		"New York, NY",
		"Austin, TX",
		"Seattle, WA",
		"Boston, MA",
		"Chicago, IL",
		"Houston, TX",
		"Raleigh, NC",
		"Canada",
		"Toronto, Canada",
		"Los Angeles, CA (Hybrid)",
	}
	for _, loc := range rejected {
		ok, reason := f.CheckLocation(loc)
		if ok {
			t.Errorf("expected non-remote US/Canada location %q to be rejected", loc)
		}
		if reason != "hedef dışı lokasyon: "+loc {
			t.Errorf("unexpected reason for %q: %q", loc, reason)
		}
	}

	allowed := []string{
		"Wilmington, DE",
		"Brussels, Belgium",
		"Barcelona, Spain",
		"Paris, France",
		"Cambridge, UK",
		"Dublin, Ireland",
		"Berlin, Germany",
		"Istanbul, Turkey",
		"Zurich, Switzerland",
		"Amsterdam, Netherlands",
		"Hybrid",
	}
	for _, loc := range allowed {
		ok, reason := f.CheckLocation(loc)
		if !ok {
			t.Errorf("expected location %q to pass, got rejected: %s", loc, reason)
		}
	}
}
