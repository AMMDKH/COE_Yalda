package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// paymentPool connects a pool and runs Migrate so payment_events exists.
func paymentPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return pool
}

// seedPayment inserts one event and removes the row after the test.
func seedPayment(t *testing.T, pool *pgxpool.Pool, e *PaymentEvent) {
	t.Helper()
	stored, err := InsertPaymentEvent(context.Background(), pool, e)
	if err != nil {
		t.Fatalf("InsertPaymentEvent: %v", err)
	}
	if !stored {
		t.Fatal("InsertPaymentEvent: not stored")
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM payment_events WHERE purchase_token = $1`, e.PurchaseToken)
	})
}

func newTestEvent(uid, token string, amount int64, paidAt time.Time) *PaymentEvent {
	return &PaymentEvent{
		PurchaseToken: token,
		GameUID:       uid,
		Email:         "test@example.com",
		Amount:        amount,
		ItemID:        "com.leme.coe.test.item",
		ServerID:      1,
		PaidAt:        paidAt,
		Raw:           json.RawMessage(`{"purchaseToken":"x"}`),
	}
}

func TestInsertPaymentEventIdempotent(t *testing.T) {
	pool := paymentPool(t)
	ctx := context.Background()
	uid := fmt.Sprintf("uid-idem-%d", time.Now().UnixNano())
	token := fmt.Sprintf("tok-%d", time.Now().UnixNano())
	e := newTestEvent(uid, token, 50000, time.Now().UTC().Truncate(time.Second))

	stored, err := InsertPaymentEvent(ctx, pool, e)
	if err != nil {
		t.Fatalf("first insert: %v", err)
	}
	if !stored {
		t.Fatal("first insert: want stored=true")
	}

	stored, err = InsertPaymentEvent(ctx, pool, e)
	if err != nil {
		t.Fatalf("second insert: %v", err)
	}
	if stored {
		t.Fatal("second insert: want stored=false")
	}

	got, err := GetPaymentEventByToken(ctx, pool, token)
	if err != nil {
		t.Fatalf("GetPaymentEventByToken: %v", err)
	}
	if got.GameUID != uid || got.Amount != 50000 || got.ItemID != e.ItemID {
		t.Errorf("stored row mismatch: %+v", got)
	}
	if got.ID == 0 {
		t.Error("stored row id = 0")
	}

	if _, err := GetPaymentEventByToken(ctx, pool, "missing-"+token); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("missing token err = %v, want pgx.ErrNoRows", err)
	}
}

func TestInsertPaymentEventConcurrent(t *testing.T) {
	pool := paymentPool(t)
	token := fmt.Sprintf("ctok-%d", time.Now().UnixNano())
	e := newTestEvent("uid-conc", token, 50000, time.Now().UTC())
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM payment_events WHERE purchase_token = $1`, token)
	})

	var wg sync.WaitGroup
	storedCh := make(chan bool, 10)
	start := make(chan struct{})
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			stored, err := InsertPaymentEvent(context.Background(), pool, e)
			if err != nil {
				t.Errorf("concurrent insert: %v", err)
				return
			}
			storedCh <- stored
		}()
	}
	close(start)
	wg.Wait()
	close(storedCh)

	count := 0
	for stored := range storedCh {
		if stored {
			count++
		}
	}
	if count != 1 {
		t.Errorf("stored==true count = %d, want exactly 1", count)
	}
}

func TestPaymentTotalsTehranDayBoundary(t *testing.T) {
	pool := paymentPool(t)
	uid := fmt.Sprintf("uid-bnd-%d", time.Now().UnixNano())

	// Tehran is UTC+3:30 (no DST since 2022). Each event lands just on one
	// side of a Tehran midnight.
	seedPayment(t, pool, newTestEvent(uid, fmt.Sprintf("bnd1-%d", time.Now().UnixNano()), 200000,
		time.Date(2026, 12, 6, 20, 29, 59, 0, time.UTC))) // Tehran 2026-12-06 23:59:59 → day 06
	seedPayment(t, pool, newTestEvent(uid, fmt.Sprintf("bnd2-%d", time.Now().UnixNano()), 200000,
		time.Date(2026, 12, 6, 20, 30, 0, 0, time.UTC))) // Tehran 2026-12-07 00:00:00 → day 07
	seedPayment(t, pool, newTestEvent(uid, fmt.Sprintf("bnd3-%d", time.Now().UnixNano()), 100000,
		time.Date(2026, 12, 5, 20, 29, 59, 0, time.UTC))) // Tehran 2026-12-05 23:59:59 → day 05

	windowStart := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	windowEnd := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	windowTotal, todayTotal, daily, err := PaymentTotals(context.Background(), pool, uid, windowStart, windowEnd)
	if err != nil {
		t.Fatalf("PaymentTotals: %v", err)
	}
	if windowTotal != 500000 {
		t.Errorf("windowTotal = %d, want 500000", windowTotal)
	}
	if todayTotal != 200000 {
		t.Errorf("todayTotal = %d, want 200000 (last Tehran day)", todayTotal)
	}
	wantDaily := []DailyTotal{
		{Date: "2026-12-05", Total: 100000},
		{Date: "2026-12-06", Total: 200000},
		{Date: "2026-12-07", Total: 200000},
	}
	if len(daily) != len(wantDaily) {
		t.Fatalf("daily = %+v, want %+v", daily, wantDaily)
	}
	for i := range wantDaily {
		if daily[i] != wantDaily[i] {
			t.Errorf("daily[%d] = %+v, want %+v", i, daily[i], wantDaily[i])
		}
	}
}

func TestPaymentTotalsExcludesTestEvents(t *testing.T) {
	pool := paymentPool(t)
	uid := fmt.Sprintf("uid-test-%d", time.Now().UnixNano())

	real := newTestEvent(uid, fmt.Sprintf("real-%d", time.Now().UnixNano()), 100000, time.Now().UTC())
	seedPayment(t, pool, real)

	testEv := newTestEvent(uid, fmt.Sprintf("testev-%d", time.Now().UnixNano()), 999999, time.Now().UTC())
	testEv.Test = true
	seedPayment(t, pool, testEv)

	windowStart := time.Now().Add(-24 * time.Hour)
	windowEnd := time.Now().Add(24 * time.Hour)

	windowTotal, _, daily, err := PaymentTotals(context.Background(), pool, uid, windowStart, windowEnd)
	if err != nil {
		t.Fatalf("PaymentTotals: %v", err)
	}
	if windowTotal != 100000 {
		t.Errorf("windowTotal = %d, want 100000 (test events excluded)", windowTotal)
	}
	if len(daily) != 1 || daily[0].Total != 100000 {
		t.Errorf("daily = %+v, want one day totaling 100000", daily)
	}
}

func TestListPaymentEventsWindowAndOrder(t *testing.T) {
	pool := paymentPool(t)
	uid := fmt.Sprintf("uid-list-%d", time.Now().UnixNano())

	outside := newTestEvent(uid, fmt.Sprintf("out-%d", time.Now().UnixNano()), 1000,
		time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	seedPayment(t, pool, outside)

	older := newTestEvent(uid, fmt.Sprintf("old-%d", time.Now().UnixNano()), 2000,
		time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC))
	seedPayment(t, pool, older)

	newer := newTestEvent(uid, fmt.Sprintf("new-%d", time.Now().UnixNano()), 3000,
		time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC))
	seedPayment(t, pool, newer)

	otherUID := newTestEvent("other-uid", fmt.Sprintf("oth-%d", time.Now().UnixNano()), 4000,
		time.Date(2026, 12, 6, 11, 30, 0, 0, time.UTC))
	seedPayment(t, pool, otherUID)

	windowStart := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	windowEnd := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)

	got, err := ListPaymentEvents(context.Background(), pool, uid, windowStart, windowEnd, 1)
	if err != nil {
		t.Fatalf("ListPaymentEvents limit=1: %v", err)
	}
	if len(got) != 1 || got[0].PurchaseToken != newer.PurchaseToken {
		t.Errorf("limit=1: got %+v, want only the newest event", got)
	}

	got, err = ListPaymentEvents(context.Background(), pool, uid, windowStart, windowEnd, 5)
	if err != nil {
		t.Fatalf("ListPaymentEvents limit=5: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("limit=5: got %d events, want 2 (outside-window and other-uid excluded)", len(got))
	}
	if got[0].PurchaseToken != newer.PurchaseToken || got[1].PurchaseToken != older.PurchaseToken {
		t.Errorf("order: got [%s %s], want [%s %s]",
			got[0].PurchaseToken, got[1].PurchaseToken, newer.PurchaseToken, older.PurchaseToken)
	}
}
