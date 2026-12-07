package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PaymentEvent is one row of payment_events: a single purchase reported by
// the game's payment server, stored idempotently by purchase_token.
type PaymentEvent struct {
	ID            int64
	PurchaseToken string
	GameUID       string
	Email         string
	Amount        int64 // Toman
	ItemID        string
	ServerID      int
	PaidAt        time.Time
	Test          bool
	Flagged       bool // amount did not resolve cleanly; review before payout
	Raw           json.RawMessage
	ReceivedAt    time.Time
}

// InsertPaymentEvent stores one payment event idempotently: a row whose
// purchase_token already exists is left untouched and reported as
// stored=false. Never returns an error for the duplicate case.
func InsertPaymentEvent(ctx context.Context, pool *pgxpool.Pool, e *PaymentEvent) (bool, error) {
	raw := e.Raw
	if len(raw) == 0 {
		raw = json.RawMessage(`{}`) // schema: raw is NOT NULL
	}
	ct, err := pool.Exec(ctx, `
		INSERT INTO payment_events
			(purchase_token, game_uid, email, amount, item_id, server_id, paid_at, test, flagged, raw)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (purchase_token) DO NOTHING`,
		e.PurchaseToken, e.GameUID, e.Email, e.Amount, e.ItemID, e.ServerID,
		e.PaidAt, e.Test, e.Flagged, raw,
	)
	if err != nil {
		return false, fmt.Errorf("insert payment event: %w", err)
	}
	return ct.RowsAffected() == 1, nil
}

// GetPaymentEventByToken returns the event with the given purchase token.
// A missing row is returned as pgx.ErrNoRows.
func GetPaymentEventByToken(ctx context.Context, pool *pgxpool.Pool, token string) (PaymentEvent, error) {
	var e PaymentEvent
	err := pool.QueryRow(ctx, `
		SELECT id, purchase_token, game_uid, email, amount, item_id, server_id,
		       paid_at, test, flagged, raw, received_at
		FROM payment_events
		WHERE purchase_token = $1`, token,
	).Scan(&e.ID, &e.PurchaseToken, &e.GameUID, &e.Email, &e.Amount, &e.ItemID,
		&e.ServerID, &e.PaidAt, &e.Test, &e.Flagged, &e.Raw, &e.ReceivedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PaymentEvent{}, pgx.ErrNoRows
	}
	if err != nil {
		return PaymentEvent{}, fmt.Errorf("get payment event %q: %w", token, err)
	}
	return e, nil
}

// DailyTotal is one Tehran calendar day's purchase sum. Date is formatted
// "2006-01-02" in Asia/Tehran.
type DailyTotal struct {
	Date  string
	Total int64
}

// PaymentTotals returns three views over one user's purchases inside the
// window, always excluding test events:
//   - windowTotal: the sum of all amounts in the window
//   - todayTotal:  the sum of the last Tehran day in the window (0 when empty)
//   - daily:       one row per Tehran day, ascending by date
func PaymentTotals(ctx context.Context, pool *pgxpool.Pool, gameUID string, windowStart, windowEnd time.Time) (windowTotal int64, todayTotal int64, daily []DailyTotal, err error) {
	if err := pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount), 0)
		FROM payment_events
		WHERE game_uid = $1 AND test = false AND paid_at >= $2 AND paid_at < $3`,
		gameUID, windowStart, windowEnd,
	).Scan(&windowTotal); err != nil {
		return 0, 0, nil, fmt.Errorf("payment window total: %w", err)
	}

	rows, err := pool.Query(ctx, `
		SELECT (paid_at AT TIME ZONE 'Asia/Tehran')::date AS d, SUM(amount)
		FROM payment_events
		WHERE game_uid = $1 AND test = false AND paid_at >= $2 AND paid_at < $3
		GROUP BY d
		ORDER BY d`,
		gameUID, windowStart, windowEnd,
	)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("payment daily totals: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var d time.Time
		var dt DailyTotal
		if err := rows.Scan(&d, &dt.Total); err != nil {
			return 0, 0, nil, fmt.Errorf("scan daily total: %w", err)
		}
		dt.Date = d.Format("2006-01-02")
		daily = append(daily, dt)
	}
	if err := rows.Err(); err != nil {
		return 0, 0, nil, fmt.Errorf("iterate daily totals: %w", err)
	}

	if len(daily) > 0 {
		todayTotal = daily[len(daily)-1].Total
	}
	return windowTotal, todayTotal, daily, nil
}

// ListPaymentEvents returns a user's non-test events inside the window,
// newest first, capped at limit rows.
func ListPaymentEvents(ctx context.Context, pool *pgxpool.Pool, gameUID string, windowStart, windowEnd time.Time, limit int) ([]PaymentEvent, error) {
	rows, err := pool.Query(ctx, `
		SELECT id, purchase_token, game_uid, email, amount, item_id, server_id,
		       paid_at, test, flagged, raw, received_at
		FROM payment_events
		WHERE game_uid = $1 AND test = false AND paid_at >= $2 AND paid_at < $3
		ORDER BY paid_at DESC, id DESC
		LIMIT $4`,
		gameUID, windowStart, windowEnd, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list payment events: %w", err)
	}
	defer rows.Close()

	var out []PaymentEvent
	for rows.Next() {
		var e PaymentEvent
		if err := rows.Scan(&e.ID, &e.PurchaseToken, &e.GameUID, &e.Email, &e.Amount,
			&e.ItemID, &e.ServerID, &e.PaidAt, &e.Test, &e.Flagged, &e.Raw, &e.ReceivedAt); err != nil {
			return nil, fmt.Errorf("scan payment event: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate payment events: %w", err)
	}
	return out, nil
}
