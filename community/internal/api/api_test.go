package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nabard-community/internal/db"
)

// testPool connects a pool against the dev database. The DSN is taken from
// the DATABASE_URL env var only (global constraint); tests skip when unset.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set; skipping api test (needs dev Postgres)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := db.Connect(ctx)
	if err != nil {
		t.Fatalf("db.Connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatalf("db.Migrate: %v", err)
	}
	return pool
}

// seed upserts a test announcement and removes the row after the test.
func seed(t *testing.T, pool *pgxpool.Pool, a *db.Announcement) int64 {
	t.Helper()
	if err := db.UpsertAnnouncement(context.Background(), pool, a); err != nil {
		t.Fatalf("UpsertAnnouncement: %v", err)
	}
	if a.ID == 0 {
		t.Fatal("UpsertAnnouncement did not set ID")
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM announcements WHERE id = $1`, a.ID)
	})
	return a.ID
}

// do performs a request against the api handler and returns the recorder.
func do(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// uniqueCategory names a category that no other test uses, so list assertions
// are immune to rows seeded by tests running concurrently in other packages.
func uniqueCategory(t *testing.T) string {
	return fmt.Sprintf("apitest-%d", time.Now().UnixNano())
}

func decodeItems(t *testing.T, rec *httptest.ResponseRecorder) []announcementDTO {
	t.Helper()
	var body struct {
		Items []announcementDTO `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode list body %q: %v", rec.Body.String(), err)
	}
	return body.Items
}

func TestListReturnsPublishedOnly(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)
	cat := uniqueCategory(t)

	published := &db.Announcement{
		SourceID:    fmt.Sprintf("api-pub-%d", time.Now().UnixNano()),
		Category:    cat,
		TitleEn:     "Published EN title",
		TitleFa:     "عنوان منتشرشده",
		SummaryEn:   "published summary",
		ContentEn:   "published content",
		PublishedAt: "2026-09-21",
		Status:      "published",
	}
	pubID := seed(t, pool, published)

	draft := &db.Announcement{
		SourceID:    fmt.Sprintf("api-draft-%d", time.Now().UnixNano()),
		Category:    cat,
		TitleEn:     "Draft EN title",
		PublishedAt: "2026-09-20",
		Status:      "draft",
	}
	draftID := seed(t, pool, draft)

	rec := do(t, h, http.MethodGet, "/api/announcements?category="+cat)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}

	items := decodeItems(t, rec)
	if !containsID(items, pubID) {
		t.Errorf("published item %d missing from list", pubID)
	}
	if containsID(items, draftID) {
		t.Errorf("draft item %d leaked into public list", draftID)
	}

	// Raw body must use camelCase keys and must not expose status.
	raw := rec.Body.String()
	if strings.Contains(raw, "title_fa") || strings.Contains(raw, `"status"`) {
		t.Errorf("body leaks snake_case or status: %s", raw)
	}

	// The published item must round-trip through the camelCase DTO.
	var got *announcementDTO
	for i := range items {
		if items[i].ID == pubID {
			got = &items[i]
		}
	}
	if got == nil {
		t.Fatal("published item not found in decoded items")
	}
	if got.TitleEn != published.TitleEn || got.TitleFa != published.TitleFa {
		t.Errorf("title roundtrip: en=%q fa=%q", got.TitleEn, got.TitleFa)
	}
	if got.Category != cat || got.PublishedAt != "2026-09-21" {
		t.Errorf("fields roundtrip: category=%q publishedAt=%q", got.Category, got.PublishedAt)
	}
	if got.CreatedAt.IsZero() {
		t.Error("createdAt empty")
	}
}

func TestDetailPublished200AndDraft404(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)

	published := &db.Announcement{
		SourceID:    fmt.Sprintf("api-det-pub-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "Detail EN title",
		TitleFa:     "عنوان جزییات",
		SummaryFa:   "خلاصه",
		ContentFa:   "متن کامل",
		SourceURL:   "https://coe.leme.hk.cn/newsdetail-1.html",
		PublishedAt: "2026-09-21",
		Status:      "published",
	}
	pubID := seed(t, pool, published)

	draft := &db.Announcement{
		SourceID:    fmt.Sprintf("api-det-draft-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "Draft detail title",
		PublishedAt: "2026-09-20",
		Status:      "draft",
	}
	draftID := seed(t, pool, draft)

	// Published detail → 200 with camelCase JSON.
	rec := do(t, h, http.MethodGet, fmt.Sprintf("/api/announcements/%d", pubID))
	if rec.Code != http.StatusOK {
		t.Fatalf("published detail status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}
	var got announcementDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode detail body: %v", err)
	}
	if got.ID != pubID || got.SourceID != published.SourceID {
		t.Errorf("detail identity: id=%d sourceId=%q", got.ID, got.SourceID)
	}
	if got.TitleEn != published.TitleEn || got.TitleFa != published.TitleFa {
		t.Errorf("detail titles: en=%q fa=%q", got.TitleEn, got.TitleFa)
	}
	if got.SummaryFa != published.SummaryFa || got.ContentFa != published.ContentFa {
		t.Errorf("detail fa fields: summary=%q content=%q", got.SummaryFa, got.ContentFa)
	}
	if got.CreatedAt.IsZero() {
		t.Error("createdAt empty")
	}

	// Draft detail → 404.
	rec = do(t, h, http.MethodGet, fmt.Sprintf("/api/announcements/%d", draftID))
	if rec.Code != http.StatusNotFound {
		t.Errorf("draft detail status = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestDetailMissing404(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)

	rec := do(t, h, http.MethodGet, "/api/announcements/9223372036854775807")
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing detail status = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}

	rec = do(t, h, http.MethodGet, "/api/announcements/not-a-number")
	if rec.Code != http.StatusNotFound {
		t.Errorf("malformed id status = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestListLimitAndCategory(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)
	cat := uniqueCategory(t)

	for i := 1; i <= 2; i++ {
		a := &db.Announcement{
			SourceID:    fmt.Sprintf("api-limit-%d-%d", time.Now().UnixNano(), i),
			Category:    cat,
			TitleEn:     fmt.Sprintf("item %d", i),
			PublishedAt: fmt.Sprintf("2026-09-2%d", i),
			Status:      "published",
		}
		seed(t, pool, a)
	}

	other := &db.Announcement{
		SourceID:    fmt.Sprintf("api-other-%d", time.Now().UnixNano()),
		Category:    uniqueCategory(t),
		TitleEn:     "other category",
		PublishedAt: "2026-09-21",
		Status:      "published",
	}
	otherID := seed(t, pool, other)

	// Category filter.
	rec := do(t, h, http.MethodGet, "/api/announcements?category="+cat)
	if rec.Code != http.StatusOK {
		t.Fatalf("category list status = %d, want 200", rec.Code)
	}
	items := decodeItems(t, rec)
	if len(items) != 2 {
		t.Fatalf("category list returned %d items, want 2", len(items))
	}
	for _, it := range items {
		if it.Category != cat {
			t.Errorf("category filter leaked item %d with category %q", it.ID, it.Category)
		}
	}

	// Limit honored (clamped to at least the set size here).
	rec = do(t, h, http.MethodGet, "/api/announcements?category="+cat+"&limit=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("limited list status = %d, want 200", rec.Code)
	}
	items = decodeItems(t, rec)
	if len(items) != 1 {
		t.Errorf("limit=1 returned %d items, want 1", len(items))
	}

	// Large limit clamps to 50 and still returns everything in this category.
	rec = do(t, h, http.MethodGet, "/api/announcements?category="+cat+"&limit=1000")
	if rec.Code != http.StatusOK {
		t.Fatalf("clamped list status = %d, want 200", rec.Code)
	}
	if items = decodeItems(t, rec); len(items) != 2 {
		t.Errorf("limit=1000 returned %d items, want 2", len(items))
	}

	// No category → all published rows; the other test row must be included.
	rec = do(t, h, http.MethodGet, "/api/announcements")
	if rec.Code != http.StatusOK {
		t.Fatalf("unfiltered list status = %d, want 200", rec.Code)
	}
	items = decodeItems(t, rec)
	if len(items) > 50 {
		t.Errorf("default list returned %d items, want <= 50 (default 10? no: all under limit)", len(items))
	}
	if !containsID(items, otherID) {
		t.Errorf("unfiltered list missing item %d from another category", otherID)
	}
}

// TestParseLimit locks the query-param contract: empty/invalid → 10,
// over 50 → 50.
func TestParseLimit(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", 10},
		{"abc", 10},
		{"0", 10},
		{"-5", 10},
		{"1", 1},
		{"10", 10},
		{"50", 50},
		{"1000", 50},
	}
	for _, c := range cases {
		if got := parseLimit(c.raw); got != c.want {
			t.Errorf("parseLimit(%q) = %d, want %d", c.raw, got, c.want)
		}
	}
}

// TestHealth runs without a DB (nil pool) — health must not depend on postgres.
func TestHealth(t *testing.T) {
	h := NewHandler(nil)

	rec := do(t, h, http.MethodGet, "/api/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", rec.Code)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"ok":true}` {
		t.Errorf("health body = %q, want {\"ok\":true}", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}
}

// TestCORSPreflight: OPTIONS requests must be answered with CORS headers.
func TestCORSPreflight(t *testing.T) {
	h := NewHandler(nil)
	rec := do(t, h, http.MethodOptions, "/api/announcements")
	if rec.Code != http.StatusNoContent {
		t.Errorf("preflight status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Access-Control-Allow-Origin = %q, want *", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "GET") {
		t.Errorf("Access-Control-Allow-Methods = %q, want GET included", got)
	}
}

// TestListWithoutDB: with no pool the list endpoint answers 503, not a panic.
func TestListWithoutDB(t *testing.T) {
	h := NewHandler(nil)
	rec := do(t, h, http.MethodGet, "/api/announcements")
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("no-db list status = %d, want 503", rec.Code)
	}
}

func containsID(items []announcementDTO, id int64) bool {
	for _, a := range items {
		if a.ID == id {
			return true
		}
	}
	return false
}
