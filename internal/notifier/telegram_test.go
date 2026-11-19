package notifier

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ulasdursun/job-hunter/internal/analyzer"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTelegramSendMasksTokenInURLError(t *testing.T) {
	secretToken := "123456789:AAFakeSecretToken_DO_NOT_LEAK"

	tg := &Telegram{
		token:  secretToken,
		chatID: "99999",
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				// Go http.Client.Do bunu *url.Error içine sarıp tam URL'yi gömer.
				return nil, context.DeadlineExceeded
			}),
		},
		apiBaseURL: "https://api.telegram.org",
	}

	err := tg.SendRaw(context.Background(), "hello")
	if err == nil {
		t.Fatal("expected error from failing HTTP transport, got nil")
	}

	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("telegram error leaked bot token: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "bot***/sendMessage") {
		t.Errorf("expected masked token in error message, got: %q", err.Error())
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected underlying context.DeadlineExceeded to remain inspectable, got: %v", err)
	}

	// Alt hata metni de yanlışlıkla token içerirse maskelenmeli
	tgInnerLeak := &Telegram{
		token:  secretToken,
		chatID: "99999",
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, &url.Error{
					Op:  "Post",
					URL: r.URL.String(),
					Err: errors.New("dial tcp failed for " + secretToken),
				}
			}),
		},
		apiBaseURL: "https://api.telegram.org",
	}
	err2 := tgInnerLeak.SendRaw(context.Background(), "hello")
	if err2 == nil {
		t.Fatal("expected error, got nil")
	}
	if strings.Contains(err2.Error(), secretToken) {
		t.Fatalf("telegram error leaked bot token from inner error: %q", err2.Error())
	}
}

func TestTelegramSendMasksTokenOnRequestCreationError(t *testing.T) {
	secretToken := "987654321:AnotherSecretToken"
	tg := &Telegram{
		token:      secretToken,
		chatID:     "99999",
		client:     &http.Client{},
		apiBaseURL: "http://[::1]:badport\n",
	}

	err := tg.SendRaw(context.Background(), "hello")
	if err == nil {
		t.Fatal("expected request creation error, got nil")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("request creation error leaked bot token: %q", err.Error())
	}
}

func TestTelegramFormatMessageHTMLEscaping(t *testing.T) {
	tg := &Telegram{token: "tok", chatID: "chat"}
	score := &analyzer.ScoreResult{
		MatchScore:    8.6,
		RoleFamily:    "primary",
		SkillOverlap:  []string{"Go <1.23>", "C++ & SQL"},
		MissingSkills: []string{"K8s > 1.30"},
		RedFlags:      []string{"<script>alert(1)</script>"},
		Reasoning:     "Strong fit & <clean> > average",
	}

	msg := tg.formatMessage(
		`Backend <Engineer> & "Lead"`,
		`Acme <Corp> & Sons`,
		`Berlin > Remote`,
		`https://example.com/job?id=1&ref="quoted"<tag>`,
		`greenhouse`,
		score,
	)

	mustContain := []string{
		`Acme &lt;Corp&gt; &amp; Sons`,
		`Backend &lt;Engineer&gt; &amp; "Lead"`,
		`Berlin &gt; Remote`,
		`Go &lt;1.23&gt;`,
		`C++ &amp; SQL`,
		`K8s &gt; 1.30`,
		`&lt;script&gt;alert(1)&lt;/script&gt;`,
		`Strong fit &amp; &lt;clean&gt; &gt; average`,
		`href="https://example.com/job?id=1&amp;ref=&quot;quoted&quot;&lt;tag&gt;"`,
	}
	for _, want := range mustContain {
		if !strings.Contains(msg, want) {
			t.Errorf("expected formatted message to contain %q, got:\n%s", want, msg)
		}
	}
}

func TestTelegramSendDailyDigestHTMLEscaping(t *testing.T) {
	var capturedText string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text      string `json:"text"`
			ParseMode string `json:"parse_mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("failed to decode payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.ParseMode != "HTML" {
			t.Errorf("expected parse_mode HTML, got %q", body.ParseMode)
		}
		capturedText = body.Text
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tg := &Telegram{
		token:      "test-token",
		chatID:     "12345",
		client:     srv.Client(),
		apiBaseURL: srv.URL,
	}

	err := tg.SendDailyDigest(context.Background(), 50, 3, 10, 37, []DailyDigestItem{
		{
			Company: "Alpha <Beta> & Co",
			Title:   "Data > Backend Engineer <Junior>",
			Score:   8.2,
			URL:     `https://jobs.example.com/apply?a=1&b="x">y`,
		},
	})
	if err != nil {
		t.Fatalf("SendDailyDigest returned unexpected error: %v", err)
	}

	mustContain := []string{
		`Alpha &lt;Beta&gt; &amp; Co`,
		`Data &gt; Backend Engineer &lt;Junior&gt;`,
		`href="https://jobs.example.com/apply?a=1&amp;b=&quot;x&quot;&gt;y"`,
	}
	for _, want := range mustContain {
		if !strings.Contains(capturedText, want) {
			t.Errorf("expected digest payload to contain %q, got:\n%s", want, capturedText)
		}
	}
}
