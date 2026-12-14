// Yalda referral bindings: an invitee account (email) is bound to the
// inviter's game uid via an HMAC-signed code, first inviter wins. A binding
// is rewarded (+1 fire level to the inviter) when the invitee makes ANY
// in-window non-test purchase at or after accepting the invite; the reward
// is a timestamped op in the chronological fire replay, so midnight drops
// and claims stay exact. Max YaldaRefCap rewarded invites per inviter.
package db

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// YaldaRefCap is the maximum number of rewarded invites per inviter.
const YaldaRefCap = 2

// YaldaRefCode signs a uid into a shareable invite code: "<uid>-<12 hex
// chars of HMAC>". Uids are numeric, so splitting at the last '-' is
// unambiguous. The secret must be non-empty; callers guard that.
func YaldaRefCode(uid, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("yalda-ref:" + uid))
	return uid + "-" + hex.EncodeToString(mac.Sum(nil))[:12]
}

// ParseYaldaRefCode verifies a code and returns the inviter uid it signs.
func ParseYaldaRefCode(code, secret string) (string, bool) {
	i := strings.LastIndex(code, "-")
	if i <= 0 || i == len(code)-1 {
		return "", false
	}
	uid := code[:i]
	if YaldaRefCode(uid, secret) != code {
		return "", false
	}
	return uid, true
}

// BindYaldaRef records the binding with the given accept time (the server's
// clock, so tests can pin it). One binding per invitee account, first
// inviter wins; inserted=false when the invitee was already bound (to this
// inviter or another — deliberately not distinguished).
func BindYaldaRef(ctx context.Context, q queryer, inviteeEmail, inviterUID string, now time.Time) (inserted bool, err error) {
	tag, err := q.Exec(ctx, `
		INSERT INTO yalda_ref_bindings (invitee_email, inviter_uid, accepted_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (invitee_email) DO NOTHING`,
		inviteeEmail, inviterUID, now,
	)
	if err != nil {
		return false, fmt.Errorf("bind yalda ref: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// YaldaRefState is the inviter's referral summary for the page.
type YaldaRefState struct {
	Invited  int
	Rewarded int
}

// YaldaRefStateOf counts the inviter's bindings and rewarded bindings.
func YaldaRefStateOf(ctx context.Context, q queryer, inviterUID string) (YaldaRefState, error) {
	var st YaldaRefState
	err := q.QueryRow(ctx, `
		SELECT COUNT(*), COUNT(rewarded_at)
		FROM yalda_ref_bindings
		WHERE inviter_uid = $1`, inviterUID,
	).Scan(&st.Invited, &st.Rewarded)
	if err != nil {
		return YaldaRefState{}, fmt.Errorf("yalda ref state: %w", err)
	}
	return st, nil
}

// applyPendingRefRewards resolves the inviter's pending bindings inside the
// caller's transaction, which MUST hold the inviter's fire-row lock (see
// WithFireTx): that lock serializes referral application per inviter, so
// concurrent invitee webhooks can never exceed the cap. A binding becomes
// rewarded when the invitee's account has a linked game uid and ANY
// in-window non-test purchase paid at or after accepting the invite; the
// earliest qualifying purchase is recorded. Oldest-accepted first, until
// YaldaRefCap rewarded total. Returns the number newly rewarded.
func applyPendingRefRewards(ctx context.Context, tx pgx.Tx, inviterUID string, windowStart, windowEnd time.Time) (int, error) {
	rows, err := tx.Query(ctx, `
		SELECT invitee_email, accepted_at, rewarded_at IS NOT NULL
		FROM yalda_ref_bindings
		WHERE inviter_uid = $1
		ORDER BY accepted_at, invitee_email`, inviterUID)
	if err != nil {
		return 0, fmt.Errorf("list yalda refs: %w", err)
	}
	type ref struct {
		email    string
		accepted time.Time
		rewarded bool
	}
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.email, &r.accepted, &r.rewarded); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan yalda ref: %w", err)
		}
		refs = append(refs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate yalda refs: %w", err)
	}

	rewarded := 0
	for _, r := range refs {
		if r.rewarded {
			rewarded++
		}
	}
	if rewarded >= YaldaRefCap {
		return 0, nil
	}

	applied := 0
	for _, r := range refs {
		if r.rewarded {
			continue
		}
		if rewarded+applied >= YaldaRefCap {
			break // cap reached; later invites stay pending
		}
		var inviteeUID string
		err := tx.QueryRow(ctx, `SELECT game_uid FROM users WHERE email = $1`, r.email).Scan(&inviteeUID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // invitee account gone or never registered
		}
		if err != nil {
			return applied, fmt.Errorf("resolve yalda invitee: %w", err)
		}
		if inviteeUID == "" {
			continue // no game account linked yet; retried lazily
		}
		var paidAt time.Time
		err = tx.QueryRow(ctx, `
			SELECT MIN(paid_at)
			FROM payment_events
			WHERE game_uid = $1 AND test = false
			  AND paid_at >= $2 AND paid_at < $3 AND paid_at >= $4`,
			inviteeUID, windowStart, windowEnd, r.accepted,
		).Scan(&paidAt)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // no qualifying purchase yet
		}
		if err != nil {
			return applied, fmt.Errorf("resolve yalda invitee purchase: %w", err)
		}
		tag, err := tx.Exec(ctx, `
			UPDATE yalda_ref_bindings SET rewarded_at = $2
			WHERE invitee_email = $1 AND rewarded_at IS NULL`,
			r.email, paidAt)
		if err != nil {
			return applied, fmt.Errorf("reward yalda ref: %w", err)
		}
		if tag.RowsAffected() > 0 {
			applied++
		}
	}
	return applied, nil
}
