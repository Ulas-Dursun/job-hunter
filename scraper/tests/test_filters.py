"""scraper.sources.filters, kariyer_source, jobspy_source ve config paritesi için stdlib unittest:
python -m unittest discover -s scraper/tests -t .
"""
from pathlib import Path
import unittest
import yaml

from scraper.sources.filters import (
    NON_TARGET_REMOTE_INDICATORS,
    is_rejected_title,
    is_target_location,
    is_tech_title,
)
from scraper.sources.kariyer_source import _should_drop_kariyer_title
from scraper.sources.jobspy_source import resolve_indeed_country
from scraper.sources.ats_source import is_allowed_location


class TestFilters(unittest.TestCase):
    def test_passes_tech_and_data_roles(self):
        for t in ["Backend Developer", "Junior Data Analyst", "Business Intelligence Analyst",
                  "Machine Learning Engineer (Graduate)", "Veri Analisti", "Yazılım Uzmanı", "Yazılım Uzman Yardımcısı",
                  "Early Stage Startup - Backend Engineer", "Seed Stage AI Engineer", "Multi-Stage Pipeline Engineer"]:
            self.assertTrue(is_tech_title(t, "Python SQL"), t)

    def test_entry_automation_roles(self):
        for role in ("SDET", "Software Engineer in Test", "Software Development Engineer in Test",
                     "Engineer in Test", "Test Automation Engineer"):
            self.assertTrue(is_tech_title("Junior " + role))
        self.assertFalse(is_tech_title("Senior SDET"))

    def test_rejects_corporate_noise(self):
        for t in ["Operational Risk Analyst", "FinCrime Analyst", "Deal Intelligence Analyst",
                  "Product Cost Analyst", "Offre de stage: Software Developer", "Stagiaire Software Developer",
                  "Veri Merkezleri İşletme Müdürü", "Senior Backend Engineer", "Ürün Yöneticisi"]:
            self.assertFalse(is_tech_title(t, "cloud data company"), t)

    def test_soft_entry_gate_needs_real_tech_terms(self):
        self.assertTrue(is_tech_title("Graduate Programme", "Python and SQL backend work"))
        self.assertTrue(is_tech_title("Young Potential Program", "Build REST API and database pipeline"))
        self.assertTrue(is_tech_title("V.I.E Tech Track", "Software development with cloud services"))
        self.assertTrue(is_tech_title("Starter Track", "REST API integration"))
        self.assertTrue(is_tech_title("Traineeship Digital", "Database and pipeline automation"))
        self.assertTrue(is_tech_title("Graduates 2026", "Software engineering track"))
        self.assertTrue(is_tech_title("Juniors Welcome", "API development"))
        self.assertTrue(is_tech_title("Jr Analyst", "SQL database"))
        self.assertFalse(is_tech_title("Graduate Programme", "sales and marketing rotation"))
        self.assertFalse(is_tech_title("Junior HR Associate", "recruiting, cloud-based tools"))

    def test_empty_title_rejected(self):
        self.assertTrue(is_rejected_title(""))

    def test_kariyer_title_filter(self):
        self.assertFalse(_should_drop_kariyer_title("Yazılım Mühendisi"))
        self.assertFalse(_should_drop_kariyer_title("Veri Analisti"))
        self.assertFalse(_should_drop_kariyer_title("Yazılım Uzman Yardımcısı"))
        self.assertTrue(_should_drop_kariyer_title("Kıdemli .Net Geliştirici"))
        self.assertTrue(_should_drop_kariyer_title("Yazılım Stajyeri"))
        self.assertTrue(_should_drop_kariyer_title("Software Engineer (Disabled Candidate)"))

    def test_denmark_copenhagen_support(self):
        self.assertEqual(resolve_indeed_country("Copenhagen, Denmark"), "Denmark")
        self.assertEqual(resolve_indeed_country("København, Denmark"), "Denmark")
        self.assertEqual(resolve_indeed_country("Brussels, Belgium"), "Belgium")
        self.assertEqual(resolve_indeed_country("Amsterdam, Netherlands"), "Netherlands")
        self.assertEqual(resolve_indeed_country("Berlin, Germany"), "Germany")
        self.assertEqual(resolve_indeed_country("Istanbul, Turkey"), "Turkey")
        self.assertTrue(is_allowed_location("Copenhagen, Denmark"))
        self.assertTrue(is_allowed_location("København"))

    def test_is_target_location_remote_and_non_target_regions(self):
        self.assertIn("ksa", NON_TARGET_REMOTE_INDICATORS)
        self.assertIn("apac", NON_TARGET_REMOTE_INDICATORS)

        # Senaryo 1: "Remote, KSA" -> "remote" var ama "ksa" var ve EMEA/EU göstergesi yok -> False
        self.assertFalse(is_target_location("Remote, KSA"))
        self.assertFalse(is_target_location("Remote - Saudi Arabia"))
        self.assertFalse(is_target_location("Remote, UAE"))

        # Senaryo 2: "Remote - US" veya "Remote, India" veya "Home Based - APAC" -> False
        self.assertFalse(is_target_location("Remote - US"))
        self.assertFalse(is_target_location("Remote, India"))
        self.assertFalse(is_target_location("Home Based - APAC"))
        self.assertFalse(is_target_location("Remote, USA"))
        self.assertFalse(is_target_location("Anywhere in LATAM"))

        # Senaryo 3: "Home Based - Americas; Home based - EMEA" -> "emea" geçtiği için -> True
        self.assertTrue(is_target_location("Home Based - Americas; Home based - EMEA"))
        self.assertTrue(is_target_location("Remote - US or UK"))

        # Senaryo 4: "Remote" veya "Remote, Europe" veya "Anywhere in France, Belgium, Spain" -> True
        self.assertTrue(is_target_location("Remote"))
        self.assertTrue(is_target_location("Remote, Europe"))
        self.assertTrue(is_target_location("Anywhere in France, Belgium, Spain"))
        self.assertTrue(is_target_location("Brussels, Belgium"))
        self.assertTrue(is_target_location("Istanbul, Turkey"))
        self.assertTrue(is_target_location("İstanbul, Türkiye"))

    def test_rejects_noise_roles_without_false_positives(self):
        noise_titles = [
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
            "Verilog Engineer",
            "VHDL Engineer",
            "ASIC Verification Engineer",
            "Mechanical Engineer",
            "Hardware Engineer",
            "Développeur Fullstack Shopify",
            "WordPress Developer",
            "Drupal Developer",
            "Magento Developer",
            "Salesforce Developer",
            "ServiceNow Developer",
            "SAP ABAP Developer",
            "SAP/ABAP Consultant",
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
        ]
        for t in noise_titles:
            self.assertTrue(is_rejected_title(t), f"expected rejected: {t}")
            self.assertFalse(is_tech_title(t, "Python Go SQL"), f"expected filtered out: {t}")

        valid_titles = [
            "Software Engineer",
            "Backend Software Engineer",
            "Junior Backend Software Engineer",
            "Platform Engineer",
            "React Developer",
            "Software Engineer (ASAP Start)",
            "Basic Systems Software Engineer",
        ]
        for t in valid_titles:
            self.assertFalse(is_rejected_title(t), f"unexpected rejection: {t}")
            self.assertTrue(is_tech_title(t, "Python Go SQL"), f"expected pass: {t}")

    def test_ats_hybrid_requires_eu_tr_or_remote_signal(self):
        self.assertFalse(is_allowed_location("Hybrid"))
        self.assertFalse(is_allowed_location("Hybrid - Boston"))
        self.assertFalse(is_allowed_location("Hybrid (Tel Aviv)"))
        self.assertTrue(is_allowed_location("Hybrid - Berlin, Germany"))
        self.assertTrue(is_allowed_location("Brussels, Belgium (Hybrid)"))
        self.assertTrue(is_allowed_location("Remote / Hybrid"))

    def test_config_key_parity_and_copenhagen_presence(self):
        root = Path(__file__).resolve().parents[2]
        with open(root / "config.yaml", encoding="utf-8") as f:
            tpl = yaml.safe_load(f)

        self.assertIn("Copenhagen, Denmark", tpl["sources"]["jobspy"]["locations"])
        self.assertTrue(tpl["sources"]["kariyer_net"]["enabled"])
        self.assertTrue(tpl["sources"]["coderspace"]["enabled"])

        for kw in [
            "junior backend engineer",
            "junior cloud engineer",
            "junior go developer",
            "junior ai engineer",
            "graduate software engineer",
            "associate platform engineer",
        ]:
            self.assertIn(kw, tpl["sources"]["jobspy"]["keywords"])

        for role in ["AI Engineer", "Distributed Systems Engineer", "Solutions Engineer", "Rust Developer"]:
            self.assertIn(role, tpl["candidate"]["target_roles"]["primary"])

        all_tpl_skills = sum(tpl["candidate"]["skills"].values(), [])
        for sk in ["AWS", "EC2", "S3", "GitHub Actions", "React", "ESP32"]:
            self.assertIn(sk, all_tpl_skills)

        tpl_blacklist = tpl["candidate"]["blacklist_keywords"]
        self.assertIn("Customer Support", tpl_blacklist)
        self.assertIn("Müşteri Destek", tpl_blacklist)
        self.assertNotIn("Support", tpl_blacklist)
        self.assertNotIn("Destek", tpl_blacklist)

        local_path = root / "config.local.yaml"
        if local_path.exists():
            with open(local_path, encoding="utf-8") as f:
                loc = yaml.safe_load(f)
            self.assertEqual(set(tpl.keys()), set(loc.keys()))
            self.assertEqual(set(tpl["candidate"].keys()), set(loc["candidate"].keys()))
            self.assertEqual(set(tpl["sources"].keys()), set(loc["sources"].keys()))
            self.assertIn("Copenhagen, Denmark", loc["sources"]["jobspy"]["locations"])
            self.assertEqual(loc["sources"]["jobspy"]["secondary_keywords_limit"], 5)
            self.assertEqual(
                loc["sources"]["jobspy"]["keywords"][:5],
                [
                    "software engineer",
                    "backend engineer",
                    "data analyst",
                    "data engineer",
                    "cloud engineer",
                ],
            )
            for kw in [
                "junior software engineer",
                "graduate software engineer",
                "business intelligence",
                "analytics engineer",
                "go developer",
                "python developer",
                "solutions engineer",
                "iş zekası analisti",
            ]:
                self.assertIn(kw, loc["sources"]["jobspy"]["keywords"])
            for role in ["AI Engineer", "Distributed Systems Engineer", "Solutions Engineer", "Rust Developer"]:
                self.assertIn(role, loc["candidate"]["target_roles"]["primary"])
            for role in ["Business Intelligence Developer", "Data Analyst", "Analytics Engineer"]:
                self.assertIn(role, loc["candidate"]["target_roles"]["secondary"])
            all_loc_skills = sum(loc["candidate"]["skills"].values(), [])
            for sk in ["AWS", "EC2", "S3", "GitHub Actions", "React", "ESP32"]:
                self.assertIn(sk, all_loc_skills)

    def test_turkish_dotted_i_and_new_tech_title_keywords(self):
        for title in [
            "İŞ ZEKASI UZMANI",
            "İş Zekası Analisti",
            "İş Zekâsı Uzmanı",
            "İŞ ZEKÂSI ANALİSTİ",
            "YAZILIM UZMANI",
            "BI Specialist",
            "BI Engineer",
            "Analytics Engineer",
            "Solution Engineer I",
            "Support Engineer",
            "Forward Deployed Engineer",
            "DevSecOps Specialist",
        ]:
            self.assertTrue(is_tech_title(title, ""), f"expected tech title to pass: {title}")

        self.assertFalse(is_tech_title("Customer Support Specialist", "ticketing"))
        self.assertEqual(resolve_indeed_country("İstanbul, Türkiye"), "Turkey")
        self.assertEqual(resolve_indeed_country("i\u0307stanbul, turkey"), "Turkey")
        self.assertEqual(resolve_indeed_country("Luxembourg"), "Luxembourg")

    def test_ats_delaware_false_positive_and_eu_tr_parity(self):
        # Delaware (DE, US) Almanya sanılmamalı
        self.assertFalse(is_allowed_location("Wilmington, DE"))
        self.assertFalse(is_allowed_location("Wilmington, DE, US"))
        self.assertFalse(is_allowed_location("Wilmington, DE (Remote)"))
        self.assertFalse(is_allowed_location("Dover, DE"))

        # Almanya şehirleri, açık country_code="de" ve Remote, DE kabul edilmeli
        self.assertTrue(is_allowed_location("Berlin, DE"))
        self.assertTrue(is_allowed_location("Unknown City", country_code="de"))
        self.assertTrue(is_allowed_location("Remote, DE"))

        # EU/TR önceliği filters.py ile uyumlu olmalı
        self.assertTrue(is_allowed_location("Remote - US / EU"))
        self.assertTrue(is_target_location("Remote - US / EU"))
        self.assertTrue(is_allowed_location("Maastricht"))
        self.assertTrue(is_allowed_location("Bruxelles"))
        self.assertTrue(is_allowed_location("İstanbul"))
        self.assertTrue(is_allowed_location("İSTANBUL"))

    def test_us_cities_states_and_empty_location_rejected(self):
        us_only = [
            "Houston, TX",
            "Raleigh, NC",
            "Dallas, TX",
            "Atlanta, GA",
            "Denver, CO",
            "Miami, FL",
            "Philadelphia, PA",
            "Phoenix, AZ",
            "Minneapolis, MN",
            "Detroit, MI",
            "Columbus, OH",
            "Newark, NJ",
            "New Jersey",
            "Chicago, IL",
            "Boston, MA",
            "Cambridge, MA",
            "Dublin, OH",
            "Athens, GA",
            "Arlington, VA",
            "United States",
            "Remote - US",
            "San Francisco, CA",
            "San Francisco; London",
        ]
        for loc in us_only:
            self.assertFalse(is_allowed_location(loc), f"expected disallowed in ATS: {loc}")
            self.assertFalse(is_target_location(loc), f"expected disallowed in filters: {loc}")

        # Açıklaması EU/TR sinyali içermeyen boş lokasyon reddedilmeli
        self.assertFalse(is_allowed_location(""))
        self.assertFalse(is_allowed_location("", description="Join our fast-growing team in the US."))
        self.assertTrue(is_allowed_location("", description="This role is based in Berlin, Germany."))
        self.assertTrue(is_allowed_location("", description="Remote across Europe with flexible hours."))
        # Avrupa şehirleri ve Remote - US / EU korunmalı
        self.assertTrue(is_allowed_location("Cambridge, UK"))
        self.assertTrue(is_allowed_location("Dublin, Ireland"))
        self.assertTrue(is_allowed_location("Remote - US / EU"))

    def test_sdet_and_test_automation_roles_accepted(self):
        for role in (
            "SDET",
            "Test Automation Engineer",
            "Software Test Engineer",
            "QA Engineer",
            "Test Engineer",
        ):
            self.assertFalse(is_rejected_title(role), f"unexpected rejection: {role}")
            self.assertTrue(is_tech_title(role, "Python pytest Selenium"), f"expected pass: {role}")
        # Manuel QA ve kalite güvence analisti hâlâ elenmeli
        for manual in ("Manual QA Engineer", "QA Analyst", "Manual Test Engineer", "Quality Assurance Engineer"):
            self.assertTrue(is_rejected_title(manual), f"expected rejection: {manual}")


if __name__ == "__main__":
    unittest.main()
