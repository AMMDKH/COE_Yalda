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

	"github.com/jackc/pgx/v5/pgxpool"
)

// seedForumThread inserts a thread in the default category with the given
// number of comments and removes it (comments cascade) after the test.
func seedForumThread(t *testing.T, pool *pgxpool.Pool, title string, comments int) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	err := pool.QueryRow(ctx, `
		INSERT INTO forum_threads (author_name, title, content, category)
		VALUES ('forumtest author', $1, 'forumtest content', 'apitest')
		RETURNING id`, title).Scan(&id)
	if err != nil {
		t.Fatalf("insert forum thread: %v", err)
	}
	for i := 0; i < comments; i++ {
		_, err := pool.Exec(ctx, `
			INSERT INTO forum_comments (thread_id, author_name, content)
			VALUES ($1, 'forumtest commenter', $2)`,
			id, fmt.Sprintf("forumtest comment %d", i))
		if err != nil {
			t.Fatalf("insert forum comment: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM forum_threads WHERE id = $1`, id)
	})
	return id
}

// doWithBody performs a request with an optional JSON body (nil = no body).
func doWithBody(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeForumItems(t *testing.T, rec *httptest.ResponseRecorder) []forumThreadItemDTO {
	t.Helper()
	var body struct {
		Items []forumThreadItemDTO `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode forum list body %q: %v", rec.Body.String(), err)
	}
	return body.Items
}

func TestForumListCommentCounts(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)

	withID := seedForumThread(t, pool, fmt.Sprintf("forumtest thread with comments %d", time.Now().UnixNano()), 2)
	emptyID := seedForumThread(t, pool, fmt.Sprintf("forumtest thread empty %d", time.Now().UnixNano()), 0)

	rec := do(t, h, http.MethodGet, "/api/forum/threads")
	if rec.Code != http.StatusOK {
		t.Fatalf("forum list status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", got)
	}

	items := decodeForumItems(t, rec)
	counts := map[int64]int64{}
	for _, it := range items {
		counts[it.ID] = it.CommentCount
	}
	if got, ok := counts[withID]; !ok || got != 2 {
		t.Errorf("thread %d commentCount = %d (present=%v), want 2", withID, got, ok)
	}
	if got, ok := counts[emptyID]; !ok || got != 0 {
		t.Errorf("thread %d commentCount = %d (present=%v), want 0", emptyID, got, ok)
	}

	// Raw body must use camelCase keys and must not expose content.
	raw := rec.Body.String()
	for _, banned := range []string{`"author_name"`, `"comment_count"`, `"content"`, `"pinned"`, `"category"`} {
		if strings.Contains(raw, banned) {
			t.Errorf("list body leaks %s: %s", banned, raw)
		}
	}

	// limit=1 returns exactly one item.
	rec = do(t, h, http.MethodGet, "/api/forum/threads?limit=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("limited forum list status = %d, want 200", rec.Code)
	}
	if items = decodeForumItems(t, rec); len(items) != 1 {
		t.Errorf("limit=1 returned %d items, want 1", len(items))
	}
}

func TestForumDetailWithComments(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)

	id := seedForumThread(t, pool, fmt.Sprintf("forumtest detail %d", time.Now().UnixNano()), 3)

	rec := do(t, h, http.MethodGet, fmt.Sprintf("/api/forum/threads/%d", id))
	if rec.Code != http.StatusOK {
		t.Fatalf("forum detail status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}

	var got forumThreadDetailDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode forum detail body: %v", err)
	}
	if got.ID != id {
		t.Errorf("detail id = %d, want %d", got.ID, id)
	}
	if got.AuthorName != "forumtest author" || got.Content != "forumtest content" || got.Category != "apitest" {
		t.Errorf("detail fields: author=%q content=%q category=%q", got.AuthorName, got.Content, got.Category)
	}
	if got.CommentCount != 3 {
		t.Errorf("detail commentCount = %d, want 3", got.CommentCount)
	}
	if len(got.Comments) != 3 {
		t.Fatalf("detail comments = %d, want 3", len(got.Comments))
	}
	for i, c := range got.Comments {
		want := fmt.Sprintf("forumtest comment %d", i)
		if c.Content != want {
			t.Errorf("comments[%d].content = %q, want %q (chronological order)", i, c.Content, want)
		}
		if c.AuthorName != "forumtest commenter" || c.CreatedAt.IsZero() {
			t.Errorf("comments[%d]: author=%q createdAt=%v", i, c.AuthorName, c.CreatedAt)
		}
	}
	if got.CreatedAt.IsZero() {
		t.Error("thread createdAt empty")
	}

	// Raw body must be camelCase.
	raw := rec.Body.String()
	if strings.Contains(raw, `"author_name"`) || strings.Contains(raw, `"comment_count"`) {
		t.Errorf("detail body leaks snake_case: %s", raw)
	}
}

func TestForumDetailMissing404(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)

	rec := do(t, h, http.MethodGet, "/api/forum/threads/9223372036854775807")
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing thread status = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}

	rec = do(t, h, http.MethodGet, "/api/forum/threads/not-a-number")
	if rec.Code != http.StatusNotFound {
		t.Errorf("malformed id status = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestForumPostPlaceholders501: both write endpoints answer 501 with the
// Persian "game-account login coming soon" body. No DB is needed (nil pool),
// and the placeholders must not panic on missing or malformed bodies.
func TestForumPostPlaceholders501(t *testing.T) {
	h := NewHandler(nil)
	const want = `{"error":"ورود با حساب بازی بهزودی فعال میشود"}`

	for _, path := range []string{
		"/api/forum/threads",
		"/api/forum/threads/1/comments",
		"/api/forum/threads/not-a-number/comments",
	} {
		rec := doWithBody(t, h, http.MethodPost, path, `{"title":"x","content":"y"}`)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("POST %s status = %d, want 501 (body %s)", path, rec.Code, rec.Body.String())
		}
		if got := strings.TrimSpace(rec.Body.String()); got != want {
			t.Errorf("POST %s body = %q, want %q", path, got, want)
		}
	}
}

// TestForumListWithoutDB: with no pool the forum list answers 503, not a panic.
func TestForumListWithoutDB(t *testing.T) {
	h := NewHandler(nil)
	rec := do(t, h, http.MethodGet, "/api/forum/threads")
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("no-db forum list status = %d, want 503", rec.Code)
	}
	rec = do(t, h, http.MethodGet, "/api/forum/threads/1")
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("no-db forum detail status = %d, want 503", rec.Code)
	}
}
