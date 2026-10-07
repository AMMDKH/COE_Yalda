// OTP code storage for nabard-community: one row per requested code. Codes
// are stored as HMAC hashes (see auth.HashOTP), expire after a short TTL,
// and track verification attempts. Old rows for an email are replaced on
// each new request.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OTPCode is one row of otp_codes.
type OTPCode struct {
	ID        int64
	Email     string
	CodeHash  string
	ExpiresAt time.Time
	Attempts  int
	CreatedAt time.Time
}

// InsertOTPCode replaces any outstanding codes for email with a fresh one
// carrying the given hash, valid for ttl. The replace happens in one
// transaction so a concurrent request can never leave two live codes.
func InsertOTPCode(ctx context.Context, pool *pgxpool.Pool, email, codeHash string, ttl time.Duration) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin otp replace: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM otp_codes WHERE email = $1`, email); err != nil {
		return fmt.Errorf("replace otp code for %s: %w", email, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO otp_codes (email, code_hash, expires_at)
		VALUES ($1, $2, now() + $3::interval)`, email, codeHash, ttl.String()); err != nil {
		return fmt.Errorf("insert otp code for %s: %w", email, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit otp replace: %w", err)
	}
	return nil
}

// GetLatestOTPCode returns the most recent (and, by InsertOTPCode's
// replace-on-request policy, the only outstanding) code for email. A
// missing row is returned as pgx.ErrNoRows.
func GetLatestOTPCode(ctx context.Context, pool *pgxpool.Pool, email string) (OTPCode, error) {
	var c OTPCode
	err := pool.QueryRow(ctx, `
		SELECT id, email, code_hash, expires_at, attempts, created_at
		FROM otp_codes WHERE email = $1
		ORDER BY id DESC LIMIT 1`, email).Scan(
		&c.ID, &c.Email, &c.CodeHash, &c.ExpiresAt, &c.Attempts, &c.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return OTPCode{}, pgx.ErrNoRows
	}
	if err != nil {
		return OTPCode{}, fmt.Errorf("get otp code for %s: %w", email, err)
	}
	return c, nil
}

// IncrementOTPAttempts bumps the attempt counter of one code row.
func IncrementOTPAttempts(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	if _, err := pool.Exec(ctx, `UPDATE otp_codes SET attempts = attempts + 1 WHERE id = $1`, id); err != nil {
		return fmt.Errorf("increment otp attempts %d: %w", id, err)
	}
	return nil
}

// DeleteOTPCode removes one code row (consumed on success).
func DeleteOTPCode(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	if _, err := pool.Exec(ctx, `DELETE FROM otp_codes WHERE id = $1`, id); err != nil {
		return fmt.Errorf("delete otp code %d: %w", id, err)
	}
	return nil
}

// CountRecentOTPRequests returns how many codes were requested for email
// within the last window. The OTP request handler uses it for rate
// limiting.
func CountRecentOTPRequests(ctx context.Context, pool *pgxpool.Pool, email string, window time.Duration) (int, error) {
	var n int
	err := pool.QueryRow(ctx, `
		SELECT count(*) FROM otp_codes
		WHERE email = $1 AND created_at > now() - $2::interval`, email, window.String()).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count otp requests for %s: %w", email, err)
	}
	return n, nil
}
