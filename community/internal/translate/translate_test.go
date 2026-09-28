package translate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeTranslateResponse is the canned JSON the mock Metis server returns.
const fakeTranslateResponse = `{
  "candidates": [{
    "content": {"role": "model", "parts": [{"text": "بهروزرسانی جدید جمعه منتشر میشود."}]},
    "finishReason": "STOP"
  }]
}`

// record holds the assertions a mock handler captured about a request.
type record struct {
	method  string
	path    string
	key     string
	ct      string
	body    generateContentRequest
	rawBody []byte
}

// TestTranslateSendsCorrectRequest pins the full wire format discovered from
// the Bazaar project's Metis usage: POST to
// /v1beta/models/gemini-2.5-pro:generateContent with the key in the
// x-goog-api-key header, the announcement as the user part and the fixed
// system prompt in systemInstruction — and asserts the Persian text that the
// canned response yields.
func TestTranslateSendsCorrectRequest(t *testing.T) {
	var got atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body generateContentRequest
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("mock: bad request body: %v", err)
		}
		got.Store(record{
			method:  r.Method,
			path:    r.URL.Path,
			key:     r.Header.Get("x-goog-api-key"),
			ct:      r.Header.Get("Content-Type"),
			body:    body,
			rawBody: raw,
		})
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, fakeTranslateResponse)
	}))
	defer server.Close()

	client := NewClient("tpsg-test-key-00000000000000000000000000", server.URL)
	out, err := client.TranslateENtoFA(context.Background(), "The new update launches on Friday.")
	if err != nil {
		t.Fatalf("TranslateENtoFA: %v", err)
	}
	if want := "بهروزرسانی جدید جمعه منتشر میشود."; out != want {
		t.Errorf("output = %q, want %q", out, want)
	}

	rec := got.Load().(record)
	if rec.method != http.MethodPost {
		t.Errorf("method = %q, want POST", rec.method)
	}
	if rec.path != generateContentPath {
		t.Errorf("path = %q, want %q", rec.path, generateContentPath)
	}
	if rec.key != "tpsg-test-key-00000000000000000000000000" {
		t.Errorf("x-goog-api-key = %q, want the configured key", rec.key)
	}
	if rec.ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", rec.ct)
	}
	if len(rec.body.Contents) != 1 {
		t.Fatalf("contents = %d entries, want 1", len(rec.body.Contents))
	}
	if got, want := rec.body.Contents[0].Parts[0].Text, "The new update launches on Friday."; got != want {
		t.Errorf("user part text = %q, want %q", got, want)
	}
	if rec.body.SystemInstruction == nil {
		t.Fatal("systemInstruction missing from request")
	}
	if got, want := rec.body.SystemInstruction.Parts[0].Text, systemPrompt; got != want {
		t.Errorf("system prompt = %q, want %q", got, want)
	}
	// The prompt must contain the announcement itself; this also guards
	// against a regression that drops the input text.
	if !strings.Contains(string(rec.rawBody), "The new update launches on Friday.") {
		t.Error("raw request body does not contain the announcement text")
	}
}

// TestTranslateRetriesThenSucceeds fails the first two attempts with 503s and
// serves a valid response on the third, asserting that TranslateENtoFA makes
// exactly maxAttempts calls (initial + 2 retries) and still succeeds.
func TestTranslateRetriesThenSucceeds(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"error": {"code": 503, "message": "overloaded"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, fakeTranslateResponse)
	}))
	defer server.Close()

	client := NewClient("tpsg-test-key", server.URL)
	out, err := client.TranslateENtoFA(context.Background(), "Server maintenance notice.")
	if err != nil {
		t.Fatalf("TranslateENtoFA: %v", err)
	}
	if !strings.Contains(out, "بهروزرسانی") {
		t.Errorf("output = %q, want the canned Persian text", out)
	}
	if got := attempts.Load(); got != 3 {
		t.Errorf("server saw %d requests, want 3 (initial + 2 retries)", got)
	}
}

// TestTranslateStopsOnClientError pins that a 401 (bad key) is not retried:
// the server must see exactly one request.
func TestTranslateStopsOnClientError(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"error": {"code": 401, "message": "invalid api key"}}`)
	}))
	defer server.Close()

	client := NewClient("tpsg-bad-key", server.URL)
	_, err := client.TranslateENtoFA(context.Background(), "Some announcement.")
	if err == nil {
		t.Fatal("TranslateENtoFA returned nil error, want 401 failure")
	}
	if !strings.Contains(err.Error(), "401") {
		t.Errorf("error = %q, want it to mention status 401", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Errorf("server saw %d requests, want 1 (401 must not be retried)", got)
	}
}

// TestTranslateHonoursContext pins that a cancelled context aborts the call
// instead of waiting out the retry backoff. The mock handler simulates a
// slow upstream that answers only after 2s; the client's 100ms context must
// abort the request well before that, with no retry.
func TestTranslateHonoursContext(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		// Hold the response until the client goes away or 2s pass, so the
		// handler never blocks server teardown.
		select {
		case <-r.Context().Done():
			return
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	client := NewClient("tpsg-test-key", server.URL)
	start := time.Now()
	_, err := client.TranslateENtoFA(ctx, "Some announcement.")
	if err == nil {
		t.Fatal("TranslateENtoFA returned nil error, want context failure")
	}
	if ctx.Err() == nil {
		t.Fatalf("context not cancelled, but TranslateENtoFA failed with %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("call took %s with a cancelled context; it should not wait out retries", elapsed)
	}
	if got := attempts.Load(); got != 1 {
		t.Errorf("server saw %d requests, want 1 (a cancelled context must not retry)", got)
	}
}

// TestNewFromEnv pins the environment contract: a missing METIS_API_KEY is
// an error, and METIS_ENDPOINT overrides the default base URL.
func TestNewFromEnv(t *testing.T) {
	t.Setenv("METIS_API_KEY", "")
	t.Setenv("METIS_ENDPOINT", "")
	if _, err := NewFromEnv(); err == nil {
		t.Error("NewFromEnv with unset METIS_API_KEY returned nil error")
	}

	t.Setenv("METIS_API_KEY", "tpsg-env-key")
	t.Setenv("METIS_ENDPOINT", "https://proxy.example.com/")
	c, err := NewFromEnv()
	if err != nil {
		t.Fatalf("NewFromEnv: %v", err)
	}
	if c.endpoint != "https://proxy.example.com" {
		t.Errorf("endpoint = %q, want trailing slash trimmed", c.endpoint)
	}
	if c.apiKey != "tpsg-env-key" {
		t.Errorf("apiKey = %q, want the env value", c.apiKey)
	}

	t.Setenv("METIS_ENDPOINT", "")
	c2, err := NewFromEnv()
	if err != nil {
		t.Fatalf("NewFromEnv: %v", err)
	}
	if c2.endpoint != defaultEndpoint {
		t.Errorf("endpoint = %q, want default %q", c2.endpoint, defaultEndpoint)
	}
}
