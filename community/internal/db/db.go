// Package db provides the database layer for nabard-community:
// connection pooling, schema migrations, and announcement CRUD.
package db

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

// Connect creates a pgx connection pool from the DATABASE_URL env var and
// verifies connectivity with a ping.
func Connect(ctx context.Context) (*pgxpool.Pool, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return nil, errors.New("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return pool, nil
}

// Migrate executes the embedded schema.sql against the pool. Every statement
// in the schema uses IF NOT EXISTS, so Migrate is idempotent and safe to run
// on every startup.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}
	return nil
}

// Announcement is a single news/activity item from the COE website.
type Announcement struct {
	ID          int64
	SourceID    string
	Category    string
	TitleEn     string
	TitleFa     string
	SummaryEn   string
	SummaryFa   string
	ContentEn   string
	ContentFa   string
	SourceURL   string
	PublishedAt string
	Status      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

const announcementColumns = `id, source_id, category, title_en, title_fa, summary_en, summary_fa, content_en, content_fa, source_url, published_at, status, created_at, updated_at`

func scanAnnouncement(row pgx.Row) (Announcement, error) {
	var a Announcement
	// source_id is NULL for manager-created posts (no crawl source); pgx
	// cannot scan NULL into *string, so it lands in an intermediate pointer.
	var sourceID *string
	err := row.Scan(
		&a.ID, &sourceID, &a.Category,
		&a.TitleEn, &a.TitleFa, &a.SummaryEn, &a.SummaryFa,
		&a.ContentEn, &a.ContentFa,
		&a.SourceURL, &a.PublishedAt, &a.Status,
		&a.CreatedAt, &a.UpdatedAt,
	)
	if sourceID != nil {
		a.SourceID = *sourceID
	}
	return a, err
}

// ListAnnouncements returns announcements, newest first. Empty category or
// status means no filter; limit <= 0 means no limit.
func ListAnnouncements(ctx context.Context, pool *pgxpool.Pool, category, status string, limit int) ([]Announcement, error) {
	query := `SELECT ` + announcementColumns + ` FROM announcements`
	var conds []string
	var args []any
	if category != "" {
		args = append(args, category)
		conds = append(conds, fmt.Sprintf("category = $%d", len(args)))
	}
	if status != "" {
		args = append(args, status)
		conds = append(conds, fmt.Sprintf("status = $%d", len(args)))
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY published_at DESC, id DESC"
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}

	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list announcements: %w", err)
	}
	defer rows.Close()

	var out []Announcement
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, fmt.Errorf("scan announcement: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate announcements: %w", err)
	}
	return out, nil
}

// GetAnnouncement returns the announcement with the given id. A missing row
// is returned as pgx.ErrNoRows (the API layer maps it to 404).
func GetAnnouncement(ctx context.Context, pool *pgxpool.Pool, id int64) (Announcement, error) {
	a, err := scanAnnouncement(pool.QueryRow(ctx,
		`SELECT `+announcementColumns+` FROM announcements WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Announcement{}, pgx.ErrNoRows
	}
	if err != nil {
		return Announcement{}, fmt.Errorf("get announcement %d: %w", id, err)
	}
	return a, nil
}

// UpsertAnnouncement inserts a new announcement or, when source_id already
// exists, updates only the English fields and published_at. Status, category,
// source_url and the Persian fields are preserved on conflict — they are
// maintained by the admin flow, never by the crawler. The row's id is written
// back to a.ID.
func UpsertAnnouncement(ctx context.Context, pool *pgxpool.Pool, a *Announcement) error {
	if a == nil {
		return errors.New("announcement is nil")
	}
	if a.Category == "" {
		a.Category = "notice" // schema default
	}
	if a.Status == "" {
		a.Status = "draft" // schema default
	}

	err := pool.QueryRow(ctx, `
		INSERT INTO announcements
			(source_id, category, title_en, title_fa, summary_en, summary_fa,
			 content_en, content_fa, source_url, published_at, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (source_id) DO UPDATE SET
			title_en     = EXCLUDED.title_en,
			summary_en   = EXCLUDED.summary_en,
			content_en   = EXCLUDED.content_en,
			published_at = EXCLUDED.published_at,
			updated_at   = now()
		RETURNING id`,
		a.SourceID, a.Category,
		a.TitleEn, a.TitleFa, a.SummaryEn, a.SummaryFa,
		a.ContentEn, a.ContentFa,
		a.SourceURL, a.PublishedAt, a.Status,
	).Scan(&a.ID)
	if err != nil {
		return fmt.Errorf("upsert announcement %q: %w", a.SourceID, err)
	}
	return nil
}

// ListUntranslated returns the announcements whose Persian fields still need
// filling: at least one of title_fa/summary_fa/content_fa is empty while the
// corresponding English field is not. limit <= 0 means no limit. Used by the
// translation pass (-translate-once) to backfill rows crawled before the
// pipeline translated them.
func ListUntranslated(ctx context.Context, pool *pgxpool.Pool, limit int) ([]Announcement, error) {
	query := `SELECT ` + announcementColumns + ` FROM announcements
		WHERE (title_fa = '' AND title_en <> '')
		   OR (summary_fa = '' AND summary_en <> '')
		   OR (content_fa = '' AND content_en <> '')
		ORDER BY id`
	var args []any
	if limit > 0 {
		args = append(args, limit)
		query += ` LIMIT $1`
	}

	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list untranslated: %w", err)
	}
	defer rows.Close()

	var out []Announcement
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, fmt.Errorf("scan announcement: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate announcements: %w", err)
	}
	return out, nil
}

// SetFaFields writes the given Persian texts into the *_fa columns of one
// announcement with one guarded UPDATE per column: a column is written only
// when the stored value is still empty, so a translation or admin edit that
// landed between the read and this write is never overwritten. Empty inputs
// are skipped entirely. Status, category and the English fields are never
// touched. It returns the number of columns actually written (0 when every
// provided value was empty or the row was already translated). The updates
// are intentionally not wrapped in a transaction: each is idempotent, and a
// partially applied row is picked up again by the next translation pass.
func SetFaFields(ctx context.Context, pool *pgxpool.Pool, id int64, titleFa, summaryFa, contentFa string) (int, error) {
	const guarded = `UPDATE announcements
		SET %s = $1, updated_at = now()
		WHERE id = $2 AND %s = ''`
	cols := []struct{ col, val string }{
		{"title_fa", titleFa},
		{"summary_fa", summaryFa},
		{"content_fa", contentFa},
	}
	written := 0
	for _, c := range cols {
		if strings.TrimSpace(c.val) == "" {
			continue
		}
		ct, err := pool.Exec(ctx, fmt.Sprintf(guarded, c.col, c.col), c.val, id)
		if err != nil {
			return written, fmt.Errorf("set %s on announcement %d: %w", c.col, id, err)
		}
		written += int(ct.RowsAffected())
	}
	return written, nil
}

// InsertAnnouncement adds a manager-created announcement (no source_id —
// manual posts have no crawl source) and writes the new row's id back to
// a.ID. Empty category/status fall back to the schema defaults. The
// crawler's UpsertAnnouncement is deliberately not used here: a manual post
// must always insert a fresh row.
func InsertAnnouncement(ctx context.Context, pool *pgxpool.Pool, a *Announcement) error {
	if a == nil {
		return errors.New("announcement is nil")
	}
	if a.Category == "" {
		a.Category = "notice" // schema default
	}
	if a.Status == "" {
		a.Status = "draft" // schema default
	}
	err := pool.QueryRow(ctx, `
		INSERT INTO announcements
			(category, title_fa, summary_fa, content_fa, source_url, published_at, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id`,
		a.Category, a.TitleFa, a.SummaryFa, a.ContentFa,
		a.SourceURL, a.PublishedAt, a.Status,
	).Scan(&a.ID)
	if err != nil {
		return fmt.Errorf("insert announcement: %w", err)
	}
	return nil
}

// UpdateAnnouncement applies admin-side edits: the Persian fields, category
// and status. English fields are never touched here (the crawler owns them).
// A missing id is returned as pgx.ErrNoRows.
func UpdateAnnouncement(ctx context.Context, pool *pgxpool.Pool, id int64, fa *Announcement) error {
	if fa == nil {
		return errors.New("announcement is nil")
	}
	ct, err := pool.Exec(ctx, `
		UPDATE announcements
		SET title_fa = $1, summary_fa = $2, content_fa = $3,
		    category = $4, status = $5, updated_at = now()
		WHERE id = $6`,
		fa.TitleFa, fa.SummaryFa, fa.ContentFa, fa.Category, fa.Status, id,
	)
	if err != nil {
		return fmt.Errorf("update announcement %d: %w", id, err)
	}
	if ct.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// DeleteAnnouncement deletes the announcement with the given id. A missing
// id is returned as pgx.ErrNoRows (the API layer maps it to 404).
func DeleteAnnouncement(ctx context.Context, pool *pgxpool.Pool, id int64) error {
	ct, err := pool.Exec(ctx, `DELETE FROM announcements WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete announcement %d: %w", id, err)
	}
	if ct.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// Admin is one row of the admins table.
type Admin struct {
	ID           int64
	Username     string
	PasswordHash string
	CreatedAt    time.Time
}

// GetAdminByUsername returns the admin row with the given username. A missing
// row is returned as pgx.ErrNoRows (the login handler maps it to 401).
func GetAdminByUsername(ctx context.Context, pool *pgxpool.Pool, username string) (Admin, error) {
	var a Admin
	err := pool.QueryRow(ctx,
		`SELECT id, username, password_hash, created_at FROM admins WHERE username = $1`,
		username,
	).Scan(&a.ID, &a.Username, &a.PasswordHash, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Admin{}, pgx.ErrNoRows
	}
	if err != nil {
		return Admin{}, fmt.Errorf("get admin %q: %w", username, err)
	}
	return a, nil
}

// InsertAdmin adds a new admin and returns the new row's id. A duplicate
// username surfaces as a unique-violation error from Postgres.
func InsertAdmin(ctx context.Context, pool *pgxpool.Pool, username, passwordHash string) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx,
		`INSERT INTO admins (username, password_hash) VALUES ($1, $2) RETURNING id`,
		username, passwordHash,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert admin %q: %w", username, err)
	}
	return id, nil
}

// BootstrapAdmin inserts username/passwordHash only when the admins table is
// empty and reports whether a row was created. The emptiness check and the
// insert share one statement, so sequential calls cannot both succeed; a
// concurrent second caller whose insert loses the race to a unique-violation
// on username is mapped to created:false, exactly like the sequential second
// call. Used by the first-run POST /api/admin/bootstrap endpoint.
func BootstrapAdmin(ctx context.Context, pool *pgxpool.Pool, username, passwordHash string) (bool, error) {
	var id int64
	err := pool.QueryRow(ctx, `
		INSERT INTO admins (username, password_hash)
		SELECT $1, $2
		WHERE NOT EXISTS (SELECT 1 FROM admins)
		RETURNING id`,
		username, passwordHash,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		// The concurrent-second-caller race: another bootstrap committed its
		// row between our NOT EXISTS check and our insert, so our insert hit
		// the unique constraint on username. An admin row now exists — report
		// created:false instead of surfacing the violation as a 500.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("bootstrap admin: %w", err)
	}
	return true, nil
}
