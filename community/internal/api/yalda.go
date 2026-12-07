// Yalda event read API: the session user's own purchase data inside the
// campaign window. The token/fire/reward logic the operator builds on this
// server consumes these totals; this endpoint only reports.
package api

import (
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"nabard-community/internal/db"
)

// yaldaEventsLimit caps the events array in the purchases response.
const yaldaEventsLimit = 500

// yaldaWindow reads the campaign window from YALDA_WINDOW_START/END
// (RFC3339) once at server construction. Unset or malformed values fall
// back to an all-time window.
func yaldaWindow() (time.Time, time.Time) {
	start, err := time.Parse(time.RFC3339, os.Getenv("YALDA_WINDOW_START"))
	if err != nil {
		start = time.Unix(0, 0)
	}
	end, err := time.Parse(time.RFC3339, os.Getenv("YALDA_WINDOW_END"))
	if err != nil {
		end = time.Now().Add(365 * 24 * time.Hour)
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

// handleYaldaPurchases serves GET /api/yalda/purchases (mounted behind
// requireUser): the session user's purchases in the campaign window, with
// test events excluded. A user whose account has no game_uid linked gets a
// 200 with zeros — the frontend shows "no account linked", not an error.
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

	empty := map[string]any{
		"windowTotal": int64(0),
		"todayTotal":  int64(0),
		"dailyTotals": []yaldaDailyDTO{},
		"events":      []yaldaEventDTO{},
	}
	if u.GameUID == "" {
		writeJSON(w, http.StatusOK, empty)
		return
	}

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
	})
}
