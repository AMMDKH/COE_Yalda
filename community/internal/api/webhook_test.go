package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/payment", bytes.NewReader(body))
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
	rec = httptest.NewRecorder()
	s.routes().ServeHTTP(rec, signedReq(t, "test-secret", second))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate"`) {
		t.Fatalf("resend: status=%d body=%s, want 200 duplicate", rec.Code, rec.Body.String())
	}

	got, err := db.GetPaymentEventByToken(context.Background(), s.pool, token)
	if err != nil {
		t.Fatalf("GetPaymentEventByToken: %v", err)
	}
	if got.GameUID != "uid-A" || got.Amount != 35000 {
		t.Errorf("stored row changed by duplicate: uid=%s amount=%d, want uid-A/35000", got.GameUID, got.Amount)
	}
}
