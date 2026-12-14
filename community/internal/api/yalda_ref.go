// Yalda referral API: POST /api/yalda/ref binds the signed-in user as the
// invitee behind an HMAC-signed invite code (first inviter wins, self-
// invites rejected). The inviter's reward (+1 fire level per valid invite,
// max 2) is applied lazily inside WithFireTx — never by this endpoint — so
// the browser cannot influence it. GET /api/yalda/purchases reports the
// signed-in user's own invite code and referral counts.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5"

	"nabard-community/internal/db"
)

// refSecret is the signing secret for referral codes. YALDA_REF_SECRET wins
// when set; otherwise the webhook secret is reused so the deployment needs
// no new environment variable. Never logged or returned.
func (s *server) refSecret() string {
	if v := os.Getenv("YALDA_REF_SECRET"); v != "" {
		return v
	}
	return os.Getenv("PAYMENT_WEBHOOK_SECRET")
}

// handleYaldaRefBind serves POST /api/yalda/ref (mounted behind requireUser)
// with body {"code": "<invite code>"}. The binding only records who invited
// whom; the reward itself is decided server-side when the invitee's signed
// webhook purchase arrives, so no client input can manufacture a level.
func (s *server) handleYaldaRefBind(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	email, ok := sessionEmail(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	secret := s.refSecret()
	if secret == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "referral not configured"})
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&body); err != nil || body.Code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing invite code"})
		return
	}
	inviterUID, valid := db.ParseYaldaRefCode(body.Code, secret)
	if !valid {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid invite code"})
		return
	}

	// Self-invite: the invitee's own linked uid is the code's uid.
	u, err := db.GetUserByEmail(r.Context(), s.pool, email)
	if err == nil && u.GameUID != "" && u.GameUID == inviterUID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "you cannot invite yourself"})
		return
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load profile"})
		return
	}

	inserted, err := db.BindYaldaRef(r.Context(), s.pool, email, inviterUID, s.now())
	if err != nil {
		log.Printf("yalda ref bind: invitee=%s: %v", email, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "bind failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already": !inserted})
}

// creditReferrer rewards the inviter behind the buyer's binding, if any.
// Eligibility mirrors creditFire: test and out-of-window purchases never
// count. All work happens inside the inviter's WithFireTx — resolving the
// pending binding, recording rewarded_at, and replaying the fire exactly —
// under the inviter's fire-row lock, so the max-2 cap holds even when two
// invitees buy at the same instant. Failures are logged, never surfaced:
// the binding stays pending and is retried lazily on the inviter's next
// access (see applyPendingRefRewards).
func (s *server) creditReferrer(ctx context.Context, buyerUID string) {
	var email string
	err := s.pool.QueryRow(ctx, `SELECT email FROM users WHERE game_uid = $1`, buyerUID).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return // account not linked yet; the lazy path picks it up later
	}
	if err != nil {
		log.Printf("webhook: referrer lookup uid=%s: %v", buyerUID, err)
		return
	}
	var inviter string
	err = s.pool.QueryRow(ctx, `SELECT inviter_uid FROM yalda_ref_bindings WHERE invitee_email = $1`, email).Scan(&inviter)
	if errors.Is(err, pgx.ErrNoRows) {
		return // buyer never accepted an invite
	}
	if err != nil {
		log.Printf("webhook: referrer binding uid=%s: %v", buyerUID, err)
		return
	}
	if inviter == buyerUID {
		return // self-binding cannot exist (bind rejects it); belt and braces
	}
	_, err = db.WithFireTx(ctx, s.pool, inviter, s.windowStart, s.windowEnd, s.now(),
		func(tx pgx.Tx, f *db.FireRow, created bool) (bool, error) { return false, nil })
	if err != nil {
		log.Printf("webhook: referral reward failed inviter=%s buyer=%s: %v", inviter, buyerUID, err)
	}
}
