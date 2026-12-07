package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nabard-community/internal/db"
)

// newTestServer builds the API server with the payment webhook secret set.
func newTestServer(t *testing.T) *server {
	t.Helper()
	t.Setenv("PAYMENT_WEBHOOK_SECRET", "test-secret")
	return newServer(testPool(t), "")
}

// signBody computes the hex HMAC-SHA256 the developer's server sends.
func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// signedReq builds a validly signed webhook POST with a fresh timestamp.
func signedReq(t *testing.T, secret string, body []byte) *http.Request {
	t.Helper()
	return signedReqTo(t, secret, "/api/webhooks/payment", body)
}

func signedReqTo(t *testing.T, secret, path string, body []byte) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("X-Signature", signBody(secret, body))
	req.Header.Set("X-Sent-At", time.Now().UTC().Format(time.RFC3339))
	return req
}

func uniqueToken(t *testing.T) string {
	return fmt.Sprintf("wh-tok-%d", time.Now().UnixNano())
}

// cleanupToken removes the seeded row after the test.
func cleanupToken(t *testing.T, s *server, token string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(),
			`DELETE FROM payment_events WHERE purchase_token = $1`, token)
	})
}

func TestPaymentWebhookStoredAndDuplicate(t *testing.T) {
	s := newTestServer(t)
	token := uniqueToken(t)
	cleanupToken(t, s, token)

	body := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"38818255","itemId":"com.leme.coe.rechargegold.01","paidAt":%q}`,
		token, time.Now().UTC().Format(time.RFC3339)))

	req := signedReq(t, "test-secret", body)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stored"`) {
		t.Fatalf("first post: status=%d body=%s, want 200 stored", rec.Code, rec.Body.String())
	}

	req = signedReq(t, "test-secret", body)
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate"`) {
		t.Fatalf("resend: status=%d body=%s, want 200 duplicate", rec.Code, rec.Body.String())
	}
}

func TestPaymentWebhookBadSignature(t *testing.T) {
	s := newTestServer(t)
	body := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"38818255","itemId":"com.leme.coe.rechargegold.01","paidAt":%q}`,
		uniqueToken(t), time.Now().UTC().Format(time.RFC3339)))

	// Wrong secret.
	req := signedReq(t, "wrong-secret", body)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong secret: status=%d, want 401", rec.Code)
	}

	// Missing header entirely.
	req = httptest.NewRequest(http.MethodPost, "/api/webhooks/payment", bytes.NewReader(body))
	req.Header.Set("X-Sent-At", time.Now().UTC().Format(time.RFC3339))
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("missing signature: status=%d, want 401", rec.Code)
	}
}

func TestPaymentWebhookStaleTimestamp(t *testing.T) {
	s := newTestServer(t)
	body := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"38818255","itemId":"com.leme.coe.rechargegold.01","paidAt":%q}`,
		uniqueToken(t), time.Now().UTC().Format(time.RFC3339)))

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/payment", bytes.NewReader(body))
	req.Header.Set("X-Signature", signBody("test-secret", body))
	req.Header.Set("X-Sent-At", time.Now().Add(-10*time.Minute).UTC().Format(time.RFC3339))
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("stale timestamp: status=%d, want 403", rec.Code)
	}
}

func TestPaymentWebhookMissingFields(t *testing.T) {
	s := newTestServer(t)
	paidAt := time.Now().UTC().Format(time.RFC3339)

	cases := []struct {
		name string
		body string
	}{
		{"no purchaseToken", fmt.Sprintf(`{"uid":"38818255","itemId":"com.leme.coe.rechargegold.01","paidAt":%q}`, paidAt)},
		{"no uid", fmt.Sprintf(`{"purchaseToken":"x1","itemId":"com.leme.coe.rechargegold.01","paidAt":%q}`, paidAt)},
		{"no itemId", fmt.Sprintf(`{"purchaseToken":"x2","uid":"38818255","paidAt":%q}`, paidAt)},
		{"invalid paidAt", `{"purchaseToken":"x3","uid":"38818255","itemId":"com.leme.coe.rechargegold.01","paidAt":"yesterday"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.routes().ServeHTTP(rec, signedReq(t, "test-secret", []byte(c.body)))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestPaymentWebhookUnresolvableAmount(t *testing.T) {
	s := newTestServer(t)
	body := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"38818255","itemId":"com.leme.coe.unknown.item","paidAt":%q}`,
		uniqueToken(t), time.Now().UTC().Format(time.RFC3339)))

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReq(t, "test-secret", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unknown itemId; send amount or add price") {
		t.Errorf("body=%s, want the unknown-itemId error", rec.Body.String())
	}
}

func TestPaymentWebhookUsdNoRate(t *testing.T) {
	s := newTestServer(t)
	// Force "not configured" deterministically: an unparsable rate counts
	// as unconfigured.
	t.Setenv("YALDA_USD_RATE", "not-a-number")
	body := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"38818255","itemId":"com.leme.coe.rechargegold.01","amountUsd":2.99,"paidAt":%q}`,
		uniqueToken(t), time.Now().UTC().Format(time.RFC3339)))

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReq(t, "test-secret", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "USD rate not configured") {
		t.Errorf("body=%s, want the USD-rate error", rec.Body.String())
	}
}

func TestPaymentWebhookUsdConversion(t *testing.T) {
	s := newTestServer(t)
	t.Setenv("YALDA_USD_RATE", "100000")
	token := uniqueToken(t)
	cleanupToken(t, s, token)

	body := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"38818255","itemId":"com.leme.coe.rechargegold.01","amountUsd":2.99,"paidAt":%q}`,
		token, time.Now().UTC().Format(time.RFC3339)))

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReq(t, "test-secret", body))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stored"`) {
		t.Fatalf("status=%d body=%s, want 200 stored", rec.Code, rec.Body.String())
	}

	got, err := db.GetPaymentEventByToken(context.Background(), s.pool, token)
	if err != nil {
		t.Fatalf("GetPaymentEventByToken: %v", err)
	}
	if got.Amount != 299000 {
		t.Errorf("stored amount = %d, want 299000 (2.99 * 100000)", got.Amount)
	}
	if !got.Flagged {
		t.Error("stored flagged = false, want true (299000 != list price 35000)")
	}
}

func TestPaymentWebhookBodyTooLarge(t *testing.T) {
	s := newTestServer(t)
	body := bytes.Repeat([]byte("x"), 1<<20+1)

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReq(t, "test-secret", body))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body: status=%d, want 413", rec.Code)
	}
}

func TestPaymentWebhookDuplicateWithDifferentData(t *testing.T) {
	s := newTestServer(t)
	token := uniqueToken(t)
	cleanupToken(t, s, token)
	paidAt := time.Now().UTC().Format(time.RFC3339)

	first := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"uid-A","itemId":"com.leme.coe.rechargegold.01","paidAt":%q}`,
		token, paidAt))
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReq(t, "test-secret", first))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stored"`) {
		t.Fatalf("first post: status=%d body=%s, want 200 stored", rec.Code, rec.Body.String())
	}

	second := []byte(fmt.Sprintf(`{"purchaseToken":%q,"uid":"uid-B","amount":99999,"itemId":"com.leme.coe.rechargegold.01","paidAt":%q}`,
		token, paidAt))

	// Capture the log from here on: the conflicting payloads must be loudly
	// recorded (reconciliation evidence), not silently dropped.
	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReq(t, "test-secret", second))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate"`) {
		t.Fatalf("resend: status=%d body=%s, want 200 duplicate", rec.Code, rec.Body.String())
	}

	logLine := logBuf.String()
	for _, want := range []string{"uid=uid-A", "amount=35000", "uid=uid-B", "amount=99999"} {
		if !strings.Contains(logLine, want) {
			t.Errorf("mismatch log %q missing %q", logLine, want)
		}
	}

	got, err := db.GetPaymentEventByToken(context.Background(), s.pool, token)
	if err != nil {
		t.Fatalf("GetPaymentEventByToken: %v", err)
	}
	if got.GameUID != "uid-A" || got.Amount != 35000 {
		t.Errorf("stored row changed by duplicate: uid=%s amount=%d, want uid-A/35000", got.GameUID, got.Amount)
	}
}

func TestPaymentBatchMixed(t *testing.T) {
	s := newTestServer(t)
	token := uniqueToken(t)
	cleanupToken(t, s, token)
	paidAt := time.Now().UTC().Format(time.RFC3339)

	payload, err := json.Marshal(map[string]any{"events": []map[string]any{
		{"purchaseToken": token, "uid": "38818255", "itemId": "com.leme.coe.rechargegold.01", "paidAt": paidAt},
		{"purchaseToken": token, "uid": "38818255", "itemId": "com.leme.coe.rechargegold.01", "paidAt": paidAt},
		{"purchaseToken": "batch-unknown", "uid": "38818255", "itemId": "com.leme.coe.unknown.item", "paidAt": paidAt},
		{"purchaseToken": "batch-no-uid", "itemId": "com.leme.coe.rechargegold.01", "paidAt": paidAt},
	}})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReqTo(t, "test-secret", "/api/webhooks/payment/batch", payload))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}

	var resp struct {
		Stored     int `json:"stored"`
		Duplicates int `json:"duplicates"`
		Errors     []struct {
			PurchaseToken string `json:"purchaseToken"`
			Error         string `json:"error"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode batch body %q: %v", rec.Body.String(), err)
	}
	if resp.Stored != 1 || resp.Duplicates != 1 {
		t.Errorf("stored=%d duplicates=%d, want 1/1", resp.Stored, resp.Duplicates)
	}
	if len(resp.Errors) != 2 {
		t.Fatalf("errors=%+v, want 2 entries", resp.Errors)
	}
	byToken := map[string]string{}
	for _, e := range resp.Errors {
		byToken[e.PurchaseToken] = e.Error
	}
	if !strings.Contains(byToken["batch-unknown"], "unknown itemId") {
		t.Errorf("unknown-item error = %q, want the unknown-itemId message", byToken["batch-unknown"])
	}
	if byToken["batch-no-uid"] != "invalid uid" {
		t.Errorf("missing-uid error = %q, want \"invalid uid\"", byToken["batch-no-uid"])
	}

	// The one stored event must actually be in the db.
	got, err := db.GetPaymentEventByToken(context.Background(), s.pool, token)
	if err != nil {
		t.Fatalf("GetPaymentEventByToken: %v", err)
	}
	if got.Amount != 35000 {
		t.Errorf("stored amount = %d, want 35000", got.Amount)
	}
}

func TestPaymentBatchTooLarge(t *testing.T) {
	s := newTestServer(t)
	paidAt := time.Now().UTC().Format(time.RFC3339)

	events := make([]map[string]any, 1001)
	for i := range events {
		events[i] = map[string]any{
			"purchaseToken": fmt.Sprintf("too-many-%d", i),
			"uid":           "38818255",
			"itemId":        "com.leme.coe.rechargegold.01",
			"paidAt":        paidAt,
		}
	}
	payload, err := json.Marshal(map[string]any{"events": events})
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReqTo(t, "test-secret", "/api/webhooks/payment/batch", payload))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("1001 events: status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
}

func TestPaymentBatchMissingEvents(t *testing.T) {
	s := newTestServer(t)

	// A signed body without the events key must be rejected, never answered
	// with a silent 200 the sender could misread as "acknowledged".
	payload := []byte(`{}`)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReqTo(t, "test-secret", "/api/webhooks/payment/batch", payload))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty body: status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}

	payload = []byte(`{"event": []}`)
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReqTo(t, "test-secret", "/api/webhooks/payment/batch", payload))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("misspelled key: status=%d body=%s, want 400", rec.Code, rec.Body.String())
	}
}
