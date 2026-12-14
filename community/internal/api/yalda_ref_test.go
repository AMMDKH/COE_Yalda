// Yalda referral tests: binding validation (self/tampered/first-wins) and
// the reward engine — an invite counts only when the invited user makes ANY
// in-window non-test purchase at/after accepting; each valid invite is +1
// fire level, max 2, applied as a timestamped op in the exact chronological
// replay (so midnight drops and claims stay correct).
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nabard-community/internal/auth"
	"nabard-community/internal/db"
)

const testRefSecret = "test-ref-secret"

// refServer builds a fire server with a deterministic referral secret.
func refServer(t *testing.T, now time.Time) *server {
	t.Helper()
	s := yaldaFireServer(t, now)
	t.Setenv("YALDA_REF_SECRET", testRefSecret)
	return s
}

// refCleanup removes referral rows created by a test.
func refCleanup(t *testing.T, s *server, emails ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, e := range emails {
			_, _ = s.pool.Exec(context.Background(), `DELETE FROM yalda_ref_bindings WHERE invitee_email = $1`, e)
		}
	})
}

// refBind performs POST /api/yalda/ref as the invitee.
func refBind(t *testing.T, s *server, email, code string) (int, map[string]any) {
	t.Helper()
	body := fmt.Sprintf(`{"code":%q}`, code)
	req := httptest.NewRequest(http.MethodPost, "/api/yalda/ref", strings.NewReader(body))
	token, err := auth.SignUserToken(email)
	if err != nil {
		t.Fatalf("SignUserToken: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode ref bind body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, out
}

// TestYaldaRefBindAndShareCode: binding succeeds, the inviter's GET reports
// the invite count and a share code that verifies back to the uid.
func TestYaldaRefBindAndShareCode(t *testing.T) {
	now := iran(2026, 12, 14, 23, 0)
	s := refServer(t, now)
	inviter := fmt.Sprintf("ref-inv-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-invitee-%d@example.com", time.Now().UnixNano())
	const inviterUID = "900101"
	seedYaldaUser(t, s, inviter, inviterUID)
	seedYaldaUser(t, s, invitee, "900102")
	cleanYaldaFire(t, s, inviterUID)
	refCleanup(t, s, invitee)

	code := db.YaldaRefCode(inviterUID, testRefSecret)
	status, body := refBind(t, s, invitee, code)
	if status != http.StatusOK || body["ok"] != true || body["already"] != false {
		t.Fatalf("bind: status=%d body=%v, want 200 ok already=false", status, body)
	}

	_, st := fireGet(t, s, inviter)
	if st.RefInvited != 1 || st.RefRewarded != 0 || st.RefCap != 2 {
		t.Errorf("inviter ref state: invited=%d rewarded=%d cap=%d, want 1/0/2",
			st.RefInvited, st.RefRewarded, st.RefCap)
	}
	if st.RefCode != code {
		t.Errorf("refCode=%q, want %q", st.RefCode, code)
	}
	if uid, ok := db.ParseYaldaRefCode(st.RefCode, testRefSecret); !ok || uid != inviterUID {
		t.Errorf("refCode does not parse back to %s: uid=%q ok=%v", inviterUID, uid, ok)
	}

	// Re-binding the same code is idempotent.
	status, body = refBind(t, s, invitee, code)
	if status != http.StatusOK || body["already"] != true {
		t.Errorf("rebind: status=%d body=%v, want 200 already=true", status, body)
	}
}

// TestYaldaRefBindSelfRejected: the invitee cannot invite themselves.
func TestYaldaRefBindSelfRejected(t *testing.T) {
	s := refServer(t, iran(2026, 12, 14, 23, 0))
	email := fmt.Sprintf("ref-self-%d@example.com", time.Now().UnixNano())
	const uid = "900103"
	seedYaldaUser(t, s, email, uid)
	refCleanup(t, s, email)

	status, body := refBind(t, s, email, db.YaldaRefCode(uid, testRefSecret))
	if status != http.StatusBadRequest || body["error"] != "you cannot invite yourself" {
		t.Errorf("self-bind: status=%d body=%v, want 400", status, body)
	}
}

// TestYaldaRefBindTampered: a code with a bad signature is rejected, as is
// garbage input.
func TestYaldaRefBindTampered(t *testing.T) {
	s := refServer(t, iran(2026, 12, 14, 23, 0))
	email := fmt.Sprintf("ref-tamper-%d@example.com", time.Now().UnixNano())
	seedYaldaUser(t, s, email, "")
	refCleanup(t, s, email)

	for _, bad := range []string{"900101-deadbeefdead", "XYZ", "", "900101-", "900101"} {
		status, body := refBind(t, s, email, bad)
		if status != http.StatusBadRequest || body["error"] != "invalid invite code" {
			t.Errorf("tampered code %q: status=%d body=%v, want 400 invalid invite code", bad, status, body)
		}
	}
}

// TestYaldaRefFirstInviterWins: the first accepted binding sticks; a later
// code from another inviter changes nothing, and the reward goes to the
// first inviter only.
func TestYaldaRefFirstInviterWins(t *testing.T) {
	s := refServer(t, iran(2026, 12, 15, 12, 0))
	invA := fmt.Sprintf("ref-a-%d@example.com", time.Now().UnixNano())
	invB := fmt.Sprintf("ref-b-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-fw-%d@example.com", time.Now().UnixNano())
	const uidA, uidB, uidInvitee = "900104", "900105", "900106"
	seedYaldaUser(t, s, invA, uidA)
	seedYaldaUser(t, s, invB, uidB)
	seedYaldaUser(t, s, invitee, uidInvitee)
	cleanYaldaFire(t, s, uidA)
	cleanYaldaFire(t, s, uidB)
	refCleanup(t, s, invitee)

	if status, body := refBind(t, s, invitee, db.YaldaRefCode(uidA, testRefSecret)); status != http.StatusOK || body["already"] != false {
		t.Fatalf("first bind: status=%d body=%v", status, body)
	}
	if status, body := refBind(t, s, invitee, db.YaldaRefCode(uidB, testRefSecret)); status != http.StatusOK || body["already"] != true {
		t.Fatalf("second bind: status=%d body=%v, want already=true", status, body)
	}

	ingest(t, s, uidInvitee, 35000, iran(2026, 12, 15, 12, 30))

	if _, st := fireGet(t, s, invA); st.Fire != 250000 || st.Level != 1 || st.RefRewarded != 1 {
		t.Errorf("first inviter: fire=%d level=%d rewarded=%d, want 250000/1/1", st.Fire, st.Level, st.RefRewarded)
	}
	if _, st := fireGet(t, s, invB); st.Fire != 0 || st.RefRewarded != 0 {
		t.Errorf("second inviter: fire=%d rewarded=%d, want 0/0", st.Fire, st.RefRewarded)
	}
}

// TestYaldaRefRewardAnyPurchase: the qualifying purchase is ANY amount —
// even the smallest pack lights the inviter's fire at level 1.
func TestYaldaRefRewardAnyPurchase(t *testing.T) {
	s := refServer(t, iran(2026, 12, 15, 12, 0))
	inviter := fmt.Sprintf("ref-any-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-any-inv-%d@example.com", time.Now().UnixNano())
	const uidInviter, uidInvitee = "900107", "900108"
	seedYaldaUser(t, s, inviter, uidInviter)
	seedYaldaUser(t, s, invitee, uidInvitee)
	cleanYaldaFire(t, s, uidInviter)
	cleanYaldaFire(t, s, uidInvitee)
	refCleanup(t, s, invitee)

	refBind(t, s, invitee, db.YaldaRefCode(uidInviter, testRefSecret))
	ingest(t, s, uidInvitee, 35000, iran(2026, 12, 15, 12, 30))

	if _, st := fireGet(t, s, inviter); st.Fire != 250000 || st.Level != 1 || st.RefRewarded != 1 {
		t.Fatalf("inviter after any-purchase invite: fire=%d level=%d rewarded=%d, want 250000/1/1",
			st.Fire, st.Level, st.RefRewarded)
	}
	// The invitee's own fire is unaffected by being invited (35K < L1).
	if _, st := fireGet(t, s, invitee); st.Fire != 35000 || st.Level != 0 {
		t.Errorf("invitee fire=%d level=%d, want 35000/0", st.Fire, st.Level)
	}
}

// TestYaldaRefCapTwo: max 2 rewarded invites — the third invitee's purchase
// is ignored even though the binding exists.
func TestYaldaRefCapTwo(t *testing.T) {
	s := refServer(t, iran(2026, 12, 15, 12, 0))
	inviter := fmt.Sprintf("ref-cap-%d@example.com", time.Now().UnixNano())
	const uidInviter = "900109"
	seedYaldaUser(t, s, inviter, uidInviter)
	cleanYaldaFire(t, s, uidInviter)
	code := db.YaldaRefCode(uidInviter, testRefSecret)

	for i := 1; i <= 3; i++ {
		ie := fmt.Sprintf("ref-cap-inv%d-%d@example.com", i, time.Now().UnixNano())
		iu := fmt.Sprintf("90011%d", i)
		seedYaldaUser(t, s, ie, iu)
		cleanYaldaFire(t, s, iu)
		refCleanup(t, s, ie)
		refBind(t, s, ie, code)
		ingest(t, s, iu, 35000, iran(2026, 12, 15, 12, 30))
	}

	_, st := fireGet(t, s, inviter)
	if st.Fire != 750000 || st.Level != 2 || st.RefInvited != 3 || st.RefRewarded != 2 {
		t.Errorf("cap: fire=%d level=%d invited=%d rewarded=%d, want 750000/2/3/2",
			st.Fire, st.Level, st.RefInvited, st.RefRewarded)
	}
}

// TestYaldaRefBindAfterPurchase: a purchase made BEFORE accepting the invite
// does not count; the first purchase at/after accepting does.
func TestYaldaRefBindAfterPurchase(t *testing.T) {
	now := iran(2026, 12, 15, 12, 0)
	s := newYaldaServer(t)
	t.Setenv("YALDA_REF_SECRET", testRefSecret)
	s.now = func() time.Time { return now }
	inviter := fmt.Sprintf("ref-late-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-late-inv-%d@example.com", time.Now().UnixNano())
	const uidInviter, uidInvitee = "900120", "900121"
	seedYaldaUser(t, s, inviter, uidInviter)
	seedYaldaUser(t, s, invitee, uidInvitee)
	cleanYaldaFire(t, s, uidInviter)
	cleanYaldaFire(t, s, uidInvitee)
	refCleanup(t, s, invitee)

	// Purchase at 10:00, accept the invite at 12:00: not a valid invite.
	ingest(t, s, uidInvitee, 35000, iran(2026, 12,15, 10, 0))
	refBind(t, s, invitee, db.YaldaRefCode(uidInviter, testRefSecret))
	if _, st := fireGet(t, s, inviter); st.Fire != 0 || st.RefRewarded != 0 {
		t.Fatalf("pre-accept purchase rewarded: fire=%d rewarded=%d, want 0/0", st.Fire, st.RefRewarded)
	}

	// Second purchase after accepting: the invite counts now.
	ingest(t, s, uidInvitee, 35000, iran(2026, 12, 15, 12, 30))
	if _, st := fireGet(t, s, inviter); st.Fire != 250000 || st.RefRewarded != 1 {
		t.Errorf("post-accept purchase: fire=%d rewarded=%d, want 250000/1", st.Fire, st.RefRewarded)
	}
}

// TestYaldaRefChronologicalDrop: the reward is a timestamped op — it drops
// at the next midnight like purchased fire, and later invites re-light it.
func TestYaldaRefChronologicalDrop(t *testing.T) {
	now := iran(2026, 12, 15, 11, 0)
	s := newYaldaServer(t)
	t.Setenv("YALDA_REF_SECRET", testRefSecret)
	s.now = func() time.Time { return now }
	inviter := fmt.Sprintf("ref-chrono-%d@example.com", time.Now().UnixNano())
	const uidInviter = "900122"
	seedYaldaUser(t, s, inviter, uidInviter)
	cleanYaldaFire(t, s, uidInviter)
	code := db.YaldaRefCode(uidInviter, testRefSecret)

	ie1 := fmt.Sprintf("ref-chrono-inv1-%d@example.com", time.Now().UnixNano())
	seedYaldaUser(t, s, ie1, "900123")
	cleanYaldaFire(t, s, "900123")
	refCleanup(t, s, ie1)
	refBind(t, s, ie1, code)
	ingest(t, s, "900123", 35000, iran(2026, 12, 15, 10, 0))
	if _, st := fireGet(t, s, inviter); st.Fire != 250000 {
		t.Fatalf("after first invite: fire=%d, want 250000", st.Fire)
	}

	// Midnight drop: the invite-earned level dies exactly like bought fire.
	now = iran(2026, 12, 16, 0, 30)
	if _, st := fireGet(t, s, inviter); st.Fire != 0 {
		t.Fatalf("after midnight drop: fire=%d, want 0", st.Fire)
	}

	ie2 := fmt.Sprintf("ref-chrono-inv2-%d@example.com", time.Now().UnixNano())
	seedYaldaUser(t, s, ie2, "900124")
	cleanYaldaFire(t, s, "900124")
	refCleanup(t, s, ie2)
	refBind(t, s, ie2, code)
	ingest(t, s, "900124", 35000, iran(2026, 12, 16, 11, 0))
	if _, st := fireGet(t, s, inviter); st.Fire != 250000 || st.RefRewarded != 2 {
		t.Errorf("second invite re-lights: fire=%d rewarded=%d, want 250000/2", st.Fire, st.RefRewarded)
	}
}

// TestYaldaRefLazyResolution: a purchase ingested while the invitee's
// account had no linked uid is still rewarded once the link exists — the
// lazy path on the inviter's next access resolves it.
func TestYaldaRefLazyResolution(t *testing.T) {
	s := refServer(t, iran(2026, 12, 15, 12, 0))
	inviter := fmt.Sprintf("ref-lazy-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-lazy-inv-%d@example.com", time.Now().UnixNano())
	const uidInviter, uidInvitee = "900125", "900126"
	seedYaldaUser(t, s, inviter, uidInviter)
	seedYaldaUser(t, s, invitee, "") // no linked uid yet
	cleanYaldaFire(t, s, uidInviter)
	refCleanup(t, s, invitee)

	refBind(t, s, invitee, db.YaldaRefCode(uidInviter, testRefSecret))
	// Purchase event arrives (webhook) while the account is still unlinked:
	// the referrer lookup finds nothing, the binding stays pending.
	seedYaldaEvent(t, s, uidInvitee, 35000, iran(2026, 12, 15, 10, 0), false)
	if _, st := fireGet(t, s, inviter); st.Fire != 0 {
		t.Fatalf("reward applied before account link: fire=%d, want 0", st.Fire)
	}

	// The invitee links their game account; the inviter's next access
	// resolves the pending binding lazily.
	if _, err := db.UpsertUser(context.Background(), s.pool, invitee, uidInvitee, "", 0, 0, 0); err != nil {
		t.Fatalf("link account: %v", err)
	}
	if _, st := fireGet(t, s, inviter); st.Fire != 250000 || st.RefRewarded != 1 {
		t.Errorf("lazy resolution: fire=%d rewarded=%d, want 250000/1", st.Fire, st.RefRewarded)
	}
}

// TestYaldaRefNoRewardForTestOrOutOfWindow: test purchases and purchases
// outside the event window never count as an invite.
func TestYaldaRefNoRewardForTestOrOutOfWindow(t *testing.T) {
	s := refServer(t, iran(2026, 12, 15, 12, 0))
	inviter := fmt.Sprintf("ref-guard-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-guard-inv-%d@example.com", time.Now().UnixNano())
	const uidInviter, uidInvitee = "900127", "900128"
	seedYaldaUser(t, s, inviter, uidInviter)
	seedYaldaUser(t, s, invitee, uidInvitee)
	cleanYaldaFire(t, s, uidInviter)
	refCleanup(t, s, invitee)
	refBind(t, s, invitee, db.YaldaRefCode(uidInviter, testRefSecret))

	// Test purchase through the real webhook path: stored, credited nowhere.
	tok := fmt.Sprintf("ref-test-tok-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM payment_events WHERE purchase_token = $1`, tok)
	})
	amount := int64(35000)
	we := &webhookEvent{PurchaseToken: tok, UID: uidInvitee, Amount: &amount,
		ItemID: "com.leme.coe.test.item", PaidAt: iran(2026, 12, 15, 12, 30).Format(time.RFC3339), Test: true}
	if status, err := s.ingestEvent(context.Background(), we, nil); err != nil || status != "stored" {
		t.Fatalf("test ingest: status=%s err=%v", status, err)
	}

	// Out-of-window (grace-day) purchase: stored, no fire, no reward.
	ingest(t, s, uidInvitee, 35000, iran(2026, 12, 22, 10, 0))

	if _, st := fireGet(t, s, inviter); st.Fire != 0 || st.RefRewarded != 0 {
		t.Errorf("guarded purchases rewarded: fire=%d rewarded=%d, want 0/0", st.Fire, st.RefRewarded)
	}
}

// TestYaldaRefDuplicateNoDoubleReward: a resent invitee webhook does not
// reward twice.
func TestYaldaRefDuplicateNoDoubleReward(t *testing.T) {
	s := refServer(t, iran(2026, 12, 15, 12, 0))
	inviter := fmt.Sprintf("ref-dup-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-dup-inv-%d@example.com", time.Now().UnixNano())
	const uidInviter, uidInvitee = "900129", "900130"
	seedYaldaUser(t, s, inviter, uidInviter)
	seedYaldaUser(t, s, invitee, uidInvitee)
	cleanYaldaFire(t, s, uidInviter)
	refCleanup(t, s, invitee)
	refBind(t, s, invitee, db.YaldaRefCode(uidInviter, testRefSecret))

	amount := int64(35000)
	paidAt := iran(2026, 12, 15, 12, 30)
	tok := fmt.Sprintf("ref-dup-tok-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM payment_events WHERE purchase_token = $1`, tok)
	})
	we := &webhookEvent{PurchaseToken: tok, UID: uidInvitee, Amount: &amount,
		ItemID: "com.leme.coe.test.item", PaidAt: paidAt.Format(time.RFC3339)}
	if status, err := s.ingestEvent(context.Background(), we, nil); err != nil || status != "stored" {
		t.Fatalf("first ingest: status=%s err=%v", status, err)
	}
	if status, _ := s.ingestEvent(context.Background(), we, nil); status != "duplicate" {
		t.Fatalf("resend status=%s, want duplicate", status)
	}
	if _, st := fireGet(t, s, inviter); st.Fire != 250000 || st.RefRewarded != 1 {
		t.Errorf("duplicate double-reward: fire=%d rewarded=%d, want 250000/1", st.Fire, st.RefRewarded)
	}
}

// TestYaldaRefCappedAtL4: a valid invite while already at level 4 is
// consumed but invisible (fire stays at the top threshold).
func TestYaldaRefCappedAtL4(t *testing.T) {
	s := refServer(t, iran(2026, 12, 15, 12, 0))
	inviter := fmt.Sprintf("ref-l4-%d@example.com", time.Now().UnixNano())
	invitee := fmt.Sprintf("ref-l4-inv-%d@example.com", time.Now().UnixNano())
	const uidInviter, uidInvitee = "900131", "900132"
	seedYaldaUser(t, s, inviter, uidInviter)
	seedYaldaUser(t, s, invitee, uidInvitee)
	cleanYaldaFire(t, s, uidInviter)
	refCleanup(t, s, invitee)
	seedYaldaEvent(t, s, uidInviter, 4000000, iran(2026, 12, 14, 12, 0), false)

	refBind(t, s, invitee, db.YaldaRefCode(uidInviter, testRefSecret))
	ingest(t, s, uidInvitee, 35000, iran(2026, 12, 15, 12, 30))

	if _, st := fireGet(t, s, inviter); st.Fire != 4000000 || st.Level != 4 || st.RefRewarded != 1 {
		t.Errorf("L4 cap: fire=%d level=%d rewarded=%d, want 4000000/4/1", st.Fire, st.Level, st.RefRewarded)
	}
}

// TestYaldaRefSecretFallback: without YALDA_REF_SECRET the webhook secret
// signs codes (deployment needs no new env var); with neither, the GET
// reports an empty code and the bind endpoint refuses.
func TestYaldaRefSecretFallback(t *testing.T) {
	s := yaldaFireServer(t, iran(2026, 12, 15, 12, 0))
	email := fmt.Sprintf("ref-fallback-%d@example.com", time.Now().UnixNano())
	const uid = "900133"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)

	// No secret configured anywhere: code empty, bind 503.
	if _, st := fireGet(t, s, email); st.RefCode != "" {
		t.Errorf("refCode without secret = %q, want empty", st.RefCode)
	}
	status, body := refBind(t, s, email, "900101-abcdefabcdef")
	if status != http.StatusServiceUnavailable {
		t.Errorf("bind without secret: status=%d body=%v, want 503", status, body)
	}

	// Webhook secret present: it signs the codes.
	t.Setenv("PAYMENT_WEBHOOK_SECRET", "webhook-fallback-secret")
	if _, st := fireGet(t, s, email); st.RefCode != db.YaldaRefCode(uid, "webhook-fallback-secret") {
		t.Errorf("refCode with webhook fallback = %q, want %q", st.RefCode, db.YaldaRefCode(uid, "webhook-fallback-secret"))
	}
}
