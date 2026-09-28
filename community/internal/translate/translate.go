// Package translate provides the AI translation client that converts
// announcement texts from English to Persian through the Metis proxy.
//
// # Endpoint discovery (recorded 2026-09-21)
//
// The Metis endpoint and auth format were discovered in the existing Bazaar
// Auto-Reply project (C:\Users\CafeBazaar\config.py and
// pages\1_Setup.py) and verified against the installed google-generativeai
// SDK's REST transport:
//
//   - Base URL:    https://api.metisai.ir        (METIS_API_URL in config.py)
//   - Request URL: {endpoint}/v1beta/models/gemini-2.5-pro:generateContent
//     The "/v1beta/{model=models/*}:generateContent" path template comes from
//     the SDK's generativelanguage_v1beta REST transport (rest_base.py);
//     the Bazaar app configures genai with api_key=..., transport="rest"
//     and ClientOptions(api_endpoint=METIS_API_URL).
//   - Auth header: x-goog-api-key: <key>
//     google.auth.api_key.Credentials applies the configured API key to the
//     x-goog-api-key header on every REST request.
//   - Key format:  Metis-issued keys use a "tpsg-" prefix (~35 chars).
//     The key is NEVER stored in code: it is read from the METIS_API_KEY
//     environment variable at runtime.
//   - Model:       gemini-2.5-pro (METIS_MODEL in config.py)
//
// Requests are JSON generateContent bodies with a systemInstruction; the
// translated text is taken from the first candidate's text parts.
package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	// defaultEndpoint is the Metis proxy base URL (METIS_API_URL in the
	// Bazaar project's config.py). Overridable via METIS_ENDPOINT.
	defaultEndpoint = "https://api.metisai.ir"

	// modelName is the Gemini model served by the Metis proxy
	// (METIS_MODEL in config.py).
	modelName = "gemini-2.5-pro"

	// generateContentPath is the generateContent REST path template of the
	// Gemini API (v1beta), which the Metis proxy mirrors.
	generateContentPath = "/v1beta/models/" + modelName + ":generateContent"

	// systemPrompt is the fixed translation system prompt (global
	// constraint; must be used verbatim).
	systemPrompt = "You are a professional game translator. Translate the following announcement for a Persian strategy-game website. Keep game terms natural for Iranian players. Output only the Persian text."

	// maxAttempts is the initial attempt plus the 2 retries required by the
	// global constraints.
	maxAttempts = 3

	// retryBackoff is the fixed 1s pause between attempts (global
	// constraint). The pause is skipped when the context is already done.
	retryBackoff = 1 * time.Second

	// requestTimeout bounds a single HTTP round trip.
	requestTimeout = 30 * time.Second

	// maxBodyBytes caps the response body we are willing to read.
	maxBodyBytes = 1 << 20
)

// Client calls the Metis proxy to translate English announcements into
// Persian. It holds no state beyond the configured key, endpoint and HTTP
// client, so one Client is safe for concurrent use.
type Client struct {
	apiKey   string
	endpoint string
	hc       *http.Client
}

// NewClient returns a Client for the given Metis API key and base endpoint.
// The endpoint may carry a trailing slash; it is normalized internally.
func NewClient(apiKey, endpoint string) *Client {
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	return &Client{
		apiKey:   apiKey,
		endpoint: strings.TrimRight(endpoint, "/"),
		hc:       &http.Client{Timeout: requestTimeout},
	}
}

// NewFromEnv builds a Client from the METIS_API_KEY and METIS_ENDPOINT
// environment variables. METIS_ENDPOINT is optional and defaults to
// https://api.metisai.ir; a missing key is an error.
func NewFromEnv() (*Client, error) {
	key := os.Getenv("METIS_API_KEY")
	if key == "" {
		return nil, errors.New("translate: METIS_API_KEY is not set")
	}
	return NewClient(key, os.Getenv("METIS_ENDPOINT")), nil
}

// TranslateENtoFA builds a client from the environment and translates text
// from English to Persian (see Client.TranslateENtoFA).
func TranslateENtoFA(ctx context.Context, text string) (string, error) {
	c, err := NewFromEnv()
	if err != nil {
		return "", err
	}
	return c.TranslateENtoFA(ctx, text)
}

// TranslateENtoFA translates an English announcement into Persian via the
// Metis proxy and returns the Persian text only. It makes up to 3 attempts
// (the initial call plus 2 retries) with a fixed 1s backoff between them.
// Transport errors, 429s and 5xx responses are retried; other failures
// (bad key, malformed request) are returned immediately. The retry pauses
// honour context cancellation, and a cancelled context aborts the call.
func (c *Client) TranslateENtoFA(ctx context.Context, text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", errors.New("translate: empty input text")
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("translate: attempt %d: %w", attempt, err)
		}

		out, err := c.translateOnce(ctx, text)
		if err == nil {
			return out, nil
		}
		lastErr = err

		if !retryable(err) || attempt == maxAttempts {
			break
		}

		// Fixed 1s backoff, but wake early when the context is done.
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("translate: attempt %d: %w", attempt, ctx.Err())
		case <-time.After(retryBackoff):
		}
	}
	return "", fmt.Errorf("translate: %w", lastErr)
}

// translateOnce performs a single generateContent request and extracts the
// translated text from the response.
func (c *Client) translateOnce(ctx context.Context, text string) (string, error) {
	body, err := json.Marshal(generateContentRequest{
		Contents: []content{{
			Role:  "user",
			Parts: []part{{Text: text}},
		}},
		SystemInstruction: &content{
			Parts: []part{{Text: systemPrompt}},
		},
	})
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.endpoint+generateContentPath, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", c.apiKey)

	resp, err := c.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("post %s: %w", c.endpoint+generateContentPath, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return "", fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return "", &httpError{status: resp.StatusCode, body: string(respBody)}
	}

	var parsed generateContentResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	if parsed.Error != nil {
		return "", fmt.Errorf("api error %d: %s", parsed.Error.Code, parsed.Error.Message)
	}
	if len(parsed.Candidates) == 0 {
		return "", errors.New("no candidates in response")
	}
	cand := parsed.Candidates[0]
	if cand.FinishReason == "SAFETY" {
		return "", fmt.Errorf("blocked by safety filters (finishReason %s)", cand.FinishReason)
	}

	var sb strings.Builder
	for _, p := range cand.Content.Parts {
		sb.WriteString(p.Text)
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", errors.New("empty translation in response")
	}
	return out, nil
}

// retryable reports whether an error from translateOnce is worth retrying:
// transport failures, rate limiting and server errors. Client errors such as
// 400/401/403 are permanent and are returned to the caller immediately.
func retryable(err error) bool {
	var he *httpError
	if errors.As(err, &he) {
		return he.status == http.StatusTooManyRequests || he.status >= 500
	}
	return true
}

// httpError is a non-200 HTTP response.
type httpError struct {
	status int
	body   string
}

func (e *httpError) Error() string {
	return fmt.Sprintf("http %d: %s", e.status, truncate(e.body, 200))
}

// truncate shortens s to at most n runes.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// generateContentRequest mirrors the Gemini v1beta generateContent JSON body
// as served by the Metis proxy.
type generateContentRequest struct {
	Contents          []content `json:"contents"`
	SystemInstruction *content  `json:"systemInstruction,omitempty"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

type part struct {
	Text string `json:"text"`
}

// generateContentResponse mirrors the relevant fields of the Gemini
// generateContent JSON response.
type generateContentResponse struct {
	Candidates []candidate `json:"candidates"`
	Error      *apiError   `json:"error,omitempty"`
}

type candidate struct {
	Content      content `json:"content"`
	FinishReason string  `json:"finishReason"`
}

type apiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
