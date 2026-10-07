// User account storage for nabard-community: rows are created on first OTP
// login and refreshed from the leme profile on every login. One row per
// registered email.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// User is one row of users.
type User struct {
	ID          int64
	Email       string
	GameUID     string
	GameName    string
	CastleLevel int
	Power       int64
	ServerID    int
	CreatedAt   time.Time
	LastLogin   time.Time
}

// GetUserByEmail returns the user with the given email. A missing row is
// returned as pgx.ErrNoRows (the API layer maps it to 401).
func GetUserByEmail(ctx context.Context, pool *pgxpool.Pool, email string) (User, error) {
	var u User
	err := pool.QueryRow(ctx, `
		SELECT id, email, game_uid, game_name, castle_level, power, server_id, created_at, last_login
		FROM users WHERE email = $1`, email).Scan(
		&u.ID, &u.Email, &u.GameUID, &u.GameName, &u.CastleLevel, &u.Power, &u.ServerID,
		&u.CreatedAt, &u.LastLogin,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, pgx.ErrNoRows
	}
	if err != nil {
		return User{}, fmt.Errorf("get user %s: %w", email, err)
	}
	return u, nil
}

// UpsertUser inserts the user with the given email or, when the email
// already exists, refreshes the game profile fields and last_login. It
// returns the stored row.
func UpsertUser(ctx context.Context, pool *pgxpool.Pool, email, gameUID, gameName string, castleLevel int, power int64, serverID int) (User, error) {
	var u User
	err := pool.QueryRow(ctx, `
		INSERT INTO users (email, game_uid, game_name, castle_level, power, server_id, last_login)
		VALUES ($1, $2, $3, $4, $5, $6, now())
		ON CONFLICT (email) DO UPDATE SET
			game_uid = EXCLUDED.game_uid,
			game_name = EXCLUDED.game_name,
			castle_level = EXCLUDED.castle_level,
			power = EXCLUDED.power,
			server_id = EXCLUDED.server_id,
			last_login = now()
		RETURNING id, email, game_uid, game_name, castle_level, power, server_id, created_at, last_login`,
		email, gameUID, gameName, castleLevel, power, serverID).Scan(
		&u.ID, &u.Email, &u.GameUID, &u.GameName, &u.CastleLevel, &u.Power, &u.ServerID,
		&u.CreatedAt, &u.LastLogin,
	)
	if err != nil {
		return User{}, fmt.Errorf("upsert user %s: %w", email, err)
	}
	return u, nil
}
