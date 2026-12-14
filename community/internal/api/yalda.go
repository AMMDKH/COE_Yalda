// Yalda fire event API: the session user's own purchase data plus the
// server-authoritative fire state. GET /api/yalda/purchases reports the
// purchase totals and the derived fire state (the client renders it and
// never decides); POST /api/yalda/claim issues a discount code per the
// walk-down rules (yalda_fire_logic.md §6). All fire math lives server-side
// in internal/db — the browser only displays.
package api

import (
	"crypto/rand"
	"errors"
	"log"
	"math/big"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"nabard-community/internal/db"
)

// yaldaEventsLimit caps the events array in the purchases response.
const yaldaEventsLimit = 500

// Fixed Iran clock (no DST since 2022); all event windows are Iran dates.
var iranZone = time.FixedZone("+03:30", 3*3600+30*60)

// Event windows from yalda_fire_logic.md §2, hard-coded as the default;
// YALDA_WINDOW_START/END override the purchase window for tests.
var (
	yaldaWindowDefaultStart = time.Date(2026, 12, 14, 0, 0, 0, 0, iranZone) // Dec 14 00:00
	yaldaWindowDefaultEnd   = time.Date(2026, 12, 22, 0, 0, 0, 0, iranZone) // Dec 22 00:00 (exclusive)
	yaldaClaimsClose        = time.Date(2026, 12, 25, 0, 0, 0, 0, iranZone) // Dec 25 00:00: fire gone, claims closed
	yaldaCodesUsableFrom    = time.Date(2026, 12, 22, 0, 0, 0, 0, iranZone) // Dec 22 00:00 (1 Dey)
	yaldaCodesExpire        = time.Date(2027, 1, 1, 0, 0, 0, 0, iranZone)   // Dec 31 23:59 (10 Dey), exclusive end
)

// yaldaWindow reads the campaign window from YALDA_WINDOW_START/END
// (RFC3339) once at server construction; unset or malformed values fall
// back to the spec's event window (Dec 14 00:00 -> Dec 22 00:00 Iran).
func yaldaWindow() (time.Time, time.Time) {
	start, err := time.Parse(time.RFC3339, os.Getenv("YALDA_WINDOW_START"))
	if err != nil {
		start = yaldaWindowDefaultStart
	}
	end, err := time.Parse(time.RFC3339, os.Getenv("YALDA_WINDOW_END"))
	if err != nil {
		end = yaldaWindowDefaultEnd
	}
	return start, end
}

type yaldaDailyDTO struct {
	Date  string `json:"date"`
	Total int64  `json:"total"`
}

type yaldaEventDTO struct {
	PurchaseToken string `json:"purchaseToken"`
	Amount        int64  `json:"amount"`
	ItemID        string `json:"itemId"`
	PaidAt        string `json:"paidAt"` // RFC3339
	ServerID      int    `json:"serverId"`
}

type yaldaCodeDTO struct {
	Code       string `json:"code"`
	Level      int    `json:"level"`
	Pct        int64  `json:"pct"`
	Cap        int64  `json:"cap"`
	UsableFrom string `json:"usableFrom"` // RFC3339
	Expires    string `json:"expires"`    // RFC3339
	Status     string `json:"status"`
	ClaimedAt  string `json:"claimedAt"` // RFC3339
}

// yaldaCodesOf converts db rows to DTOs.
func yaldaCodesOf(codes []db.YaldaCode) []yaldaCodeDTO {
	out := make([]yaldaCodeDTO, 0, len(codes))
	for _, c := range codes {
		out = append(out, yaldaCodeDTO{
			Code:       c.Code,
			Level:      c.Level,
			Pct:        c.Pct,
			Cap:        c.Cap,
			UsableFrom: c.UsableFrom.Format(time.RFC3339),
			Expires:    c.Expires.Format(time.RFC3339),
			Status:     c.Status,
			ClaimedAt:  c.ClaimedAt.Format(time.RFC3339),
		})
	}
	return out
}

// yaldaEmpty is the zero-state response for users without a linked game
// account: zeros everywhere, empty arrays.
func yaldaEmpty() map[string]any {
	return map[string]any{
		"windowTotal": int64(0),
		"todayTotal":  int64(0),
		"dailyTotals": []yaldaDailyDTO{},
		"events":      []yaldaEventDTO{},
		"fire":        int64(0),
		"level":       0,
		"claimsToday": 0,
		"claimsLeft":  0,
		"codes":       []yaldaCodeDTO{},
		"fullBar":     false,
		"closed":      false,
		"packs":       []int64{},
		"refCode":     "",
		"refInvited":  0,
		"refRewarded": 0,
		"refCap":      db.YaldaRefCap,
	}
}

// handleYaldaPurchases serves GET /api/yalda/purchases (mounted behind
// requireUser): the session user's purchases in the campaign window plus
// the server-derived fire state. The fire row is brought up to date with
// lazy midnight-drop catch-up inside the response's own transaction, so the
// client always sees the true current state. A user whose account has no
// game_uid linked gets a 200 with zeros — the frontend shows "no account
// linked", not an error.
func (s *server) handleYaldaPurchases(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	email, ok := sessionEmail(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	u, err := db.GetUserByEmail(r.Context(), s.pool, email)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load profile"})
		return
	}
	if u.GameUID == "" {
		writeJSON(w, http.StatusOK, yaldaEmpty())
		return
	}

	now := s.now()
	windowTotal, todayTotal, daily, err := db.PaymentTotals(r.Context(), s.pool, u.GameUID, s.windowStart, s.windowEnd)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load purchases"})
		return
	}
	events, err := db.ListPaymentEvents(r.Context(), s.pool, u.GameUID, s.windowStart, s.windowEnd, yaldaEventsLimit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load purchases"})
		return
	}

	// Fire state: read-only pass through the same transactional helper the
	// mutations use, so the reported fire is always post-catch-up.
	fireRow, err := db.WithFireTx(r.Context(), s.pool, u.GameUID, s.windowStart, s.windowEnd, now,
		func(tx pgx.Tx, f *db.FireRow, created bool) (bool, error) { return false, nil })
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load fire state"})
		return
	}
	codes, err := db.ListYaldaCodes(r.Context(), s.pool, u.GameUID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load fire state"})
		return
	}
	claimsToday, err := db.CountClaimsOnDay(r.Context(), s.pool, u.GameUID, db.IranDayStart(now))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load fire state"})
		return
	}

	// Referral state: after WithFireTx above, pending invite rewards are
	// already applied, so the counts and the fire agree.
	refState, err := db.YaldaRefStateOf(r.Context(), s.pool, u.GameUID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load referral state"})
		return
	}
	refCode := ""
	if secret := s.refSecret(); secret != "" {
		refCode = db.YaldaRefCode(u.GameUID, secret)
	}

	fire, level, fullBar, closed := s.displayFire(fireRow.Fire, now)
	claimsLeft := 0
	if !closed {
		claimsLeft = db.YaldaClaimsPerDay - claimsToday
		if claimsLeft < 0 {
			claimsLeft = 0
		}
	}

	dailyDTOs := make([]yaldaDailyDTO, 0, len(daily))
	for _, d := range daily {
		dailyDTOs = append(dailyDTOs, yaldaDailyDTO{Date: d.Date, Total: d.Total})
	}
	eventDTOs := make([]yaldaEventDTO, 0, len(events))
	for _, e := range events {
		eventDTOs = append(eventDTOs, yaldaEventDTO{
			PurchaseToken: e.PurchaseToken,
			Amount:        e.Amount,
			ItemID:        e.ItemID,
			PaidAt:        e.PaidAt.Format(time.RFC3339),
			ServerID:      e.ServerID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"windowTotal": windowTotal,
		"todayTotal":  todayTotal,
		"dailyTotals": dailyDTOs,
		"events":      eventDTOs,
		"fire":        fire,
		"level":       level,
		"claimsToday": claimsToday,
		"claimsLeft":  claimsLeft,
		"codes":       yaldaCodesOf(codes),
		"fullBar":     fullBar,
		"closed":      closed,
		"packs":       s.prices.SortedPrices(),
		"refCode":     refCode,
		"refInvited":  refState.Invited,
		"refRewarded": refState.Rewarded,
		"refCap":      db.YaldaRefCap,
	})
}

// displayFire maps the stored fire to what the page shows. After Dec 25
// 00:00 the event is over: fire shows as gone (stored value kept for
// audit), level 0, no claim slot; issued codes stay listed until Dec 31.
func (s *server) displayFire(stored int64, now time.Time) (fire int64, level int, fullBar, closed bool) {
	if !now.Before(yaldaClaimsClose) {
		return 0, 0, false, true
	}
	level = db.YaldaLevelOf(stored)
	return stored, level, stored >= db.YaldaFireFull, false
}

// handleYaldaClaim serves POST /api/yalda/claim (mounted behind
// requireUser): issues one discount code per the walk-down rules. All
// validation and the fire mutation run inside one locked transaction, so
// concurrent clicks cannot double-issue. The daily cap and midnight reset
// are enforced against the same Iran clock the drops use.
func (s *server) handleYaldaClaim(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	email, ok := sessionEmail(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	u, err := db.GetUserByEmail(r.Context(), s.pool, email)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "not logged in"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load profile"})
		return
	}
	if u.GameUID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no game account linked"})
		return
	}

	now := s.now()
	if !now.Before(yaldaClaimsClose) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "event closed"})
		return
	}

	// Retry on code-collision only: the 12-char alphabet makes collisions
	// astronomically rare, but the unique index is the final arbiter.
	for attempt := 0; attempt < 5; attempt++ {
		code := genYaldaCode()
		claimsToday := 0
		issuedLevel := 0
		fireRow, err := db.WithFireTx(r.Context(), s.pool, u.GameUID, s.windowStart, s.windowEnd, now,
			func(tx pgx.Tx, f *db.FireRow, created bool) (bool, error) {
				level := db.YaldaLevelOf(f.Fire)
				if level < 1 {
					return false, db.ErrYaldaNoLevel
				}
				n, err := db.CountClaimsOnDay(r.Context(), tx, u.GameUID, db.IranDayStart(now))
				if err != nil {
					return false, err
				}
				if n >= db.YaldaClaimsPerDay {
					return false, db.ErrYaldaCap
				}
				if err := db.InsertYaldaCode(r.Context(), tx, u.GameUID, code, level,
					db.YaldaLevels[level-1], yaldaCodesUsableFrom, yaldaCodesExpire, now); err != nil {
					return false, err
				}
				issuedLevel = level
				f.Fire = db.YaldaThresholdBelow(level)
				claimsToday = n + 1
				return true, nil
			})
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"code":        code,
				"level":       issuedLevel,
				"pct":         db.YaldaLevels[issuedLevel-1].Pct,
				"cap":         db.YaldaLevels[issuedLevel-1].Cap,
				"usableFrom":  yaldaCodesUsableFrom.Format(time.RFC3339),
				"expires":     yaldaCodesExpire.Format(time.RFC3339),
				"fire":        fireRow.Fire,
				"fireLevel":   db.YaldaLevelOf(fireRow.Fire),
				"claimsToday": claimsToday,
				"claimsLeft":  db.YaldaClaimsPerDay - claimsToday,
			})
			return
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			continue // code collision: regenerate and retry
		}
		if errors.Is(err, db.ErrYaldaNoLevel) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "fire not lit"})
			return
		}
		if errors.Is(err, db.ErrYaldaCap) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "daily claim cap reached"})
			return
		}
		log.Printf("yalda claim: uid=%s: %v", u.GameUID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "claim failed"})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "claim failed"})
}

// genYaldaCode returns a 12-character code from an unambiguous alphabet
// (no 0/O, 1/I), grouped YALDA-XXXX-XXXX-XXXX.
func genYaldaCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 12)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			// crypto/rand failure is unrecoverable; fall back to a
			// timestamp-derived char so the request still gets a code.
			buf[i] = alphabet[(time.Now().UnixNano()>>uint(i*4))%int64(len(alphabet))]
			continue
		}
		buf[i] = alphabet[n.Int64()]
	}
	return "YALDA-" + string(buf[0:4]) + "-" + string(buf[4:8]) + "-" + string(buf[8:12])
}
