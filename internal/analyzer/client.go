package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"
)

type Provider string

const (
	ProviderGemini     Provider = "gemini"
	ProviderGroq       Provider = "groq"
	ProviderOpenAIComp Provider = "openai_compat"
)

const (
	groqAPIURL   = "https://api.groq.com/openai/v1/chat/completions"
	geminiAPIURL = "https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent"
)

// providerEndpoint represents a single API key + model + endpoint URL in the failover chain.
type providerEndpoint struct {
	provider Provider
	apiKey   string
	model    string
	baseURL  string
	label    string
}

// collectEnvKeys reads primary and numbered/comma-separated env vars (e.g. GEMINI_API_KEY, GEMINI_API_KEY_2 .. _5).
func collectEnvKeys(baseEnv string) []string {
	var raw []string
	seen := make(map[string]bool)
	for _, envName := range []string{baseEnv, baseEnv + "_2", baseEnv + "_3", baseEnv + "_4", baseEnv + "_5"} {
		val := strings.TrimSpace(os.Getenv(envName))
		if val == "" {
			continue
		}
		for _, part := range strings.Split(val, ",") {
			k := strings.TrimSpace(part)
			if k != "" && !seen[k] {
				seen[k] = true
				raw = append(raw, k)
			}
		}
	}
	return raw
}

// buildFailoverChain constructs an ordered slice of Gemini, Groq (gpt-oss-120b + qwen3.8-27b),
// and optional Mistral/Cerebras/OpenRouter endpoints from environment variables.
func buildFailoverChain(cfgModel string) []providerEndpoint {
	geminiKeys := collectEnvKeys("GEMINI_API_KEY")
	groqKeys := collectEnvKeys("GROQ_API_KEY")
	mistralKeys := collectEnvKeys("MISTRAL_API_KEY")
	cerebrasKeys := collectEnvKeys("CEREBRAS_API_KEY")
	openrouterKeys := collectEnvKeys("OPENROUTER_API_KEY")

	geminiModel := "gemini-flash-lite-latest"
	if cfgModel != "" && strings.HasPrefix(cfgModel, "gemini") {
		geminiModel = cfgModel
	}

	chain := make([]providerEndpoint, 0)
	for idx, k := range geminiKeys {
		chain = append(chain, providerEndpoint{
			provider: ProviderGemini,
			apiKey:   k,
			model:    geminiModel,
			baseURL:  geminiAPIURL,
			label:    fmt.Sprintf("gemini#%d", idx+1),
		})
	}

	for idx, k := range groqKeys {
		chain = append(chain,
			providerEndpoint{
				provider: ProviderGroq,
				apiKey:   k,
				model:    "openai/gpt-oss-120b",
				baseURL:  groqAPIURL,
				label:    fmt.Sprintf("groq#%d(gpt-oss-120b)", idx+1),
			},
			providerEndpoint{
				provider: ProviderGroq,
				apiKey:   k,
				model:    "qwen/qwen3.8-27b",
				baseURL:  groqAPIURL,
				label:    fmt.Sprintf("groq#%d(qwen3.8-27b)", idx+1),
			},
		)
	}

	for idx, k := range mistralKeys {
		chain = append(chain, providerEndpoint{
			provider: ProviderOpenAIComp,
			apiKey:   k,
			model:    "mistral-small-latest",
			baseURL:  "https://api.mistral.ai/v1/chat/completions",
			label:    fmt.Sprintf("mistral#%d", idx+1),
		})
	}

	for idx, k := range cerebrasKeys {
		chain = append(chain, providerEndpoint{
			provider: ProviderOpenAIComp,
			apiKey:   k,
			model:    "llama3.1-8b",
			baseURL:  "https://api.cerebras.ai/v1/chat/completions",
			label:    fmt.Sprintf("cerebras#%d", idx+1),
		})
	}

	for idx, k := range openrouterKeys {
		chain = append(chain, providerEndpoint{
			provider: ProviderOpenAIComp,
			apiKey:   k,
			model:    "meta-llama/llama-3.3-70b-instruct:free",
			baseURL:  "https://openrouter.ai/api/v1/chat/completions",
			label:    fmt.Sprintf("openrouter#%d", idx+1),
		})
	}

	return chain
}

var (
	sharedLimiterMu sync.Mutex
	sharedLimiter   *rate.Limiter
	sharedRPM       int
)

// SharedRateLimiter returns a process-wide rate limiter shared between GeminiAnalyzer and TailorService
// so concurrent scoring and CV/interview generation calls respect the same API key pool quota.
func SharedRateLimiter(rpm int) *rate.Limiter {
	if rpm <= 0 {
		rpm = 30
	}
	sharedLimiterMu.Lock()
	defer sharedLimiterMu.Unlock()
	if sharedLimiter == nil || sharedRPM != rpm {
		interval := time.Duration(60000/rpm) * time.Millisecond
		if interval <= 0 {
			interval = time.Millisecond
		}
		sharedLimiter = rate.NewLimiter(rate.Every(interval), 1)
		sharedRPM = rpm
	}
	return sharedLimiter
}

// LLMClient manages failover, retry loops, shared rate limiting, and HTTP requests across multi-provider AI endpoints.
type LLMClient struct {
	endpoints   []providerEndpoint
	cursor      atomic.Uint64
	client      *http.Client
	limiter     *rate.Limiter
	baseBackoff time.Duration
}

// NewLLMClient creates a failover AI client with specified timeout and configured model.
func NewLLMClient(cfgModel string, timeout time.Duration, rpm ...int) *LLMClient {
	var lim *rate.Limiter
	if len(rpm) > 0 && rpm[0] > 0 {
		lim = SharedRateLimiter(rpm[0])
	}
	return &LLMClient{
		endpoints: buildFailoverChain(cfgModel),
		client:    &http.Client{Timeout: timeout},
		limiter:   lim,
	}
}

// SetRateLimiter attaches a rate limiter to the client.
func (c *LLMClient) SetRateLimiter(lim *rate.Limiter) {
	if c != nil {
		c.limiter = lim
	}
}

// EndpointsCount returns the number of active endpoints in failover chain.
func (c *LLMClient) EndpointsCount() int {
	return len(c.endpoints)
}

// EndpointLabels returns human-readable labels of the failover chain.
func (c *LLMClient) EndpointLabels() []string {
	labels := make([]string, len(c.endpoints))
	for i, ep := range c.endpoints {
		labels[i] = ep.label
	}
	return labels
}

// Generate executes prompt with failover rotation and exponential backoff retry.
// Optional temperature defaults to 0.25 if omitted (scoring passes 0.10, tailoring/interview passes 0.25).
func (c *LLMClient) Generate(ctx context.Context, prompt string, maxTokens int, temperature ...float64) (string, error) {
	n := len(c.endpoints)
	if n == 0 {
		return "", fmt.Errorf("missing AI API key (set GEMINI_API_KEY or GROQ_API_KEY in .env)")
	}

	temp := 0.25
	if len(temperature) > 0 && temperature[0] >= 0 {
		temp = temperature[0]
	}

	var lastErr error
	maxRounds := 2
	// skipEndpoints, bu çağrıda 413 (Payload Too Large / TPM aşımı) dönen istasyonları işaretler;
	// aynı istasyonda tekrar denemek/uyumak yerine sıradaki istasyona hemen geçilir.
	skipEndpoints := make([]bool, n)
	for round := 0; round < maxRounds; round++ {
		startIdx := int(c.cursor.Load() % uint64(n))
		sawRetryable := false

		for step := 0; step < n; step++ {
			idx := (startIdx + step) % n
			if skipEndpoints[idx] {
				continue
			}
			ep := c.endpoints[idx]

			// Her HTTP denemesi, yedek anahtarlar dahil, ayrı kota tüketir.
			if c.limiter != nil {
				if err := c.limiter.Wait(ctx); err != nil {
					return "", fmt.Errorf("rate limiter: %w", err)
				}
			}

			var rawText string
			var err error

			if ep.provider == ProviderGemini {
				rawText, err = c.callGemini(ctx, ep, prompt, maxTokens, temp)
			} else {
				rawText, err = c.callGroq(ctx, ep, prompt, maxTokens, temp)
			}

			if err == nil {
				if step > 0 {
					slog.Info("ai failover: yedek istasyon ile başarılı oldu", "endpoint", ep.label)
				}
				return rawText, nil
			}
			lastErr = err

			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			payloadTooLarge := isPayloadTooLarge(err)
			if payloadTooLarge {
				skipEndpoints[idx] = true
			} else if isFailoverRetryable(ctx, err) {
				sawRetryable = true
			} else {
				// Yetki hatasında diğer anahtar geçerli olabilir. Bozuk isteği tekrar yayma.
				var httpErr *httpStatusError
				if errors.As(err, &httpErr) && httpErr.Status != http.StatusUnauthorized && httpErr.Status != http.StatusForbidden {
					return "", err
				}
			}

			nextIdx := (idx + 1) % n
			hasRemaining := false
			for probe := 1; probe < n; probe++ {
				cand := (idx + probe) % n
				if !skipEndpoints[cand] {
					nextIdx = cand
					hasRemaining = true
					break
				}
			}
			c.cursor.Store(uint64(nextIdx))

			if hasRemaining && step+1 < n {
				slog.Warn("ai failover: istasyon meşgul/limitli, sıradaki yedek anahtara geçiliyor...",
					"failed_endpoint", ep.label,
					"next_endpoint", c.endpoints[nextIdx].label,
					"payload_too_large", payloadTooLarge,
				)
				continue
			}

			if payloadTooLarge && !hasRemaining && !sawRetryable {
				return "", err
			}

			if sawRetryable {
				if round+1 < maxRounds {
					unit := c.baseBackoff
					if unit <= 0 {
						unit = 3 * time.Second
					}
					backoff := time.Duration(round+1) * unit
					slog.Warn("ai failover: tüm istasyonlar meşgul (429/503), bekleniyor...",
						"round", round+1,
						"wait", backoff.String(),
					)
					select {
					case <-time.After(backoff):
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
			} else {
				return "", err
			}
		}
	}

	return "", fmt.Errorf("%w: all %d AI endpoints busy or rate-limited after %d rounds (last: %v)", ErrAIBusy, n, maxRounds, lastErr)
}

func (c *LLMClient) callGemini(ctx context.Context, ep providerEndpoint, prompt string, maxTokens int, temperature float64) (string, error) {
	reqURL := fmt.Sprintf(geminiAPIURL, ep.model)

	if maxTokens <= 0 {
		maxTokens = 2000
	}

	reqPayload := map[string]any{
		"contents": []map[string]any{
			{
				"parts": []map[string]any{
					{"text": prompt},
				},
			},
		},
		"generationConfig": map[string]any{
			"temperature":      temperature,
			"maxOutputTokens":  maxTokens,
			"responseMimeType": "application/json",
		},
	}

	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return "", fmt.Errorf("marshaling gemini payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("creating gemini request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", ep.apiKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("gemini http call: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", newStatusError("gemini", resp)
	}

	var geminiResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&geminiResp); err != nil {
		return "", fmt.Errorf("decoding gemini response: %w", err)
	}

	if len(geminiResp.Candidates) == 0 || len(geminiResp.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("empty gemini response candidates")
	}

	var sb strings.Builder
	for _, part := range geminiResp.Candidates[0].Content.Parts {
		if part.Text != "" {
			sb.WriteString(part.Text)
		}
	}
	combined := sb.String()
	if strings.TrimSpace(combined) == "" {
		return "", fmt.Errorf("empty gemini response text parts")
	}

	return combined, nil
}

func (c *LLMClient) callGroq(ctx context.Context, ep providerEndpoint, prompt string, maxTokens int, temperature float64) (string, error) {
	if maxTokens <= 0 {
		maxTokens = 2000
	}
	// Groq ve reasoning modellerinde (gpt-oss-120b, qwen3.8-27b) düşünme tokenları bütçeyi tüketebileceği için alt sınır uygulanır.
	if (ep.provider == ProviderGroq || strings.Contains(ep.model, "gpt-oss") || strings.Contains(ep.model, "qwen3")) && maxTokens < 1800 {
		maxTokens = 1800
	}

	reqBody := map[string]any{
		"model": ep.model,
		"messages": []map[string]any{
			{
				"role":    "user",
				"content": prompt,
			},
		},
		"max_tokens":  maxTokens,
		"temperature": temperature,
		"response_format": map[string]any{
			"type": "json_object",
		},
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshaling %s payload: %w", ep.provider, err)
	}

	targetURL := ep.baseURL
	if targetURL == "" {
		targetURL = groqAPIURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("creating %s request: %w", ep.provider, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ep.apiKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s http call: %w", ep.provider, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", newStatusError(string(ep.provider), resp)
	}

	var apiResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		return "", fmt.Errorf("decoding %s response: %w", ep.provider, err)
	}

	if len(apiResp.Choices) == 0 {
		return "", fmt.Errorf("empty %s response", ep.provider)
	}

	return apiResp.Choices[0].Message.Content, nil
}

// isFailoverRetryable, 429/500/502/503/504 HTTP durumları ile üst context iptal edilmemişken
// oluşan HTTP client timeout / ağ hatalarını geçici ve failover yapılabilir sayar.
func isFailoverRetryable(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if isRetryable(err) {
		return true
	}
	var se *httpStatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusInternalServerError, http.StatusBadGateway, http.StatusGatewayTimeout, http.StatusRequestEntityTooLarge:
			return true
		}
		return false
	}
	if ctx != nil && ctx.Err() == nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return true
		}
		var netErr net.Error
		if errors.As(err, &netErr) {
			return true
		}
	}
	return false
}
