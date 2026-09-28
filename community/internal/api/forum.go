// Forum API for nabard-community: public read endpoints (thread list with
// comment counts, thread detail with comments) plus POST placeholders that
// answer 501 until game-account auth is ready. Keys are camelCase per the
// global constraint.
package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"nabard-community/internal/db"
)

// forumThreadItemDTO is the list-item shape of a thread: exactly the five
// fields the frontend list needs, content excluded to keep the payload light.
type forumThreadItemDTO struct {
	ID           int64     `json:"id"`
	Title        string    `json:"title"`
	AuthorName   string    `json:"authorName"`
	CreatedAt    time.Time `json:"createdAt"`
	CommentCount int64     `json:"commentCount"`
}

// forumCommentDTO is the public JSON shape of a comment.
type forumCommentDTO struct {
	ID         int64     `json:"id"`
	AuthorName string    `json:"authorName"`
	Content    string    `json:"content"`
	CreatedAt  time.Time `json:"createdAt"`
}

// forumThreadDetailDTO is the full thread plus its comments, served by
// GET /api/forum/threads/{id}.
type forumThreadDetailDTO struct {
	ID           int64             `json:"id"`
	Title        string            `json:"title"`
	AuthorName   string            `json:"authorName"`
	Content      string            `json:"content"`
	Category     string            `json:"category"`
	Pinned       bool              `json:"pinned"`
	CreatedAt    time.Time         `json:"createdAt"`
	CommentCount int64             `json:"commentCount"`
	Comments     []forumCommentDTO `json:"comments"`
}

// forumWriteNotAvailable is the 501 body for the POST placeholders: thread
// and comment creation ship once game-account login exists.
const forumWriteNotAvailable = "ورود با حساب بازی بهزودی فعال میشود"

// handleListForumThreads serves GET /api/forum/threads?limit= — all threads
// (pinned first, newest first) with comment counts, no content.
func (s *server) handleListForumThreads(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	threads, err := db.ListForumThreads(r.Context(), s.pool, parseLimit(r.URL.Query().Get("limit")))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list forum threads"})
		return
	}
	items := make([]forumThreadItemDTO, 0, len(threads))
	for _, t := range threads {
		items = append(items, forumThreadItemDTO{
			ID:           t.ID,
			Title:        t.Title,
			AuthorName:   t.AuthorName,
			CreatedAt:    t.CreatedAt,
			CommentCount: t.CommentCount,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleGetForumThread serves GET /api/forum/threads/{id} — the thread with
// its comments in chronological order. Missing rows and malformed ids both
// answer 404.
func (s *server) handleGetForumThread(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "thread not found"})
		return
	}
	t, err := db.GetForumThread(r.Context(), s.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "thread not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to get forum thread"})
		return
	}
	comments, err := db.ListForumComments(r.Context(), s.pool, id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list comments"})
		return
	}
	commentDTOs := make([]forumCommentDTO, 0, len(comments))
	for _, c := range comments {
		commentDTOs = append(commentDTOs, forumCommentDTO{
			ID:         c.ID,
			AuthorName: c.AuthorName,
			Content:    c.Content,
			CreatedAt:  c.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, forumThreadDetailDTO{
		ID:           t.ID,
		Title:        t.Title,
		AuthorName:   t.AuthorName,
		Content:      t.Content,
		Category:     t.Category,
		Pinned:       t.Pinned,
		CreatedAt:    t.CreatedAt,
		CommentCount: t.CommentCount,
		Comments:     commentDTOs,
	})
}

// handleCreateForumThread is the POST /api/forum/threads placeholder: 501
// until game-account auth exists. It deliberately ignores the body.
func (s *server) handleCreateForumThread(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{"error": forumWriteNotAvailable})
}

// handleCreateForumComment is the POST /api/forum/threads/{id}/comments
// placeholder: same 501 as thread creation.
func (s *server) handleCreateForumComment(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{"error": forumWriteNotAvailable})
}
