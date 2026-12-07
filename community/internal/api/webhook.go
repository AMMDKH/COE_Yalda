// Payment webhook API: the game's payment server POSTs every purchase here.
// Requests are authenticated with an HMAC-SHA256 signature (X-Signature) over
// the raw body and an X-Sent-At timestamp within ±5 minutes; storage is
// idempotent by purchaseToken, so the sender retries freely.
package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"nabard-community/internal/db"
	"nabard-community/internal/pricing"
)

const (
	// webhookBodyLimit caps a single webhook request body at 1 MB.
	webhookBodyLimit = 1 << 20
	// sentAtSkew is how far the sender's clock may drift from ours.
	sentAtSkew = 5 * time.Minute
)

// webhookEvent is one purchase as the developer's payment server sends it.
type webhookEvent struct {
	PurchaseToken string   `json:"purchaseToken"`
	UID           string   `json:"uid"`
	Email         string   `json:"email"`   // optional, <= 254
	Amount        *int64   `json:"amount"`  // Toman, optional
	AmountUSD     *float64 `json:"amountUsd"` // optional
	ItemID        string   `json:"itemId"`
	ServerID      *int     `json:"serverId"` // optional
	PaidAt        string   `json:"paidAt"`   // RFC3339
	Test          bool     `json:"test"`
}

// ingestError is a webhook failure that maps to a specific HTTP status.
type ingestError struct {
	status int
	msg    string
}

func (e *ingestError) Error() string { return e.msg }

func ingestErrorf(status int, format string, args ...any) *ingestError {
	return &ingestError{status: status, msg: fmt.Sprintf(format, args...)}
}

// validate checks the shape of one event and returns a client-facing error
// message, or "" when the event is well-formed.
func (we *webhookEvent) validate() string {
	if we.PurchaseToken == "" || len(we.PurchaseToken) > 512 {
		return "invalid purchaseToken"
	}
	if we.UID == "" || len(we.UID) > 64 {
		return "invalid uid"
	}
	if len(we.Email) > 254 {
		return "invalid email"
	}
	if we.ItemID == "" || len(we.ItemID) > 256 {
		return "invalid itemId"
	}
	if we.Amount != nil && *we.Amount <= 0 {
		return "invalid amount"
	}
	if we.AmountUSD != nil && *we.AmountUSD <= 0 {
		return "invalid amountUsd"
	}
	if _, err := time.Parse(time.RFC3339, we.PaidAt); err != nil {
		return "invalid paidAt"
	}
	return ""
}

// handlePaymentWebhook serves POST /api/webhooks/payment: validate the
// request envelope, then ingest exactly one event.
func (s *server) handlePaymentWebhook(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	body, err := readWebhookBody(w, r)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "body too large"})
		return
	}
	if authErr := checkWebhookAuth(r, body); authErr != nil {
		writeJSON(w, authErr.status, map[string]string{"error": authErr.msg})
		return
	}
	var we webhookEvent
	if err := json.Unmarshal(body, &we); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if msg := we.validate(); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}

	status, ingestErr := s.ingestEvent(r.Context(), &we, json.RawMessage(body))
	if ingestErr != nil {
		var ie *ingestError
		if errors.As(ingestErr, &ie) {
			writeJSON(w, ie.status, map[string]string{"error": ie.msg})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

// readWebhookBody reads the raw request body, enforcing the 1 MB cap.
func readWebhookBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > webhookBodyLimit {
		return nil, errBodyTooLarge
	}
	return body, nil
}

var errBodyTooLarge = errors.New("webhook: body too large")

// checkWebhookAuth verifies the signature and timestamp headers against the
// raw body. Failures carry their own status: 503 when the secret is not
// configured, 401 on a bad signature, 403 on a missing/stale timestamp.
func checkWebhookAuth(r *http.Request, body []byte) *ingestError {
	secret := os.Getenv("PAYMENT_WEBHOOK_SECRET")
	if secret == "" {
		return ingestErrorf(http.StatusServiceUnavailable, "webhook secret not configured")
	}
	sigHex := r.Header.Get("X-Signature")
	if sigHex == "" {
		return ingestErrorf(http.StatusUnauthorized, "missing signature")
	}
	got, err := hex.DecodeString(sigHex)
	if err != nil {
		return ingestErrorf(http.StatusUnauthorized, "bad signature")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	if !hmac.Equal(got, mac.Sum(nil)) {
		return ingestErrorf(http.StatusUnauthorized, "bad signature")
	}
	sentAt := r.Header.Get("X-Sent-At")
	if sentAt == "" {
		return ingestErrorf(http.StatusForbidden, "missing timestamp")
	}
	t, err := time.Parse(time.RFC3339, sentAt)
	if err != nil {
		return ingestErrorf(http.StatusForbidden, "bad timestamp")
	}
	drift := time.Since(t)
	if drift > sentAtSkew || drift < -sentAtSkew {
		return ingestErrorf(http.StatusForbidden, "stale timestamp")
	}
	return nil
}

// resolveAmount turns one event's itemId/amount/amountUsd fields into the
// Toman amount to store plus the review flag, per the spec's rules. Amount
// wins over amountUsd when both are sent.
func (s *server) resolveAmount(we *webhookEvent) (int64, bool, error) {
	if we.Amount != nil {
		return s.prices.Resolve(we.ItemID, we.Amount)
	}
	if we.AmountUSD != nil {
		rate, err := strconv.ParseFloat(os.Getenv("YALDA_USD_RATE"), 64)
		if err != nil || rate <= 0 {
			return 0, false, ingestErrorf(http.StatusBadRequest, "USD rate not configured")
		}
		toman, ok := pricing.USDToToman(*we.AmountUSD, rate)
		if !ok {
			return 0, false, ingestErrorf(http.StatusBadRequest, "USD rate not configured")
		}
		price, known := s.prices.Price(we.ItemID)
		return toman, !known || toman != price, nil
	}
	toman, flagged, err := s.prices.Resolve(we.ItemID, nil)
	if errors.Is(err, pricing.ErrUnresolvable) {
		return 0, false, ingestErrorf(http.StatusBadRequest, "unknown itemId; send amount or add price")
	}
	if err != nil {
		return 0, false, ingestErrorf(http.StatusBadRequest, "unknown itemId; send amount or add price")
	}
	return toman, flagged, nil
}

// ingestEvent stores one already-validated event and reports "stored" or
// "duplicate". On duplicate, a mismatch against the stored row is logged as
// evidence for reconciliation, never surfaced to the sender.
func (s *server) ingestEvent(ctx context.Context, we *webhookEvent, raw json.RawMessage) (string, error) {
	toman, flagged, err := s.resolveAmount(we)
	if err != nil {
		return "", err
	}
	paidAt, err := time.Parse(time.RFC3339, we.PaidAt)
	if err != nil {
		return "", ingestErrorf(http.StatusBadRequest, "invalid paidAt")
	}
	serverID := 0
	if we.ServerID != nil {
		serverID = *we.ServerID
	}

	ev := &db.PaymentEvent{
		PurchaseToken: we.PurchaseToken,
		GameUID:       we.UID,
		Email:         we.Email,
		Amount:        toman,
		ItemID:        we.ItemID,
		ServerID:      serverID,
		PaidAt:        paidAt,
		Test:          we.Test,
		Flagged:       flagged,
		Raw:           raw,
	}
	stored, err := db.InsertPaymentEvent(ctx, s.pool, ev)
	if err != nil {
		return "", ingestErrorf(http.StatusInternalServerError, "failed to store event")
	}
	if stored {
		return "stored", nil
	}

	prev, err := db.GetPaymentEventByToken(ctx, s.pool, we.PurchaseToken)
	if err != nil {
		return "", ingestErrorf(http.StatusInternalServerError, "failed to load event")
	}
	if prev.GameUID != we.UID || prev.Amount != toman || prev.ItemID != we.ItemID {
		log.Printf("webhook: duplicate purchase_token %q with different data: stored(uid=%s amount=%d item=%s) incoming(uid=%s amount=%d item=%s)",
			we.PurchaseToken, prev.GameUID, prev.Amount, prev.ItemID, we.UID, toman, we.ItemID)
	}
	return "duplicate", nil
}
