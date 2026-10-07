// Forum queries for nabard-community: read access to forum_threads and
// forum_comments plus the authenticated write paths (thread and comment
// creation), which the API layer gates behind the user session.
package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ForumThread is one row of forum_threads. CommentCount is populated by both
// ListForumThreads and GetForumThread through a count subquery.
type ForumThread struct {
	ID           int64
	AuthorName   string
	Title        string
	Content      string
	Category     string
	Pinned       bool
	CreatedAt    time.Time
	CommentCount int64
}

// ForumComment is one row of forum_comments.
type ForumComment struct {
	ID         int64
	ThreadID   int64
	AuthorName string
	Content    string
	CreatedAt  time.Time
}

// forumThreadSelect is shared by ListForumThreads and GetForumThread so both
// scan paths stay identical; the comment count comes from a correlated
// subquery, which keeps the rows themselves simple to scan.
const forumThreadSelect = `
	SELECT t.id, t.author_name, t.title, t.content, t.category, t.pinned,
	       t.created_at,
	       (SELECT count(*) FROM forum_comments c WHERE c.thread_id = t.id) AS comment_count
	FROM forum_threads t`

func scanForumThread(row pgx.Row) (ForumThread, error) {
	var t ForumThread
	err := row.Scan(
		&t.ID, &t.AuthorName, &t.Title, &t.Content, &t.Category, &t.Pinned,
		&t.CreatedAt, &t.CommentCount,
	)
	return t, err
}

// ListForumThreads returns threads with their comment counts, pinned threads
// first then newest first. limit <= 0 means no limit.
func ListForumThreads(ctx context.Context, pool *pgxpool.Pool, limit int) ([]ForumThread, error) {
	query := forumThreadSelect + ` ORDER BY t.pinned DESC, t.created_at DESC, t.id DESC`
	var args []any
	if limit > 0 {
		args = append(args, limit)
		query += ` LIMIT $1`
	}

	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list forum threads: %w", err)
	}
	defer rows.Close()

	var out []ForumThread
	for rows.Next() {
		t, err := scanForumThread(rows)
		if err != nil {
			return nil, fmt.Errorf("scan forum thread: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate forum threads: %w", err)
	}
	return out, nil
}

// GetForumThread returns the thread with the given id. A missing row is
// returned as pgx.ErrNoRows (the API layer maps it to 404).
func GetForumThread(ctx context.Context, pool *pgxpool.Pool, id int64) (ForumThread, error) {
	t, err := scanForumThread(pool.QueryRow(ctx, forumThreadSelect+` WHERE t.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ForumThread{}, pgx.ErrNoRows
	}
	if err != nil {
		return ForumThread{}, fmt.Errorf("get forum thread %d: %w", id, err)
	}
	return t, nil
}

// ListForumComments returns the comments of one thread in chronological order
// (oldest first). An empty slice is returned for a thread without comments.
func ListForumComments(ctx context.Context, pool *pgxpool.Pool, threadID int64) ([]ForumComment, error) {
	rows, err := pool.Query(ctx, `
		SELECT id, thread_id, author_name, content, created_at
		FROM forum_comments
		WHERE thread_id = $1
		ORDER BY created_at ASC, id ASC`, threadID)
	if err != nil {
		return nil, fmt.Errorf("list forum comments: %w", err)
	}
	defer rows.Close()

	var out []ForumComment
	for rows.Next() {
		var c ForumComment
		if err := rows.Scan(&c.ID, &c.ThreadID, &c.AuthorName, &c.Content, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan forum comment: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate forum comments: %w", err)
	}
	return out, nil
}

// CreateForumThread inserts a new thread authored by authorName and returns
// its id.
func CreateForumThread(ctx context.Context, pool *pgxpool.Pool, authorName, title, content, category string) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx, `
		INSERT INTO forum_threads (author_name, title, content, category)
		VALUES ($1, $2, $3, $4)
		RETURNING id`, authorName, title, content, category).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create forum thread: %w", err)
	}
	return id, nil
}

// CreateForumComment inserts a comment authored by authorName on the given
// thread and returns its id. A missing thread surfaces as the thread-not-
// found sentinel: the foreign key violation (23503) is mapped to
// pgx.ErrNoRows so the API layer can answer 404 uniformly.
func CreateForumComment(ctx context.Context, pool *pgxpool.Pool, threadID int64, authorName, content string) (int64, error) {
	var id int64
	err := pool.QueryRow(ctx, `
		INSERT INTO forum_comments (thread_id, author_name, content)
		VALUES ($1, $2, $3)
		RETURNING id`, threadID, authorName, content).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" {
			return 0, pgx.ErrNoRows
		}
		return 0, fmt.Errorf("create forum comment: %w", err)
	}
	return id, nil
}
