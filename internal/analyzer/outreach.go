package analyzer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"
)

const linkedInNoteMaxChars = 300

// ColdOutreachAssets represents structured, human-toned cold outreach messages tailored for a job posting.
type ColdOutreachAssets struct {
	TargetPersona    string   `json:"target_persona"`
	KeyHook          string   `json:"key_hook"`
	LinkedInNote     string   `json:"linkedin_note"`
	LinkedInDM       string   `json:"linkedin_dm"`
	ColdEmailSubject string   `json:"cold_email_subject"`
	ColdEmailBody    string   `json:"cold_email_body"`
	FollowUpMessage  string   `json:"follow_up_message"`
	Warnings         []string `json:"warnings"`
}

// GenerateColdOutreach creates personalized LinkedIn and cold email outreach assets grounded strictly in the candidate's verified profile.
func (s *TailorService) GenerateColdOutreach(
	ctx context.Context,
	title, company, location, description string,
) (*ColdOutreachAssets, error) {
	prompt := s.buildColdOutreachPrompt(title, company, location, description)
	return generateWithParseRetry(ctx, s.client, prompt, 3000, 0.25, "cold outreach", func(raw string) (*ColdOutreachAssets, error) {
		return parseColdOutreachResult(raw, s.unownedTech...)
	})
}

func (s *TailorService) buildColdOutreachPrompt(title, company, location, description string) string {
	desc := truncateUTF8(strings.TrimSpace(description), 4000)
	if desc == "" {
		desc = "(No detailed description provided — tailor using the job title, company, and candidate profile.)"
	}

	unownedStr := strings.Join(s.unownedTech, ", ")
	if unownedStr == "" {
		unownedStr = "(none)"
	}

	return fmt.Sprintf(`You are helping %s write concise, human, high-signal cold outreach messages to land a conversation for the %s role at %s (%s).
Write all outreach messages in FIRST-PERSON ENGLISH ("I", "my"), with a concrete, peer-level software engineer tone:
- Zero corporate buzzwords or AI clichés ("I hope this finds you well", "thrilled to apply", "synergy", "passionate rockstar", "delighted to reach out").
- Lead with a real technical hook connecting a specific problem/stack in the job posting to a verified project, metric, or architecture from the Candidate Master Profile.
- STRICT FACTUALITY: Never invent experience, metrics, or technologies not present in the Candidate Master Profile. Do NOT claim production experience with unowned technologies (%s). If the job asks for an unowned tool, focus on verified transferable fundamentals instead.

FIELD REQUIREMENTS:
1. target_persona:
   - Who to reach out to at %s (e.g., "Engineering Manager (Backend / Platform)" or "Staff Software Engineer / Tech Lead" or "Technical Recruiter"). Include a 1-line rationale on why this persona is best.
2. key_hook:
   - 1-2 crisp sentences identifying the exact technical overlap between %s's role and the candidate's verified experience/projects that anchors the outreach.
3. linkedin_note:
   - LinkedIn connection request note. STRICT MAXIMUM 300 CHARACTERS (aim for 220-285 characters so it fits safely inside LinkedIn's 300-character limit). First-person English, specific and natural.
4. linkedin_dm:
   - Short LinkedIn follow-up DM after connecting (3-4 short sentences, <= 700 chars). Concrete, peer-level, ends with a low-friction question or call-to-action.
5. cold_email_subject:
   - Specific, non-spammy email subject line (under 65 characters) referencing the role or technical overlap.
6. cold_email_body:
   - Concise cold email (110-160 words, 3 short paragraphs): (a) direct context + why %s, (b) 1-2 concrete verified engineering proofs/metrics from the Master Profile, (c) clear, polite CTA. Sign off with %s.
7. follow_up_message:
   - Polite, concise follow-up message to send 5-7 days later if there is no reply (2-3 short sentences, adding value or reiterating a concrete fit angle without sounding pushy).

CANDIDATE MASTER PROFILE:
%s

TARGET JOB POSTING:
Title: %s
Company: %s
Location: %s
Description:
%s

OUTPUT FORMAT:
Return ONLY a strict, valid JSON object with no markdown fences, backticks, or extra text:
{
  "target_persona": "string",
  "key_hook": "string",
  "linkedin_note": "string",
  "linkedin_dm": "string",
  "cold_email_subject": "string",
  "cold_email_body": "string",
  "follow_up_message": "string"
}`,
		s.candidateName, title, company, location,
		unownedStr,
		company, company, company, s.candidateName,
		s.masterProfile,
		title, company, location, desc,
	)
}

func parseColdOutreachResult(text string, customUnowned ...string) (*ColdOutreachAssets, error) {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start == -1 || end == -1 || end < start {
		return nil, fmt.Errorf("no valid JSON found in cold outreach response")
	}

	var result ColdOutreachAssets
	if err := json.Unmarshal([]byte(text[start:end+1]), &result); err != nil {
		slog.Error("failed to unmarshal cold outreach json", "raw", text[start:end+1])
		return nil, fmt.Errorf("unmarshaling cold outreach json: %w", err)
	}

	result.TargetPersona = strings.TrimSpace(result.TargetPersona)
	result.KeyHook = strings.TrimSpace(result.KeyHook)
	result.LinkedInNote = strings.TrimSpace(result.LinkedInNote)
	result.LinkedInDM = strings.TrimSpace(result.LinkedInDM)
	result.ColdEmailSubject = strings.TrimSpace(result.ColdEmailSubject)
	result.ColdEmailBody = strings.TrimSpace(result.ColdEmailBody)
	result.FollowUpMessage = strings.TrimSpace(result.FollowUpMessage)

	requiredFields := []struct {
		name string
		val  string
	}{
		{"target_persona", result.TargetPersona},
		{"key_hook", result.KeyHook},
		{"linkedin_note", result.LinkedInNote},
		{"linkedin_dm", result.LinkedInDM},
		{"cold_email_subject", result.ColdEmailSubject},
		{"cold_email_body", result.ColdEmailBody},
		{"follow_up_message", result.FollowUpMessage},
	}
	for _, f := range requiredFields {
		if f.val == "" {
			return nil, fmt.Errorf("cold outreach validation: %s is empty", f.name)
		}
	}

	if result.Warnings == nil {
		result.Warnings = []string{}
	}

	if noteLen := utf8.RuneCountInString(result.LinkedInNote); noteLen > linkedInNoteMaxChars {
		slog.Warn("cold outreach linkedin_note exceeded 300-char limit", "length", noteLen)
		result.Warnings = append(result.Warnings, fmt.Sprintf("linkedin_note 300 karakter sınırını aşıyor (%d karakter) — göndermeden önce kısaltın", noteLen))
	}

	unowned := defaultUnownedTech
	if len(customUnowned) > 0 {
		unowned = customUnowned
	}
	sanitizeColdOutreachAssets(&result, unowned)

	return &result, nil
}

func sanitizeColdOutreachAssets(res *ColdOutreachAssets, unownedList []string) {
	detected := make(map[string]bool)
	checkField := func(fieldName, text string) {
		low := strings.ToLower(text)
		for _, bad := range unownedList {
			b := strings.ToLower(strings.TrimSpace(bad))
			if b != "" && containsTechToken(low, b) {
				key := fmt.Sprintf("%s:%s", fieldName, b)
				if !detected[key] {
					detected[key] = true
					slog.Warn("unowned technology detected in cold outreach text", "field", fieldName, "tech", b)
					res.Warnings = append(res.Warnings, fmt.Sprintf("%s içinde adayın profilinde yer almayan teknoloji tespit edildi: %s (gözden geçirin)", fieldName, b))
				}
			}
		}
	}

	checkField("Key Hook", res.KeyHook)
	checkField("LinkedIn Note", res.LinkedInNote)
	checkField("LinkedIn DM", res.LinkedInDM)
	checkField("Cold Email Subject", res.ColdEmailSubject)
	checkField("Cold Email Body", res.ColdEmailBody)
	checkField("Follow-up Message", res.FollowUpMessage)
}
