package crawler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nabard-community/internal/db"
)

// fakeTranslator records every text it is asked to translate and answers
// with a canned Persian string. Failure modes, in priority order: okOnly
// makes every call fail except texts containing the marker; failAll makes
// every call fail; errOn makes texts containing it fail — letting tests pin
// the skip-and-continue behavior.
type fakeTranslator struct {
	calls   []string
	errOn   string
	failAll bool
	okOnly  string
}

func (f *fakeTranslator) TranslateENtoFA(_ context.Context, text string) (string, error) {
	f.calls = append(f.calls, text)
	if f.okOnly != "" {
		if !strings.Contains(text, f.okOnly) {
			return "", fmt.Errorf("fake failure on %q", text)
		}
		return "فارسی: " + text, nil
	}
	if f.failAll || (f.errOn != "" && strings.Contains(text, f.errOn)) {
		return "", fmt.Errorf("fake failure on %q", text)
	}
	return "فارسی: " + text, nil
}

func (f *fakeTranslator) count() int { return len(f.calls) }

// testPool connects a pool against the dev database via the DATABASE_URL env
// var only; the test skips when it is not set (same contract as the db
// package tests).
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set; skipping translation pass test (needs dev Postgres)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := db.Connect(ctx)
	if err != nil {
		t.Fatalf("db.Connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// seedAnnouncement upserts a test row (empty fa fields) and removes it after
// the test.
func seedAnnouncement(t *testing.T, pool *pgxpool.Pool, a *db.Announcement) int64 {
	t.Helper()
	if err := db.UpsertAnnouncement(context.Background(), pool, a); err != nil {
		t.Fatalf("UpsertAnnouncement: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM announcements WHERE id = $1`, a.ID)
	})
	return a.ID
}

// TestTranslateEnabled pins the TRANSLATE_ENABLED gate: unset or unrecognized
// values leave the pass on (default true), the documented disable values turn
// it off, and parsing is case- and whitespace-insensitive.
func TestTranslateEnabled(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"", true},
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{"on", true},
		{" false ", false},
		{"false", false},
		{"FALSE", false},
		{"0", false},
		{"no", false},
		{"off", false},
	}
	for _, tc := range cases {
		t.Setenv("TRANSLATE_ENABLED", tc.value)
		if got := translateEnabled(); got != tc.want {
			t.Errorf("translateEnabled() with TRANSLATE_ENABLED=%q = %v, want %v", tc.value, got, tc.want)
		}
	}
}

// TestNewTranslatorGate: without a METIS_API_KEY the pipeline gets nil (the
// crawl must not fail when translation is unavailable), and a disabled pass
// yields nil without even looking at the key.
func TestNewTranslatorGate(t *testing.T) {
	t.Setenv("METIS_API_KEY", "")
	t.Setenv("TRANSLATE_ENABLED", "1")
	if tr := newTranslator(); tr != nil {
		t.Errorf("newTranslator() without METIS_API_KEY = %v, want nil", tr)
	}

	t.Setenv("TRANSLATE_ENABLED", "off")
	if tr := newTranslator(); tr != nil {
		t.Errorf("newTranslator() with TRANSLATE_ENABLED=off = %v, want nil", tr)
	}
}

// TestTranslatePendingGate: the explicit pass refuses to run when disabled —
// it is an error, not a silent no-op.
func TestTranslatePendingGate(t *testing.T) {
	t.Setenv("TRANSLATE_ENABLED", "0")
	_, _, err := TranslatePending(context.Background(), nil, 0)
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("TranslatePending() with TRANSLATE_ENABLED=0 err = %v, want disabled error", err)
	}
}

// TestTranslateItemFillsEmptyFaOnly drives the per-item pipeline path with a
// fake translator: after the upsert, every empty *_fa field is translated in
// a follow-up UPDATE, the status is never touched, and a second pass over the
// same row does nothing (no redundant API calls).
func TestTranslateItemFillsEmptyFaOnly(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	a := &db.Announcement{
		SourceID:    fmt.Sprintf("test-translate-item-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "english title",
		SummaryEn:   "english summary",
		ContentEn:   "english content",
		PublishedAt: "2026-09-21",
		Status:      "draft",
	}
	id := seedAnnouncement(t, pool, a)

	tr := &fakeTranslator{}
	if err := translateItem(ctx, pool, tr, id); err != nil {
		t.Fatalf("translateItem: %v", err)
	}
	if tr.count() != 3 {
		t.Errorf("translator called %d times, want 3 (title, summary, content)", tr.count())
	}

	got, err := db.GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa != "فارسی: english title" ||
		got.SummaryFa != "فارسی: english summary" ||
		got.ContentFa != "فارسی: english content" {
		t.Errorf("fa fields = %q/%q/%q, want fake translations", got.TitleFa, got.SummaryFa, got.ContentFa)
	}
	if got.Status != "draft" {
		t.Errorf("Status = %q, want draft (translation never changes status)", got.Status)
	}
	if got.TitleEn != "english title" || got.SummaryEn != "english summary" || got.ContentEn != "english content" {
		t.Errorf("en fields changed: %q/%q/%q", got.TitleEn, got.SummaryEn, got.ContentEn)
	}

	// Second pass: nothing left to translate, no further API calls.
	if err := translateItem(ctx, pool, tr, id); err != nil {
		t.Fatalf("translateItem (2nd pass): %v", err)
	}
	if tr.count() != 3 {
		t.Errorf("translator called %d times after 2nd pass, want still 3", tr.count())
	}
}

// TestTranslateItemPreservesExistingFa: a field already filled (e.g. by the
// admin flow or an earlier pass) is neither re-translated nor overwritten.
func TestTranslateItemPreservesExistingFa(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	a := &db.Announcement{
		SourceID:    fmt.Sprintf("test-translate-preserve-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "english title",
		TitleFa:     "عنوان موجود",
		SummaryEn:   "english summary",
		ContentEn:   "english content",
		PublishedAt: "2026-09-21",
	}
	id := seedAnnouncement(t, pool, a)

	tr := &fakeTranslator{}
	if err := translateItem(ctx, pool, tr, id); err != nil {
		t.Fatalf("translateItem: %v", err)
	}
	if tr.count() != 2 {
		t.Errorf("translator called %d times, want 2 (title already filled)", tr.count())
	}
	for _, c := range tr.calls {
		if c == "english title" {
			t.Errorf("already-filled title was re-translated (calls: %v)", tr.calls)
		}
	}

	got, err := db.GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa != "عنوان موجود" {
		t.Errorf("TitleFa = %q, want preserved", got.TitleFa)
	}
	if got.SummaryFa == "" || got.ContentFa == "" {
		t.Errorf("empty fields not translated: summary=%q content=%q", got.SummaryFa, got.ContentFa)
	}
}

// TestTranslateItemSkipsEmptyEn: a field with no English source is left
// empty rather than handed to the translator (which rejects empty input).
func TestTranslateItemSkipsEmptyEn(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	a := &db.Announcement{
		SourceID:    fmt.Sprintf("test-translate-emptyen-%d", time.Now().UnixNano()),
		Category:    "notice",
		SummaryEn:   "english summary",
		ContentEn:   "english content",
		PublishedAt: "2026-09-21",
	}
	id := seedAnnouncement(t, pool, a)

	tr := &fakeTranslator{}
	if err := translateItem(ctx, pool, tr, id); err != nil {
		t.Fatalf("translateItem: %v", err)
	}
	if tr.count() != 2 {
		t.Errorf("translator called %d times, want 2 (title has no source)", tr.count())
	}
	got, err := db.GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa != "" {
		t.Errorf("TitleFa = %q, want empty (no English source)", got.TitleFa)
	}
}

// TestFillTranslationContinuesAfterFieldError: a failing field does not abort
// the row — the fields that did translate are still written, and the error
// is surfaced for logging.
func TestFillTranslationContinuesAfterFieldError(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	a := &db.Announcement{
		SourceID:    fmt.Sprintf("test-translate-partial-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "english title",
		SummaryEn:   "english summary",
		ContentEn:   "english content with a blocked phrase",
		PublishedAt: "2026-09-21",
	}
	id := seedAnnouncement(t, pool, a)

	tr := &fakeTranslator{errOn: "blocked phrase"}
	written, err := fillTranslation(ctx, pool, tr, *a)
	if err == nil {
		t.Fatal("fillTranslation with a failing field returned nil error")
	}
	if written != 2 {
		t.Errorf("written = %d, want 2 (title + summary)", written)
	}
	got, err := db.GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa == "" || got.SummaryFa == "" {
		t.Errorf("succeeded fields not written: title=%q summary=%q", got.TitleFa, got.SummaryFa)
	}
	if got.ContentFa != "" {
		t.Errorf("failed field written: content=%q", got.ContentFa)
	}
	if got.Status != "draft" {
		t.Errorf("Status = %q, want draft", got.Status)
	}
}

// TestTranslatePendingRowsTotalFailure: when every attempted row fails, the
// batch survives (nothing is written anywhere, including the dev DB's
// pre-existing pending rows) but reports the systematic failure as an error,
// so -translate-once exits non-zero instead of pretending success.
func TestTranslatePendingRowsTotalFailure(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	// A fake that fails every call.
	tr := &fakeTranslator{failAll: true}

	rows, fields, err := translatePendingRows(ctx, pool, tr, 0)
	if err == nil {
		t.Fatal("translatePendingRows with a total failure returned nil error")
	}
	if rows != 0 || fields != 0 {
		t.Errorf("rows/fields = %d/%d, want 0/0 (every call failed)", rows, fields)
	}
	if tr.count() == 0 {
		t.Error("translator was never called; the dev DB should have pending rows to attempt")
	}
}

// TestTranslatePendingRowsPartialSuccess pins the positive path of the batch
// loop without polluting the dev DB's real pending rows: the fake fails on
// every row except the test's own seed row (detected via a unique marker in
// its text), so the hundreds of dev rows that fail write nothing, the seed
// row is translated, and the pass counts only the seed — proving that
// partial failures do not turn the pass into an error.
func TestTranslatePendingRowsPartialSuccess(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	marker := fmt.Sprintf("seed-marker-%d", time.Now().UnixNano())
	a := &db.Announcement{
		SourceID:    fmt.Sprintf("test-seed-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     marker + " title",
		SummaryEn:   marker + " summary",
		ContentEn:   marker + " content",
		PublishedAt: "2026-09-21",
	}
	seedAnnouncement(t, pool, a) // registers cleanup delete of the seed row

	tr := &fakeTranslator{okOnly: marker}
	rows, fields, err := translatePendingRows(ctx, pool, tr, 0)
	if err != nil {
		t.Fatalf("translatePendingRows: %v", err)
	}
	// Only the seed row is filled; the dev rows that failed are not counted
	// and do not trigger the total-failure error.
	if rows != 1 || fields != 3 {
		t.Errorf("rows/fields = %d/%d, want 1/3 (seed row only)", rows, fields)
	}

	got, err := db.GetAnnouncement(ctx, pool, a.ID)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa != "فارسی: "+a.TitleEn ||
		got.SummaryFa != "فارسی: "+a.SummaryEn ||
		got.ContentFa != "فارسی: "+a.ContentEn {
		t.Errorf("seed fa fields = %q/%q/%q, want fake translations", got.TitleFa, got.SummaryFa, got.ContentFa)
	}
	if got.Status != "draft" {
		t.Errorf("Status = %q, want draft", got.Status)
	}

	// No row other than the seed carries the fake's text pattern: the dev
	// DB's real pending rows were left untouched (any real Metis
	// translations already present never match "فارسی: %").
	var fakeWrites int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM announcements WHERE title_fa LIKE 'فارسی: %' AND id <> $1`, a.ID).
		Scan(&fakeWrites); err != nil {
		t.Fatalf("count fake writes: %v", err)
	}
	if fakeWrites != 0 {
		t.Errorf("fake translator wrote to %d rows other than the seed", fakeWrites)
	}
}

// TestCrawlItemTranslatesAfterUpsert drives crawlItem end to end against a
// local httptest detail page and the dev DB: the upsert stores the English
// fields, then the translation pass fills the *_fa fields as a follow-up
// UPDATE and the status stays draft. A second run over the same source_id
// must not re-translate. Needs DATABASE_URL only (no live site).
func TestCrawlItemTranslatesAfterUpsert(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	const detailPage = `<!doctype html><html><body>
<h1>Test kingdom opens</h1>
<div class="author"><span> Last Land Team</span><span>2026/09/21 02:00:00</span></div>
<div class="news-details"><p>Lords,</p><p>A new kingdom opens at 10:00 UTC.</p></div>
</body></html>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, detailPage)
	}))
	defer srv.Close()

	item := ListItem{
		SourceID: fmt.Sprintf("newsdetail-test-%d", time.Now().UnixNano()),
		Title:    "list title",
		Date:     "09-21",
		Summary:  "a summary from the list page",
		URL:      srv.URL + "/newsdetail-1.html",
	}

	tr := &fakeTranslator{}
	if err := crawlItem(ctx, newHTTPClient(), pool, tr, "notice", item); err != nil {
		t.Fatalf("crawlItem: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM announcements WHERE source_id = $1`, item.SourceID)
	})
	if tr.count() != 3 {
		t.Errorf("translator called %d times, want 3 (title, summary, content)", tr.count())
	}

	var titleFa, summaryFa, contentFa, status, titleEn string
	err := pool.QueryRow(ctx, `SELECT title_fa, summary_fa, content_fa, status, title_en
		FROM announcements WHERE source_id = $1`, item.SourceID).
		Scan(&titleFa, &summaryFa, &contentFa, &status, &titleEn)
	if err != nil {
		t.Fatalf("read row: %v", err)
	}
	if titleFa != "فارسی: Test kingdom opens" {
		t.Errorf("title_fa = %q, want fake translation", titleFa)
	}
	if summaryFa != "فارسی: a summary from the list page" {
		t.Errorf("summary_fa = %q, want fake translation", summaryFa)
	}
	if contentFa != "فارسی: Lords,\nA new kingdom opens at 10:00 UTC." {
		t.Errorf("content_fa = %q, want fake translation", contentFa)
	}
	if status != "draft" {
		t.Errorf("status = %q, want draft (translation never changes status)", status)
	}
	if titleEn != "Test kingdom opens" {
		t.Errorf("title_en = %q, want the parsed detail title", titleEn)
	}

	// Second crawl of the same item (upsert conflict): the fa fields are
	// preserved and nothing is re-translated.
	if err := crawlItem(ctx, newHTTPClient(), pool, tr, "notice", item); err != nil {
		t.Fatalf("crawlItem (2nd run): %v", err)
	}
	if tr.count() != 3 {
		t.Errorf("translator called %d times after 2nd run, want still 3", tr.count())
	}
	var titleFa2 string
	if err := pool.QueryRow(ctx, `SELECT title_fa FROM announcements WHERE source_id = $1`, item.SourceID).
		Scan(&titleFa2); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if titleFa2 != titleFa {
		t.Errorf("title_fa changed on re-crawl: %q -> %q", titleFa, titleFa2)
	}
}

// TestCrawlOneLiveRowRealMetis runs the real crawl path on one live COE
// detail page with the real Metis client: crawlItem fetches the page,
// upserts, and translateItem fills the *_fa fields with real Persian text.
// Opt-in like the other live tests (CRAWL_NETWORK_TEST + METIS_API_KEY +
// DATABASE_URL). It picks the oldest still-pending row, so re-runs always
// have work; the row is real dev data and is left in place (its fa fields
// are a genuine translation).
func TestCrawlOneLiveRowRealMetis(t *testing.T) {
	if os.Getenv("CRAWL_NETWORK_TEST") == "" {
		t.Skip("CRAWL_NETWORK_TEST not set; skipping live crawl+translate test")
	}
	if os.Getenv("METIS_API_KEY") == "" {
		t.Skip("METIS_API_KEY not set; skipping live crawl+translate test")
	}
	t.Setenv("TRANSLATE_ENABLED", "1")
	pool := testPool(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	rows, err := db.ListUntranslated(ctx, pool, 1)
	if err != nil {
		t.Fatalf("ListUntranslated: %v", err)
	}
	if len(rows) == 0 {
		t.Skip("no pending rows in dev DB; skipping live crawl+translate test")
	}
	target := rows[0]
	t.Logf("live row: %s (%s)", target.SourceID, target.SourceURL)

	item := ListItem{
		SourceID: target.SourceID,
		Title:    target.TitleEn,
		Date:     target.PublishedAt,
		Summary:  target.SummaryEn,
		URL:      target.SourceURL,
	}
	tr := newTranslator()
	if tr == nil {
		t.Fatal("newTranslator() returned nil despite METIS_API_KEY being set")
	}
	if err := crawlItem(ctx, newHTTPClient(), pool, tr, target.Category, item); err != nil {
		t.Fatalf("crawlItem: %v", err)
	}

	var titleFa, summaryFa, contentFa, status string
	if err := pool.QueryRow(ctx, `SELECT title_fa, summary_fa, content_fa, status
		FROM announcements WHERE source_id = $1`, target.SourceID).
		Scan(&titleFa, &summaryFa, &contentFa, &status); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if titleFa == "" || summaryFa == "" || contentFa == "" {
		t.Errorf("fa fields not filled: title=%q summary=%q content=%q", titleFa, summaryFa, contentFa)
	}
	if status != "draft" {
		t.Errorf("status = %q, want draft", status)
	}
	t.Logf("translated: title_fa=%q", titleFa)
}
