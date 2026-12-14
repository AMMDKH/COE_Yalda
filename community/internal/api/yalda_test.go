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

// newYaldaServer builds the API server with the session secret set.
func newYaldaServer(t *testing.T) *server {
	t.Helper()
	t.Setenv("ADMIN_JWT_SECRET", "test-secret")
	return newServer(testPool(t), "")
}

// seedYaldaUser upserts a user row and removes it after the test.
func seedYaldaUser(t *testing.T, s *server, email, gameUID string) {
	t.Helper()
	if _, err := db.UpsertUser(context.Background(), s.pool, email, gameUID, "", 0, 0, 0); err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM users WHERE email = $1`, email)
	})
}

// seedYaldaEvent inserts one payment event and removes it after the test.
func seedYaldaEvent(t *testing.T, s *server, uid string, amount int64, paidAt time.Time, test bool) string {
	t.Helper()
	token := fmt.Sprintf("yalda-%d", time.Now().UnixNano())
	_, err := db.InsertPaymentEvent(context.Background(), s.pool, &db.PaymentEvent{
		PurchaseToken: token,
		GameUID:       uid,
		Amount:        amount,
		ItemID:        "com.leme.coe.test.item",
		PaidAt:        paidAt,
		Test:          test,
	})
	if err != nil {
		t.Fatalf("InsertPaymentEvent: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(),
			`DELETE FROM payment_events WHERE purchase_token = $1`, token)
	})
	return token
}

// yaldaReq builds a GET /api/yalda/purchases request; email "" means no
// session cookie.
func yaldaReq(t *testing.T, email string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/yalda/purchases", nil)
	if email != "" {
		token, err := auth.SignUserToken(email)
		if err != nil {
			t.Fatalf("SignUserToken: %v", err)
		}
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
	}
	return req
}

// yaldaResponse is the JSON shape of GET /api/yalda/purchases.
type yaldaResponse struct {
	WindowTotal int64 `json:"windowTotal"`
	TodayTotal  int64 `json:"todayTotal"`
	DailyTotals []struct {
		Date  string `json:"date"`
		Total int64  `json:"total"`
	} `json:"dailyTotals"`
	Events []struct {
		PurchaseToken string `json:"purchaseToken"`
		Amount        int64  `json:"amount"`
		ItemID        string `json:"itemId"`
		PaidAt        string `json:"paidAt"`
		ServerID      int    `json:"serverId"`
	} `json:"events"`
}

func TestYaldaPurchasesRequiresSession(t *testing.T) {
	s := newYaldaServer(t)
	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, yaldaReq(t, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no session: status=%d body=%s, want 401", rec.Code, rec.Body.String())
	}
}

func TestYaldaPurchasesNoGameUID(t *testing.T) {
	s := newYaldaServer(t)
	email := fmt.Sprintf("yalda-nouid-%d@example.com", time.Now().UnixNano())
	seedYaldaUser(t, s, email, "")

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, yaldaReq(t, email))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var resp yaldaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if resp.WindowTotal != 0 || resp.TodayTotal != 0 {
		t.Errorf("totals = %d/%d, want 0/0", resp.WindowTotal, resp.TodayTotal)
	}
	if !strings.Contains(rec.Body.String(), `"dailyTotals":[]`) ||
		!strings.Contains(rec.Body.String(), `"events":[]`) {
		t.Errorf("body=%s, want empty dailyTotals and events arrays", rec.Body.String())
	}
}

func TestYaldaPurchasesTotalsAndEvents(t *testing.T) {
	// The default window is the live event (Dec 14+); widen it so the fixed
	// Dec 5 fixtures land inside.
	t.Setenv("YALDA_WINDOW_START", "2026-12-01T00:00:00+03:30")
	t.Setenv("YALDA_WINDOW_END", "2026-12-10T00:00:00+03:30")
	s := newYaldaServer(t)
	email := fmt.Sprintf("yalda-totals-%d@example.com", time.Now().UnixNano())
	const uid = "38818255"
	seedYaldaUser(t, s, email, uid)

	// Fixed paidAt values (not "now") so the events always share one Tehran
	// day — no midnight-crossing flake.
	oldTok := seedYaldaEvent(t, s, uid, 100000, time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC), false)
	seedYaldaEvent(t, s, uid, 200000, time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC), false)
	newTok := seedYaldaEvent(t, s, uid, 300000, time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC), false)
	seedYaldaEvent(t, s, uid, 999999, time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC), true) // test event

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, yaldaReq(t, email))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var resp yaldaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if resp.WindowTotal != 600000 {
		t.Errorf("windowTotal = %d, want 600000 (test events excluded)", resp.WindowTotal)
	}
	if resp.TodayTotal != 600000 {
		t.Errorf("todayTotal = %d, want 600000", resp.TodayTotal)
	}
	if len(resp.DailyTotals) != 1 || resp.DailyTotals[0].Total != 600000 {
		t.Errorf("dailyTotals = %+v, want one day totaling 600000", resp.DailyTotals)
	}
	if len(resp.Events) != 3 {
		t.Fatalf("events = %+v, want 3 (test event absent)", resp.Events)
	}
	if resp.Events[0].PurchaseToken != newTok || resp.Events[2].PurchaseToken != oldTok {
		t.Errorf("event order = [%s %s %s], want newest-first [%s .. %s]",
			resp.Events[0].PurchaseToken, resp.Events[1].PurchaseToken, resp.Events[2].PurchaseToken, newTok, oldTok)
	}
	for _, e := range resp.Events {
		if e.PaidAt == "" {
			t.Error("event paidAt empty, want RFC3339 string")
		}
	}
}

func TestYaldaPurchasesWindowFilter(t *testing.T) {
	// The window is read at server construction — set it before building.
	t.Setenv("YALDA_WINDOW_START", "2026-12-05T00:00:00+03:30")
	s := newYaldaServer(t)
	email := fmt.Sprintf("yalda-window-%d@example.com", time.Now().UnixNano())
	const uid = "38818255"
	seedYaldaUser(t, s, email, uid)

	// Outside the window (before 2026-12-05T00:00:00+03:30).
	seedYaldaEvent(t, s, uid, 111111, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), false)
	// Inside.
	seedYaldaEvent(t, s, uid, 50000, time.Now().UTC(), false)

	rec := httptest.NewRecorder()
	s.routes().ServeHTTP(rec, yaldaReq(t, email))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var resp yaldaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if resp.WindowTotal != 50000 {
		t.Errorf("windowTotal = %d, want 50000 (pre-window event excluded)", resp.WindowTotal)
	}
	if len(resp.Events) != 1 || resp.Events[0].Amount != 50000 {
		t.Errorf("events = %+v, want only the in-window event", resp.Events)
	}
}
