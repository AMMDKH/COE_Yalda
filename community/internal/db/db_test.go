package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// testPool connects a pool against the dev database. The DSN is taken from
// the DATABASE_URL env var only — the dev password is never hardcoded here
// (global constraint). Tests skip when the env var is not set.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL not set; skipping db test (needs dev Postgres)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pool, err := Connect(ctx)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// seedUpsert upserts a test announcement and removes the row after the test.
func seedUpsert(t *testing.T, pool *pgxpool.Pool, a *Announcement) int64 {
	t.Helper()
	if err := UpsertAnnouncement(context.Background(), pool, a); err != nil {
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

// missingID is a BIGSERIAL id that will never exist in tests.
const missingID int64 = 9223372036854775807

func TestSmokeConnectMigrateCount(t *testing.T) {
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Migrate must be idempotent: the second run must not error.
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate (1st run): %v", err)
	}
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate (2nd run, idempotency): %v", err)
	}

	var n int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM announcements`).Scan(&n); err != nil {
		t.Fatalf("count announcements: %v", err)
	}
	t.Logf("announcements row count after migrate: %d", n)
}

func TestAnnouncementRoundtrip(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	in := &Announcement{
		SourceID:    fmt.Sprintf("test-roundtrip-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "Server maintenance notice",
		SummaryEn:   "Short summary",
		ContentEn:   "Full article content",
		SourceURL:   "https://coe.leme.hk.cn/newsdetail-2301.html",
		PublishedAt: "2026-09-20",
		Status:      "draft",
	}
	id := seedUpsert(t, pool, in)

	got, err := GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.SourceID != in.SourceID {
		t.Errorf("SourceID = %q, want %q", got.SourceID, in.SourceID)
	}
	if got.Category != "notice" {
		t.Errorf("Category = %q, want notice", got.Category)
	}
	if got.TitleEn != in.TitleEn {
		t.Errorf("TitleEn = %q, want %q", got.TitleEn, in.TitleEn)
	}
	if got.SummaryEn != in.SummaryEn {
		t.Errorf("SummaryEn = %q, want %q", got.SummaryEn, in.SummaryEn)
	}
	if got.ContentEn != in.ContentEn {
		t.Errorf("ContentEn = %q, want %q", got.ContentEn, in.ContentEn)
	}
	if got.SourceURL != in.SourceURL {
		t.Errorf("SourceURL = %q, want %q", got.SourceURL, in.SourceURL)
	}
	if got.PublishedAt != in.PublishedAt {
		t.Errorf("PublishedAt = %q, want %q", got.PublishedAt, in.PublishedAt)
	}
	if got.Status != "draft" {
		t.Errorf("Status = %q, want draft", got.Status)
	}
	if got.CreatedAt.IsZero() || got.UpdatedAt.IsZero() {
		t.Errorf("timestamps not set: created=%v updated=%v", got.CreatedAt, got.UpdatedAt)
	}

	// A missing id must surface pgx.ErrNoRows (Task 3 maps it to 404).
	if _, err := GetAnnouncement(ctx, pool, missingID); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetAnnouncement(missing) err = %v, want pgx.ErrNoRows", err)
	}
}

func TestUpsertConflictPreservesStatusAndFa(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	sourceID := fmt.Sprintf("test-conflict-%d", time.Now().UnixNano())

	first := &Announcement{
		SourceID:    sourceID,
		Category:    "notice",
		TitleEn:     "v1 title",
		TitleFa:     "عنوان فارسی",
		SummaryFa:   "خلاصه فارسی",
		ContentFa:   "متن فارسی",
		SourceURL:   "https://coe.leme.hk.cn/newsdetail-1.html",
		PublishedAt: "2026-09-01",
		Status:      "draft",
	}
	seedUpsert(t, pool, first)

	// Second upsert simulates the crawler: English fields only, new status.
	second := &Announcement{
		SourceID:    sourceID,
		Category:    "activity",
		TitleEn:     "v2 title",
		SummaryEn:   "v2 summary",
		ContentEn:   "v2 content",
		SourceURL:   "https://coe.leme.hk.cn/newsdetail-1.html",
		PublishedAt: "2026-09-20",
		Status:      "published",
	}
	if err := UpsertAnnouncement(ctx, pool, second); err != nil {
		t.Fatalf("UpsertAnnouncement (conflict): %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("conflict upsert returned id %d, want existing row %d", second.ID, first.ID)
	}

	got, err := GetAnnouncement(ctx, pool, first.ID)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}

	// English fields + published_at updated.
	if got.TitleEn != "v2 title" || got.SummaryEn != "v2 summary" || got.ContentEn != "v2 content" {
		t.Errorf("en fields not updated on conflict: title=%q summary=%q content=%q",
			got.TitleEn, got.SummaryEn, got.ContentEn)
	}
	if got.PublishedAt != "2026-09-20" {
		t.Errorf("PublishedAt = %q, want 2026-09-20", got.PublishedAt)
	}
	// Status, category, source_url and Persian fields preserved.
	if got.Status != "draft" {
		t.Errorf("Status = %q, want draft (must be preserved on conflict)", got.Status)
	}
	if got.Category != "notice" {
		t.Errorf("Category = %q, want notice (must be preserved on conflict)", got.Category)
	}
	if got.SourceURL != "https://coe.leme.hk.cn/newsdetail-1.html" {
		t.Errorf("SourceURL = %q, want preserved", got.SourceURL)
	}
	if got.TitleFa != "عنوان فارسی" || got.SummaryFa != "خلاصه فارسی" || got.ContentFa != "متن فارسی" {
		t.Errorf("fa fields not preserved on conflict: title=%q summary=%q content=%q",
			got.TitleFa, got.SummaryFa, got.ContentFa)
	}
}

func TestUpdateAnnouncement(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	in := &Announcement{
		SourceID: fmt.Sprintf("test-update-%d", time.Now().UnixNano()),
		Category: "notice",
		TitleEn:  "original english",
		Status:   "draft",
	}
	id := seedUpsert(t, pool, in)

	fa := &Announcement{
		TitleFa:   "عنوان ترجمه‌شده",
		SummaryFa: "خلاصه ترجمه‌شده",
		ContentFa: "متن ترجمه‌شده",
		Category:  "activity",
		Status:    "published",
	}
	if err := UpdateAnnouncement(ctx, pool, id, fa); err != nil {
		t.Fatalf("UpdateAnnouncement: %v", err)
	}

	got, err := GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa != fa.TitleFa || got.SummaryFa != fa.SummaryFa || got.ContentFa != fa.ContentFa {
		t.Errorf("fa fields not updated: title=%q summary=%q content=%q",
			got.TitleFa, got.SummaryFa, got.ContentFa)
	}
	if got.Category != "activity" {
		t.Errorf("Category = %q, want activity", got.Category)
	}
	if got.Status != "published" {
		t.Errorf("Status = %q, want published", got.Status)
	}
	// English fields untouched by UpdateAnnouncement.
	if got.TitleEn != "original english" {
		t.Errorf("TitleEn = %q, want unchanged", got.TitleEn)
	}

	// Updating a missing id must surface pgx.ErrNoRows.
	if err := UpdateAnnouncement(ctx, pool, missingID, fa); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("UpdateAnnouncement(missing) err = %v, want pgx.ErrNoRows", err)
	}
}

func TestListAnnouncementsFiltersAndLimit(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	published := &Announcement{
		SourceID:    fmt.Sprintf("test-list-pub-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "published item",
		PublishedAt: "2026-09-21",
		Status:      "published",
	}
	seedUpsert(t, pool, published)

	draft := &Announcement{
		SourceID:    fmt.Sprintf("test-list-draft-%d", time.Now().UnixNano()),
		Category:    "activity",
		TitleEn:     "draft item",
		PublishedAt: "2026-09-20",
		Status:      "draft",
	}
	seedUpsert(t, pool, draft)

	// Status filter.
	rows, err := ListAnnouncements(ctx, pool, "", "published", 50)
	if err != nil {
		t.Fatalf("ListAnnouncements(status=published): %v", err)
	}
	for _, a := range rows {
		if a.Status != "published" {
			t.Errorf("status filter leaked row %d with status %q", a.ID, a.Status)
		}
	}
	if !containsID(rows, published.ID) {
		t.Errorf("published item %d missing from status-filtered list", published.ID)
	}

	// Category filter.
	rows, err = ListAnnouncements(ctx, pool, "notice", "", 50)
	if err != nil {
		t.Fatalf("ListAnnouncements(category=notice): %v", err)
	}
	for _, a := range rows {
		if a.Category != "notice" {
			t.Errorf("category filter leaked row %d with category %q", a.ID, a.Category)
		}
	}
	if !containsID(rows, published.ID) {
		t.Errorf("notice item %d missing from category-filtered list", published.ID)
	}

	// Combined filter.
	rows, err = ListAnnouncements(ctx, pool, "notice", "draft", 50)
	if err != nil {
		t.Fatalf("ListAnnouncements(category=notice,status=draft): %v", err)
	}
	for _, a := range rows {
		if a.Category != "notice" || a.Status != "draft" {
			t.Errorf("combined filter leaked row %d (%q/%q)", a.ID, a.Category, a.Status)
		}
	}

	// Limit.
	rows, err = ListAnnouncements(ctx, pool, "", "", 1)
	if err != nil {
		t.Fatalf("ListAnnouncements(limit=1): %v", err)
	}
	if len(rows) > 1 {
		t.Errorf("limit not honored: got %d rows", len(rows))
	}
}

func TestSetFaFields(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	in := &Announcement{
		SourceID:    fmt.Sprintf("test-setfa-%d", time.Now().UnixNano()),
		Category:    "notice",
		TitleEn:     "english title",
		SummaryEn:   "english summary",
		ContentEn:   "english content",
		PublishedAt: "2026-09-21",
		Status:      "draft",
	}
	id := seedUpsert(t, pool, in)

	// First write: all three columns are empty, all three get written.
	written, err := SetFaFields(ctx, pool, id, "عنوان", "خلاصه", "متن")
	if err != nil {
		t.Fatalf("SetFaFields: %v", err)
	}
	if written != 3 {
		t.Errorf("written = %d, want 3", written)
	}
	got, err := GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa != "عنوان" || got.SummaryFa != "خلاصه" || got.ContentFa != "متن" {
		t.Errorf("fa fields = %q/%q/%q, want written values", got.TitleFa, got.SummaryFa, got.ContentFa)
	}
	// Status, category and English fields are never touched.
	if got.Status != "draft" {
		t.Errorf("Status = %q, want draft", got.Status)
	}
	if got.Category != "notice" {
		t.Errorf("Category = %q, want notice", got.Category)
	}
	if got.TitleEn != "english title" || got.SummaryEn != "english summary" || got.ContentEn != "english content" {
		t.Errorf("en fields changed: %q/%q/%q", got.TitleEn, got.SummaryEn, got.ContentEn)
	}

	// Second write: the guarded update refuses to overwrite non-empty columns.
	written, err = SetFaFields(ctx, pool, id, "دیگر", "مقادیر", "جدید")
	if err != nil {
		t.Fatalf("SetFaFields (overwrite attempt): %v", err)
	}
	if written != 0 {
		t.Errorf("written = %d, want 0 (columns already filled)", written)
	}
	got, err = GetAnnouncement(ctx, pool, id)
	if err != nil {
		t.Fatalf("GetAnnouncement: %v", err)
	}
	if got.TitleFa != "عنوان" || got.SummaryFa != "خلاصه" || got.ContentFa != "متن" {
		t.Errorf("fa fields overwritten: %q/%q/%q", got.TitleFa, got.SummaryFa, got.ContentFa)
	}

	// Empty inputs are skipped entirely.
	written, err = SetFaFields(ctx, pool, id, "", "", "")
	if err != nil {
		t.Fatalf("SetFaFields (empty inputs): %v", err)
	}
	if written != 0 {
		t.Errorf("written = %d, want 0 (empty inputs)", written)
	}
}

func TestListUntranslated(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	// u1: everything translatable. u2: only the summary is pending. u3: fully
	// translated. u4: nothing to translate (no English source text).
	u1 := &Announcement{SourceID: fmt.Sprintf("test-untrans-1-%d", time.Now().UnixNano()), Category: "notice",
		TitleEn: "t1", SummaryEn: "s1", ContentEn: "c1"}
	seedUpsert(t, pool, u1)
	u2 := &Announcement{SourceID: fmt.Sprintf("test-untrans-2-%d", time.Now().UnixNano()), Category: "notice",
		TitleEn: "t2", TitleFa: "تی", SummaryEn: "s2", ContentEn: "c2", ContentFa: "سی"}
	seedUpsert(t, pool, u2)
	u3 := &Announcement{SourceID: fmt.Sprintf("test-untrans-3-%d", time.Now().UnixNano()), Category: "notice",
		TitleEn: "t3", TitleFa: "تی3", SummaryEn: "s3", SummaryFa: "س3", ContentEn: "c3", ContentFa: "س3"}
	seedUpsert(t, pool, u3)
	u4 := &Announcement{SourceID: fmt.Sprintf("test-untrans-4-%d", time.Now().UnixNano()), Category: "notice"}
	seedUpsert(t, pool, u4)

	rows, err := ListUntranslated(ctx, pool, 0)
	if err != nil {
		t.Fatalf("ListUntranslated: %v", err)
	}
	// Every returned row must have at least one empty fa field with a
	// non-empty en source (the query's invariant) — checked even against the
	// dev DB's pre-existing rows.
	for _, a := range rows {
		pend := (a.TitleFa == "" && a.TitleEn != "") ||
			(a.SummaryFa == "" && a.SummaryEn != "") ||
			(a.ContentFa == "" && a.ContentEn != "")
		if !pend {
			t.Errorf("row %d (%q) returned with nothing left to translate", a.ID, a.SourceID)
		}
	}
	if !containsID(rows, u1.ID) || !containsID(rows, u2.ID) {
		t.Errorf("pending rows %d/%d missing from list", u1.ID, u2.ID)
	}
	if containsID(rows, u3.ID) {
		t.Errorf("fully translated row %d leaked into list", u3.ID)
	}
	if containsID(rows, u4.ID) {
		t.Errorf("row %d with no English text leaked into list", u4.ID)
	}

	// The limit is honored.
	rows, err = ListUntranslated(ctx, pool, 1)
	if err != nil {
		t.Fatalf("ListUntranslated(limit=1): %v", err)
	}
	if len(rows) != 1 {
		t.Errorf("limit not honored: got %d rows, want 1", len(rows))
	}
}

func containsID(rows []Announcement, id int64) bool {
	for _, a := range rows {
		if a.ID == id {
			return true
		}
	}
	return false
}

// adminTestLockKey is an arbitrary advisory-lock key shared by every test
// that touches the admins table — including the ones in the api package,
// which uses the same key. Test binaries of different packages run in
// parallel against the one dev database, and admin state is global, so the
// lock keeps wipes/seeds/reads from interleaving.
const adminTestLockKey = 823441907

// withAdminLock runs f while holding the shared admins advisory lock on a
// dedicated connection. Session-level advisory locks are tied to one
// connection, so the lock is acquired and released on the same conn.
func withAdminLock(t *testing.T, pool *pgxpool.Pool, f func()) {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire conn for admin lock: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, adminTestLockKey); err != nil {
		t.Fatalf("take admin advisory lock: %v", err)
	}
	defer func() {
		_, _ = conn.Exec(ctx, `SELECT pg_advisory_unlock($1)`, adminTestLockKey)
	}()
	f()
}

// withAdminsEmpty runs f with the admins table empty, holding the shared
// admins advisory lock; the pre-existing rows are restored afterwards.
func withAdminsEmpty(t *testing.T, pool *pgxpool.Pool, f func()) {
	t.Helper()
	withAdminLock(t, pool, func() {
		ctx := context.Background()
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire conn for admin wipe: %v", err)
		}
		defer conn.Release()

		type savedAdmin struct {
			id           int64
			username     string
			passwordHash string
			createdAt    time.Time
		}
		var saved []savedAdmin
		rows, err := conn.Query(ctx, `SELECT id, username, password_hash, created_at FROM admins`)
		if err != nil {
			t.Fatalf("snapshot admins: %v", err)
		}
		for rows.Next() {
			var a savedAdmin
			if err := rows.Scan(&a.id, &a.username, &a.passwordHash, &a.createdAt); err != nil {
				t.Fatalf("scan admin snapshot: %v", err)
			}
			saved = append(saved, a)
		}
		rows.Close()
		if rows.Err() != nil {
			t.Fatalf("iterate admin snapshot: %v", rows.Err())
		}

		if _, err := conn.Exec(ctx, `DELETE FROM admins`); err != nil {
			t.Fatalf("wipe admins: %v", err)
		}
		defer func() {
			_, _ = conn.Exec(ctx, `DELETE FROM admins`)
			for _, a := range saved {
				_, _ = conn.Exec(ctx,
					`INSERT INTO admins (id, username, password_hash, created_at) VALUES ($1, $2, $3, $4)`,
					a.id, a.username, a.passwordHash, a.createdAt)
			}
		}()
		f()
	})
}

func TestAdminRoundtrip(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	withAdminLock(t, pool, func() {
		username := fmt.Sprintf("dbtest-admin-%d", time.Now().UnixNano())
		id, err := InsertAdmin(ctx, pool, username, "some-bcrypt-hash")
		if err != nil {
			t.Fatalf("InsertAdmin: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM admins WHERE id = $1`, id)
		})

		got, err := GetAdminByUsername(ctx, pool, username)
		if err != nil {
			t.Fatalf("GetAdminByUsername: %v", err)
		}
		if got.ID != id {
			t.Errorf("ID = %d, want %d", got.ID, id)
		}
		if got.Username != username {
			t.Errorf("Username = %q, want %q", got.Username, username)
		}
		if got.PasswordHash != "some-bcrypt-hash" {
			t.Errorf("PasswordHash = %q, want stored hash", got.PasswordHash)
		}
		if got.CreatedAt.IsZero() {
			t.Error("CreatedAt empty")
		}

		// A missing username must surface pgx.ErrNoRows (login maps it to 401).
		if _, err := GetAdminByUsername(ctx, pool, "no-such-"+username); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("GetAdminByUsername(missing) err = %v, want pgx.ErrNoRows", err)
		}
	})
}

func TestBootstrapAdminOnlyWhenEmpty(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	withAdminsEmpty(t, pool, func() {
		created, err := BootstrapAdmin(ctx, pool, "bootstrap-test", "hash-1")
		if err != nil {
			t.Fatalf("BootstrapAdmin (empty table): %v", err)
		}
		if !created {
			t.Fatal("BootstrapAdmin on an empty table reported created=false")
		}

		// Second call with a different name: table is non-empty → no-op.
		created, err = BootstrapAdmin(ctx, pool, "bootstrap-test-2", "hash-2")
		if err != nil {
			t.Fatalf("BootstrapAdmin (non-empty table): %v", err)
		}
		if created {
			t.Error("BootstrapAdmin on a non-empty table reported created=true")
		}

		// Exactly one row exists and it is the first one.
		var n int64
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM admins`).Scan(&n); err != nil {
			t.Fatalf("count admins: %v", err)
		}
		if n != 1 {
			t.Errorf("admins row count = %d, want 1", n)
		}
		if _, err := GetAdminByUsername(ctx, pool, "bootstrap-test-2"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("second bootstrap call created a row: err = %v", err)
		}
	})
}

// TestBootstrapAdminConcurrent pins the bootstrap race fix: N simultaneous
// first-run calls must yield exactly one created:true and zero errors. Every
// loser either sees the winner's row (ErrNoRows) or loses its insert to the
// unique constraint on username (23505), which must be caught and mapped to
// created:false — never surfaced as an error. All goroutines use the same
// username, mirroring the endpoint's hardcoded "admin".
func TestBootstrapAdminConcurrent(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	withAdminsEmpty(t, pool, func() {
		const n = 8
		start := make(chan struct{})
		type result struct {
			created bool
			err     error
		}
		results := make(chan result, n)
		for i := 0; i < n; i++ {
			go func() {
				<-start
				created, err := BootstrapAdmin(ctx, pool, "admin", "race-hash")
				results <- result{created, err}
			}()
		}
		close(start)

		trues := 0
		for i := 0; i < n; i++ {
			r := <-results
			if r.err != nil {
				t.Errorf("concurrent bootstrap call %d errored: %v", i, r.err)
			}
			if r.created {
				trues++
			}
		}
		if trues != 1 {
			t.Errorf("concurrent bootstrap created %d rows, want exactly 1", trues)
		}
	})
}

func TestDeleteAnnouncement(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	in := &Announcement{
		SourceID: fmt.Sprintf("test-delete-%d", time.Now().UnixNano()),
		Category: "notice",
		TitleEn:  "to be deleted",
	}
	id := seedUpsert(t, pool, in)

	if err := DeleteAnnouncement(ctx, pool, id); err != nil {
		t.Fatalf("DeleteAnnouncement: %v", err)
	}
	if _, err := GetAnnouncement(ctx, pool, id); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetAnnouncement after delete err = %v, want pgx.ErrNoRows", err)
	}

	// Deleting a missing id must surface pgx.ErrNoRows.
	if err := DeleteAnnouncement(ctx, pool, id); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("DeleteAnnouncement(missing) err = %v, want pgx.ErrNoRows", err)
	}
}
