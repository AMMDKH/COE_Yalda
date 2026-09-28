package crawler

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"nabard-community/internal/db"
)

func loadFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/noticelist.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(b)
}

// TestParseListPageFixture pins the parser against a real noticelist page
// saved during implementation (fetched live 2026-09-21). It must yield the
// 10 entries on that page with the correct source ids, titles, dates and
// absolute detail URLs.
func TestParseListPageFixture(t *testing.T) {
	items, err := parseListPage(loadFixture(t))
	if err != nil {
		t.Fatalf("parseListPage: %v", err)
	}
	if len(items) != 10 {
		t.Fatalf("got %d items, want 10", len(items))
	}

	wantFirst := ListItem{
		SourceID: "newsdetail-2301",
		Title:    "The newest Kingdom 586 arrives!",
		Date:     "09-20",
		URL:      "https://coe.leme.hk.cn/newsdetail-2301.html",
	}
	if items[0].SourceID != wantFirst.SourceID {
		t.Errorf("first SourceID = %q, want %q", items[0].SourceID, wantFirst.SourceID)
	}
	if items[0].Title != wantFirst.Title {
		t.Errorf("first Title = %q, want %q", items[0].Title, wantFirst.Title)
	}
	if items[0].Date != wantFirst.Date {
		t.Errorf("first Date = %q, want %q", items[0].Date, wantFirst.Date)
	}
	if items[0].URL != wantFirst.URL {
		t.Errorf("first URL = %q, want %q", items[0].URL, wantFirst.URL)
	}
	if items[0].Summary == "" {
		t.Error("first Summary is empty; list entries carry a one-sentence summary")
	}

	// The fixture page lists the 10 newest notices, newest first.
	wantIDs := []string{
		"newsdetail-2301", "newsdetail-2297", "newsdetail-2294", "newsdetail-2291",
		"newsdetail-2288", "newsdetail-2280", "newsdetail-2277", "newsdetail-2274",
		"newsdetail-2270", "newsdetail-2265",
	}
	if len(items) != len(wantIDs) {
		t.Fatalf("got %d items, want %d", len(items), len(wantIDs))
	}
	for i, want := range wantIDs {
		if items[i].SourceID != want {
			t.Errorf("items[%d].SourceID = %q, want %q", i, items[i].SourceID, want)
		}
		if items[i].Title == "" {
			t.Errorf("items[%d].Title is empty", i)
		}
		if items[i].Date == "" {
			t.Errorf("items[%d].Date is empty", i)
		}
		if !strings.HasPrefix(items[i].URL, "https://coe.leme.hk.cn/newsdetail-") {
			t.Errorf("items[%d].URL = %q, not an absolute detail URL", i, items[i].URL)
		}
	}
}

// TestParseListPageNoItems: an empty page yields zero items, not an error.
func TestParseListPageNoItems(t *testing.T) {
	items, err := parseListPage(`<!doctype html><html><body><ul></ul></body></html>`)
	if err != nil {
		t.Fatalf("parseListPage: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

// TestParseDetailPage pins the detail parser against markup shaped exactly
// like the live Vue SSR detail pages (h1 title, .author date span,
// .news-details body with <p> blocks and &nbsp;).
func TestParseDetailPage(t *testing.T) {
	const page = `<!doctype html><html><body>
<div class="content" data-v-x>
  <h1 data-v-x>The newest Kingdom 586 arrives!</h1>
  <div class="author" data-v-x>
    <span data-v-x> Last Land Team</span>
    <span data-v-x>2026/09/20 02:00:00</span>
  </div>
  <div class="news-details" style="color: white" data-v-x>
    <p>Lords,</p>
    <p>Kingdom 586 is scheduled to open at 10:00 UTC&nbsp;On&nbsp;September 20 2026.&nbsp;</p>
    <p>Expand your new empire through your strategy!<br><img src="https://cdn.example/x.jpg"></p>
  </div>
</div></body></html>`

	title, publishedAt, content, err := parseDetailPage(page)
	if err != nil {
		t.Fatalf("parseDetailPage: %v", err)
	}
	if want := "The newest Kingdom 586 arrives!"; title != want {
		t.Errorf("title = %q, want %q", title, want)
	}
	if want := "2026/09/20 02:00:00"; publishedAt != want {
		t.Errorf("publishedAt = %q, want %q", publishedAt, want)
	}
	want := "Lords,\nKingdom 586 is scheduled to open at 10:00 UTC On September 20 2026.\nExpand your new empire through your strategy!"
	if content != want {
		t.Errorf("content = %q, want %q", content, want)
	}
}

// TestParseDetailPageEmptyBody: a detail page without the news-details block
// yields an empty body (the caller then skips the item rather than wiping a
// stored row on conflict).
func TestParseDetailPageEmptyBody(t *testing.T) {
	_, _, content, err := parseDetailPage(`<html><body><h1>No body</h1></body></html>`)
	if err != nil {
		t.Fatalf("parseDetailPage: %v", err)
	}
	if content != "" {
		t.Errorf("content = %q, want empty", content)
	}
}

func TestNormalizePublishedAt(t *testing.T) {
	cases := map[string]string{
		"2026/09/20 02:00:00":   "2026-09-20 02:00:00",
		"2026-09-20 02:00:00":   "2026-09-20 02:00:00",
		"09-20":                 "09-20",
		"":                      "",
		" 2026/09/20 02:00:00 ": "2026-09-20 02:00:00",
	}
	for in, want := range cases {
		if got := normalizePublishedAt(in); got != want {
			t.Errorf("normalizePublishedAt(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestCrawlListPage0Live verifies the real fetch path end to end: it crawls
// only page 0 of the live noticelist (one list request + ten detail
// requests), upserts into the dev database, and re-runs to prove the upsert
// is idempotent (no duplicate rows). It is opt-in: it needs a network
// connection to the live site (CRAWL_NETWORK_TEST) and the dev Postgres
// (DATABASE_URL), so it is skipped everywhere else.
func TestCrawlListPage0Live(t *testing.T) {
	if os.Getenv("CRAWL_NETWORK_TEST") == "" {
		t.Skip("CRAWL_NETWORK_TEST not set; skipping live crawl test")
	}
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set; skipping live crawl test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	pool, err := db.Connect(ctx)
	if err != nil {
		t.Fatalf("db.Connect: %v", err)
	}
	t.Cleanup(pool.Close)

	// Crawl page 0 twice: the second run must upsert, not duplicate. The
	// translator is nil, so no translation pass runs (separately tested).
	n1, err := crawlList(ctx, newHTTPClient(), pool, nil, "notice", "noticelist", 1)
	if err != nil {
		t.Fatalf("crawlList run 1: %v", err)
	}
	n2, err := crawlList(ctx, newHTTPClient(), pool, nil, "notice", "noticelist", 1)
	if err != nil {
		t.Fatalf("crawlList run 2: %v", err)
	}

	// The live page is expected to list 10 entries.
	if n1 != 10 || n2 != 10 {
		t.Fatalf("crawlList upserted %d then %d items, want 10 and 10", n1, n2)
	}

	// Exactly one row per page-0 source id, even after the second run.
	body, status, err := fetchPage(ctx, newHTTPClient(), listPageURL("noticelist", 0))
	if err != nil || status != 200 {
		t.Fatalf("fetch page 0: status %d, err %v", status, err)
	}
	items, err := parseListPage(body)
	if err != nil || len(items) == 0 {
		t.Fatalf("parse live page 0: %d items, err %v", len(items), err)
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.SourceID
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM announcements WHERE source_id = ANY($1)`, ids)
	})

	var rows int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM announcements WHERE source_id = ANY($1)`, ids).Scan(&rows); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if rows != len(ids) {
		t.Errorf("rows in db = %d, want %d (no duplicates after second run)", rows, len(ids))
	}
}
