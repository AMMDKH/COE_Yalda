package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nabard-community/internal/auth"
)

// Iran test times (fixed +03:30).
var testIran = time.FixedZone("+03:30", 3*3600+30*60)

func iran(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, testIran)
}

// yaldaFireServer builds a server whose clock is pinned to `now`.
func yaldaFireServer(t *testing.T, now time.Time) *server {
	t.Helper()
	s := newYaldaServer(t)
	s.now = func() time.Time { return now }
	return s
}

// cleanYaldaFire removes the fire and code rows a test creates.
func cleanYaldaFire(t *testing.T, s *server, uid string) {
	t.Helper()
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM yalda_fire WHERE game_uid = $1`, uid)
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM yalda_codes WHERE game_uid = $1`, uid)
	})
}

// yaldaFireState is the fire-related part of GET /api/yalda/purchases.
type yaldaFireState struct {
	Fire        int64   `json:"fire"`
	Level       int     `json:"level"`
	ClaimsToday int     `json:"claimsToday"`
	ClaimsLeft  int     `json:"claimsLeft"`
	FullBar     bool    `json:"fullBar"`
	Closed      bool    `json:"closed"`
	Packs       []int64 `json:"packs"`
	Codes       []struct {
		Code  string `json:"code"`
		Level int    `json:"level"`
		Pct   int64  `json:"pct"`
		Cap   int64  `json:"cap"`
	} `json:"codes"`
	RefCode     string `json:"refCode"`
	RefInvited  int    `json:"refInvited"`
	RefRewarded int    `json:"refRewarded"`
	RefCap      int    `json:"refCap"`
}

// yaldaClaimResponse is the POST /api/yalda/claim body.
type yaldaClaimResponse struct {
	Code        string `json:"code"`
	Level       int    `json:"level"`
	Pct         int64  `json:"pct"`
	Cap         int64  `json:"cap"`
	Fire        int64  `json:"fire"`
	FireLevel   int    `json:"fireLevel"`
	ClaimsToday int    `json:"claimsToday"`
	ClaimsLeft  int    `json:"claimsLeft"`
	Error       string `json:"error"`
}

// fireGet performs the GET and decodes the fire state.
func fireGet(t *testing.T, s *server, email string) (int, yaldaFireState) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, yaldaReq(t, email))
	var st yaldaFireState
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode fire state %q: %v", rec.Body.String(), err)
	}
	return rec.Code, st
}

// fireClaim performs the POST and decodes the claim response.
func fireClaim(t *testing.T, s *server, email string) (int, yaldaClaimResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/yalda/claim", nil)
	token, err := auth.SignUserToken(email)
	if err != nil {
		t.Fatalf("SignUserToken: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, req)
	var resp yaldaClaimResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode claim body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, resp
}

// ingest adds a purchase through the real webhook path so the fire credit
// runs exactly as in production.
func ingest(t *testing.T, s *server, uid string, amount int64, paidAt time.Time) {
	t.Helper()
	token := fmt.Sprintf("fire-ingest-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM payment_events WHERE purchase_token = $1`, token)
	})
	status, err := s.ingestEvent(context.Background(), &webhookEvent{
		PurchaseToken: token,
		UID:           uid,
		Amount:        &amount,
		ItemID:        "com.leme.coe.test.item",
		PaidAt:        paidAt.Format(time.RFC3339),
	}, nil)
	if err != nil || status != "stored" {
		t.Fatalf("ingestEvent: status=%s err=%v", status, err)
	}
}

// TestYaldaFireWalkdown: the md §12 example 1/5 walk: 4M -> claim 40% ->
// 1.75M -> 30% -> 750K -> 20% -> 250K -> 15% -> out -> rejected.
func TestYaldaFireWalkdown(t *testing.T) {
	now := iran(2026, 12, 14, 23, 0) // before any midnight drop
	s := yaldaFireServer(t, now)
	email := fmt.Sprintf("fire-walk-%d@example.com", time.Now().UnixNano())
	const uid = "900001"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 4000000, iran(2026, 12, 14, 12, 0), false)

	code, st := fireGet(t, s, email)
	if code != http.StatusOK {
		t.Fatalf("GET status=%d", code)
	}
	if st.Fire != 4000000 || st.Level != 4 || !st.FullBar {
		t.Fatalf("initial state fire=%d level=%d fullBar=%v, want 4000000/4/true", st.Fire, st.Level, st.FullBar)
	}

	want := []struct {
		pct  int64
		fire int64
		lv   int
	}{
		{40, 1750000, 3},
		{30, 750000, 2},
		{20, 250000, 1},
		{15, 0, 0},
	}
	for i, w := range want {
		status, resp := fireClaim(t, s, email)
		if status != http.StatusOK {
			t.Fatalf("claim %d: status=%d body=%+v", i+1, status, resp)
		}
		if resp.Pct != w.pct || resp.Level != 4-i || resp.Fire != w.fire || resp.FireLevel != w.lv {
			t.Errorf("claim %d = %+v, want pct=%d fire=%d fireLevel=%d", i+1, resp, w.pct, w.fire, w.lv)
		}
		if resp.Code == "" || resp.ClaimsToday != i+1 {
			t.Errorf("claim %d: code=%q claimsToday=%d", i+1, resp.Code, resp.ClaimsToday)
		}
	}

	// Fire is out: 5th claim of the day must be rejected with "fire not lit".
	status, resp := fireClaim(t, s, email)
	if status != http.StatusBadRequest || resp.Error != "fire not lit" {
		t.Errorf("claim after walkdown: status=%d error=%q, want 400 fire not lit", status, resp.Error)
	}

	_, st = fireGet(t, s, email)
	if st.Fire != 0 || st.Level != 0 || len(st.Codes) != 4 || st.ClaimsToday != 4 || st.ClaimsLeft != 1 {
		t.Errorf("final state: fire=%d level=%d codes=%d claims=%d/%d",
			st.Fire, st.Level, len(st.Codes), st.ClaimsToday, st.ClaimsLeft)
	}
}

// TestYaldaClaimSubL1Rejected: 100K lights nothing; claim must refuse and
// the near-miss pack list must be present.
func TestYaldaClaimSubL1Rejected(t *testing.T) {
	now := iran(2026, 12, 14, 23, 0)
	s := yaldaFireServer(t, now)
	email := fmt.Sprintf("fire-subl1-%d@example.com", time.Now().UnixNano())
	const uid = "900002"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 100000, iran(2026, 12, 14, 12, 0), false)

	code, st := fireGet(t, s, email)
	if code != http.StatusOK || st.Fire != 100000 || st.Level != 0 || st.FullBar {
		t.Fatalf("state fire=%d level=%d, want 100000/0", st.Fire, st.Level)
	}
	if len(st.Packs) == 0 {
		t.Error("packs empty; near-miss trap needs the pack price list")
	}
	status, resp := fireClaim(t, s, email)
	if status != http.StatusBadRequest || resp.Error != "fire not lit" {
		t.Errorf("sub-L1 claim: status=%d error=%q, want 400", status, resp.Error)
	}
}

// TestYaldaMidnightDropLazy: the exactness check from the design review —
// chronological replay, never a lump sum: 100K Dec 14, 4M Dec 16 -> at
// Dec 17 00:01 the fire must be 1.75M (not a lump-sum-derived value), and
// a sub-L1 fire must be erased overnight.
func TestYaldaMidnightDropLazy(t *testing.T) {
	s := yaldaFireServer(t, iran(2026, 12, 17, 0, 1))
	email := fmt.Sprintf("fire-drop-%d@example.com", time.Now().UnixNano())
	const uid = "900003"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 100000, iran(2026, 12, 14, 10, 0), false)
	seedYaldaEvent(t, s, uid, 4000000, iran(2026, 12, 16, 10, 0), false)

	_, st := fireGet(t, s, email)
	if st.Fire != 1750000 || st.Level != 3 {
		t.Errorf("lazy drops: fire=%d level=%d, want 1750000/3 (chronological replay)", st.Fire, st.Level)
	}

	// Sub-L1 progress never survives the night (md §5).
	s2 := yaldaFireServer(t, iran(2026, 12, 16, 0, 1))
	email2 := fmt.Sprintf("fire-subl1drop-%d@example.com", time.Now().UnixNano())
	const uid2 = "900004"
	seedYaldaUser(t, s2, email2, uid2)
	cleanYaldaFire(t, s2, uid2)
	seedYaldaEvent(t, s2, uid2, 100000, iran(2026, 12, 14, 10, 0), false)

	_, st2 := fireGet(t, s2, email2)
	if st2.Fire != 0 {
		t.Errorf("sub-L1 overnight: fire=%d, want 0 (partial progress erased)", st2.Fire)
	}
}

// TestYaldaClaimCap: 5 codes in one Iran day, the 6th rejected.
func TestYaldaClaimCap(t *testing.T) {
	now := iran(2026, 12, 14, 23, 0)
	s := yaldaFireServer(t, now)
	email := fmt.Sprintf("fire-cap-%d@example.com", time.Now().UnixNano())
	const uid = "900005"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 4000000, iran(2026, 12, 14, 12, 0), false)

	for i := 1; i <= 5; i++ {
		status, resp := fireClaim(t, s, email)
		if status != http.StatusOK {
			t.Fatalf("claim %d: status=%d body=%+v, want 200", i, status, resp)
		}
		// Refill to L4 for the next claim.
		if i < 5 {
			ingest(t, s, uid, 2250000, iran(2026, 12, 14, 12, 30))
		}
	}
	status, resp := fireClaim(t, s, email)
	if status != http.StatusBadRequest || resp.Error != "daily claim cap reached" {
		t.Errorf("6th claim: status=%d error=%q, want 400 cap", status, resp.Error)
	}
}

// TestYaldaClaimResetsAtMidnight: 23:59 claim then 00:01 claim — both
// allowed because the cap resets at Iran midnight (md §11).
func TestYaldaClaimResetsAtMidnight(t *testing.T) {
	var now = iran(2026, 12, 20, 23, 59)
	s := newYaldaServer(t)
	s.now = func() time.Time { return now }
	email := fmt.Sprintf("fire-reset-%d@example.com", time.Now().UnixNano())
	const uid = "900006"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 4000000, iran(2026, 12, 20, 22, 0), false)

	status, resp := fireClaim(t, s, email)
	if status != http.StatusOK || resp.ClaimsToday != 1 {
		t.Fatalf("23:59 claim: status=%d body=%+v, want 200 claimsToday=1", status, resp)
	}
	now = iran(2026, 12, 21, 0, 1)
	status, resp = fireClaim(t, s, email)
	if status != http.StatusOK {
		t.Fatalf("00:01 claim: status=%d body=%+v, want 200 (cap reset)", status, resp)
	}
	if resp.ClaimsToday != 1 {
		t.Errorf("00:01 claim claimsToday=%d, want 1 (new Iran day)", resp.ClaimsToday)
	}
}

// TestYaldaGraceFreeze: no drop during grace, claims work, and a grace-day
// purchase adds nothing.
func TestYaldaGraceFreeze(t *testing.T) {
	now := iran(2026, 12, 22, 10, 0) // grace
	s := yaldaFireServer(t, now)
	email := fmt.Sprintf("fire-grace-%d@example.com", time.Now().UnixNano())
	const uid = "900007"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 4000000, iran(2026, 12, 21, 20, 0), false)

	_, st := fireGet(t, s, email)
	if st.Fire != 4000000 || st.Level != 4 {
		t.Fatalf("grace start: fire=%d level=%d, want 4000000/4 (frozen, no drop)", st.Fire, st.Level)
	}
	status, resp := fireClaim(t, s, email)
	if status != http.StatusOK || resp.Pct != 40 || resp.Fire != 1750000 {
		t.Fatalf("grace claim: status=%d body=%+v", status, resp)
	}
	// A purchase made during grace has a grace timestamp: logged, ignored.
	ingest(t, s, uid, 500000, iran(2026, 12, 22, 10, 30))
	_, st = fireGet(t, s, email)
	if st.Fire != 1750000 {
		t.Errorf("grace purchase changed fire to %d, want 1750000 (frozen)", st.Fire)
	}
}

// TestYaldaLateWebhookCredits: a Dec 21 23:50 payment delivered Dec 22
// 02:00 must still count (timestamp rule), exactly once on retry.
func TestYaldaLateWebhookCredits(t *testing.T) {
	now := iran(2026, 12, 22, 2, 0)
	s := yaldaFireServer(t, now)
	email := fmt.Sprintf("fire-late-%d@example.com", time.Now().UnixNano())
	const uid = "900008"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)

	_, st := fireGet(t, s, email) // creates the fire row (empty)
	if st.Fire != 0 {
		t.Fatalf("initial fire=%d, want 0", st.Fire)
	}

	amount := int64(4000000)
	paidAt := iran(2026, 12, 21, 23, 50)
	tok := fmt.Sprintf("fire-late-tok-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM payment_events WHERE purchase_token = $1`, tok)
	})
	we := &webhookEvent{PurchaseToken: tok, UID: uid, Amount: &amount,
		ItemID: "com.leme.coe.test.item", PaidAt: paidAt.Format(time.RFC3339)}
	if status, err := s.ingestEvent(context.Background(), we, nil); err != nil || status != "stored" {
		t.Fatalf("late ingest: status=%s err=%v", status, err)
	}
	_, st = fireGet(t, s, email)
	if st.Fire != 4000000 {
		t.Fatalf("late webhook fire=%d, want 4000000 (timestamp rule)", st.Fire)
	}
	// Resend: duplicate, no second credit.
	if status, _ := s.ingestEvent(context.Background(), we, nil); status != "duplicate" {
		t.Fatalf("resend status=%s, want duplicate", status)
	}
	_, st = fireGet(t, s, email)
	if st.Fire != 4000000 {
		t.Errorf("duplicate double-credited: fire=%d, want 4000000", st.Fire)
	}
}

// TestYaldaLateWebhookMultiDay: an event delivered days after its purchase
// time must be recomputed exactly — the midnight drops it missed apply, so
// a Dec 15 4M purchase delivered Dec 18 is worth only 250K (not 4M).
func TestYaldaLateWebhookMultiDay(t *testing.T) {
	now := iran(2026, 12, 16, 10, 0)
	s := newYaldaServer(t)
	s.now = func() time.Time { return now }
	email := fmt.Sprintf("fire-late2-%d@example.com", time.Now().UnixNano())
	const uid = "900011"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)

	_, st := fireGet(t, s, email) // create the (empty) fire row on Dec 16
	if st.Fire != 0 {
		t.Fatalf("initial fire=%d, want 0", st.Fire)
	}

	now = iran(2026, 12, 18, 10, 0)
	ingest(t, s, uid, 4000000, iran(2026, 12, 15, 10, 0)) // 4M, three midnights late

	_, st = fireGet(t, s, email)
	if st.Fire != 250000 || st.Level != 1 {
		t.Errorf("multi-day-late fire=%d level=%d, want 250000/1 (drops applied)", st.Fire, st.Level)
	}
}

// TestYaldaBackfillReplay: first-ever access with pre-existing purchases
// replays them chronologically with per-night drops — the whale rhythm:
// 4M, +2.25M, +2.25M across three days ends at 1.75M at Dec 17 00:01.
func TestYaldaBackfillReplay(t *testing.T) {
	s := yaldaFireServer(t, iran(2026, 12, 17, 0, 1))
	email := fmt.Sprintf("fire-backfill-%d@example.com", time.Now().UnixNano())
	const uid = "900009"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 4000000, iran(2026, 12, 14, 10, 0), false)
	seedYaldaEvent(t, s, uid, 2250000, iran(2026, 12, 15, 12, 0), false)
	seedYaldaEvent(t, s, uid, 2250000, iran(2026, 12, 16, 12, 0), false)

	_, st := fireGet(t, s, email)
	if st.Fire != 1750000 || st.Level != 3 {
		t.Errorf("backfill fire=%d level=%d, want 1750000/3", st.Fire, st.Level)
	}
}

// TestYaldaEventClosedDec25: after Dec 25 00:00 the fire shows gone,
// claims are rejected, and the codes remain listed.
func TestYaldaEventClosedDec25(t *testing.T) {
	now := iran(2026, 12, 25, 0, 1)
	s := yaldaFireServer(t, now)
	email := fmt.Sprintf("fire-closed-%d@example.com", time.Now().UnixNano())
	const uid = "900010"
	seedYaldaUser(t, s, email, uid)
	cleanYaldaFire(t, s, uid)
	seedYaldaEvent(t, s, uid, 4000000, iran(2026, 12, 14, 12, 0), false)

	// Issue one code before the event closes, then move past Dec 25.
	s.now = func() time.Time { return iran(2026, 12, 14, 23, 0) }
	if status, resp := fireClaim(t, s, email); status != http.StatusOK {
		t.Fatalf("pre-close claim: status=%d body=%+v", status, resp)
	}
	s.now = func() time.Time { return now }

	status, resp := fireClaim(t, s, email)
	if status != http.StatusBadRequest || resp.Error != "event closed" {
		t.Errorf("post-close claim: status=%d error=%q, want 400 event closed", status, resp.Error)
	}
	_, st := fireGet(t, s, email)
	if !st.Closed || st.Fire != 0 || st.Level != 0 || st.ClaimsLeft != 0 {
		t.Errorf("closed state: closed=%v fire=%d level=%d claimsLeft=%d, want true/0/0/0",
			st.Closed, st.Fire, st.Level, st.ClaimsLeft)
	}
	if len(st.Codes) != 1 {
		t.Errorf("codes after close = %d, want 1 (listed until Dec 31)", len(st.Codes))
	}
}

// TestYaldaClaimNoGameUID: a session without a linked game account cannot
// claim.
func TestYaldaClaimNoGameUID(t *testing.T) {
	s := yaldaFireServer(t, iran(2026, 12, 14, 23, 0))
	email := fmt.Sprintf("fire-nouid-%d@example.com", time.Now().UnixNano())
	seedYaldaUser(t, s, email, "")
	status, resp := fireClaim(t, s, email)
	if status != http.StatusBadRequest || resp.Error != "no game account linked" {
		t.Errorf("claim without uid: status=%d error=%q", status, resp.Error)
	}
}
