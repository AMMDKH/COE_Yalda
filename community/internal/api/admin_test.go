package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nabard-community/internal/auth"
	"nabard-community/internal/db"
)

// setAdminEnv pins the admin env contract used by the handlers under test.
func setAdminEnv(t *testing.T) {
	t.Helper()
	t.Setenv("ADMIN_JWT_SECRET", "api-test-secret")
	t.Setenv("ADMIN_INITIAL_PASSWORD", "api-test-bootstrap-pw")
}

// adminToken returns a signed token for username (requireAdmin only checks
// the signature, so no DB row is needed).
func adminToken(t *testing.T, username string) string {
	t.Helper()
	setAdminEnv(t)
	tok, err := auth.SignToken(username)
	if err != nil {
		t.Fatalf("SignToken: %v", err)
	}
	return tok
}

// doJSON performs a request with an optional JSON body and Bearer token.
func doJSON(t *testing.T, h http.Handler, method, path string, body any, token string) *httptest.ResponseRecorder {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// seedAdmin inserts a test admin and removes the row after the test. Callers
// that seed admins must run inside withAdminLock (admin state is global).
func seedAdmin(t *testing.T, pool *pgxpool.Pool, username, password string) {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	id, err := db.InsertAdmin(context.Background(), pool, username, hash)
	if err != nil {
		t.Fatalf("InsertAdmin: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM admins WHERE id = $1`, id)
	})
}

// adminTestLockKey is the same arbitrary advisory-lock key the db package's
// admin tests use: test binaries of different packages run in parallel
// against the one dev database, and admin state is global, so every test
// touching admins serializes on this lock.
const adminTestLockKey = 823441907

// withAdminLock runs f while holding the shared admins advisory lock on a
// dedicated connection (session-level locks are tied to one connection).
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
// lock; the pre-existing rows are restored afterwards.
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

func decodeAdminItems(t *testing.T, rec *httptest.ResponseRecorder) []adminAnnouncementDTO {
	t.Helper()
	var body struct {
		Items []adminAnnouncementDTO `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode admin list body %q: %v", rec.Body.String(), err)
	}
	return body.Items
}

func containsAdminID(items []adminAnnouncementDTO, id int64) bool {
	for _, a := range items {
		if a.ID == id {
			return true
		}
	}
	return false
}

// TestAdminBootstrapCreatesOnce pins the first-run contract end to end:
// empty table → created:true, the admin can log in with the env password;
// second call → created:false no-op.
func TestAdminBootstrapCreatesOnce(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)
	setAdminEnv(t)
	withAdminsEmpty(t, pool, func() {
		rec := doJSON(t, h, http.MethodPost, "/api/admin/bootstrap", nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("bootstrap (1st) status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		var created struct {
			Created bool `json:"created"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode bootstrap body: %v", err)
		}
		if !created.Created {
			t.Fatal("bootstrap on empty table reported created:false")
		}

		// The created admin logs in with the env password.
		rec = doJSON(t, h, http.MethodPost, "/api/admin/login",
			map[string]string{"username": "admin", "password": "api-test-bootstrap-pw"}, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("login after bootstrap status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}

		// Second bootstrap call is a no-op.
		rec = doJSON(t, h, http.MethodPost, "/api/admin/bootstrap", nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("bootstrap (2nd) status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode bootstrap body (2nd): %v", err)
		}
		if created.Created {
			t.Error("second bootstrap call reported created:true, want no-op false")
		}
	})
}

// TestAdminBootstrapNoOpWhenNonEmpty: a non-empty admins table turns
// bootstrap into a no-op that leaves existing rows untouched.
func TestAdminBootstrapNoOpWhenNonEmpty(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)
	setAdminEnv(t)
	withAdminsEmpty(t, pool, func() {
		seedAdmin(t, pool, "existing-admin", "existing-pw")

		rec := doJSON(t, h, http.MethodPost, "/api/admin/bootstrap", nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("bootstrap status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		var created struct {
			Created bool `json:"created"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode bootstrap body: %v", err)
		}
		if created.Created {
			t.Error("bootstrap on non-empty table reported created:true")
		}

		// No bootstrap admin was added, and the existing one still logs in.
		if _, err := db.GetAdminByUsername(context.Background(), pool, "admin"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("bootstrap created an admin row despite non-empty table: err = %v", err)
		}
		rec = doJSON(t, h, http.MethodPost, "/api/admin/login",
			map[string]string{"username": "existing-admin", "password": "existing-pw"}, "")
		if rec.Code != http.StatusOK {
			t.Errorf("existing admin login status = %d, want 200", rec.Code)
		}
	})
}

// TestAdminBootstrapWithoutPassword: the env password is required — the
// endpoint answers 500 rather than creating an admin with an empty password.
func TestAdminBootstrapWithoutPassword(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)
	t.Setenv("ADMIN_INITIAL_PASSWORD", "")
	withAdminsEmpty(t, pool, func() {
		rec := doJSON(t, h, http.MethodPost, "/api/admin/bootstrap", nil, "")
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("bootstrap without password status = %d, want 500 (body %s)", rec.Code, rec.Body.String())
		}
		if _, err := db.GetAdminByUsername(context.Background(), pool, "admin"); !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("bootstrap without password created a row: err = %v", err)
		}
	})
}

// TestAdminLoginFlow pins login with httptest: good credentials → token that
// opens admin endpoints; wrong password and unknown user → 401; malformed
// body → 400.
func TestAdminLoginFlow(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)
	setAdminEnv(t)
	withAdminLock(t, pool, func() {
		seedAdmin(t, pool, "login-admin", "correct-pw")

		// Good credentials → 200 + token, and the token passes requireAdmin.
		rec := doJSON(t, h, http.MethodPost, "/api/admin/login",
			map[string]string{"username": "login-admin", "password": "correct-pw"}, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("login status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		var login struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &login); err != nil {
			t.Fatalf("decode login body: %v", err)
		}
		if login.Token == "" {
			t.Fatal("login returned an empty token")
		}
		rec = doJSON(t, h, http.MethodGet, "/api/admin/announcements", nil, login.Token)
		if rec.Code != http.StatusOK {
			t.Errorf("authed list with login token status = %d, want 200", rec.Code)
		}

		// Wrong password → 401, same body as unknown user.
		rec = doJSON(t, h, http.MethodPost, "/api/admin/login",
			map[string]string{"username": "login-admin", "password": "wrong-pw"}, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("wrong password status = %d, want 401", rec.Code)
		}
		rec = doJSON(t, h, http.MethodPost, "/api/admin/login",
			map[string]string{"username": "no-such-user", "password": "correct-pw"}, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("unknown user status = %d, want 401", rec.Code)
		}

		// Malformed body → 400.
		req := httptest.NewRequest(http.MethodPost, "/api/admin/login", strings.NewReader("not-json"))
		recBad := httptest.NewRecorder()
		h.ServeHTTP(recBad, req)
		if recBad.Code != http.StatusBadRequest {
			t.Errorf("malformed body status = %d, want 400", recBad.Code)
		}
	})
}

// TestAdminCRUDWithToken walks the full authenticated CRUD flow: unauthorized
// 401s, create (with defaults), list-including-draft, update, delete.
func TestAdminCRUDWithToken(t *testing.T) {
	pool := testPool(t)
	h := NewHandler(pool)
	tok := adminToken(t, "crud-admin")

	// Every admin endpoint answers 401 without a token or with garbage.
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/admin/announcements"},
		{http.MethodPost, "/api/admin/announcements"},
		{http.MethodPut, "/api/admin/announcements/1"},
		{http.MethodDelete, "/api/admin/announcements/1"},
	} {
		rec := doJSON(t, h, c.method, c.path, nil, "")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token = %d, want 401", c.method, c.path, rec.Code)
		}
		rec = doJSON(t, h, c.method, c.path, nil, "garbage.token")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with garbage token = %d, want 401", c.method, c.path, rec.Code)
		}
	}

	// Create: titleFa required, category/status default to notice/draft,
	// publishedAt defaults to today.
	rec := doJSON(t, h, http.MethodPost, "/api/admin/announcements",
		map[string]string{"titleFa": "عنوان جدید", "summaryFa": "خلاصه", "contentFa": "متن"}, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("create without token = %d, want 401", rec.Code)
	}
	rec = doJSON(t, h, http.MethodPost, "/api/admin/announcements",
		map[string]string{"summaryFa": "no title"}, tok)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("create without titleFa = %d, want 400", rec.Code)
	}
	rec = doJSON(t, h, http.MethodPost, "/api/admin/announcements",
		map[string]string{"titleFa": "عنوان جدید", "status": "bogus"}, tok)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("create with bogus status = %d, want 400", rec.Code)
	}

	rec = doJSON(t, h, http.MethodPost, "/api/admin/announcements",
		map[string]string{"titleFa": "عنوان جدید", "summaryFa": "خلاصه", "contentFa": "متن"}, tok)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201 (body %s)", rec.Code, rec.Body.String())
	}
	var created adminAnnouncementDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	if created.ID == 0 {
		t.Fatal("create returned id 0")
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM announcements WHERE id = $1`, created.ID)
	})
	if created.Status != "draft" || created.Category != "notice" {
		t.Errorf("create defaults: status=%q category=%q, want draft/notice", created.Status, created.Category)
	}
	if created.PublishedAt != time.Now().Format("2006-01-02") {
		t.Errorf("create publishedAt = %q, want today", created.PublishedAt)
	}
	if created.TitleFa != "عنوان جدید" || created.SummaryFa != "خلاصه" || created.ContentFa != "متن" {
		t.Errorf("create fa fields roundtrip: %q/%q/%q", created.TitleFa, created.SummaryFa, created.ContentFa)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Error("create timestamps empty")
	}

	// Admin list includes the draft row (public list must NOT).
	rec = doJSON(t, h, http.MethodGet, "/api/admin/announcements?status=draft&limit=1000", nil, tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin list status = %d, want 200", rec.Code)
	}
	if !containsAdminID(decodeAdminItems(t, rec), created.ID) {
		t.Errorf("admin list missing created draft row %d", created.ID)
	}
	raw := rec.Body.String()
	if !strings.Contains(raw, `"status"`) {
		t.Errorf("admin list does not expose status: %s", raw)
	}

	// Update: all five fields are written; English fields untouched.
	rec = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/admin/announcements/%d", created.ID),
		map[string]string{
			"titleFa": "عنوان ویرایش", "summaryFa": "خ۲", "contentFa": "م۲",
			"category": "activity", "status": "published",
		}, tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var updated adminAnnouncementDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode update body: %v", err)
	}
	if updated.TitleFa != "عنوان ویرایش" || updated.SummaryFa != "خ۲" || updated.ContentFa != "م۲" {
		t.Errorf("update fa fields: %q/%q/%q", updated.TitleFa, updated.SummaryFa, updated.ContentFa)
	}
	if updated.Category != "activity" || updated.Status != "published" {
		t.Errorf("update category/status = %q/%q, want activity/published", updated.Category, updated.Status)
	}

	// Update validation: missing status/category → 400, bogus status → 400,
	// missing id → 404, malformed id → 404.
	rec = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/admin/announcements/%d", created.ID),
		map[string]string{"titleFa": "x"}, tok)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("update without status/category = %d, want 400", rec.Code)
	}
	rec = doJSON(t, h, http.MethodPut, fmt.Sprintf("/api/admin/announcements/%d", created.ID),
		map[string]string{"titleFa": "x", "category": "notice", "status": "nope"}, tok)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("update with bogus status = %d, want 400", rec.Code)
	}
	rec = doJSON(t, h, http.MethodPut, "/api/admin/announcements/9223372036854775807",
		map[string]string{"titleFa": "x", "category": "notice", "status": "draft"}, tok)
	if rec.Code != http.StatusNotFound {
		t.Errorf("update missing id = %d, want 404", rec.Code)
	}
	rec = doJSON(t, h, http.MethodPut, "/api/admin/announcements/not-a-number",
		map[string]string{"titleFa": "x", "category": "notice", "status": "draft"}, tok)
	if rec.Code != http.StatusNotFound {
		t.Errorf("update malformed id = %d, want 404", rec.Code)
	}

	// Delete: 200, row gone, second delete 404, malformed id 404.
	rec = doJSON(t, h, http.MethodDelete, fmt.Sprintf("/api/admin/announcements/%d", created.ID), nil, tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var del struct {
		Deleted bool `json:"deleted"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &del); err != nil || !del.Deleted {
		t.Errorf("delete body = %s, want deleted:true", rec.Body.String())
	}
	if _, err := db.GetAnnouncement(context.Background(), pool, created.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("GetAnnouncement after delete err = %v, want pgx.ErrNoRows", err)
	}
	rec = doJSON(t, h, http.MethodDelete, fmt.Sprintf("/api/admin/announcements/%d", created.ID), nil, tok)
	if rec.Code != http.StatusNotFound {
		t.Errorf("second delete = %d, want 404", rec.Code)
	}
	rec = doJSON(t, h, http.MethodDelete, "/api/admin/announcements/not-a-number", nil, tok)
	if rec.Code != http.StatusNotFound {
		t.Errorf("delete malformed id = %d, want 404", rec.Code)
	}
}
