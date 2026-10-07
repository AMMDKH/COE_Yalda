// Forum API for nabard-community: public read endpoints (thread list with
// comment counts, thread detail with comments) plus session-guarded POSTs
// for thread and comment creation. Keys are camelCase per the global
// constraint.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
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

// forumWriteNotAvailable was the 501 body for the POST placeholders; the
// write endpoints are now live behind the user session, so the constant is
// retired. Write requests without a session answer 401 from requireUser.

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

// forumWriteLimits cap the size of user-written posts. The frontend text
// areas enforce the same limits; the server checks are the real gate.
const (
	forumMaxTitleLength   = 120
	forumMaxContentLength = 4000
)

// handleCreateForumThread serves POST /api/forum/threads (session required):
// {title, content, category} → the new thread's id. The author name is the
// poster's in-game name, falling back to the email's local part.
func (s *server) handleCreateForumThread(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	var req struct {
		Title    string `json:"title"`
		Content  string `json:"content"`
		Category string `json:"category"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	title := strings.TrimSpace(req.Title)
	content := strings.TrimSpace(req.Content)
	category := strings.TrimSpace(req.Category)
	if title == "" || content == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "عنوان و متن الزامی است"})
		return
	}
	if utf8Len(title) > forumMaxTitleLength || utf8Len(content) > forumMaxContentLength {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "متن بیش از حد طولانی است"})
		return
	}
	if category == "" {
		category = "general"
	}
	author, err := s.authorName(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load profile"})
		return
	}
	id, err := db.CreateForumThread(r.Context(), s.pool, author, title, content, category)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create thread"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// handleCreateForumComment serves POST /api/forum/threads/{id}/comments
// (session required): {content} → the new comment's id. A missing thread
// answers 404, mirroring the read endpoint.
func (s *server) handleCreateForumComment(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "thread not found"})
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	content := strings.TrimSpace(req.Content)
	if content == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "متن نظر الزامی است"})
		return
	}
	if utf8Len(content) > forumMaxContentLength {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "متن بیش از حد طولانی است"})
		return
	}
	author, err := s.authorName(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load profile"})
		return
	}
	commentID, err := db.CreateForumComment(r.Context(), s.pool, id, author, content)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "thread not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create comment"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": commentID})
}

// authorName resolves the display name for the session's author: the in-game
// name when the profile has one, else the email's local part.
func (s *server) authorName(r *http.Request) (string, error) {
	email, _ := r.Context().Value(ctxUserEmailKey{}).(string)
	u, err := db.GetUserByEmail(r.Context(), s.pool, email)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(u.GameName) != "" {
		return strings.TrimSpace(u.GameName), nil
	}
	if i := strings.IndexByte(email, '@'); i > 0 {
		return email[:i], nil
	}
	return email, nil
}

// utf8Len counts runes, so length limits apply to characters, not bytes.
func utf8Len(s string) int {
	return len([]rune(s))
}
